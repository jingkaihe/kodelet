import { executionOptionsSchema, type ExecutionOptions } from '../execution.js';
import type { ExtensionEntrypoint } from '../portable.js';
import { attachExtensions } from './relay.js';
import { DaemonAPI, generateConversationId } from './transport.js';
import type {
  ChatRequest,
  ChatStreamEvent,
  ContentBlock,
  Conversation,
  SessionSettings,
} from './types.js';

export interface CreateSessionOptions extends SessionSettings {
  /** Resume an existing conversation. Creation settings cannot be changed on resume. */
  resume?: string;
  runner?: string;
  profile?: string;
  environmentProfile?: string;
  cwd?: string;
  projectId?: string;
  parentConversationId?: string;
  options?: ExecutionOptions;
  extensions?: ExtensionEntrypoint[];
  signal?: AbortSignal;
}

export interface RunOptions {
  message: string;
  content?: ContentBlock[];
  signal?: AbortSignal;
  onEvent?: (event: ChatStreamEvent) => void;
}

export interface AgentResponse {
  conversationId: string;
  turnId: string;
  content: string;
}

type Attachment = Awaited<ReturnType<typeof attachExtensions>>;

/** A new client owns its event socket unless a host supplies a shared API. */
export class Client {
  readonly api: DaemonAPI;
  private readonly shared: boolean;
  private readonly sessions = new Set<Session>();
  private readonly shutdown = new AbortController();
  private closing?: Promise<void>;

  constructor(api?: DaemonAPI) {
    this.shared = Boolean(api);
    this.api = api ?? new DaemonAPI();
  }

  async createSession(input: CreateSessionOptions = {}): Promise<Session> {
    const signal = input.signal
      ? AbortSignal.any([this.shutdown.signal, input.signal])
      : this.shutdown.signal;
    signal.throwIfAborted();
    const {
      resume,
      profile,
      environmentProfile,
      cwd,
      projectId,
      parentConversationId,
      instructions,
      metadata,
      noTools,
      allowedTools,
      extensions,
    } = input;
    const options = input.options && executionOptionsSchema.parse(input.options);
    const settings = { instructions, metadata, noTools, allowedTools };
    const session = Object.values(settings).some((value) => value !== undefined)
      ? structuredClone(settings)
      : undefined;
    if (
      resume !== undefined &&
      (!resume.trim() ||
        session ||
        parentConversationId ||
        projectId ||
        cwd ||
        environmentProfile ||
        profile)
    ) {
      throw new Error(
        'Resume requires a conversation ID and inherits its saved session and workspace'
      );
    }
    const id = resume ?? generateConversationId();
    let runnerId = input.runner;
    if (resume) {
      const saved = await this.api.getConversation(id, signal);
      if (runnerId && runnerId !== saved.runnerId)
        throw new Error('Runner does not match the saved conversation');
      runnerId = saved.runnerId;
    }
    let attachment: Attachment | undefined;
    if (extensions?.length) {
      if (options?.noExtensions)
        throw new Error('Session extensions are disabled by options.noExtensions');
      if (!runnerId && projectId) runnerId = (await this.api.getProject(projectId)).runnerId;
      runnerId ||= (await this.api.getChatSettings(undefined, undefined, { bootstrap: true }))
        .defaultRunnerId;
      if (!runnerId) throw new Error('Select a runner for session extensions');
      signal.throwIfAborted();
      attachment = await attachExtensions({
        clientId: this.api.clientId,
        conversationId: id,
        runnerId,
        extensions,
        signal,
      });
    }
    if (signal.aborted) {
      await attachment?.close();
      signal.throwIfAborted();
    }
    const creation = resume
      ? undefined
      : { runnerId, profile, environmentProfile, cwd, projectId, parentConversationId, session };
    const handle = new Session(this.api, id, creation, options, attachment, () =>
      this.sessions.delete(handle)
    );
    this.sessions.add(handle);
    return handle;
  }

  close(): Promise<void> {
    if (!this.closing) {
      this.shutdown.abort();
      this.closing = Promise.allSettled([...this.sessions].map((s) => s.close())).then((results) => {
        if (!this.shared) this.api.setChatEventSocket(null);
        const failure = results.find((item) => item.status === 'rejected');
        if (failure) throw failure.reason;
      });
    }
    return this.closing;
  }
}

/** A conversation ID is allocated locally; its first accepted turn creates the durable record. */
export class Session {
  private closing?: Promise<void>;
  private running?: { controller: AbortController; finished: Promise<AgentResponse> };

  /** @internal Use Client.createSession. */
  constructor(
    private readonly api: DaemonAPI,
    readonly id: string,
    private creation: Partial<ChatRequest> | undefined,
    private readonly options: ExecutionOptions | undefined,
    private readonly attachment: Attachment | undefined,
    private readonly release: () => void
  ) {}

  getConversation(): Promise<Conversation> {
    return this.api.getConversation(this.id);
  }

  send(message: string, options: Omit<RunOptions, 'message'> = {}): Promise<AgentResponse> {
    return this.runAndWait({ ...options, message });
  }

  async runAndWait(input: RunOptions): Promise<AgentResponse> {
    if (this.closing) throw new Error('Cannot run a closed session');
    if (this.running) throw new Error('A run is already in progress');
    if (this.attachment?.closed)
      throw new Error('Session extensions disconnected; resume and reattach them');
    const controller = new AbortController();
    const signal = input.signal
      ? AbortSignal.any([controller.signal, input.signal])
      : controller.signal;
    signal.throwIfAborted();
    const finished = this.run(input, signal);
    this.running = { controller, finished };
    try {
      return await finished;
    } finally {
      this.running = undefined;
    }
  }

  private async run(input: RunOptions, signal: AbortSignal): Promise<AgentResponse> {
    const turnId = generateConversationId();
    let error: Error | undefined;
    let result: string | undefined;
    let cancelled = false;
    // Disconnecting only unsubscribes. The daemon also records a cancellation
    // for a POST still in flight, without touching another tab's active turn.
    let stopping: Promise<unknown> | undefined;
    const cancel = () => {
      stopping = this.api.stopTurn(this.id, turnId);
      void stopping.catch(() => {}); // Awaited in finally, including late aborts.
    };
    signal.addEventListener('abort', cancel, { once: true });
    try {
      await this.api.streamChat(
        {
          ...this.creation,
          conversationId: this.id,
          turnId,
          sessionExtensionsId: this.attachment?.id,
          options: this.options,
          message: input.message,
          content: input.content,
        },
        {
          signal,
          onEvent: (event) => {
            if (event.kind === 'error') error = new Error(event.error || 'Agent run failed');
            if (event.kind === 'done') cancelled = Boolean(event.cancelled);
            if (event.kind === 'result') result = event.result;
            input.onEvent?.(event);
          },
        }
      );
    } finally {
      signal.removeEventListener('abort', cancel);
      await stopping;
    }
    signal.throwIfAborted();
    if (cancelled) throw new DOMException('Run cancelled', 'AbortError');
    if (error) throw error;
    this.creation = undefined;
    // The durable result also covers missed text during socket reconnection.
    result ??= (await this.api.getTurnReceipt(this.id, turnId)).result;
    return { conversationId: this.id, turnId, content: result ?? '' };
  }

  async steer(message: string) {
    if (!this.running) throw new Error('Steering requires an active run');
    return this.api.steerConversation(this.id, message);
  }

  async cancel(): Promise<void> {
    const run = this.running;
    if (!run) return;
    run.controller.abort();
    try {
      await run.finished;
    } catch (error) {
      // A local abort is expected. Failure to stop the actual turn is not.
      if (!(error instanceof Error && error.name === 'AbortError')) throw error;
    }
  }

  close(): Promise<void> {
    this.closing ??= this.cancel()
      .finally(() => this.attachment?.close())
      .finally(this.release);
    return this.closing;
  }
}
