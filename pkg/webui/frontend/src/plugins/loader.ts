import { Client, defineExtension, type WebPluginManifest, z } from 'kodelet/web';
import React from 'react';
import apiService from '../services/api';
import { compileTheme, type RegisteredTheme } from '../theme';
import type { SlotName, SlotProps, WebPlugin } from './api';
import { pluginVoice } from './voice';

export type { WebPluginManifest } from 'kodelet/web';

export type Replacements = {
  [K in SlotName]?: { plugin: string; component: React.ComponentType<SlotProps<K>> };
};

const supported: Record<SlotName, true> = {
  sidebar: true,
  'conversation.tabs': true,
  'message.footer': true,
  'composer.footer': true,
  'tool.card': true,
};

export const pluginRevision = (plugins: WebPluginManifest[]) =>
  JSON.stringify(plugins.map(({ name, apiVersion, digest }) => [name, apiVersion, digest]));

const importBundle = (url: string): Promise<{ default: WebPlugin }> =>
  import(/* @vite-ignore */ url);

// Only the daemon's authenticated, content-addressed endpoint supplies modules.
// The manifest is sorted by the daemon. First successful registration wins.
export async function loadPlugins(plugins: WebPluginManifest[], load = importBundle) {
  const slots: Replacements = {};
  const themes: RegisteredTheme[] = [];
  const failed: string[] = [];
  for (const plugin of plugins) {
    const { name, apiVersion, digest } = plugin;
    const client = new Client(apiService);
    try {
      if (
        apiVersion !== 1 ||
        !/^[a-z][a-z0-9-]{0,63}$/.test(name) ||
        !/^[a-f0-9]{64}$/.test(digest)
      ) {
        throw new Error('Invalid web plugin manifest or unsupported API version');
      }
      const { default: activate } = await load(`/api/web-plugins/${name}/${digest}.js`);
      const pending: Replacements = {};
      const pendingThemes: RegisteredTheme[] = [];
      await activate({
        apiVersion,
        client,
        service: plugin.service ? apiService.pluginService(plugin) : undefined,
        voice: pluginVoice,
        defineExtension,
        z,
        React,
        theme(definition) {
          const theme = compileTheme(definition);
          const id = theme.palette.id;
          if ([...themes, ...pendingThemes].some(({ palette }) => palette.id === id)) {
            throw new Error(`Theme already registered: ${id}`);
          }
          pendingThemes.push(theme);
        },
        replace(key, component) {
          if (supported[key] !== true || typeof component !== 'function') {
            throw new Error(`Invalid replacement for ${key}`);
          }
          if (slots[key] || pending[key]) throw new Error(`Slot already replaced: ${key}`);
          // The generic replace signature ties this component to this one slot.
          pending[key] = { plugin: name, component } as Replacements[typeof key];
        },
      });
      // A failed activation must not leave a half-installed plugin behind.
      Object.assign(slots, pending);
      themes.push(...pendingThemes);
    } catch (error) {
      await client.close().catch((cause) => console.error('Failed to close plugin session', cause));
      console.error(`Could not load web plugin ${name}`, error);
      failed.push(name);
    }
  }
  return { revision: pluginRevision(plugins), slots, themes, failed };
}
