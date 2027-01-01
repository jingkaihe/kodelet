import type { PluginRunnerTarget, WebPluginManifest } from 'kodelet/web';
import { Folder } from 'lucide-react';
import { createContext, useContext, useLayoutEffect, useMemo, useState } from 'react';
import { PANEL_ICONS } from '../components/panels/panelIcons';
import apiService from '../services/api';
import type { AuthPrincipal, Runner } from '../types';
import { isRunnerAvailable } from '../utils';
import type { PluginWorkspace, WorkspacePanel } from './api';

export type PluginView = `plugin:${string}:${string}`;
export interface RegisteredPanel extends WorkspacePanel {
  plugin: string;
  runnerBound: boolean;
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
    plugin: manifest.name,
    runnerBound: !!manifest.runnerRpc,
    view: `plugin:${manifest.name}:${panel.id}`,
  });
}

export interface WorkspacePlugins {
  panels: RegisteredPanel[];
  versions: Map<string, string>;
  revision: string;
}

export const WorkspacePluginsContext = createContext<WorkspacePlugins | null>(null);

interface Selection {
  runner?: Runner;
  id: string;
  kind: 'saved' | 'draft' | 'pending';
  cwd: string;
  profile: string;
  environmentProfile: string;
  principal: AuthPrincipal | null;
}

interface WorkspaceScope {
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
export function useWebWorkspace({
  runner,
  id,
  kind,
  cwd,
  profile,
  environmentProfile,
  principal,
}: Selection) {
  const registry = useContext(WorkspacePluginsContext);
  // A runner listing can outlive authentication. Even UI-only panels get a
  // workspace only after /auth/me confirms a signed-in principal.
  const plugins = principal?.id && principal.id !== 'anonymous' ? registry : null;
  const runnerId = runner?.id;
  const generation = runner?.generation;
  const available =
    isRunnerAvailable(runner) && (runner?.workspace.path === cwd || !!runner?.workspaceCwd);
  const callable = !!(
    available &&
    runner?.workspaceRpc &&
    principal?.roles.some((role) => role === 'terminal' || role === 'admin')
  );
  const selection = JSON.stringify([
    plugins?.revision,
    principal?.id,
    principal?.roles,
    kind,
    id,
    runnerId,
    generation,
    cwd,
    profile,
    environmentProfile,
    available,
    callable,
  ]);
  const target = useMemo<PluginRunnerTarget | null>(() => {
    if (!available || !runnerId || !generation || !id || kind === 'pending') return null;
    return kind === 'saved'
      ? { kind, runnerId, generation, conversationId: id }
      : { kind, runnerId, generation, draftId: id, cwd, profile, environmentProfile };
  }, [available, runnerId, generation, id, kind, cwd, profile, environmentProfile]);
  const [current, setCurrent] = useState<WorkspaceScope | null>(null);
  useLayoutEffect(() => {
    if (!plugins) {
      setCurrent(null);
      return;
    }
    const controller = new AbortController();
    setCurrent({
      key: `workspace-${++nextSnapshot}`,
      selection,
      target,
      cwd,
      callable: callable && !!target,
      signal: controller.signal,
    });
    return () => controller.abort();
  }, [selection, plugins, target, cwd, callable]);

  // Don't render a previous chat's component even for one commit before layout effects.
  const scope = plugins && current?.selection === selection ? current : null;
  const pluginPanels =
    scope && plugins
      ? plugins.panels.filter((panel) => !panel.requiresRunner || scope.callable)
      : [];
  return { scope, pluginPanels };
}

export function usePluginWorkspace(plugin: WebPluginManifest) {
  const scope = useContext(WorkspaceContext);
  const plugins = useContext(WorkspacePluginsContext);
  return useMemo<PluginWorkspace | null>(() => {
    if (!scope?.target || plugins?.versions.get(plugin.name) !== plugin.digest) return null;
    const { target, cwd, key, signal } = scope;
    return Object.freeze({
      key,
      cwd,
      runnerId: target.runnerId,
      conversationId: target.kind === 'saved' ? target.conversationId : null,
      runner:
        plugin.runnerRpc && scope.callable
          ? apiService.pluginRunner(plugin, target, signal)
          : undefined,
    });
  }, [scope, plugins, plugin]);
}
