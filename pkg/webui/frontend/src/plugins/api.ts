import type React from 'react';

/** Public v1 contract. Keep this file independent of Kodelet's internal component props. */
export interface WebPluginSlots {
  'composer.footer': {
    data: {
      conversationId: string | null;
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
      focus: () => void;
      submit: () => void;
      stop: () => void;
    };
  };
}

export type SlotName = keyof WebPluginSlots;
export type SlotProps<K extends SlotName> = WebPluginSlots[K] & {
  /** Renders this slot's native controls with their current props. */
  BuiltIn: React.ComponentType;
};

export interface WebPluginAPI {
  apiVersion: 1;
  React: typeof React;
  replace: <K extends SlotName>(name: K, component: React.ComponentType<SlotProps<K>>) => void;
}

export type WebPlugin = (api: WebPluginAPI) => void | Promise<void>;

/** Optional typed identity helper for authors bundling TypeScript or JSX. */
export const definePlugin = (activate: WebPlugin): WebPlugin => activate;
