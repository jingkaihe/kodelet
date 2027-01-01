import type {
  Client,
  defineExtension,
  PluginRunner,
  PluginService,
  SessionSettings,
  z,
} from 'kodelet/web';
import type React from 'react';

export interface SidebarConversation {
  id: string;
  sessionMetadata?: Record<string, string>;
  title: string;
  projectId?: string;
  runnerId?: string;
  cwd?: string;
  updatedAt: string;
  running: boolean;
}

export interface PluginTab {
  id: string;
  title: string;
  cwd?: string;
  status: 'idle' | 'running' | 'unread' | 'attention' | 'error';
  draft: boolean;
}

export interface PluginToolCall {
  id: string;
  name: string;
  input: string;
  summary: string;
  status: string;
  running: boolean;
  result?: {
    /** False for a command that failed, too. */
    success: boolean;
    error?: string;
    outcome?: string;
    data?: unknown;
    metadataType?: string;
    /** For `bash`: `command`, `output` and `exitCode`. See `components/tool-renderers` for others. */
    metadata?: unknown;
  };
}

/** Public v1 contract. Keep this file independent of Kodelet's internal component props. */
export interface WebPluginSlots {
  /**
   * Its native controls include search, older chats, settings and the web plugins dialog, so keep a
   * way to reach `BuiltIn`.
   */
  sidebar: {
    data: {
      activeId: string | null;
      loading: boolean;
      conversations: readonly SidebarConversation[];
      projects: readonly { id: string; name: string; conversationCount: number }[];
      runners: readonly { id: string; name: string; connected: boolean }[];
      hasMore: boolean;
    };
    actions: {
      select: (id: string) => void;
      /** Call it in a handler of your own: as `onClick` itself, it gets an event for a project. */
      newChat: (projectId?: string) => void;
      newProject: () => void;
      search: () => void;
      hide: () => void;
      loadOlder: (projectId?: string) => void;
      fork: (id: string) => void;
    };
  };
  /** Chats that haven't started are tabs too. */
  'conversation.tabs': {
    data: { activeId: string; tabs: readonly PluginTab[] };
    actions: {
      select: (id: string) => void;
      close: (id: string) => void;
      /** Takes the ID of every tab, in the new order. */
      reorder: (ids: string[]) => void;
      newChat: () => void;
      newChatFrom: (id: string) => void;
      configure: (id: string) => void;
    };
  };
  /** Below each block of text that can be copied. One turn can have several. */
  'message.footer': {
    data: {
      conversationId: string | null;
      session?: SessionSettings;
      role: 'user' | 'assistant';
      text: string;
      /** Whether this text is still arriving. */
      streaming: boolean;
      /** Set if an extension wrote it, not the user or the model. */
      extensionId?: string;
    };
    actions: { copy: () => Promise<void> };
  };
  /** One card can stand for several calls, some of them unfinished. */
  'tool.card': {
    data: { calls: readonly PluginToolCall[]; nested: boolean };
    /** Both copy JSON. For only a command's output, copy `result.metadata.output` yourself. */
    actions: {
      copyInput: (index?: number) => Promise<void>;
      copyResult: (index?: number) => Promise<void>;
    };
  };
  /**
   * In the message box's grid. Return a fragment, since a wrapper around `BuiltIn` breaks the grid.
   * An element beside it gets a row of its own.
   */
  'composer.footer': {
    data: {
      conversationId: string | null;
      session?: SessionSettings;
      draft: string;
      attachments: number;
      context: string;
      contextTokens?: number;
      maxContextTokens?: number;
      streaming: boolean;
      canSubmit: boolean;
      canStop: boolean;
      /** What sending does now. During a reply it can steer the agent or queue a command. */
      submitLabel: string;
    };
    actions: {
      setDraft: (text: string) => void;
      /**
       * Only available before the first turn, which fixes the settings for good. Replaces all of
       * them, so spread `data.session` to keep the rest; null clears them. Does not change or submit
       * the draft.
       */
      setSession?: (settings: SessionSettings | null) => void;
      focus: () => void;
      submit: () => void;
      stop: () => void;
    };
  };
}

export type SlotName = keyof WebPluginSlots;
export type SlotProps<K extends SlotName> = {
  data: WebPluginSlots[K]['data'];
  actions: WebPluginSlots[K]['actions'];
  /** Renders this slot's native controls, and other plugins' additions, with their current props. */
  BuiltIn: React.ComponentType;
};

export interface PluginTheme {
  /** Like a plugin's name. No other theme can have it. */
  name: string;
  /** One line of up to 60 characters. */
  label: string;
  /** Supplies every color that you leave out. */
  base: 'kodelet' | 'gruvbox-dark' | 'kodelet-classic';
  /**
   * Each is `#rrggbb`. The browser keeps these for the first paint, and the terminal and project
   * panels use them, so a color set only in `css` is missing there.
   */
  colors?: Partial<
    Record<
      | 'background'
      | 'surface'
      | 'foreground'
      | 'accent'
      | 'onAccent'
      | 'muted'
      | 'link'
      | 'success'
      | 'warning'
      | 'error'
      | 'elevated'
      | 'border'
      | 'selection',
      string
    >
  >;
  /** One font that the user has installed, for each. */
  fonts?: Partial<Record<'body' | 'heading' | 'mono', string>>;
  /** Applied only while this theme is selected in chat. Never cached with the palette. */
  css?: string;
}

export interface VoiceStatus {
  /** Whether the server offers this. Hide its controls if not. */
  enabled: boolean;
  /** Whether it can start now. If not, show its controls disabled, with the reason. */
  available: boolean;
  reason?: string;
}

/**
 * Kodelet's own voice input. The page has one microphone, shared with the main chat.
 *
 * To handle Alt+Shift+V (dictate) and Alt+Shift+R (talk) while the user is in your own controls,
 * put a `data-voice-shortcuts` attribute on their container and listen there. Otherwise the main
 * composer takes them.
 */
export interface PluginVoice {
  /** What the user can do on this page. Start calls with the browser SDK's `session.call`. */
  status: () => Promise<{ dictation: VoiceStatus; calls: VoiceStatus }>;
  /**
   * Opens the dictation dialog. Resolves to the text, or null if the user or the signal cancelled.
   * Rejects with a message to show if dictation failed or the microphone is in use. Call it
   * directly from a click or key press, which some browsers require.
   */
  dictate: (options?: { signal?: AbortSignal }) => Promise<string | null>;
}

/** A snapshot, not a mutable pointer to the latest chat. Never persist its key. */
export interface PluginWorkspace {
  readonly key: string;
  readonly runnerId: string;
  readonly cwd: string;
  /** Null until the first turn is saved. */
  readonly conversationId: string | null;
  /**
   * Present only for a runnerRpc binding, a terminal user or admin and a compatible live runner.
   * call(method, input, {signal}?) returns one unknown JSON value. Validate it before rendering.
   * No retries. Error.code: invalid_input, forbidden, stale_target, unavailable, incompatible,
   * busy, too_large, timeout, cancelled or failed. Display the message for recovery hints.
   * Calls are aborted on a workspace change; an old handle cannot call the new workspace.
   */
  readonly runner?: PluginRunner;
  /**
   * Present only with both an approved service and a callable workspace.runner.
   * Unlike api.service.call, permits the service to call this runner during the request.
   * The host binds the target and cancels calls on workspace changes. projectId selects
   * service storage, not the runner.
   */
  readonly service?: PluginService;
}

export interface WorkspacePanelProps {
  /** Pause work and cancel pending requests when false. */
  visible: boolean;
  /** Insert literal text at the selection on user action. Never sends. Returns false if stale. */
  insertText: (text: string) => boolean;
}

export interface WorkspacePanel {
  /** Unique in this plugin. Lowercase letter then up to 63 lowercase letters, digits or hyphens. */
  id: string;
  /** Short, accessible label (1–48 characters). */
  title: string;
  icon:
    | 'folder'
    | 'board'
    | 'calendar'
    | 'chart'
    | 'checklist'
    | 'code'
    | 'database'
    | 'diagram'
    | 'document'
    | 'flask'
    | 'image'
    | 'list'
    | 'map'
    | 'note'
    | 'panel'
    | 'table'
    | 'timeline';
  component: React.ComponentType<WorkspacePanelProps>;
  /** Require a runnerRpc binding and hide the button when workspace.runner is unavailable. */
  requiresRunner?: boolean;
  /** Default false. Preserve local state while hidden, never across workspace changes. */
  keepMounted?: boolean;
}

export interface WebPluginAPI {
  apiVersion: 1;
  /** Shares the host's authenticated browser transport, not its active conversation. */
  client: Client;
  /** Available only for a separately approved service. Bound to this installation. */
  service?: PluginService;
  /** Missing from older servers, so check for it. */
  voice?: PluginVoice;
  defineExtension: typeof defineExtension;
  z: typeof z;
  React: typeof React;
  theme: (definition: PluginTheme) => void;
  /** Register during activation. Adds a workspace rail button, not a saved project panel. */
  registerWorkspacePanel?: (panel: WorkspacePanel) => void;
  /** React hook for panels and slot components. Null without a resolved runner target. */
  useWorkspace?: () => PluginWorkspace | null;
  /** Plugins can share a slot. Each one's `BuiltIn` includes what the plugins before it added. */
  replace: <K extends SlotName>(name: K, component: React.ComponentType<SlotProps<K>>) => void;
}

export type WebPlugin = (api: WebPluginAPI) => void | Promise<void>;

/** What a plugin's `index.js` exports. */
export interface WebPluginModule {
  default: WebPlugin;
  /**
   * A stylesheet for the whole page, whichever theme is selected. The build fills it in from
   * `*.module.css` imports, and puts the plugin's name in front of their classes.
   */
  css?: string;
}

/** Optional typed identity helper for authors bundling TypeScript or JSX. */
export const definePlugin = (activate: WebPlugin): WebPlugin => activate;
