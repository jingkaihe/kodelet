import { Client, defineExtension, type WebPluginManifest, z } from 'kodelet/web';
import React from 'react';
import apiService from '../services/api';
import { compileTheme, type RegisteredTheme } from '../theme';
import type { SlotName, SlotProps, WebPluginModule } from './api';
import { pluginVoice } from './voice';
import { type RegisteredPanel, registerPanel, usePluginWorkspace } from './workspace';

export type { WebPluginManifest } from 'kodelet/web';

/** The plugins that extend each slot, innermost first. */
export type Replacements = {
  [K in SlotName]?: {
    plugin: string;
    runnerDigest?: string;
    component: React.ComponentType<SlotProps<K>>;
  }[];
};

/** What became of a plugin on this page. */
export interface PluginStatus {
  name: string;
  digest: string;
  slots: SlotName[];
  themes: string[];
  panels: string[];
  error?: string;
}

declare global {
  interface Window {
    /** Set once plugins have loaded, for `kodelet web-plugin check` and the console. */
    kodeletWebPlugins?: PluginStatus[];
  }
}

const supported: Record<SlotName, true> = {
  sidebar: true,
  'conversation.tabs': true,
  'message.footer': true,
  'composer.footer': true,
  'tool.card': true,
};

export const pluginRevision = (plugins: WebPluginManifest[]) =>
  JSON.stringify(plugins.map(({ name, apiVersion, digest }) => [name, apiVersion, digest]));

/** The message and, in Chrome, where in the bundle it came from. */
export const describeError = (error: unknown): string =>
  String((error instanceof Error && error.stack) || error).slice(0, 1000);

const importBundle = (url: string): Promise<WebPluginModule> => import(/* @vite-ignore */ url);

// Only the daemon's authenticated, content-addressed endpoint supplies modules.
// The manifest is sorted by the daemon. Each plugin wraps the ones before it.
export async function loadPlugins(plugins: WebPluginManifest[], load = importBundle) {
  const slots: { [K in SlotName]?: unknown[] } = {};
  const themes: RegisteredTheme[] = [];
  const panels: RegisteredPanel[] = [];
  const styles: { plugin: string; css: string }[] = [];
  const statuses: PluginStatus[] = [];
  for (const plugin of plugins) {
    const { name, apiVersion, digest } = plugin;
    const client = new Client(apiService);
    let activating = true;
    try {
      if (
        apiVersion !== 1 ||
        !/^[a-z][a-z0-9-]{0,63}$/.test(name) ||
        !/^[a-f0-9]{64}$/.test(digest)
      ) {
        throw new Error('Invalid web plugin manifest or unsupported API version');
      }
      const { default: activate, css } = await load(`/api/web-plugins/${name}/${digest}.js`);
      if (css !== undefined && typeof css !== 'string') {
        throw new Error('The css export must be a string');
      }
      const pending: { [K in SlotName]?: unknown } = {};
      const pendingThemes: RegisteredTheme[] = [];
      const pendingPanels: RegisteredPanel[] = [];
      await activate({
        apiVersion,
        client,
        service: plugin.service ? apiService.pluginService(plugin) : undefined,
        voice: pluginVoice,
        defineExtension,
        z,
        React,
        registerWorkspacePanel(panel) {
          if (!activating) throw new Error('Register workspace panels during plugin activation');
          registerPanel(plugin, pendingPanels, panel);
        },
        useWorkspace() {
          return usePluginWorkspace(plugin);
        },
        theme(definition) {
          const theme = compileTheme(definition);
          const id = theme.palette.id;
          if ([...themes, ...pendingThemes].some(({ palette }) => palette.id === id)) {
            throw new Error(`Theme already registered: ${id}`);
          }
          pendingThemes.push(theme);
        },
        replace(key, component) {
          if (supported[key] !== true) {
            throw new Error(
              `Unknown slot: ${key}. Use one of ${Object.keys(supported).join(', ')}`
            );
          }
          if (typeof component !== 'function') {
            throw new Error(`The replacement for ${key} must be a component`);
          }
          if (pending[key]) throw new Error(`Slot already replaced: ${key}`);
          pending[key] = {
            plugin: name,
            component,
            runnerDigest: plugin.runnerRpc ? digest : undefined,
          };
        },
      });
      // A failed activation must not leave a half-installed plugin behind.
      const claimed = Object.keys(pending) as SlotName[];
      for (const key of claimed) slots[key] = [...(slots[key] ?? []), pending[key]];
      themes.push(...pendingThemes);
      panels.push(...pendingPanels);
      if (css) styles.push({ plugin: name, css });
      statuses.push({
        name,
        digest,
        slots: claimed,
        themes: pendingThemes.map(({ palette }) => palette.id),
        panels: pendingPanels.map(({ id }) => id),
      });
    } catch (error) {
      await client.close().catch((cause) => console.error('Failed to close plugin session', cause));
      console.error(`Could not load web plugin ${name}`, error);
      statuses.push({
        name,
        digest,
        slots: [],
        themes: [],
        panels: [],
        error: describeError(error),
      });
    } finally {
      activating = false;
    }
  }
  // The generic replace signature tied each component to its slot.
  return {
    revision: pluginRevision(plugins),
    slots: slots as Replacements,
    themes,
    panels,
    styles,
    statuses,
  };
}
