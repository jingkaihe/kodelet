import type { z } from "zod";
import type { ExtensionProfileOptions } from "./execution.js";

export type Awaitable<T> = T | Promise<T>;
export type AnyZodSchema = z.ZodTypeAny;
export type JSONSchema = Record<string, unknown>;
export type ToolInputSchema = AnyZodSchema | JSONSchema;
export type InferInput<Schema> = Schema extends z.ZodTypeAny ? z.infer<Schema> : Record<string, unknown>;

/** The side of Kodelet that runs an extension. */
export type ExtensionHostKind = "runner" | "daemon";

export interface ExtensionMetadata {
  name?: string;
  version?: string;
  /**
   * Defaults to "runner". A "daemon" extension installed on the Kodelet server runs once, for every
   * conversation. It can register only tools, and a conversation's files may be on another machine.
   */
  host?: ExtensionHostKind;
}

export interface ToolPresentation {
  /** Complete compact label; the host normalizes and validates it before display. */
  summary: string;
  /** Expanded content; omitted values fall back to tool content and hosts may truncate it. */
  body?: string;
  /** Body rendering format; omitted values are treated as text. */
  format?: "text" | "markdown";
}

export interface ExtensionToolData {
  presentation?: ToolPresentation;
  [key: string]: unknown;
}

/** An image output ingested and persisted by the host; provide exactly one source. */
export type ToolAttachment = {
  type: "image";
  filename?: string;
  mimeType?: string;
  alt?: string;
} & (
  | { path: string; data?: never }
  | { path?: never; /** Transient base64 image bytes, not a data URL. */ data: string }
);

export interface ToolExecutionResult {
  content: string;
  data?: ExtensionToolData;
  /** Canonical JSON result for programmatic callers, separate from presentation data. */
  structuredContent?: unknown;
  error?: string;
  attachments?: ToolAttachment[];
}

export interface ToolUpdateRequest {
  content: string;
  data?: ExtensionToolData;
}

export type CommandAction = "pass" | "respond" | "runAgent";

export type CommandPassResult = { action: "pass" };
export type CommandRespondResult = { action: "respond"; response: string };
export type CommandRunAgentResult = {
  action: "runAgent";
  prompt: string;
  recipeName?: string;
  display?: string;
};

export type CommandResult =
  | CommandPassResult
  | CommandRespondResult
  | CommandRunAgentResult;

export type CommandKind = "command" | "recipe";
export type CommandFlagValue = string | boolean | string[];

export interface CommandInvocation {
  raw: string;
  commandName: string;
  args: string[];
  flags: Record<string, CommandFlagValue>;
}

export interface BaseCallContext {
  sessionId?: string;
  runnerId?: string;
  conversationId?: string;
  /** Opaque host scope used internally to route persistent UI. */
  uiScopeId?: string;
  cwd?: string;
  provider?: string;
  model?: string;
  profile?: string;
  recipeName?: string;
  invokedBy?: string;
}

export interface StorageContext {
  dataDir: string;
  readText(path: string): Promise<string | undefined>;
  writeText(path: string, content: string): Promise<void>;
  readJson<T = unknown>(path: string): Promise<T | undefined>;
  writeJson(path: string, value: unknown): Promise<void>;
}

export interface PathContext {
  resolveWorkspacePath(path: string): string;
  relativeToWorkspace(path: string): string;
}

export interface FileInfo {
  name: string;
  path: string;
  type: "file" | "dir" | "other";
}

export interface FileSystemContext {
  exists(path: string): Promise<boolean>;
  readText(path: string): Promise<string>;
  writeText(path: string, content: string): Promise<void>;
  list(path: string): Promise<FileInfo[]>;
}

export interface ExecResult {
  stdout: string;
  stderr: string;
  exitCode: number;
}

export interface ProcessExecOptions {
  cwd?: string;
  timeoutMs?: number;
}

export interface ProcessSpawnOptions {
  cwd?: string;
  detach?: boolean;
}

export interface ProcessContext {
  exec(command: string, args?: string[], opts?: ProcessExecOptions): Promise<ExecResult>;
  spawn(command: string, args?: string[], opts?: ProcessSpawnOptions): Promise<void>;
}

export interface EnvContext {
  get(name: string): string | undefined;
}

export interface LogContext {
  debug(message: string, fields?: Record<string, unknown>): void;
  info(message: string, fields?: Record<string, unknown>): void;
  warn(message: string, fields?: Record<string, unknown>): void;
  error(message: string, fields?: Record<string, unknown>): void;
}

export interface UIInputRequest {
  title: string;
  id?: string;
  helpText?: string;
  message?: string;
  placeholder?: string;
  defaultValue?: string;
  submitButtonText?: string;
  cancelButtonText?: string;
  required?: boolean;
  secret?: boolean;
}

export interface UIConfirmRequest {
  title: string;
  id?: string;
  message?: string;
  confirmButtonText?: string;
  cancelButtonText?: string;
}

export interface UISelectRequest {
  title: string;
  id?: string;
  message?: string;
  options: string[];
  submitButtonText?: string;
  cancelButtonText?: string;
}

export interface UINotifyRequest {
  title?: string;
  message: string;
}

export interface UITranscriptAppendRequest {
  title?: string;
  message: string;
}

export type UIWidgetPlacement = "aboveComposer" | "belowComposer";

export interface UIStyle {
  foreground?: string;
  background?: string;
  bold?: boolean;
  dim?: boolean;
  italic?: boolean;
  underline?: boolean;
  strikethrough?: boolean;
  reverse?: boolean;
}

export interface UIStyledSpan {
  text: string;
  style?: UIStyle;
}

export interface UIStyledLine {
  spans: UIStyledSpan[];
}

export type UIFrameLine = string | UIStyledLine;
export type UISizeValue = number | `${number}%`;
export type UISurfaceAnchor =
  | "topLeft"
  | "top"
  | "topRight"
  | "left"
  | "center"
  | "right"
  | "bottomLeft"
  | "bottom"
  | "bottomRight";

export interface UIMargin {
  top?: number;
  right?: number;
  bottom?: number;
  left?: number;
}

export interface UISurfaceOpenOptions {
  id: string;
  initialLines?: UIFrameLine[];
  width?: UISizeValue;
  height?: UISizeValue;
  maxWidth?: UISizeValue;
  maxHeight?: UISizeValue;
  anchor?: UISurfaceAnchor;
  offsetX?: number;
  offsetY?: number;
  margin?: UIMargin;
  nonCapturing?: boolean;
}

export interface UISurfaceSize {
  width: number;
  height: number;
}

export interface UISurfaceMouseEvent {
  x: number;
  y: number;
  button: string;
  action: string;
  shift?: boolean;
  alt?: boolean;
  ctrl?: boolean;
}

export interface UISurfaceInputEvent {
  sequence: number;
  kind: "key" | "mouse" | "focus" | "blur";
  key?: string;
  text?: string;
  alt?: boolean;
  shift?: boolean;
  ctrl?: boolean;
  mouse?: UISurfaceMouseEvent;
}

export interface UISurfaceResizeEvent extends UISurfaceSize {
  sequence: number;
}

export interface UISurface {
  readonly id: string;
  readonly size: UISurfaceSize | undefined;
  update(lines: UIFrameLine[]): void;
  close(): Promise<void>;
  onInput(handler: (event: UISurfaceInputEvent) => void): () => void;
  onResize(handler: (event: UISurfaceResizeEvent) => void): () => void;
  /** Called once on close, or immediately if already closed. Returns an unsubscribe function. */
  onClose(handler: () => void): () => void;
}

export type UIInputStatus = "submitted" | "dismissed" | "timeout" | "unavailable";

export interface UIInputResponse {
  status: UIInputStatus;
  value?: string;
  confirmed?: boolean;
  reason?: string;
}

export interface UIContext {
  input(request: UIInputRequest): Promise<string | undefined>;
  confirm(request: UIConfirmRequest): Promise<boolean>;
  select(request: UISelectRequest): Promise<string | undefined>;
  notify(request: string | UINotifyRequest): Promise<void>;
  appendTranscript(request: string | UITranscriptAppendRequest): Promise<void>;
  setWidget(id: string, lines: UIFrameLine[] | undefined, options?: { placement?: UIWidgetPlacement }): Promise<void>;
  openSurface(options: UISurfaceOpenOptions): Promise<UISurface>;
}

export interface ConversationForkOptions {
  /** Explicit user-facing name for the forked conversation. */
  name?: string;
  /** Explicitly make the fork a child of the caller. Ordinary forks have no hierarchy parent. */
  asChild?: boolean;
}

export interface BackgroundTaskLease {
  /** Host-generated lease ID, or undefined when the host already has a persistent lifetime. */
  readonly id?: string;
  /** Release the host-owned lifetime lease. Repeated calls are harmless. */
  close(): Promise<void>;
}

/** Raw CDP access for trusted runner-local extensions, scoped to the active tool invocation. */
export interface BrowserConnection {
  readonly leaseId: string;
  readonly sessionId: string;
  /** Runner-local browser endpoint; not a remotely accessible or page-restricted capability. */
  readonly cdpUrl: string;
  /** The exact page target shared with the human. */
  readonly pageTargetId: string;
  /**
   * Release the lifetime lease, not the automation client or Chrome. Concurrent calls share
   * one request; a failed release can be retried while the tool invocation remains active.
   * The host also releases leases when that invocation completes or is canceled.
   */
  release(): Promise<void>;
}

/** Data common to every callback, independent of the host's capabilities. */
export interface CallContext extends Omit<BaseCallContext, "cwd" | "uiScopeId"> {
  cwd: string;
  signal: AbortSignal;
  /** This extension's `extensions.config` entry from initialization, deeply frozen; `{}` when unset. */
  config: Readonly<Record<string, unknown>>;
}

export interface SharedContext extends CallContext, Pick<BaseCallContext, "uiScopeId"> {
  storage: StorageContext;
  path: PathContext;
  fs: FileSystemContext;
  process: ProcessContext;
  env: EnvContext;
  log: LogContext;
  ui: UIContext;
  acquireBackgroundTask(description?: string): Promise<BackgroundTaskLease>;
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

export interface ToolContext extends SharedContext {
  /** Query saved conversations with read-only SQL. Only for daemon extensions, during a tool call. */
  queryConversations(sql: string, options?: QueryConversationsOptions): Promise<ConversationQueryResult>;
  browser: {
    /** Acquire the shared browser for this tool invocation; remote inline extensions are unsupported. */
    acquire(): Promise<BrowserConnection>;
  };
  update(content: string, data?: ExtensionToolData): Promise<void>;
  forkConversation(options?: ConversationForkOptions): Promise<string>;
}

export interface CommandContext extends SharedContext {
  input: CommandInvocation;
}

export interface ShortcutContext extends SharedContext {}

export interface ShortcutSubmitResult {
  action: "submit";
  message: string;
}

export type ShortcutResult = ShortcutSubmitResult;

export interface EventContext extends SharedContext {}

export interface ToolRegistration<Schema extends ToolInputSchema = ToolInputSchema, Context = ToolContext> {
  name: string;
  description: string;
  inputSchema: Schema;
  /** Optional raw JSON Schema describing structuredContent, not presentation data. */
  outputSchema?: JSONSchema;
  /** Recorded catalog group; defaults to the owning extension on the host. */
  group?: string;
  /**
   * One-line summary for compact code-mode tool listings. Defaults to the first
   * sentence of `description`.
   */
  short?: string;
  timeoutInSec?: number;
  execute(input: InferInput<Schema>, ctx: Context): Awaitable<ToolExecutionResult | string>;
}

export interface CommandRegistration<Schema extends AnyZodSchema | undefined = undefined, Context = CommandContext> {
  name: string;
  aliases?: string[];
  description: string;
  inputSchema?: Schema;
  kind?: CommandKind;
  timeoutInSec?: number;
  execute(input: InferInput<Schema>, ctx: Context): Awaitable<CommandResult | undefined>;
}

export interface ShortcutOptions<Context = ShortcutContext> {
  description?: string;
  handler(ctx: Context): Awaitable<ShortcutResult | void>;
}

export type EventName =
  | "session.start"
  | "resources.discover"
  | "user.message"
  | "agent.init"
  | "agent.start"
  | "turn.start"
  | "tool.call"
  | "tool.update"
  | "tool.result"
  | "turn.end"
  | "agent.end"
  | "agent.finished"
  | "session.end"
  | (string & {});

export interface EmptyEventPayload {}

export interface ToolCallDetails {
  name: string;
  callId?: string;
  input: unknown;
}

export interface ToolResultDetails extends ToolCallDetails {
  output: unknown;
}

export interface ToolCallEventPayload {
  tool: ToolCallDetails;
}

export interface ToolResultEventPayload {
  tool: ToolResultDetails;
}

export interface UserMessageEventPayload {
  message: string;
}

export interface AgentInitEventPayload {
  systemPrompt?: string;
  /** Current tool allowlist, including patches from earlier init handlers. */
  allowedTools?: string[];
}

export interface TurnStartEventPayload {
  turnNumber?: number;
}

/** After each completed iteration and its tool results, even without assistant text; handlers may continue. */
export interface TurnEndEventPayload {
  response: string;
  turnNumber?: number;
}

/** A continuation hook, not a termination notification. */
export interface AgentEndEventPayload {
  messages?: unknown[];
}

/** Termination outcome, observed once per started run on a handled exit. */
export interface AgentFinishedEventPayload {
  status: "succeeded" | "failed" | "canceled";
  reason?: "completed" | "error" | "canceled" | "deadline_exceeded" | "turn_limit";
  error?: string;
}

export interface EventPayloadMap {
  "session.start": EmptyEventPayload;
  "resources.discover": EmptyEventPayload;
  "tool.call": ToolCallEventPayload;
  "tool.update": ToolResultEventPayload;
  "tool.result": ToolResultEventPayload;
  "user.message": UserMessageEventPayload;
  "agent.init": AgentInitEventPayload;
  "agent.start": EmptyEventPayload;
  "turn.start": TurnStartEventPayload;
  "turn.end": TurnEndEventPayload;
  "agent.end": AgentEndEventPayload;
  "agent.finished": AgentFinishedEventPayload;
  "session.end": EmptyEventPayload;
}

export type EventPayload<Name extends EventName> = Name extends keyof EventPayloadMap
  ? EventPayloadMap[Name]
  : Record<string, unknown>;

export type ExtensionEvent<Name extends EventName> = EventPayload<Name> & {
  id: string;
  event: Name;
};

export type EmptyEvent = ExtensionEvent<"session.start" | "resources.discover" | "agent.start" | "session.end">;
export type SessionStartEvent = ExtensionEvent<"session.start">;
export type ResourcesDiscoverEvent = ExtensionEvent<"resources.discover">;
export type UserMessageEvent = ExtensionEvent<"user.message">;
export type AgentInitEvent = ExtensionEvent<"agent.init">;
export type AgentStartEvent = ExtensionEvent<"agent.start">;
export type TurnStartEvent = ExtensionEvent<"turn.start">;
export type ToolCallEvent = ExtensionEvent<"tool.call">;
export type ToolUpdateEvent = ExtensionEvent<"tool.update">;
export type ToolResultEvent = ExtensionEvent<"tool.result">;
export type TurnEndEvent = ExtensionEvent<"turn.end">;
export type AgentEndEvent = ExtensionEvent<"agent.end">;
/** Observational only: returned blocks, mutations, and follow-ups are ignored by the host. */
export type AgentFinishedEvent = ExtensionEvent<"agent.finished">;
export type SessionEndEvent = ExtensionEvent<"session.end">;

export interface EventBlock {
  reason: string;
}

export interface SystemPromptPatch {
  append?: string;
  prepend?: string;
  replace?: string;
}

export interface ToolListPatch {
  disable?: string[];
  enable?: string[];
}

/**
 * A model-visible turn.end or agent.end notification, attributed by the host.
 * Visibility defaults to visible; hidden suppresses user-facing text. Use a stable
 * key per logical stream, not per message, and increasing positive revisions to
 * deduplicate per extension and conversation. Repeated unkeyed follow-ups can
 * continue indefinitely with maxTurns=0. Checkpoint save failures stop continuation.
 */
export interface FollowUp {
  text: string;
  visibility?: "hidden" | "visible";
  key?: string;
  revision?: number;
}

export interface EventResult {
  input?: unknown;
  output?: unknown;
  block?: EventBlock;
  message?: string;
  followUpMessages?: string[];
  followUps?: FollowUp[];
  systemPrompt?: SystemPromptPatch;
  tools?: ToolListPatch;
  resources?: unknown;
}

export interface EventSubscriptionOptions {
  priority?: number;
  timeoutInSec?: number;
}

export type EventHandler<Name extends EventName = EventName, Context = EventContext> = (
  event: ExtensionEvent<Name>,
  ctx: Context,
) => Awaitable<EventResult | void>;

/** A self-contained profile using ordinary configuration keys and built-in defaults. */
export type ExtensionProfileRegistration = ExtensionProfileOptions & {
  name: string;
  /** Hide from ordinary profile pickers; this is not access control. Defaults to false. */
  hidden?: boolean;
};

/** Items that a template needs. A project that has the collection keeps its own definition. */
export interface PanelCollection {
  name: string;
  description: string;
  schema: JSONSchema;
}

/** A panel's sidebar list of project items. */
export interface PanelSidebar {
  title: string;
  collection: string;
  /** Top-level field key to display for each item. */
  label: string;
  /** Match top-level fields by equality, as in project_data_get. */
  where?: Record<string, unknown>;
}

/** A web page over a project's data, for projects to copy. */
export interface PanelTemplate {
  /** Lowercase letters, numbers and dashes. */
  name: string;
  title: string;
  description?: string;
  /** Such as "board" or "chart". */
  icon?: string;
  /** HTTPS hosts the page loads from. */
  sites?: string[];
  html: string;
  collections?: PanelCollection[];
  sidebar?: PanelSidebar;
}

/** A prebuilt HTML card for a tool registered by this extension. */
export interface ToolCard {
  tool: string;
  /** Inline HTML, at most 64 KiB in UTF-8. */
  html: string;
}

export const composerButtonIcons = ["check", "play", "sparkles", "search", "terminal", "wand"] as const;

/** A composer action that invokes an extension command without arguments. */
export interface ComposerButton {
  /** Primary command name without the leading slash. */
  command: string;
  title: string;
  icon?: typeof composerButtonIcons[number];
}

/** Context passed to initialize handlers. */
export interface InitializeContext {
  /** Aborted when the host cancels initialization or disconnects. */
  signal: AbortSignal;
}

/** Registers extension features from initialize parameters such as `params.extension.config`. */
export type InitializeHandler = (params: InitializeParams, ctx: InitializeContext) => Awaitable<void>;

/** Contexts supplied by a host. Default type parameters preserve the Node SDK contracts. */
export interface ExtensionContexts {
  tool: CallContext;
  command: CallContext & { input: CommandInvocation };
  shortcut: CallContext;
  event: CallContext;
}

export interface NodeContexts extends ExtensionContexts {
  tool: ToolContext;
  command: CommandContext;
  shortcut: ShortcutContext;
  event: EventContext;
}

export interface SharedExtensionAPI<C extends ExtensionContexts> {
  setMetadata(metadata: ExtensionMetadata): void;
  /**
   * Run handler once, at the first initialization and before registrations are
   * declared, so it can register from `params.extension.config`. Handlers run in
   * registration order; a throw or rejection fails every initialization.
   */
  onInitialize(handler: InitializeHandler): void;
  /** Declare a self-contained profile with native snake_case configuration and return its name unchanged. */
  registerProfile(registration: ExtensionProfileRegistration): string;
  /** Offer a panel for projects to copy. */
  registerPanelTemplate(template: PanelTemplate): void;
  registerTool<Schema extends ToolInputSchema>(registration: ToolRegistration<Schema, C["tool"]>): void;
  /** Register at most one card per previously registered tool. */
  registerToolCard(card: ToolCard): void;
  registerCommand<Schema extends AnyZodSchema | undefined = undefined>(
    registration: CommandRegistration<Schema, C["command"]>,
  ): void;
  /** Register at most one button per previously registered primary command. */
  registerComposerButton(button: ComposerButton): void;
  registerShortcut(shortcut: string, options: ShortcutOptions<C["shortcut"]>): void;
  on<Name extends EventName>(event: Name, handler: EventHandler<Name, C["event"]>): void;
  on<Name extends EventName>(event: Name, options: EventSubscriptionOptions, handler: EventHandler<Name, C["event"]>): void;
}

/** Resolved workspace and caller for one web plugin RPC, not an agent session. */
export interface RPCContext {
  cwd: string;
  runnerId: string;
  /** Omitted for drafts. */
  conversationId?: string;
  userId: string;
  roles: readonly string[];
  plugin: string;
  /** Trusted, deeply frozen extension configuration from initialization. */
  config: Readonly<Record<string, unknown>>;
  signal: AbortSignal;
}

export interface RPCRegistration<Input extends AnyZodSchema, Output extends AnyZodSchema> {
  name: string;
  /** Positive contract version, independent of the extension and transport versions. */
  version: number;
  inputSchema: Input;
  outputSchema: Output;
  execute(input: z.output<Input>, ctx: RPCContext): Awaitable<z.input<Output>>;
}

export interface ExtensionAPI<C extends ExtensionContexts = NodeContexts> extends SharedExtensionAPI<C> {
  /** Register a web plugin method on an installed runner extension, never a model tool. */
  registerRPC<Input extends AnyZodSchema, Output extends AnyZodSchema>(registration: RPCRegistration<Input, Output>): void;
}

export type ExtensionEntrypoint<C extends ExtensionContexts = NodeContexts> = (ext: ExtensionAPI<C>) => Awaitable<void>;

export interface InitializeParams {
  protocolVersion: string;
  kodelet?: Record<string, unknown>;
  extension: {
    id: string;
    runnerId?: string;
    /** "daemon" in the Kodelet server; otherwise omitted. */
    host?: ExtensionHostKind;
    config?: Record<string, unknown>;
    cwd?: string;
    dataDir?: string;
  };
  capabilities?: Record<string, unknown>;
}

export interface InitializeResult {
  name: string;
  version?: string;
  host?: ExtensionHostKind;
  profiles?: Array<{
    name: string;
    options: ExtensionProfileOptions;
    hidden: boolean;
  }>;
  panelTemplates?: PanelTemplate[];
  toolCards?: ToolCard[];
  composerButtons?: ComposerButton[];
  rpcMethods?: Array<{
    name: string;
    version: number;
    inputSchema: JSONSchema;
    outputSchema: JSONSchema;
  }>;
  tools: Array<{
    name: string;
    description: string;
    inputSchema: Record<string, unknown>;
    outputSchema?: JSONSchema;
    group?: string;
    short?: string;
    timeoutInSec?: number;
  }>;
  commands: Array<{
    name: string;
    aliases?: string[];
    description: string;
    inputSchema?: Record<string, unknown>;
    kind?: CommandKind;
    timeoutInSec?: number;
  }>;
  shortcuts: Array<{
    key: string;
    description?: string;
  }>;
  subscriptions: Array<{
    event: string;
    priority?: number;
    timeoutInSec?: number;
  }>;
}

export interface ExecuteToolParams {
  name: string;
  input: unknown;
  context?: BaseCallContext;
}

export interface ExecuteCommandParams {
  name: string;
  input?: Record<string, unknown>;
  context?: BaseCallContext;
  invocation: CommandInvocation;
}

export interface ExecuteShortcutParams {
  key: string;
  context?: BaseCallContext;
}

export interface HandleEventParams<Name extends EventName = EventName> {
  id: string;
  event: Name;
  payload?: EventPayload<Name>;
  context?: BaseCallContext;
}
