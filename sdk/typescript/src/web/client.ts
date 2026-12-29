import { executionOptionsSchema, type ExecutionOptions } from '../execution.js';
import type { ExtensionEntrypoint } from '../portable.js';
import { startCall, type StartedCall } from './call.js';
import { attachExtensions, type Attachment } from './relay.js';
import { DaemonAPI, generateConversationId } from './transport.js';
import type {
  ChatRequest,
  ChatStreamEvent,
  ContentBlock,
  Conversation,
  RealtimeEvent,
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

export interface CallOptions {
  /** Who is speaking, in up to 4,096 bytes. The server adds its own rules. */
  instructions?: string;
  /** One of the voices in `api.getRealtimeCapabilities()`. */
  voice?: string;
  /** Ends the call. */
  signal?: AbortSignal;
  onConnected?: () => void;
  /** Captions and warnings. */
  onEvent?: (event: RealtimeEvent) => void;
  /** Every event of the conversation's turns, spoken or sent. */
  onTurnEvent?: (event: ChatStreamEvent) => void;
}

export interface Call {
  /** Resolves when the call ends, or rejects with a message for the user if it failed. */
  readonly ended: Promise<void>;
  mute: (on: boolean) => void;
  end: () => void;
}

export interface AgentResponse {
  conversationId: string;
  turnId: string;
  content: string;
}

function activeSignal(controller: AbortController, external?: AbortSignal): AbortSignal {
  const signal = external ? AbortSignal.any([controller.signal, external]) : controller.signal;
  signal.throwIfAborted();
  return signal;
}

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
    const signal = activeSignal(this.shutdown, input.signal);
    const { resume, extensions, profile, environmentProfile, cwd, projectId, parentConversationId } = input;
    const { instructions, metadata, noTools, allowedTools } = input;
    const options = input.options && executionOptionsSchema.parse(input.options);
    const workspace = { profile, environmentProfile, cwd, projectId, parentConversationId };
    const settings = { instructions, metadata, noTools, allowedTools };
    const session = Object.values(settings).some((value) => value !== undefined)
      ? structuredClone(settings)
      : undefined;
    if (resume !== undefined && (!resume.trim() || session || Object.values(workspace).some(Boolean))) {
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
    const creation = resume ? undefined : { runnerId, ...workspace, session };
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
  private calling?: StartedCall;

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
    const signal = activeSignal(controller, input.signal);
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

  /**
   * Talks with the conversation's agent. A voice hands it each request as an ordinary turn with
   * this session's tools. Call this from a click or key press. Hanging up leaves a turn running
   * until this session closes.
   */
  call({ instructions, signal, onTurnEvent, ...options }: CallOptions = {}): Call {
    if (this.closing) throw new Error('Cannot call from a closed session');
    if (this.calling) throw new Error('A call is already in progress');
    signal?.throwIfAborted();
    const watching = new AbortController();
    let call!: StartedCall;
    const ended = new Promise<void>((resolve, reject) => {
      call = startCall({
        ...options,
        api: this.api,
        chat: {
          ...this.creation,
          conversationId: this.id,
          sessionExtensionsId: this.attachment?.id,
          options: this.options,
          message: '',
        },
        persona: instructions,
        onStarted: () => {
          this.creation = undefined;
          // The server also gives this watcher any prompts from turns that the voice starts.
          this.api
            .streamConversation(this.id, {
              signal: watching.signal,
              onEvent: (event) => onTurnEvent?.(event),
            })
            .catch(() => {}); // The call reports a lost connection.
        },
        onEnded: (error) => {
          this.calling = undefined;
          watching.abort();
          if (error) reject(error);
          else resolve();
        },
      });
    });
    ended.catch(() => {}); // The caller may not watch it.
    this.calling = call;
    signal?.addEventListener('abort', call.end, { once: true });
    return { ended, mute: call.mute, end: call.end };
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
    this.calling?.end();
    this.closing ??= this.cancel()
      .finally(() => this.attachment?.close())
      .finally(this.release);
    return this.closing;
  }
}
