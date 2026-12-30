import type { Client, defineExtension, PluginService, SessionSettings, z } from 'kodelet/web';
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
    success: boolean;
    error?: string;
    outcome?: string;
    data?: unknown;
    metadataType?: string;
    metadata?: unknown;
  };
}

/** Public v1 contract. Keep this file independent of Kodelet's internal component props. */
export interface WebPluginSlots {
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
      newChat: (projectId?: string) => void;
      newProject: () => void;
      search: () => void;
      hide: () => void;
      loadOlder: (projectId?: string) => void;
      fork: (id: string) => void;
    };
  };
  'conversation.tabs': {
    data: { activeId: string; tabs: readonly PluginTab[] };
    actions: {
      select: (id: string) => void;
      close: (id: string) => void;
      reorder: (ids: string[]) => void;
      newChat: () => void;
      newChatFrom: (id: string) => void;
      configure: (id: string) => void;
    };
  };
  'message.footer': {
    data: {
      conversationId: string | null;
      session?: SessionSettings;
      role: 'user' | 'assistant';
      text: string;
      streaming: boolean;
      extensionId?: string;
    };
    actions: { copy: () => Promise<void> };
  };
  'tool.card': {
    data: { calls: readonly PluginToolCall[]; nested: boolean };
    actions: {
      copyInput: (index?: number) => Promise<void>;
      copyResult: (index?: number) => Promise<void>;
    };
  };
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
      submitLabel: string;
    };
    actions: {
      setDraft: (text: string) => void;
      /** Only available before the first turn. Does not change or submit the draft. */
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
  name: string;
  label: string;
  base: 'kodelet' | 'gruvbox-dark' | 'kodelet-classic';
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
  /** Plugins can share a slot. Each one's `BuiltIn` includes what the plugins before it added. */
  replace: <K extends SlotName>(name: K, component: React.ComponentType<SlotProps<K>>) => void;
}

export type WebPlugin = (api: WebPluginAPI) => void | Promise<void>;

/** What a plugin's `index.js` exports. */
export interface WebPluginModule {
  default: WebPlugin;
  /**
   * A stylesheet for the whole page, whichever theme is selected. The build fills it in from
   * `*.module.css` imports, whose classes no other plugin can share.
   */
  css?: string;
}

/** Optional typed identity helper for authors bundling TypeScript or JSX. */
export const definePlugin = (activate: WebPlugin): WebPlugin => activate;
