import type { ExecutionOptions } from '../execution.js';

/** Settings snapshotted when the first turn creates a conversation. */
export interface SessionSettings {
  instructions?: string;
  metadata?: Record<string, string>;
  noTools?: boolean;
  allowedTools?: string[];
}

export interface CompactionMarker {
  id: string;
  method: 'api' | 'summary';
  summary?: string;
  createdAt: string;
}

export interface Message {
  /** Trusted host attribution, not inferred from content. */
  extensionId?: string;
  id?: string;
  anchor?: number;
  role: 'user' | 'assistant';
  content: string | ContentBlock[];
  kind?: 'context-compacted' | 'resources-reloaded' | 'resource-reload-refused';
  compaction?: CompactionMarker;
  resourceReloadId?: string;
  toolCalls?: ToolCall[];
  tool_calls?: ToolCall[]; // Alternative format
  thinkingText?: string; // For Claude thinking blocks
  thinkingTexts?: string[]; // Multiple persisted thinking blocks
}

export interface ContentBlock {
  type: 'text' | 'image' | 'slash-command';
  text?: string;
  command?: string;
  source?: {
    data: string;
    media_type: string;
  };
  image_url?: {
    url: string;
  };
}

export interface ToolCall {
  id: string;
  function: {
    name: string;
    arguments: string;
  };
}

export interface ToolResult {
  toolName: string;
  metadataType?: string;
  success: boolean;
  outcome?: string;
  data?: unknown;
  error?: string;
  attachments?: ToolAttachment[];
  metadata?:
    | FileMetadata
    | ApplyPatchMetadata
    | BashMetadata
    | GrepMetadata
    | GlobMetadata
    | WebFetchMetadata
    | ThinkingMetadata
    | BatchMetadata
    | ViewImageMetadata
    | BrowserMetadata
    | CodeExecutionMetadata
    | SkillMetadata
    | OpenAIWebSearchMetadata
    | ReadConversationMetadata
    | ExtensionToolMetadata
    | Record<string, unknown>;
  timestamp?: string;
}

export interface ToolAttachment {
  type: 'image';
  path?: string;
  artifactId?: string;
  shortCode?: string;
  viewUrl?: string;
  filename?: string;
  mimeType?: string;
  alt?: string;
  width?: number;
  height?: number;
  size?: number;
  error?: string;
}

export interface Usage {
  inputTokens?: number;
  outputTokens?: number;
  cacheCreationInputTokens?: number;
  cacheReadInputTokens?: number;
  inputCost?: number;
  outputCost?: number;
  cacheCreationCost?: number;
  cacheReadCost?: number;
  currentContextWindow?: number;
  maxContextWindow?: number;
  contextBreakdown?: ContextBreakdown;
}

export interface ContextBreakdown {
  systemPromptTokens: number;
  toolDefinitionTokens: number;
  inputTextTokens: number;
  outputTextTokens: number;
  // Reported thinking accumulated since context replacement; retention is estimated.
  thinkingTokens?: number | null;
  otherTokens: number;
  tools: ToolContextUsage[];
  totalTokens: number;
  codeMode: string;
  estimated: boolean;
}

export interface ToolContextUsage {
  name: string;
  inputTokens: number;
  outputTokens: number;
  calls: number;
}

export interface Conversation {
  session?: SessionSettings;
  id: string;
  messages?: Message[]; // Optional for list view
  pendingSteer?: Message[];
  toolResults?: Record<string, ToolResult>; // Optional for list view
  usage?: Usage; // Optional for list view
  createdAt: string;
  updatedAt: string;
  messageCount: number;
  summary?: string;
  provider?: string;
  model?: string;
  cwd?: string;
  cwdLocked?: boolean;
  profile?: string;
  profileLocked?: boolean;
  reasoningEffort?: string;
  reasoningEffortOptions?: string[];
  reasoningEffortLocked?: boolean;
  runnerId?: string;
  environmentProfile?: string;
  runner?: Runner;
  platform?: string;
  api_mode?: string;
  metadata?: Record<string, unknown> & { session?: Pick<SessionSettings, 'metadata'> };
  parentConversationId?: string;
  projectId?: string;
  isRunning?: boolean;
  preview?: string;
  firstMessage?: string; // For list view - truncated first user message
  created_at?: string; // Alternative format
  updated_at?: string; // Alternative format
}

export interface ConversationListResponse {
  conversations: Conversation[];
  hasMore: boolean;
  total: number;
  cwds?: string[];
  limit: number;
  offset: number;
  stats?: ConversationStats;
  /** Conversations not yet indexed for search; results may be incomplete while nonzero. */
  searchPending?: number;
}

export interface ConversationStats {
  totalConversations: number;
  totalMessages: number;
  totalTokens: number;
  totalCost: number;
  inputTokens: number;
  outputTokens: number;
  cacheReadTokens: number;
  cacheWriteTokens: number;
  inputCost: number;
  outputCost: number;
  cacheReadCost: number;
  cacheWriteCost: number;
}

/** Defaults a project supplies to new conversations; empty ones use the server's. */
export interface ProjectSettings {
  name: string;
  runnerId?: string;
  cwd?: string;
  profile?: string;
  environmentProfile?: string;
}

export interface Project extends ProjectSettings {
  id: string;
  conversationCount: number;
}

/** What changed in a project since the previous notice. */
export interface ProjectNotice {
  collections?: string[];
  panels?: boolean;
}

/** Filters conversations that belong to no project. */
export const NO_PROJECT_FILTER = 'none';

export interface SearchFilters {
  searchTerm: string;
  cwd?: string;
  runnerId?: string;
  /** A project ID, or NO_PROJECT_FILTER. */
  projectId?: string;
  sortBy: 'updated' | 'created' | 'messages';
  sortOrder: 'asc' | 'desc';
  limit: number;
  offset: number;
}

export interface ApiError {
  error: string;
  message?: string;
}

export interface ChatRequest {
  session?: SessionSettings;
  parentConversationId?: string;
  sessionExtensionsId?: string;
  message: string;
  content?: ContentBlock[];
  conversationId?: string;
  /** The project a new conversation joins. It supplies the settings this request leaves out. */
  projectId?: string;
  /** Identifies this turn; resubmitting the same turn never runs it twice. */
  turnId?: string;
  runnerId?: string;
  environmentProfile?: string;
  profile?: string;
  reasoningEffort?: string;
  options?: ExecutionOptions;
  cwd?: string;
  clientCapabilities?: {
    interactiveUI: boolean;
    persistentWidgets: boolean;
    persistentSurfaces: boolean;
  };
}

export interface RunnerHost {
  instanceId: string;
  hostname: string;
  os: string;
  arch: string;
  pid?: number;
}

export interface RunnerWorkspace {
  path: string;
  name: string;
}

export interface Runner {
  id: string;
  displayName?: string;
  host: RunnerHost;
  workspace: RunnerWorkspace;
  kodeletVersion?: string;
  manifestDigest?: string;
  manifestChanged: boolean;
  compatibilityError?: string;
  status: 'offline' | 'connecting' | 'idle' | 'busy' | 'error' | 'incompatible';
  connected: boolean;
  workspaceGitDiff?: boolean;
  workspaceTerminal?: boolean;
  workspaceSessionCleanup?: boolean;
  workspaceBrowser?: boolean;
  workspaceDiscovery?: boolean;
  workspaceCwd?: boolean;
  workspaceInventory?: boolean;
  activeRunId?: string;
  activeRunIds?: string[];
  generation: number;
  connectedAt?: string;
  lastHeartbeatAt?: string;
}

export interface RunnerListResponse {
  runners: Runner[];
}

export interface SteerConversationResponse {
  success: boolean;
  conversation_id: string;
  queued: boolean;
}

export interface StopConversationResponse {
  success: boolean;
  conversation_id: string;
  stopped: boolean;
}

export interface UIInputResponseResult {
  success: boolean;
}

export interface ForkConversationResponse {
  success: boolean;
  conversation_id: string;
}

export interface ChatProfileOption {
  name: string;
  scope: string;
  /** Whether this is the daemon's configured default, not the current selection. */
  active?: boolean;
  hidden?: boolean;
}

export interface RealtimeEvent {
  /** Errors end the call; warnings are shown while the call continues. */
  kind:
    | 'state'
    | 'transcript'
    | 'warning'
    | 'error'
    | 'closed'
    | 'agent-started'
    | 'agent-completed';
  id?: string;
  anchor?: number;
  role?: 'user' | 'assistant';
  text?: string;
  final?: boolean;
  conversationId?: string;
  turnId?: string;
}

export interface ChatSettings {
  /** Concrete profile resolved for this request, or the configured default when omitted. */
  currentProfile: string;
  profiles: ChatProfileOption[];
  model?: string;
  modelOptions?: string[];
  reasoningEffort: string;
  reasoningEffortOptions: string[];
  modelReasoningEfforts?: Record<string, string[]>;
  defaultCWD?: string;
  defaultRunnerId?: string;
  defaultRunnerReady?: boolean;
}

export interface ChatStreamEvent {
  extensionId?: string;
  delegatedUser?: boolean;
  kind:
    | 'conversation'
    | 'usage'
    | 'ui-input-request'
    | 'ui-confirm-request'
    | 'ui-select-request'
    | 'ui-notification'
    | 'ui-request-end'
    | 'ui-widget'
    | 'ui-widgets'
    | 'thinking-start'
    | 'thinking-delta'
    | 'thinking-end'
    | 'thinking'
    | 'context-compacted'
    | 'resources-reloaded'
    | 'resource-reload-refused'
    | 'text-delta'
    | 'content-end'
    | 'text'
    | 'user-message'
    | 'user-message-display'
    | 'tool-use'
    | 'tool-update'
    | 'tool-result'
    | 'result'
    | 'done'
    | 'error';
  conversation_id?: string;
  /** Set on a server-owned run's conversation, done and error events. */
  turn_id?: string;
  cwd?: string;
  role?: 'user' | 'assistant';
  delta?: string;
  content?: string | ContentBlock[];
  compaction?: CompactionMarker;
  resource_reload_id?: string;
  before_current_user?: boolean;
  usage?: Usage;
  tool_name?: string;
  tool_call_id?: string;
  input?: string;
  tool_result?: ToolResult;
  ui_input?: UIInputRequestEvent;
  ui_confirm?: UIConfirmRequestEvent;
  ui_select?: UISelectRequestEvent;
  ui_notify?: UINotifyEvent;
  ui_request_id?: string;
  ui_widget?: UIWidgetEvent;
  ui_widgets?: UIWidgetEvent[];
  ui_widget_revision?: string;
  cancelled?: boolean;
  result?: string;
  error?: string;
  errorCode?: string;
}

/** A turn's saved status, which outlives the connection that submitted it. */
export interface TurnReceipt {
  conversationId: string;
  turnId: string;
  runId?: string;
  status: 'pending' | 'running' | 'succeeded' | 'failed' | 'cancelled' | 'interrupted' | string;
  cancelRequested?: boolean;
  result?: string;
  error?: string;
  errorCode?: string;
  createdAt?: string;
  updatedAt?: string;
}

/** The reply to a chat request whose events arrive on the page's event socket. */
export interface ChatSubmissionResponse {
  conversation_id: string;
  turn_id: string;
  /** False when the turn was already submitted; receipt then reports its status. */
  accepted: boolean;
  receipt?: TurnReceipt;
}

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

export type UIFrameLine = string | { spans: UIStyledSpan[] };

export interface UIFrame {
  sequence: number;
  lines: UIFrameLine[];
}

export interface UIWidgetEvent {
  key: string;
  extension_id: string;
  generation?: string;
  id: string;
  placement?: 'aboveComposer' | 'belowComposer' | string;
  frame: UIFrame;
  removed?: boolean;
}

export interface UIInputRequestEvent {
  id: string;
  conversationId?: string;
  title: string;
  helpText?: string;
  message?: string;
  placeholder?: string;
  defaultValue?: string;
  submitButtonText?: string;
  cancelButtonText?: string;
  required?: boolean;
  secret?: boolean;
}

export interface UIConfirmRequestEvent {
  id: string;
  conversationId?: string;
  title: string;
  message?: string;
  confirmButtonText?: string;
  cancelButtonText?: string;
}

export interface UISelectRequestEvent {
  id: string;
  conversationId?: string;
  title: string;
  message?: string;
  options: string[];
  submitButtonText?: string;
  cancelButtonText?: string;
}

export interface UINotifyEvent {
  title?: string;
  message: string;
}

export interface FileMetadata {
  filePath: string;
  language?: string;
  size?: number;
  lines?: string[];
  offset?: number;
  lineLimit?: number;
  totalLines?: number;
  remainingLines?: number;
  truncated?: boolean;
}

export interface ApplyPatchMetadata {
  changes: ApplyPatchChange[];
}

export interface ApplyPatchChange {
  path: string;
  operation: 'add' | 'delete' | 'update' | string;
  oldContent?: string;
  newContent?: string;
  unifiedDiff?: string;
  movePath?: string;
}

export interface BashMetadata {
  command: string;
  output?: string;
  exitCode?: number;
  executionTime?: number;
  workingDir?: string;
  truncation?: {
    truncated: boolean;
    totalLines: number;
    totalBytes: number;
    maxBytes: number;
  };
  fullOutputPath?: string;
}

export interface GrepMetadata {
  pattern: string;
  path?: string;
  include?: string;
  results: GrepResult[];
  truncated?: boolean;
  truncationReason?: 'file_limit' | 'output_size' | '';
  maxResults?: number;
}

export interface GrepResult {
  filePath: string;
  matches?: GrepMatch[];
  lineNumber?: number;
  content?: string;
}

export interface GrepMatch {
  lineNumber: number;
  content: string;
  isContext?: boolean;
}

export interface GlobMetadata {
  pattern: string;
  path?: string;
  files: FileInfo[];
  truncated?: boolean;
}

export interface FileInfo {
  path: string;
  name?: string;
  size?: number;
  modTime?: string;
  modified?: string;
  type?: string;
  language?: string;
}

export interface WebFetchMetadata {
  url: string;
  contentType?: string;
  size?: number;
  savedPath?: string;
  filePath?: string;
  prompt?: string;
  processedType?: string;
  content?: string;
}

export interface ThinkingMetadata {
  thought: string;
}

export interface BatchMetadata {
  description: string;
  subResults: ToolResult[];
  results?: ToolResult[];
  successCount?: number;
  failureCount?: number;
}

export interface ViewImageMetadata {
  path?: string;
  mimeType?: string;
  mime_type?: string;
  detail?: string;
  imageSize?: {
    width?: number;
    height?: number;
  };
}

export interface BrowserMetadata {
  action: string;
  url?: string;
  expression?: string;
  path?: string;
  sessionId?: string;
  output?: string;
}

export interface SkillMetadata {
  skillName: string;
  directory: string;
}

export interface OpenAIWebSearchMetadata {
  callId?: string;
  status?: string;
  action?: string;
  queries?: string[];
  sources?: string[];
  results?: string[];
  url?: string;
  pattern?: string;
}

export interface ReadConversationMetadata {
  conversationID?: string;
  conversationId?: string;
  goal?: string;
  content?: string;
}

export interface CodeExecutionMetadata {
  status: string;
  durationMs: number;
  /** Legacy text/JSON outputs, used only when typed items are absent. */
  outputs?: unknown[];
  items?: Array<
    | { type: 'json'; value: unknown }
    | { type: 'image'; artifactId: string; detail?: 'original' }
    | { type: 'artifact'; artifactId: string }
  >;
  calls: Array<{
    callId: string;
    toolName: string;
    status: string;
    durationMs: number;
    errorKind?: string;
    outcome?: string;
    input?: Record<string, unknown>;
    result?: ToolResult;
    detailsOmitted?: boolean;
  }>;
}

export interface ExtensionToolMetadata {
  /** Snapshot shipped by the runner. Only render as an opaque, sandboxed document. */
  cardHtml?: string;
  extensionID?: string;
  extensionId?: string;
  toolName?: string;
  executionTime?: number;
  output?: string;
  data?: Record<string, unknown>;
}
