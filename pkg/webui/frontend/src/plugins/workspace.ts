import type { PluginRunnerTarget, WebPluginManifest } from 'kodelet/web';
import { Folder } from 'lucide-react';
import { createContext, useContext, useLayoutEffect, useMemo, useState } from 'react';
import { PANEL_ICONS } from '../components/panels/panelIcons';
import apiService from '../services/api';
import type { AuthPrincipal } from '../types';
import type { PluginWorkspace, WorkspacePanel } from './api';

export type PluginView = `plugin:${string}:${string}`;
export interface RegisteredPanel extends WorkspacePanel {
  plugin: WebPluginManifest;
  view: PluginView;
}

export const workspaceIcons: typeof PANEL_ICONS = { ...PANEL_ICONS, folder: Folder };

export function registerPanel(
  manifest: WebPluginManifest,
  pending: RegisteredPanel[],
  panel: WorkspacePanel
) {
  if (
    typeof panel?.id !== 'string' ||
    !/^[a-z][a-z0-9-]{0,63}$/.test(panel.id) ||
    typeof panel.title !== 'string' ||
    panel.title.trim() !== panel.title ||
    !panel.title ||
    panel.title.length > 48 ||
    /[\r\n\t]/.test(panel.title) ||
    typeof panel.icon !== 'string' ||
    !Object.hasOwn(workspaceIcons, panel.icon) ||
    typeof panel.component !== 'function' ||
    (panel.keepMounted !== undefined && typeof panel.keepMounted !== 'boolean') ||
    (panel.requiresRunner !== undefined && typeof panel.requiresRunner !== 'boolean')
  ) {
    throw new Error('Invalid workspace panel: check id, title, icon, component and flags');
  }
  if (panel.requiresRunner && !manifest.runnerRpc) {
    throw new Error('A workspace panel with requiresRunner needs a runnerRpc binding');
  }
  if (pending.some(({ id }) => id === panel.id)) {
    throw new Error(`Workspace panel already registered: ${panel.id}`);
  }
  pending.push({
    ...panel,
    plugin: manifest,
    view: `plugin:${manifest.name}:${panel.id}`,
  });
}

/** Keep only contributions from the exact installations still active on the daemon. */
export function workspacePlugins(
  revision: string,
  active: Pick<WebPluginManifest, 'name' | 'digest'>[],
  panels: RegisteredPanel[]
) {
  const versions = new Map(active.map(({ name, digest }) => [name, digest]));
  const installed = ({ name, digest }: WebPluginManifest) => versions.get(name) === digest;
  return { revision, installed, panels: panels.filter(({ plugin }) => installed(plugin)) };
}

export type WorkspacePlugins = ReturnType<typeof workspacePlugins>;
export const WorkspacePluginsContext = createContext<WorkspacePlugins | null>(null);

interface Selection {
  runnerId?: string;
  generation?: number;
  available: boolean;
  rpc: boolean;
  id: string;
  kind: 'saved' | 'draft' | 'pending';
  cwd: string;
  profile: string;
  environmentProfile: string;
}

interface WorkspaceScope extends WorkspacePlugins {
  key: string;
  selection: string;
  target: PluginRunnerTarget | null;
  cwd: string;
  callable: boolean;
  signal: AbortSignal;
}

export const WorkspaceContext = createContext<WorkspaceScope | null>(null);
let nextSnapshot = 0;

/** A runner heartbeat must not remount a panel. Changing any authority or target must. */
export function useWebWorkspace(principal: AuthPrincipal | null, input: Selection) {
  const registry = useContext(WorkspacePluginsContext);
  // A runner listing can outlive authentication. Even UI-only panels get a
  // workspace only after /auth/me confirms a signed-in principal.
  const plugins = principal?.id && principal.id !== 'anonymous' ? registry : null;
  const selection =
    plugins && JSON.stringify([plugins.revision, principal?.id, principal?.roles, input]);
  const { runnerId, generation, available, rpc, kind, id, cwd, profile, environmentProfile } =
    input;
  const [current, setCurrent] = useState<WorkspaceScope | null>(null);
  useLayoutEffect(() => {
    if (!plugins || !selection) {
      setCurrent(null);
      return;
    }
    let target: PluginRunnerTarget | null = null;
    if (available && runnerId && generation && id && kind !== 'pending') {
      target =
        kind === 'saved'
          ? { kind, runnerId, generation, conversationId: id }
          : { kind, runnerId, generation, draftId: id, cwd, profile, environmentProfile };
    }
    const callable = rpc && !!target;
    const controller = new AbortController();
    setCurrent({
      ...plugins,
      panels: plugins.panels.filter((panel) => !panel.requiresRunner || callable),
      key: `workspace-${++nextSnapshot}`,
      selection,
      target,
      cwd,
      callable,
      signal: controller.signal,
    });
    return () => controller.abort();
  }, [
    selection,
    plugins,
    runnerId,
    generation,
    available,
    rpc,
    kind,
    id,
    cwd,
    profile,
    environmentProfile,
  ]);

  // Don't render a previous chat's component even for one commit before layout effects.
  return current?.selection === selection ? current : null;
}

export function usePluginWorkspace(plugin: WebPluginManifest) {
  const scope = useContext(WorkspaceContext);
  return useMemo<PluginWorkspace | null>(() => {
    if (!scope?.target || !scope.installed(plugin)) return null;
    const { target, cwd, key, signal } = scope;
    const runner =
      plugin.runnerRpc && scope.callable
        ? apiService.pluginRunner(plugin, target, signal)
        : undefined;
    return Object.freeze({
      key,
      cwd,
      runnerId: target.runnerId,
      conversationId: target.kind === 'saved' ? target.conversationId : null,
      runner,
      service:
        runner && plugin.service
          ? apiService.pluginWorkspaceService(plugin, target, signal)
          : undefined,
    });
  }, [scope, plugin]);
}
