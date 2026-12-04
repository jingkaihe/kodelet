import { spawn as spawnProcess, type SpawnOptions } from "node:child_process";
import { EventEmitter } from "node:events";
import { StringDecoder } from "node:string_decoder";

import { createExtensionHost } from "./api.js";
import { ExtensionRuntime, type ExtensionRPCMessage } from "./runtime.js";
import { executionArgs, executionOptionsSchema, remoteExecutionOptions, type ExecutionOptions } from "./execution.js";
import type {
  ExtensionEntrypoint,
  UIConfirmRequest,
  UIInputRequest,
  UINotifyRequest,
  UISelectRequest,
} from "./types.js";

const ACP_PROTOCOL_VERSION = 1;
/** ACP's error code for a missing resource, such as an unknown conversation. */
const RESOURCE_NOT_FOUND = -32002;
const ACP_MESSAGE_LIMIT = 64 * 1024 * 1024;
const EXTENSION_FRAME_METHOD = "kodelet/extensionFrame";
const CONTEXT_COMPACTED_METADATA_KEY = "kodelet/contextCompacted";

export type BridgeTransport = "unix" | "tcp";

export type ProfileValue = string | number | boolean | string[] | number[] | boolean[] | ProfileObject | undefined;
export interface ProfileObject {
  [key: string]: ProfileValue;
}

export interface ProfileInput extends ProfileObject {
  name?: string;
  provider?: string;
  /** @deprecated Use provider. Accepted for compatibility with early SDK examples. */
  profiler?: string;
}

export interface AgentUIHandlers {
  input?(request: UIInputRequest, signal?: AbortSignal): Promise<string | undefined> | string | undefined;
  confirm?(request: UIConfirmRequest, signal?: AbortSignal): Promise<boolean> | boolean;
  select?(request: UISelectRequest, signal?: AbortSignal): Promise<string | undefined> | string | undefined;
  notify?(request: UINotifyRequest, signal?: AbortSignal): Promise<void> | void;
}

export interface ClientOptions {
  /** Explicit daemon endpoint and registered runner; never use a local fallback. */
  server?: string;
  runner?: string;
  /** Kodelet executable to launch. Defaults to `kodelet`. */
  command?: string;
  /** Default working directory for sessions. Defaults to process.cwd(). */
  cwd?: string;
  /** Extra environment variables for spawned kodelet processes. */
  env?: NodeJS.ProcessEnv;
  /** Test seam for spawning kodelet. */
  spawn?: SpawnFunction;
}

export interface CreateSessionOptions {
  options?: ExecutionOptions;
  environmentProfile?: string;
  /** Named profile, inline profile, or omitted to use the default Kodelet config. */
  profile?: string | Profile | ProfileInput;
  /** Session-scoped callbacks hosted in this SDK process and exposed by the selected runner. */
  extensions?: ExtensionEntrypoint[];
  /** Kept for API compatibility. ACP emits chunks as JSON-RPC session/update notifications. */
  streaming?: boolean;
  /** Working directory for the agent. Defaults to the client cwd or process.cwd(). */
  cwd?: string;
  /** Existing Kodelet conversation ID to resume. */
  resume?: string;
  /** Parent of a new conversation, independent of context inheritance. Cannot be combined with resume. */
  parentConversationId?: string;
  /** Maximum agentic turns for each run. 0/undefined means Kodelet default. */
  maxTurns?: number;
  /** Local handlers for inline extension ctx.ui input, confirm, select, and notify requests. */
  ui?: AgentUIHandlers;
  /** @deprecated Compatibility no-op. Inline extensions use the authenticated ACP relay, not local sockets. */
  extensionTransport?: BridgeTransport;
}

export interface RunOptions {
  message: string;
  images?: string[];
  /** ACP configures max turns when the session process starts; per-run overrides are not supported. */
  maxTurns?: number;
  signal?: AbortSignal;
}

export interface AgentResponse {
  content: string;
  conversationId?: string;
  /** Run event log; transient tool.update snapshots are coalesced by toolCallId. */
  events: AgentStreamEvent[];
  exitCode: number;
  stopReason?: string;
}

export type SessionSteeringOutcome = "injected" | "startedNewTurn" | "promptRequired" | "failed";

export interface SessionSteerResult {
  outcome: SessionSteeringOutcome;
  reason?: string;
}

/** A turn's status; `accepted` and `running` turns have not finished. */
export type ConversationTurnStatus = "accepted" | "running" | "succeeded" | "failed" | "cancelled" | "interrupted";

/** The daemon's record of one submitted turn. */
export interface ConversationTurn {
  id: string;
  status: ConversationTurnStatus;
  /** Final reply of a succeeded turn. */
  result?: string;
  error?: string;
  createdAt: string;
  updatedAt: string;
}

/** A conversation's token usage and estimated cost. */
export interface ConversationUsage {
  inputTokens: number;
  outputTokens: number;
  cacheReadTokens: number;
  cacheWriteTokens: number;
  inputCost: number;
  outputCost: number;
  cacheReadCost: number;
  cacheWriteCost: number;
  totalCost: number;
  currentContextWindow: number;
  maxContextWindow: number;
}

/**
 * A conversation's state without its messages, cheap enough to poll. A
 * conversation whose first turn was accepted but not yet saved has only
 * `id`, `running`, and `latestTurn`.
 */
export interface ConversationStatus {
  id: string;
  cwd?: string;
  profile?: string;
  model?: string;
  runnerId?: string;
  summary?: string;
  /** True while the daemon is running or about to run a turn. */
  running: boolean;
  messageCount: number;
  createdAt?: string;
  updatedAt?: string;
  usage: ConversationUsage;
  /** Most recently submitted turn, if any is on record. */
  latestTurn?: ConversationTurn;
}

export interface StopConversationOptions {
  /** Stop only this turn, including one the daemon accepted but has not started. */
  turnId?: string;
}

export interface SearchConversationsOptions {
  /** Keep only conversations saved with this exact absolute directory. */
  cwd?: string;
  /** Keep only conversations on this runner. */
  runnerId?: string;
  /** Maximum number of conversations, 1-100; defaults to 10. */
  limit?: number;
  /** Skip this many of the most relevant conversations. */
  offset?: number;
  /** Highlighted excerpts per conversation, 1-10; defaults to 3. */
  matches?: number;
}

/** Where a search match was found. */
export type ConversationSearchMatchKind = "title" | "text" | "tool-use" | "compaction";

/** A highlighted excerpt; matched terms are wrapped in `**`. */
export interface ConversationSearchMatch {
  /** The entry's position in the transcript; the title uses -1. */
  entryIndex: number;
  role?: string;
  kind: ConversationSearchMatchKind;
  snippet: string;
}

/** One matching conversation. */
export interface ConversationSearchResult {
  id: string;
  title: string;
  cwd?: string;
  runnerId?: string;
  createdAt: string;
  updatedAt: string;
  messageCount: number;
  matchCount: number;
  matches: ConversationSearchMatch[];
}

/** One page of matching conversations, most relevant first. */
export interface ConversationSearchResults {
  conversations: ConversationSearchResult[];
  /** Every matching conversation, not only this page. */
  total: number;
  /** Conversations not yet indexed; results may be incomplete while nonzero. */
  searchPending: number;
}

export interface QueryConversationsOptions {
  /** Maximum rows, 1-1000; defaults to 100. */
  maxRows?: number;
  /** Maximum characters per text value, 1-100000; defaults to 4000. */
  maxCellChars?: number;
}

/**
 * One read-only query's columns and rows. Values are numbers, strings, or
 * null; integers beyond ±(2^53-1) arrive as decimal strings, and text cut at
 * `maxCellChars` ends with "… [+N chars]".
 */
export interface ConversationQueryResult {
  columns: string[];
  rows: Array<Array<string | number | null>>;
  /** The query produced more rows than were returned. */
  truncated: boolean;
  /** Text values cut at `maxCellChars`. */
  truncatedCells: number;
  /** Conversations not yet in the event log; results may be incomplete while nonzero. */
  indexPending: number;
  elapsedMs: number;
}

/**
 * `markdown` renders the transcript, including tool calls and results, after a
 * metadata header, like `kodelet conversation show --format markdown`.
 * `messages` lists display messages as role and content.
 */
export type ConversationFormat = "markdown" | "messages";

export interface GetConversationOptions {
  /** Defaults to `markdown`. */
  format?: ConversationFormat;
  /** Shorten verbose tool results in Markdown. */
  truncateToolResults?: boolean;
}

/** One display message of a saved conversation. */
export interface ConversationMessage {
  role: string;
  content: string;
}

/**
 * A saved conversation's metadata and transcript: `markdown` for the
 * `markdown` format and `messages` for the `messages` format.
 */
export interface Conversation {
  id: string;
  title: string;
  cwd?: string;
  runnerId?: string;
  createdAt: string;
  updatedAt: string;
  markdown?: string;
  messages?: ConversationMessage[];
}

export interface AgentStreamEvent<T = unknown> {
  type: string;
  data: T;
  conversationId?: string;
  raw?: unknown;
}

export interface AssistantMessageDeltaData {
  deltaContent: string;
}

export interface AssistantMessageData {
  content: string;
}

export interface AssistantThinkingDeltaData {
  deltaContent: string;
}

export interface ToolCallData {
  toolName: string;
  input: unknown;
  rawInput?: string;
  toolCallId?: string;
}

export interface ToolResultData {
  toolName: string;
  result: string;
  toolCallId?: string;
  status?: string;
}

export type ToolUpdateData = ToolResultData;

export interface CompactionMarker {
  id: string;
  method: "api" | "summary";
  summary?: string;
  createdAt: string;
}

export interface ContextCompactedData {
  compaction: CompactionMarker;
  /** Place the marker before the current submitted user message during pre-turn compaction. */
  beforeCurrentUser: boolean;
}

export interface SessionEventMap {
  "agent.start": AgentStreamEvent<{ message: string }>;
  "agent.end": AgentStreamEvent<AgentResponse>;
  "assistant.message_delta": AgentStreamEvent<AssistantMessageDeltaData>;
  "assistant.message": AgentStreamEvent<AssistantMessageData>;
  "assistant.thinking_start": AgentStreamEvent<Record<string, never>>;
  "assistant.thinking_delta": AgentStreamEvent<AssistantThinkingDeltaData>;
  "assistant.thinking_end": AgentStreamEvent<Record<string, never>>;
  "assistant.content_end": AgentStreamEvent<Record<string, never>>;
  "user.message": AgentStreamEvent<{ content: string }>;
  "context.compacted": AgentStreamEvent<ContextCompactedData>;
  "tool.call": AgentStreamEvent<ToolCallData>;
  "tool.update": AgentStreamEvent<ToolUpdateData>;
  "tool.result": AgentStreamEvent<ToolResultData>;
  "agent.output": AgentStreamEvent<{ line: string }>;
  "agent.error": AgentStreamEvent<{ message: string }>;
  event: AgentStreamEvent;
}

export interface SpawnedProcess extends EventEmitter {
  stdin?: NodeJS.WritableStream | null;
  stdout?: NodeJS.ReadableStream | null;
  stderr?: NodeJS.ReadableStream | null;
  kill(signal?: NodeJS.Signals | number): boolean;
}

export type SpawnFunction = (command: string, args: string[], options: SpawnOptions) => SpawnedProcess;

interface ResolvedProfile {
  args: string[];
  config?: ProfileInput;
}

interface JsonRPCMessage {
  jsonrpc?: "2.0";
  id?: number | string | null;
  method?: string;
  params?: unknown;
  result?: unknown;
  error?: { code: number; message: string; data?: unknown };
}

interface PendingRPCRequest {
  resolve(value: unknown): void;
  reject(error: Error): void;
}

interface ACPContentBlock {
  type: string;
  text?: string;
  data?: string;
  mimeType?: string;
  uri?: string;
  name?: string;
  resource?: {
    uri: string;
    mimeType?: string;
    text?: string;
    blob?: string;
  };
  _meta?: Record<string, unknown>;
}

interface ACPToolCallUpdate {
  sessionUpdate?: string;
  toolCallId?: string;
  toolName?: string;
  title?: string;
  kind?: string;
  status?: string;
  rawInput?: unknown;
  content?: unknown[];
}

export class Profile {
  readonly name?: string;
  readonly config: ProfileInput;

  constructor(config: string | ProfileInput) {
    if (typeof config === "string") {
      this.name = config;
      this.config = { name: config };
      return;
    }

    const normalized = { ...config };
    if (normalized.provider === undefined && typeof normalized.profiler === "string") {
      normalized.provider = normalized.profiler;
    }
    delete normalized.profiler;

    this.name = typeof normalized.name === "string" ? normalized.name : undefined;
    this.config = normalized;
  }

  static named(name: string): Profile {
    return new Profile(name);
  }

  isNamedOnly(): boolean {
    return Object.keys(this.config).every((key) => key === "name");
  }

  toLaunchConfig(): ResolvedProfile {
    if (this.name && this.isNamedOnly()) {
      return { args: ["--profile", this.name] };
    }

    return {
      args: [],
      config: this.config,
    };
  }
}

export class AgentRunError extends Error {
  readonly code: number | null;
  readonly signal: NodeJS.Signals | null;
  readonly stderr: string;

  constructor(message: string, opts: { code: number | null; signal: NodeJS.Signals | null; stderr: string }) {
    super(message);
    this.name = "AgentRunError";
    this.code = opts.code;
    this.signal = opts.signal;
    this.stderr = opts.stderr;
  }
}

/** The daemon has neither the conversation nor any turn submitted to it. */
export class ConversationNotFoundError extends Error {
  readonly conversationId: string;

  constructor(conversationId: string) {
    super(`Conversation not found: ${conversationId}`);
    this.name = "ConversationNotFoundError";
    this.conversationId = conversationId;
  }
}

class RPCError extends Error {
  readonly code: number;
  readonly data?: unknown;

  constructor(error: { code: number; message: string; data?: unknown }) {
    super(error.message);
    this.name = "RPCError";
    this.code = error.code;
    this.data = error.data;
  }
}

export class Client {
  private readonly command: string;
  private readonly cwd: string;
  private readonly env: NodeJS.ProcessEnv;
  private readonly spawn: SpawnFunction;
  private readonly sessions = new Set<Session>();
  private readonly serverArgs: string[];
  private readonly endpointArgs: string[];

  constructor(options: ClientOptions = {}) {
    this.command = options.command ?? "kodelet";
    this.cwd = options.cwd ?? process.cwd();
    this.serverArgs = options.server ? ["--server", options.server] : [];
    this.endpointArgs = [...this.serverArgs, ...(options.runner ? ["--runner", options.runner] : [])];
    this.env = options.env ?? {};
    this.spawn = options.spawn ?? ((command, args, spawnOptions) => spawnProcess(command, args, spawnOptions) as SpawnedProcess);
  }

  async createSession(options: CreateSessionOptions = {}): Promise<Session> {
    if (options.extensionTransport !== undefined && options.extensionTransport !== "unix" && options.extensionTransport !== "tcp") {
      throw new Error("extensionTransport must be unix or tcp (both are compatibility no-ops)");
    }
    const parentConversationId = options.parentConversationId;
    if (parentConversationId !== undefined) {
      if (typeof parentConversationId !== "string" || !parentConversationId.trim()) {
        throw new Error("parentConversationId must be a non-empty conversation ID");
      }
      if (options.resume) {
        throw new Error("parentConversationId cannot be combined with resume; existing conversations retain their parent");
      }
    }
    const cwd = options.cwd ?? this.cwd;
    const profile = normalizeProfile(options.profile);
    const inline = profile && !profile.isNamedOnly() ? remoteExecutionOptions(profile.config) : {};
    const overrides = options.options === undefined ? {} : executionOptionsSchema.parse(options.options);
    const execution = executionOptionsSchema.parse({ ...inline, ...overrides, ...(options.maxTurns === undefined ? {} : { maxTurns: options.maxTurns }) });
    let rpc: ACPRPCClient | undefined;

    try {
      const env = cleanEnv(this._baseEnv());
      const args = ["acp", ...this.endpointArgs, ...executionArgs(execution),
        ...(profile?.name && profile.isNamedOnly() ? [`--profile=${profile.name}`] : []),
        ...(options.environmentProfile ? [`--runner-profile=${options.environmentProfile}`] : [])];
      rpc = new ACPRPCClient(this._spawn(args, { cwd: process.cwd(), env, stdio: ["pipe", "pipe", "pipe"] }), options.extensions, options.ui);
      await rpc.initialize();
      const sessionID = options.resume ? await rpc.loadSession(options.resume, cwd) : await rpc.createSession(cwd, parentConversationId?.trim());
      const session = new Session(this, {
        ...options,
        cwd,
        profile,
        sessionID,
        rpc,
      });
      this.sessions.add(session);
      return session;
    } catch (error) {
      await rpc?.close();
      throw error;
    }
  }

  async close(): Promise<void> {
    await Promise.all([...this.sessions].map((session) => session.close()));
    this.sessions.clear();
  }

  /**
   * Reads a conversation's status from the daemon without loading its
   * messages, through a kodelet acp process that lives only for the call.
   * Rejects with ConversationNotFoundError for an unknown conversation.
   */
  async getConversationStatus(conversationId: string): Promise<ConversationStatus> {
    const id = requireConversationId(conversationId);
    const result = await this.conversationRequest("_conversation/status", { conversationId: id });
    if (!isRecord(result) || result.id !== id || typeof result.running !== "boolean") {
      throw new Error("Invalid _conversation/status response from kodelet acp");
    }
    return result as unknown as ConversationStatus;
  }

  /**
   * Asks the daemon to stop a conversation's running turn. Resolves once the
   * stop is accepted; poll getConversationStatus for the turn's final status.
   */
  async stopConversation(conversationId: string, options: StopConversationOptions = {}): Promise<void> {
    const id = requireConversationId(conversationId);
    const turnId = options.turnId?.trim();
    await this.conversationRequest("_conversation/stop", { conversationId: id, ...(turnId ? { turnId } : {}) });
  }

  /**
   * Searches saved conversations by full text, most relevant first, through a
   * kodelet acp process that lives only for the call. Bare words match as
   * prefixes and "quoted text" as an exact phrase; all terms must appear in
   * the same message.
   */
  async searchConversations(query: string, options: SearchConversationsOptions = {}): Promise<ConversationSearchResults> {
    const trimmed = typeof query === "string" ? query.trim() : "";
    if (!trimmed) {
      throw new Error("query must be a non-empty search query");
    }
    const params: Record<string, unknown> = { query: trimmed };
    for (const key of ["cwd", "runnerId"] as const) {
      const value = options[key]?.trim();
      if (value) {
        params[key] = value;
      }
    }
    for (const key of ["limit", "offset", "matches"] as const) {
      if (options[key] !== undefined) {
        params[key] = options[key];
      }
    }
    const result = await this.conversationRequest("_conversation/search", params);
    if (!isRecord(result) || !Array.isArray(result.conversations) || typeof result.total !== "number") {
      throw new Error("Invalid _conversation/search response from kodelet acp");
    }
    return result as unknown as ConversationSearchResults;
  }

  /**
   * Runs one read-only SQL statement (SELECT, WITH, or VALUES) against the
   * daemon's conversation event log through a kodelet acp process that lives
   * only for the call. The log has the tables `conversations`, `events`, and
   * `events_fts` (FTS5 over `events.content`); see `kodelet conversation
   * query --help`. A query the daemon rejects, such as a syntax error, rejects
   * with an RPCError whose message explains why.
   */
  async queryConversations(sql: string, options: QueryConversationsOptions = {}): Promise<ConversationQueryResult> {
    const trimmed = typeof sql === "string" ? sql.trim() : "";
    if (!trimmed) {
      throw new Error("sql must be a non-empty query");
    }
    const params: Record<string, unknown> = { sql: trimmed };
    for (const key of ["maxRows", "maxCellChars"] as const) {
      if (options[key] !== undefined) {
        params[key] = options[key];
      }
    }
    const result = await this.conversationRequest("_conversation/query", params);
    if (!isRecord(result) || !Array.isArray(result.columns) || !Array.isArray(result.rows)) {
      throw new Error("Invalid _conversation/query response from kodelet acp");
    }
    return result as unknown as ConversationQueryResult;
  }

  /**
   * Reads a saved conversation's transcript through a kodelet acp process
   * that lives only for the call. Rejects with ConversationNotFoundError for
   * an unknown conversation.
   */
  async getConversation(conversationId: string, options: GetConversationOptions = {}): Promise<Conversation> {
    const id = requireConversationId(conversationId);
    const format = options.format ?? "markdown";
    if (format !== "markdown" && format !== "messages") {
      throw new Error("format must be markdown or messages");
    }
    const result = await this.conversationRequest("_conversation/get", {
      conversationId: id,
      format,
      ...(options.truncateToolResults ? { truncateToolResults: true } : {}),
    });
    const hasTranscript = isRecord(result)
      && (format === "markdown" ? typeof result.markdown === "string" && result.markdown !== "" : Array.isArray(result.messages));
    if (!isRecord(result) || result.id !== id || !hasTranscript) {
      throw new Error("Invalid _conversation/get response from kodelet acp");
    }
    return result as unknown as Conversation;
  }

  private async conversationRequest(method: string, params: ConversationRequestParams): Promise<unknown> {
    const rpc = new ACPRPCClient(this._spawn(["acp", ...this.serverArgs], { cwd: process.cwd(), env: cleanEnv(this._baseEnv()), stdio: ["pipe", "pipe", "pipe"] }));
    try {
      await rpc.initialize();
      return await rpc.conversationRequest(method, params);
    } finally {
      await rpc.close();
    }
  }

  _spawn(args: string[], options: SpawnOptions): SpawnedProcess {
    return this.spawn(this.command, args, options);
  }

  _baseEnv(): NodeJS.ProcessEnv {
    return { ...process.env, ...this.env };
  }

  _deleteSession(session: Session): void {
    this.sessions.delete(session);
  }
}

interface SessionInternalOptions extends CreateSessionOptions {
  cwd: string;
  profile?: Profile;
  sessionID: string;
  rpc: ACPRPCClient;
}

export class Session extends EventEmitter {
  readonly cwd: string;
  private readonly client: Client;
  private readonly rpc: ACPRPCClient;
  private readonly maxTurns?: number;
  private conversationId: string;
  private closed = false;
  private closePromise?: Promise<void>;
  private running = false;
  private readonly seenCompactions = new Set<string>();

  constructor(client: Client, options: SessionInternalOptions) {
    super();
    this.client = client;
    this.cwd = options.cwd;
    this.rpc = options.rpc;
    this.maxTurns = options.maxTurns;
    this.conversationId = options.sessionID;
  }

  get id(): string {
    return this.conversationId;
  }

  on<Name extends keyof SessionEventMap>(eventName: Name, listener: (event: SessionEventMap[Name]) => void): this;
  on(eventName: string | symbol, listener: (...args: any[]) => void): this {
    return super.on(eventName, listener);
  }

  once<Name extends keyof SessionEventMap>(eventName: Name, listener: (event: SessionEventMap[Name]) => void): this;
  once(eventName: string | symbol, listener: (...args: any[]) => void): this {
    return super.once(eventName, listener);
  }

  off<Name extends keyof SessionEventMap>(eventName: Name, listener: (event: SessionEventMap[Name]) => void): this;
  off(eventName: string | symbol, listener: (...args: any[]) => void): this {
    return super.off(eventName, listener);
  }

  async runAndWait(options: RunOptions): Promise<AgentResponse> {
    if (this.closed) {
      throw new Error("Cannot run a closed Kodelet session");
    }
    if (this.running) {
      throw new Error("Cannot run a Kodelet session while another run is in progress");
    }
    if (options.maxTurns !== undefined && options.maxTurns !== this.maxTurns) {
      throw new Error("Per-run maxTurns is not supported by the RPC transport; set maxTurns in createSession instead");
    }
    throwIfAlreadyAborted(options.signal);

    this.running = true;
    const events: AgentStreamEvent[] = [];
    const assistantChunks: string[] = [];
    const thinkingActive = { value: false };
    const toolNames = new Map<string, string>();
    const unsubscribe = this.rpc.onNotification((method, params) => {
      if (method !== "session/update") {
        return;
      }
      this.handleSessionUpdate(params, events, assistantChunks, thinkingActive, toolNames);
    });
    const abort = () => this.rpc.cancelSession(this.conversationId);
    options.signal?.addEventListener("abort", abort, { once: true });

    this.emitSDKEvent("agent.start", { message: options.message }, events);
    this.emitSDKEvent("user.message", { content: options.message }, events);

    try {
      const result = await this.rpc.prompt(this.conversationId, buildPromptBlocks(options));
      if (thinkingActive.value) {
        thinkingActive.value = false;
        this.emitSDKEvent("assistant.thinking_end", {}, events);
      }
      this.emitSDKEvent("assistant.content_end", {}, events);
      const content = assistantChunks.join("");
      if (content !== "") {
        this.emitSDKEvent("assistant.message", { content }, events);
      }
      const response: AgentResponse = {
        content,
        conversationId: this.conversationId,
        events,
        exitCode: 0,
        stopReason: result.stopReason,
      };
      this.emitSDKEvent("agent.end", { ...response, events: [...events] }, events);
      return response;
    } catch (error) {
      this.emitSDKEvent("agent.error", { message: errorMessage(error) }, events);
      throw error;
    } finally {
      options.signal?.removeEventListener("abort", abort);
      unsubscribe();
      this.running = false;
    }
  }

  async steer(message: string): Promise<SessionSteerResult> {
    if (this.closed) {
      throw new Error("Cannot steer a closed Kodelet session");
    }
    if (!this.running) {
      throw new Error("Cannot steer a Kodelet session without an active run");
    }
    const normalized = message.trim();
    if (normalized === "") {
      throw new Error("Steering message must be a non-empty string");
    }
    return await this.rpc.steerSession(this.conversationId, normalized);
  }

  async close(): Promise<void> {
    this.closed = true;
    this.closePromise ??= (async () => {
      await this.rpc.close();
      this.client._deleteSession(this);
    })().catch((error) => {
      this.closePromise = undefined;
      throw error;
    });
    await this.closePromise;
  }

  private handleSessionUpdate(
    params: unknown,
    events: AgentStreamEvent[],
    assistantChunks: string[],
    thinkingActive: { value: boolean },
    toolNames: Map<string, string>,
  ): void {
    if (!isRecord(params)) {
      return;
    }
    const sessionId = stringField(params, "sessionId");
    if (sessionId !== this.conversationId) {
      return;
    }
    const update = params.update;
    if (!isRecord(update)) {
      return;
    }

    switch (stringField(update, "sessionUpdate")) {
      case "agent_message_chunk": {
        const compaction = compactionFromACPUpdate(update);
        if (compaction) {
          if (!this.seenCompactions.has(compaction.compaction.id)) {
            this.seenCompactions.add(compaction.compaction.id);
            this.emitSDKEvent("context.compacted", compaction, events, update);
          }
          break;
        }
        const content = textFromACPContent(update.content);
        if (content !== "") {
          assistantChunks.push(content);
          this.emitSDKEvent("assistant.message_delta", { deltaContent: content }, events, update);
        }
        break;
      }
      case "agent_thought_chunk": {
        if (!thinkingActive.value) {
          thinkingActive.value = true;
          this.emitSDKEvent("assistant.thinking_start", {}, events, update);
        }
        const content = textFromACPContent(update.content);
        if (content !== "") {
          this.emitSDKEvent("assistant.thinking_delta", { deltaContent: content }, events, update);
        }
        break;
      }
      case "tool_call": {
        const tool = update as ACPToolCallUpdate;
        const toolCallId = tool.toolCallId;
        const toolName = toolNameFromUpdate(tool);
        if (toolCallId && toolName) {
          toolNames.set(toolCallId, toolName);
        }
        this.emitSDKEvent(
          "tool.call",
          {
            toolName,
            input: tool.rawInput,
            rawInput: typeof tool.rawInput === "string" ? tool.rawInput : JSON.stringify(tool.rawInput ?? null),
            toolCallId,
          },
          events,
          update,
        );
        break;
      }
      case "tool_call_update": {
        const tool = update as ACPToolCallUpdate;
        const toolCallId = tool.toolCallId;
        const data = {
          toolName: (toolCallId && toolNames.get(toolCallId)) || toolNameFromUpdate(tool),
          result: toolContentToText(tool.content),
          toolCallId,
          status: tool.status,
        };
        if (tool.status === "in_progress" && tool.content !== undefined) {
          this.emitToolUpdateEvent(data, events, update);
          break;
        }
        if (tool.status === "in_progress") {
          break;
        }
        if (tool.status !== "completed" && tool.status !== "failed") {
          this.emitSDKEvent("event", update, events, update);
          break;
        }
        this.emitSDKEvent(
          "tool.result",
          data,
          events,
          update,
        );
        break;
      }
      default:
        this.emitSDKEvent("event", update, events, update);
    }
  }

  private emitSDKEvent<T>(type: string, data: T, events: AgentStreamEvent[], raw?: unknown): AgentStreamEvent<T> {
    const event: AgentStreamEvent<T> = { type, data, conversationId: this.conversationId, raw };
    events.push(event);
    this.emit(type, event);
    if (type !== "event") {
      this.emit("event", event);
    }
    return event;
  }

  private emitToolUpdateEvent(data: ToolUpdateData, events: AgentStreamEvent[], raw?: unknown): AgentStreamEvent<ToolUpdateData> {
    const event: AgentStreamEvent<ToolUpdateData> = { type: "tool.update", data, conversationId: this.conversationId, raw };
    const existingIndex = data.toolCallId === undefined ? -1 : events.findIndex((candidate) => {
      if (candidate.type !== "tool.update" || !isRecord(candidate.data)) {
        return false;
      }
      return candidate.data.toolCallId === data.toolCallId;
    });
    if (existingIndex >= 0) {
      events.splice(existingIndex, 1);
    }
    events.push(event);
    this.emit("tool.update", event);
    this.emit("event", event);
    return event;
  }
}

function compactionFromACPUpdate(update: Record<string, unknown>): ContextCompactedData | undefined {
  const meta = update._meta;
  if (!isRecord(meta)) return undefined;
  const data = meta[CONTEXT_COMPACTED_METADATA_KEY];
  if (!isRecord(data) || !isRecord(data.compaction)) return undefined;
  const marker = data.compaction;
  if (typeof marker.id !== "string" || marker.id === "" ||
    (marker.method !== "api" && marker.method !== "summary") || typeof marker.createdAt !== "string") {
    return undefined;
  }
  return {
    compaction: {
      id: marker.id,
      method: marker.method,
      ...(typeof marker.summary === "string" ? { summary: marker.summary } : {}),
      createdAt: marker.createdAt,
    },
    beforeCurrentUser: data.beforeCurrentUser === true,
  };
}

interface ExtensionFrame {
  sessionId: string;
  runId: string;
  extensionId: string;
  message?: ExtensionRPCMessage;
  close?: boolean;
}

interface InlineExtensionRuntime {
  ready?: Promise<ExtensionRuntime>;
  runtime?: ExtensionRuntime;
  cleanup?: Promise<void>;
  closed: boolean;
}

/** Params of a _conversation/* request; a conversationId maps not-found errors. */
type ConversationRequestParams = Record<string, unknown> & { conversationId?: string };

class ACPRPCClient {
  private nextId = 0;
  private pending = new Map<number, PendingRPCRequest>();
  private readonly stdoutBuffer = new LineBuffer();
  private readonly stderrChunks: string[] = [];
  private readonly notificationHandlers = new Set<(method: string, params: unknown) => void>();
  private closed = false;
  private steeringSupported = false;
  private exited = false;
  private readonly processClosed: Promise<void>;
  private closePromise?: Promise<void>;
  private readonly extensions: Map<string, ExtensionEntrypoint>;
  private readonly extensionRuntimes = new Map<string, InlineExtensionRuntime>();
  private sessionId?: string;
  private sessionExtensionsSupported = false;
  private conversationHierarchySupported = false;
  private conversationsSupported = false;
  private conversationQuerySupported = false;
  private extensionsClosePromise?: Promise<void>;

  constructor(private readonly child: SpawnedProcess, extensions: ExtensionEntrypoint[] = [], private readonly ui?: AgentUIHandlers) {
    this.extensions = new Map(extensions.map((entrypoint, index) => [`inline-${index + 1}`, entrypoint]));
    if (!child.stdin) {
      throw new Error("kodelet acp process did not expose stdin");
    }
    this.processClosed = new Promise((resolve) => {
      child.once("close", () => {
        this.exited = true;
        resolve();
      });
    });
    child.stdout?.on("data", (chunk: Buffer | string) => {
      if (this.closed) {
        return;
      }
      try {
        this.stdoutBuffer.push(chunk);
        for (const line of this.stdoutBuffer.drainLines()) {
          this.handleLine(line);
          if (this.closed) {
            break;
          }
        }
      } catch (error) {
        this.failTransport(error instanceof Error ? error : new Error(String(error)));
      }
    });
    child.stderr?.on("data", (chunk: Buffer | string) => {
      this.stderrChunks.push(String(chunk));
    });
    for (const [name, stream] of [["stdin", child.stdin], ["stdout", child.stdout], ["stderr", child.stderr]] as const) {
      stream?.on("error", (error: Error) => this.failTransport(new Error(`ACP ${name} failed: ${error.message}`, { cause: error })));
    }
    child.stdout?.once("end", () => this.failTransport(new Error("ACP stdout ended before the client closed the session")));
    child.stdout?.once("close", () => this.failTransport(new Error("ACP stdout closed before the client closed the session")));
    child.once("error", (error: Error) => this.failTransport(error));
    child.once("close", (code: number | null, signal: NodeJS.Signals | null) => {
      this.closed = true;
      const message = this.stderrChunks.join("").trim() || `kodelet acp exited with status ${code ?? "unknown"}${signal ? ` (${signal})` : ""}`;
      const error = new AgentRunError(message, { code, signal, stderr: this.stderrChunks.join("") });
      this.rejectPending(error);
      void this.closeExtensions(error);
    });
  }

  async initialize(): Promise<void> {
    const result = await this.request("initialize", {
      protocolVersion: ACP_PROTOCOL_VERSION,
      clientCapabilities: {
        terminal: true,
        fs: { readTextFile: false, writeTextFile: false },
        _meta: { sessionExtensions: { version: 1 } },
      },
      clientInfo: { name: "kodelet-sdk", title: "Kodelet SDK" },
    });
    this.steeringSupported = isRecord(result)
      && isRecord(result._meta)
      && isRecord(result._meta.steering)
      && result._meta.steering.supported === true;
    this.sessionExtensionsSupported = isRecord(result)
      && isRecord(result._meta)
      && isRecord(result._meta.sessionExtensions)
      && result._meta.sessionExtensions.version === 1;
    this.conversationHierarchySupported = isRecord(result)
      && isRecord(result._meta)
      && isRecord(result._meta.conversationHierarchy)
      && result._meta.conversationHierarchy.version === 1;
    this.conversationsSupported = isRecord(result)
      && isRecord(result._meta)
      && isRecord(result._meta.conversations)
      && result._meta.conversations.version === 1;
    // SDKs require conversations version 1 exactly, so later methods are flags.
    this.conversationQuerySupported = this.conversationsSupported
      && isRecord(result)
      && isRecord(result._meta)
      && isRecord(result._meta.conversations)
      && result._meta.conversations.query === true;
    if (this.extensions.size && !this.sessionExtensionsSupported) {
      throw new Error("kodelet acp does not support inline session extensions (sessionExtensions version 1); update Kodelet and the selected runner");
    }
  }

  async createSession(cwd: string, parentConversationId?: string): Promise<string> {
    if (parentConversationId && !this.conversationHierarchySupported) {
      throw new Error("Child conversations require kodelet acp conversationHierarchy version 1 support; update Kodelet and the daemon");
    }
    const result = await this.request("session/new", { cwd, ...this.sessionMetadata(parentConversationId) });
    if (!isRecord(result) || typeof result.sessionId !== "string") {
      throw new Error("Invalid session/new response from kodelet acp");
    }
    if (this.sessionId !== undefined && this.sessionId !== result.sessionId) {
      throw new Error("Inline extension frame belongs to a different ACP session");
    }
    this.sessionId = result.sessionId;
    return this.sessionId;
  }

  async loadSession(sessionId: string, cwd: string): Promise<string> {
    this.sessionId = sessionId;
    await this.request("session/load", { sessionId, cwd, ...this.sessionMetadata() });
    return sessionId;
  }

  async prompt(sessionId: string, prompt: ACPContentBlock[]): Promise<{ stopReason?: string }> {
    const result = await this.request("session/prompt", { sessionId, prompt });
    if (!isRecord(result)) {
      return {};
    }
    return { stopReason: stringField(result, "stopReason") };
  }

  async steerSession(sessionId: string, message: string): Promise<SessionSteerResult> {
    if (!this.steeringSupported) {
      throw new Error("kodelet acp does not advertise session steering support");
    }
    const result = await this.request("_session/steering", {
      sessionId,
      prompt: [{ type: "text", text: message }],
      _meta: { steering: { idleBehavior: "promptRequired" } },
    });
    if (!isRecord(result) || !isSessionSteeringOutcome(result.outcome)) {
      throw new Error("Invalid _session/steering response from kodelet acp");
    }
    if (result.reason !== undefined && result.reason !== null && typeof result.reason !== "string") {
      throw new Error("Invalid _session/steering response from kodelet acp");
    }
    const reason = stringField(result, "reason");
    if (result.outcome === "promptRequired" && reason !== "noRunningTurn") {
      throw new Error("Invalid _session/steering response from kodelet acp");
    }
    return reason === undefined ? { outcome: result.outcome } : { outcome: result.outcome, reason };
  }

  async conversationRequest(method: string, params: ConversationRequestParams): Promise<unknown> {
    if (!this.conversationsSupported) {
      throw new Error("kodelet acp does not support conversation methods (conversations version 1); update Kodelet and the daemon");
    }
    if (method === "_conversation/query" && !this.conversationQuerySupported) {
      throw new Error("kodelet acp does not support conversation queries (_meta.conversations.query); update Kodelet and the daemon");
    }
    try {
      return await this.request(method, params);
    } catch (error) {
      if (error instanceof RPCError && error.code === RESOURCE_NOT_FOUND && typeof params.conversationId === "string") {
        throw new ConversationNotFoundError(params.conversationId);
      }
      throw error;
    }
  }

  cancelSession(sessionId: string): void {
    this.notify("session/cancel", { sessionId });
  }

  onNotification(handler: (method: string, params: unknown) => void): () => void {
    this.notificationHandlers.add(handler);
    return () => this.notificationHandlers.delete(handler);
  }

  async close(): Promise<void> {
    this.closed = true;
    const error = new Error("kodelet acp process closed");
    this.rejectPending(error);
    const extensionsClosed = this.closeExtensions(error);
    this.closePromise ??= (async () => {
      if (this.exited) {
        return;
      }
      this.child.kill("SIGTERM");
      if (await this.waitForExit()) {
        return;
      }
      this.child.kill("SIGKILL");
      if (!await this.waitForExit()) {
        throw new Error("kodelet acp process did not close after SIGKILL; cleanup is incomplete");
      }
    })().catch((error) => {
      this.closePromise = undefined;
      throw error;
    });
    await Promise.all([this.closePromise, extensionsClosed]);
  }

  private async waitForExit(): Promise<boolean> {
    let timer: ReturnType<typeof setTimeout> | undefined;
    try {
      return await Promise.race([
        this.processClosed.then(() => true),
        new Promise<boolean>((resolve) => { timer = setTimeout(() => resolve(false), 1000); }),
      ]);
    } finally {
      clearTimeout(timer);
    }
  }

  private failTransport(error: Error): void {
    if (this.closed) {
      return;
    }
    this.closed = true;
    this.rejectPending(error);
    void this.closeExtensions(error);
    // Stop a child blocked on a broken/full pipe even if its caller does not
    // immediately close the session. close() still awaits actual process exit.
    this.child.kill("SIGKILL");
  }

  private request(method: string, params?: unknown): Promise<unknown> {
    if (this.closed) {
      throw new Error("kodelet acp process is closed");
    }
    const id = ++this.nextId;
    return new Promise((resolve, reject) => {
      this.pending.set(id, { resolve, reject });
      this.write({ jsonrpc: "2.0", id, method, params });
    });
  }

  private notify(method: string, params?: unknown): void {
    if (!this.closed) {
      this.write({ jsonrpc: "2.0", method, params });
    }
  }

  private write(message: JsonRPCMessage): void {
    try {
      this.child.stdin?.write(`${JSON.stringify(message)}\n`);
    } catch (error) {
      this.failTransport(error instanceof Error ? error : new Error(String(error)));
    }
  }

  private rejectPending(error: Error): void {
    for (const pending of this.pending.values()) {
      pending.reject(error);
    }
    this.pending.clear();
  }

  private handleLine(line: string): void {
    const trimmed = line.trim();
    if (!trimmed) {
      return;
    }

    let message: JsonRPCMessage;
    try {
      message = JSON.parse(trimmed) as JsonRPCMessage;
    } catch {
      for (const handler of this.notificationHandlers) {
        handler("$/stdout", { line });
      }
      return;
    }

    if (message.method && message.id !== undefined && message.id !== null) {
      this.respondToServerRequest(message);
      return;
    }
    if (message.method) {
      for (const handler of this.notificationHandlers) {
        handler(message.method, message.params);
      }
      return;
    }
    if (typeof message.id !== "number") {
      return;
    }
    const pending = this.pending.get(message.id);
    if (!pending) {
      return;
    }
    this.pending.delete(message.id);
    if (message.error) {
      pending.reject(new RPCError(message.error));
      return;
    }
    pending.resolve(message.result);
  }

  private respondToServerRequest(message: JsonRPCMessage): void {
    if (message.method === EXTENSION_FRAME_METHOD) {
      try {
        const dispatch = this.acceptExtensionFrame(message.params);
        // ACK acceptance before invoking callbacks: nested host RPC uses this same duplex pipe.
        this.write({ jsonrpc: "2.0", id: message.id, result: {} });
        queueMicrotask(dispatch);
      } catch (error) {
        this.write({ jsonrpc: "2.0", id: message.id, error: { code: -32602, message: errorMessage(error) } });
      }
      return;
    }
    this.write({
      jsonrpc: "2.0",
      id: message.id,
      error: { code: -32601, message: `Unsupported client RPC method: ${message.method}` },
    });
  }

  private sessionMetadata(parentConversationId?: string): Record<string, unknown> {
    const meta: Record<string, unknown> = {};
    if (this.extensions.size) {
      meta.sessionExtensions = { version: 1, extensionIds: [...this.extensions.keys()] };
    }
    if (parentConversationId) {
      meta.conversationHierarchy = { version: 1, parentConversationId };
    }
    return Object.keys(meta).length ? { _meta: meta } : {};
  }

  private acceptExtensionFrame(params: unknown): () => void {
    if (!this.sessionExtensionsSupported || !isRecord(params)
      || typeof params.sessionId !== "string" || !params.sessionId
      || typeof params.runId !== "string" || !params.runId
      || typeof params.extensionId !== "string" || !this.extensions.has(params.extensionId)
      || (params.close !== undefined && typeof params.close !== "boolean")
      || (params.close === true ? params.message !== undefined : !validExtensionMessage(params.message))) {
      throw new Error("Invalid or unsupported inline extension frame");
    }
    if (this.sessionId !== undefined && this.sessionId !== params.sessionId) {
      throw new Error("Inline extension frame belongs to a different ACP session");
    }
    const frame = params as unknown as ExtensionFrame;
    this.sessionId = frame.sessionId;
    const key = JSON.stringify([frame.runId, frame.extensionId]);
    let state = this.extensionRuntimes.get(key);
    if (frame.close) {
      if (!state) throw new Error("Unknown inline extension runtime");
      state.closed = true;
      const closing = state;
      return () => { void this.closeInlineRuntime(closing); };
    }
    if (state?.closed) throw new Error("Inline extension runtime is closed; callbacks cannot be replayed");
    const message = frame.message!;
    const initializing = "method" in message && message.method === "extension.initialize";
    // The runner owns the raw extension identity (for example session:inline-1).
    // Only the outer extensionId identifies the SDK callback entrypoint.
    if (initializing && (!isRecord(message.params) || !isRecord(message.params.extension)
      || typeof message.params.extension.id !== "string" || !message.params.extension.id)) {
      throw new Error("Inline extension initialize requires an extension identity");
    }
    if (!state) {
      if (!initializing || message.id === undefined || message.id === null) {
        throw new Error("An inline extension runtime must start with extension.initialize");
      }
      const entrypoint = this.extensions.get(frame.extensionId)!;
      const created: InlineExtensionRuntime = { closed: false };
      // Promise callbacks do not run until after the acceptance ACK above has been written.
      created.ready = Promise.resolve().then(async () => {
        if (created.closed || this.closed) throw new Error("Inline extension runtime is closed");
        const host = await createExtensionHost(entrypoint);
        const runtime = new ExtensionRuntime(host, {
          send: async (message) => {
            if (created.closed || this.closed) throw new Error("Inline extension runtime is closed");
            try {
              await this.request(EXTENSION_FRAME_METHOD, { sessionId: frame.sessionId, runId: frame.runId, extensionId: frame.extensionId, message });
            } catch (error) {
              void this.closeInlineRuntime(created, error instanceof Error ? error : new Error(String(error)));
              throw error;
            }
          },
          request: (method, params, signal) => this.localUIRequest(method, params, signal),
        });
        if (created.closed || this.closed) {
          void runtime.close();
          throw new Error("Inline extension runtime is closed");
        }
        created.runtime = runtime;
        return runtime;
      });
      state = created;
      this.extensionRuntimes.set(key, state);
    } else if (initializing) {
      throw new Error("Inline extension runtime cannot be initialized again");
    }
    const target = state;
    const ready = target.ready!;
    return () => {
      void ready.then((runtime) => {
        if (target.closed || this.closed) return;
        if (initializing && this.ui && isRecord(message.params)) {
          const capabilities = isRecord(message.params.capabilities) ? message.params.capabilities : {};
          runtime.receive({ ...message, params: { ...message.params, capabilities: {
            ...capabilities, ui: { ...(isRecord(capabilities.ui) ? capabilities.ui : {}),
              input: !!this.ui.input, confirm: !!this.ui.confirm, select: !!this.ui.select, notify: !!this.ui.notify },
          } } });
        } else {
          runtime.receive(message);
        }
      }).catch((error) => {
        if (target.closed || this.closed) return;
        void this.closeInlineRuntime(target, error instanceof Error ? error : new Error(String(error)));
        if (!this.closed && message.id !== undefined && message.id !== null) {
          void this.request(EXTENSION_FRAME_METHOD, { sessionId: frame.sessionId, runId: frame.runId, extensionId: frame.extensionId,
            message: { jsonrpc: "2.0", id: message.id, error: { code: -32000, message: errorMessage(error) } },
          }).catch(() => undefined);
        }
      });
    };
  }

  private localUIRequest(method: string, params: unknown, signal: AbortSignal): Promise<unknown> | undefined {
    if (!this.ui) return undefined;
    const unavailable = { status: "unavailable" };
    switch (method) {
      case "kodelet.ui.input":
        return this.ui.input ? Promise.resolve(this.ui.input(params as UIInputRequest, signal)).then((value) => value === undefined ? { status: "dismissed" } : { status: "submitted", value }) : Promise.resolve(unavailable);
      case "kodelet.ui.confirm":
        return this.ui.confirm ? Promise.resolve(this.ui.confirm(params as UIConfirmRequest, signal)).then((confirmed) => ({ status: "submitted", confirmed })) : Promise.resolve(unavailable);
      case "kodelet.ui.select":
        return this.ui.select ? Promise.resolve(this.ui.select(params as UISelectRequest, signal)).then((value) => value === undefined ? { status: "dismissed" } : { status: "submitted", value }) : Promise.resolve(unavailable);
      case "kodelet.ui.notify":
        return this.ui.notify ? Promise.resolve(this.ui.notify(params as UINotifyRequest, signal)).then(() => ({ status: "submitted" })) : Promise.resolve(unavailable);
      default:
        return undefined;
    }
  }

  private closeExtensions(error: Error): Promise<void> {
    this.extensionsClosePromise ??= Promise.all([...this.extensionRuntimes.values()].map(state => this.closeInlineRuntime(state, error))).then(() => undefined);
    return this.extensionsClosePromise;
  }

  private closeInlineRuntime(state: InlineExtensionRuntime, error?: Error): Promise<void> | undefined {
    state.closed = true;
    state.cleanup ??= state.runtime?.close(error);
    // Retain only a tombstone, not every completed run's host and callback context.
    state.runtime = undefined;
    state.ready = undefined;
    return state.cleanup;
  }
}

function validExtensionMessage(message: unknown): message is ExtensionRPCMessage {
  if (!isRecord(message) || message.jsonrpc !== "2.0") return false;
  if (message.id !== undefined && message.id !== null && typeof message.id !== "number" && typeof message.id !== "string") return false;
  if (message.method !== undefined) return typeof message.method === "string" && !!message.method && message.result === undefined && message.error === undefined;
  return message.id !== undefined && (("result" in message) !== ("error" in message));
}

class LineBuffer {
  private buffer = "";
  private bytes = 0;
  private readonly decoder = new StringDecoder("utf8");

  push(chunk: Buffer | string): void {
    const text = this.decoder.write(typeof chunk === "string" ? Buffer.from(chunk) : chunk);
    this.buffer += text;
    this.bytes += Buffer.byteLength(text);
  }

  drainLines(): string[] {
    const lines: string[] = [];
    while (true) {
      const index = this.buffer.indexOf("\n");
      if (index === -1) {
        this.checkLimit(this.bytes);
        return lines;
      }
      const line = this.buffer.slice(0, index);
      const bytes = Buffer.byteLength(line);
      this.checkLimit(bytes);
      lines.push(line.replace(/\r$/, ""));
      this.buffer = this.buffer.slice(index + 1);
      this.bytes -= bytes + 1;
    }
  }

  private checkLimit(bytes: number): void {
    if (bytes > ACP_MESSAGE_LIMIT) {
      this.buffer = "";
      this.bytes = 0;
      throw new Error(`ACP stdout message exceeds ${ACP_MESSAGE_LIMIT} byte limit`);
    }
  }
}

function normalizeProfile(profile: CreateSessionOptions["profile"]): Profile | undefined {
  if (profile === undefined) {
    return undefined;
  }
  return profile instanceof Profile ? profile : new Profile(profile);
}

function buildPromptBlocks(options: RunOptions): ACPContentBlock[] {
  const prompt: ACPContentBlock[] = [{ type: "text", text: options.message }];
  for (const image of options.images ?? []) {
    prompt.push(imageToContentBlock(image));
  }
  return prompt;
}

function throwIfAlreadyAborted(signal?: AbortSignal): void {
  if (!signal?.aborted) {
    return;
  }
  signal.throwIfAborted();
  const error = new Error("The operation was aborted");
  error.name = "AbortError";
  throw error;
}

function imageToContentBlock(image: string): ACPContentBlock {
  const match = image.match(/^data:([^;,]+);base64,(.*)$/);
  if (match) {
    return { type: "image", mimeType: match[1], data: match[2] };
  }
  return { type: "image", uri: image };
}

function textFromACPContent(content: unknown): string {
  if (!isRecord(content)) {
    return "";
  }
  if (typeof content.text === "string") {
    return content.text;
  }
  if (isRecord(content.resource) && typeof content.resource.text === "string") {
    return content.resource.text;
  }
  return "";
}

function toolNameFromUpdate(update: ACPToolCallUpdate): string {
  if (typeof update.toolName === "string" && update.toolName.trim() !== "") {
    return update.toolName;
  }
  return "";
}

function toolContentToText(content: unknown): string {
  if (!Array.isArray(content)) {
    return "";
  }
  const parts: string[] = [];
  for (const item of content) {
    if (!isRecord(item)) {
      continue;
    }
    if (item.type === "content" && isRecord(item.content)) {
      const text = textFromACPContent(item.content);
      if (text !== "") {
        parts.push(text);
      }
      continue;
    }
    if (typeof item.path === "string") {
      parts.push(item.path);
    }
    if (typeof item.newText === "string") {
      parts.push(item.newText);
    }
  }
  return parts.join("\n");
}

function requireConversationId(conversationId: string): string {
  const id = typeof conversationId === "string" ? conversationId.trim() : "";
  if (!id) {
    throw new Error("conversationId must be a non-empty conversation ID");
  }
  return id;
}

function cleanEnv(env: NodeJS.ProcessEnv): NodeJS.ProcessEnv {
  return Object.fromEntries(Object.entries(env).filter((entry): entry is [string, string] => entry[1] !== undefined));
}

function stringField(record: Record<string, unknown>, key: string): string | undefined {
  const value = record[key];
  return typeof value === "string" ? value : undefined;
}

function isRecord(value: unknown): value is Record<string, unknown> {
  return typeof value === "object" && value !== null && !Array.isArray(value);
}

function isSessionSteeringOutcome(value: unknown): value is SessionSteeringOutcome {
  return value === "injected"
    || value === "startedNewTurn"
    || value === "promptRequired"
    || value === "failed";
}

function errorMessage(error: unknown): string {
  return error instanceof Error ? error.message : String(error);
}
