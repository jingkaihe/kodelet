import type { CompactionMarker, ContentBlock, ProjectSettings, ToolResult } from 'kodelet/web';

export type {
  ApiError,
  ApplyPatchChange,
  ApplyPatchMetadata,
  BashMetadata,
  BatchMetadata,
  BrowserMetadata,
  ChatProfileOption,
  ChatRequest,
  ChatSettings,
  ChatStreamEvent,
  ChatSubmissionResponse,
  CodeExecutionMetadata,
  CompactionMarker,
  ContentBlock,
  ContextBreakdown,
  Conversation,
  ConversationListResponse,
  ConversationStats,
  ExtensionToolMetadata,
  FileInfo,
  FileMetadata,
  ForkConversationResponse,
  GlobMetadata,
  GrepMatch,
  GrepMetadata,
  GrepResult,
  Message,
  OpenAIWebSearchMetadata,
  Project,
  ProjectNotice,
  ProjectSettings,
  ReadConversationMetadata,
  RealtimeCapabilities,
  RealtimeEvent,
  RealtimeSession,
  Runner,
  RunnerHost,
  RunnerListResponse,
  RunnerWorkspace,
  SearchFilters,
  SessionSettings,
  SkillMetadata,
  SteerConversationResponse,
  StopConversationResponse,
  ThinkingMetadata,
  ToolAttachment,
  ToolCall,
  ToolContextUsage,
  ToolResult,
  TurnReceipt,
  UIConfirmRequestEvent,
  UIFrame,
  UIFrameLine,
  UIInputRequestEvent,
  UIInputResponseResult,
  UINotifyEvent,
  UISelectRequestEvent,
  UIStyle,
  UIStyledSpan,
  UIWidgetEvent,
  Usage,
  ViewImageMetadata,
  WebFetchMetadata,
} from 'kodelet/web';
export { NO_PROJECT_FILTER } from 'kodelet/web';

// Core types for the Kodelet Web UI

export interface CreateProjectRequest extends ProjectSettings {
  includeFolderConversations?: boolean;
}

/** Project data keeps the field names that agents and panels see. */
export interface ProjectCollection {
  name: string;
  version: number;
  description: string;
  schema?: Record<string, unknown>;
  count: number;
  /** Set while a user can still bring the collection back. */
  deleted_at?: string;
}

export interface ProjectItemValue {
  version: number;
  data: Record<string, unknown>;
  updated_by: string;
  replaced_at: string;
}

export interface ProjectItem {
  id: string;
  /** Absent when the item is deleted and only its history remains. */
  version?: number;
  data?: Record<string, unknown>;
  updated_by?: string;
  updated_at?: string;
  history?: ProjectItemValue[];
}

/** Without a version the item is created; with the one that was read, it is updated. */
export interface ProjectItemChange {
  id?: string;
  version?: number;
  /** Only the fields to change; null removes one. */
  data?: Record<string, unknown>;
  /** Instead of data: the earlier version to bring back. */
  restore?: number;
}

export interface ProjectChangedItem {
  collection: string;
  id: string;
  action: 'created' | 'updated' | 'deleted';
  title: string;
}

/** One request that changed items, which can be undone as a whole. */
export interface ProjectChange {
  revision: number;
  at: string;
  by: string;
  items: ProjectChangedItem[];
}

export interface ProjectUndoResult {
  restored: ProjectChangedItem[];
  deleted: ProjectChangedItem[];
  /** Left alone because they changed since. */
  skipped: ProjectChangedItem[];
}

export interface ProjectSidebarSection {
  panelId: string;
  panelName: string;
  title: string;
  collection: string;
  rows: Array<{ id: string; label: string }>;
}

/** A web page that an agent or a user saved to a project. */
export interface ProjectPanel {
  id: string;
  project_id: string;
  name: string;
  title: string;
  icon?: string;
  version: number;
  /** Hosts that the current version asks for, and those that a user allowed. */
  sites: string[];
  approved_sites: string[];
  created_by: string;
  updated_at: string;
  /** The address of the sandboxed page, which changes with its version and approved sites. */
  document: string;
}

export interface ProjectPanelVersion {
  version: number;
  sites: string[];
  note?: string;
  created_by: string;
  created_at: string;
}

export interface AuthPrincipal {
  id: string;
  issuer?: string;
  subject?: string;
  name?: string;
  email?: string;
  roles: string[];
}

/** An installed web plugin as administrators see it. */
export interface InstalledWebPlugin {
  name: string;
  enabled: boolean;
  service?: { transport: 'stdio' | 'http' };
  runnerRpc?: { extension: string; version: number; methods: string[] };
  /** The GitHub repository it came from; absent if it was installed from a folder. */
  source?: { repo: string; commit: string };
  /** Why it failed on someone's page, since it was installed or the server started. */
  errors?: { message: string; count: number; last_seen: string }[];
}

export interface ServerStatus {
  version: string;
  gitCommit?: string;
  buildTime?: string;
  apiReady: boolean;
  embeddedRunner: {
    enabled: boolean;
    ready: boolean;
    runnerId?: string;
    error?: string;
  };
}

export interface CodexProviderStatus {
  provider: 'codex';
  connected: boolean;
}

export interface DeviceLogin {
  id: string;
  status: 'pending' | 'connected' | 'failed' | 'canceled';
  verificationUrl?: string;
  userCode?: string;
  message?: string;
}

export interface CopilotProviderStatus {
  provider: 'copilot';
  connected: boolean;
}

export interface AnthropicProviderStatus {
  provider: 'anthropic';
  connected: boolean;
}

export type AnthropicOAuthLoginStatus =
  | 'pending'
  | 'completing'
  | 'connected'
  | 'failed'
  | 'canceled';

export interface AnthropicOAuthLogin {
  id: string;
  status: AnthropicOAuthLoginStatus;
  authorizationUrl?: string;
  message?: string;
}

export type ApprovalStatus = 'pending' | 'approved' | 'denied' | 'expired';

export interface UserLoginAuthorization {
  status: ApprovalStatus;
  userCode: string;
  clientName: string;
  clientOS: string;
  clientArch: string;
  kodeletVersion: string;
  expiresAt: string;
}

export interface UserLoginDecisionResponse {
  status: ApprovalStatus;
  authorization?: UserLoginAuthorization;
  message?: string;
}

export interface RunnerEnrollmentAuthorization {
  status: ApprovalStatus;
  userCode: string;
  displayName?: string;
  host: {
    hostname: string;
    os: string;
    arch: string;
  };
  workspace: {
    path: string;
  };
  kodeletVersion?: string;
  fingerprint: string;
  expiresAt: string;
  replaceNeeded: boolean;
}

export interface RunnerEnrollmentDecisionResponse {
  status: ApprovalStatus;
  enrollment?: RunnerEnrollmentAuthorization;
  message?: string;
}

export interface BrowserSession {
  id: string;
  sessionId: string;
  cwd: string;
  devTools: boolean;
}

export interface SlashCommandOption {
  name: string;
  description: string;
  hint?: string;
  placeholder?: string;
  button?: { title: string; icon?: 'check' | 'play' | 'sparkles' | 'search' | 'terminal' | 'wand' };
}

export interface SlashCommandsResponse {
  commands: SlashCommandOption[];
}

export interface RunnerDiscoveryTarget {
  runnerId?: string;
  conversationId?: string;
  environmentProfile?: string;
  profile?: string;
}

/** Selects the runner workspace whose tools to list; conversations use their saved directory. */
export interface ToolInventoryTarget extends RunnerDiscoveryTarget {
  cwd?: string;
}

/** A panel that an extension offers, ready to be copied into a project. */
export interface PanelTemplate {
  /** The extension's name, a slash, and the template's name. */
  id: string;
  title: string;
  description?: string;
  sidebar?: { title: string; collection: string; label: string; where?: Record<string, unknown> };
  sites?: string[];
  /** Whether the project already has a panel by this name. */
  added: boolean;
}

/** Where an inventory item was installed. */
export type InventoryScope = 'repo' | 'global' | 'path' | 'session' | 'daemon';

export interface InventoryTool {
  name: string;
  description: string;
  /** False when configuration or the active profile excludes the tool. */
  enabled?: boolean;
}

export interface InventoryExtension {
  id: string;
  name: string;
  version?: string;
  scope: InventoryScope;
  path: string;
  status: 'ready' | 'failed';
  error?: string;
  tools: InventoryTool[];
  commands?: string[];
  shortcuts?: string[];
  hooks?: string[];
  panelTemplates?: string[];
}

export interface InventorySkill {
  name: string;
  description: string;
  scope: InventoryScope;
  path: string;
  /** False when configuration excludes the skill. */
  enabled?: boolean;
}

export interface InventoryPlugin {
  name: string;
  scope: InventoryScope;
  path: string;
  extensions: InventoryExtension[];
  skills: InventorySkill[];
}

/** The built-in tools, plugins, extensions and skills a run in the workspace would load. */
export interface ToolInventory {
  cwd?: string;
  environmentProfile?: string;
  builtinTools: InventoryTool[];
  plugins: InventoryPlugin[];
  /** Extensions installed outside a plugin. */
  extensions: InventoryExtension[];
  /** Skills installed outside a plugin. */
  skills: InventorySkill[];
}

export interface TranscriptionCapabilities {
  enabled: boolean;
  available: boolean;
  reason?: string;
  maxAudioBytes: number;
  maxDurationSeconds: number;
  mimeTypes: string[];
}

export interface TranscriptionResult {
  text: string;
}

export interface CWDHint {
  path: string;
}

export interface CWDHintsResponse {
  baseDir?: string;
  query?: string;
  hints: CWDHint[];
}

export interface GitDiffResponse {
  cwd: string;
  diff: string;
  has_diff: boolean;
  git_root?: string;
  exit_code: number;
  truncated?: boolean;
}

export type WorkspaceTarget =
  | { kind: 'local'; cwd?: string }
  | { kind: 'runner'; runnerId: string; conversationId?: string; cwd?: string };

export interface BrowserTarget {
  runnerId: string;
  conversationId: string;
  cwd?: string;
}

export interface TerminalReadyEvent {
  type: 'ready';
  sessionId?: string;
  cwd: string;
  name: string;
  git: boolean;
  pid: number;
}

export interface TerminalExitEvent {
  type: 'exit';
  code: number;
}

export interface TerminalStatusEvent {
  type: 'status';
  cwd: string;
  homeDir?: string;
  foregroundCommand?: string;
}

export interface TerminalInfoEvent {
  type: 'info';
  text: string;
}

export interface TerminalReplayCompleteEvent {
  type: 'replay-complete';
}

export interface TerminalInputMessage {
  type: 'input';
  data: string;
}

export interface TerminalResizeMessage {
  type: 'resize';
  rows: number;
  cols: number;
}

export interface TerminalSignalMessage {
  type: 'signal';
  name: string;
}

export type TerminalServerEvent =
  | TerminalReadyEvent
  | TerminalStatusEvent
  | TerminalExitEvent
  | TerminalInfoEvent
  | TerminalReplayCompleteEvent;
export type TerminalClientMessage =
  | TerminalInputMessage
  | TerminalResizeMessage
  | TerminalSignalMessage;

export interface PendingImageAttachment {
  id: string;
  name: string;
  mediaType: string;
  data: string;
  previewUrl: string;
  size: number;
}

export interface ChatRenderMessage {
  extensionId?: string;
  id?: string;
  anchor?: number;
  /** Block offsets retain ordinary display-message boundaries after grouping. */
  codingMessageEnds?: number[];
  role: 'user' | 'assistant';
  content?: string | ContentBlock[];
  blocks?: ChatAssistantBlock[];
}

export type ChatAssistantBlock =
  | {
      type: 'resources-reloaded';
      id: string;
      // Outcome label; older markers fall back to "Resources reloaded".
      text?: string;
      // The reload was refused and the previous environment kept.
      refused?: boolean;
    }
  | {
      type: 'compaction';
      compaction: CompactionMarker;
    }
  | {
      type: 'thinking';
      content: string;
      inProgress?: boolean;
    }
  | {
      type: 'message';
      content: string | ContentBlock[];
      inProgress?: boolean;
    }
  | {
      type: 'tools';
      tools: ChatRenderToolCall[];
    };

export interface ChatRenderToolCall {
  callId: string;
  name: string;
  input: string;
  result?: ToolResult;
  detailsNote?: string;
  inProgress?: boolean;
}

// Tool renderer types
export interface ToolRenderProps {
  toolResult: ToolResult;
  toolInput?: string;
  isPartial?: boolean;
}

export interface ToolPresentation {
  summary: string;
  body?: string;
  format?: 'text' | 'markdown';
}

export interface TaskRunCounts {
  succeeded: number;
  failed: number;
  running: number;
}

export interface TaskRunActivity {
  id: string;
  sequence: number;
  kind: string;
  label: string;
  detail?: string;
  status: 'running' | 'succeeded' | 'failed';
  preview?: string;
}

export interface TaskRunSnapshot {
  version: 1;
  revision: number;
  kind: string;
  status: 'running' | 'completed' | 'failed';
  phase: string;
  title: string;
  detail?: string;
  task?: string;
  cwd?: string;
  elapsedMs: number;
  counts: TaskRunCounts;
  activities: TaskRunActivity[];
  omittedSucceeded?: number;
  omittedFailed?: number;
  omittedRunning?: number;
}
