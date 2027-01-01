import React, { createContext, useContext, useEffect, useRef, useState } from 'react';
import { createPortal } from 'react-dom';
import apiService from '../services/api';
import { isSafeMode, setPluginThemes } from '../theme';
import { showToast } from '../utils';
import type { SlotName, WebPluginSlots } from './api';
import {
  describeError,
  loadPlugins,
  type PluginStatus,
  pluginRevision,
  type Replacements,
  type WebPluginManifest,
} from './loader';
import { PluginDictation } from './voice';
import {
  WorkspaceContext,
  type WorkspacePlugins,
  WorkspacePluginsContext,
  workspacePlugins,
} from './workspace';

const Slots = createContext<Replacements>({});
const NativeControls = createContext<React.ReactNode>(null);

// A stable component type keeps focus, open menus and other native state across renders.
function BuiltIn() {
  return useContext(NativeControls);
}

function reportFailure({ name, digest }: PluginStatus, error: string) {
  showToast(`Web plugin “${name}” failed. Using built-in controls.`, 'error');
  // The console has the reason already. This also shows it to administrators.
  void apiService.reportWebPluginError(name, digest, error).catch(() => {});
}

export class PluginBoundary extends React.Component<{
  plugin: WebPluginManifest;
  children: React.ReactNode;
  fallback?: React.ReactNode;
  loading?: React.ReactNode;
}> {
  state = { failed: false };

  static getDerivedStateFromError() {
    return { failed: true };
  }

  componentDidCatch(error: Error) {
    const { name, runnerRpc } = this.props.plugin;
    // Render exceptions can include the runner's response. Never send them
    // to administrators or keep them in the page's plugin status.
    const message = runnerRpc ? 'Runner-bound web plugin failed to render.' : describeError(error);
    console.error(`Web plugin ${name} failed to render`, runnerRpc ? message : error);
    const status = window.kodeletWebPlugins?.find((status) => status.name === name);
    if (!status) return;
    status.error ??= message;
    reportFailure(status, message);
  }

  render() {
    const { children, fallback = <BuiltIn />, loading = fallback } = this.props;
    if (this.state.failed) return fallback;
    return <React.Suspense fallback={loading}>{children}</React.Suspense>;
  }
}

export function useHasWebSlot(name: SlotName) {
  return Boolean(useContext(Slots)[name]);
}

// Reset only the runner wrapper on snapshot changes. Its BuiltIn may itself
// contain stateful ordinary plugins; keep that subtree outside the keyed
// boundary and move its stable portal to wherever the wrapper renders BuiltIn.
function RunnerSlot({
  plugin,
  controls,
  children,
}: {
  plugin: WebPluginManifest;
  controls: React.ReactNode;
  children: React.ReactNode;
}) {
  const scope = useContext(WorkspaceContext);
  const [root] = useState(() => {
    const element = document.createElement('div');
    element.style.display = 'contents';
    return element;
  });
  const [attached, setAttached] = useState(false);
  const focus = useRef<HTMLElement | null>(null);
  const attach = React.useCallback(
    (host: HTMLDivElement | null) => {
      if (!host) {
        const active = document.activeElement;
        focus.current = active instanceof HTMLElement && root.contains(active) ? active : null;
        root.remove();
      } else {
        host.append(root);
        // Restore focus only for a moved control, never over the composer or another new target.
        if (document.activeElement === document.body && focus.current?.isConnected) {
          focus.current.focus({ preventScroll: true });
        }
        focus.current = null;
      }
      setAttached(!!host);
    },
    [root]
  );

  return (
    <>
      <NativeControls.Provider value={<div ref={attach} style={{ display: 'contents' }} />}>
        {scope?.installed(plugin) ? (
          <React.Fragment key={scope.key}>{children}</React.Fragment>
        ) : (
          <BuiltIn />
        )}
      </NativeControls.Provider>
      {attached && createPortal(controls, root)}
    </>
  );
}

export function WebSlot<K extends SlotName>({
  name,
  children,
  data,
  actions,
}: { name: K; children: React.ReactNode } & WebPluginSlots[K]) {
  const replacements = useContext(Slots)[name] ?? [];
  let content = children;
  // To each plugin, the built-in control is whatever the plugins before it made of it.
  for (const { component: Component, plugin } of replacements) {
    const wrapper = (
      <PluginBoundary plugin={plugin}>
        <Component BuiltIn={BuiltIn} data={data} actions={actions} />
      </PluginBoundary>
    );
    content = plugin.runnerRpc ? (
      <RunnerSlot plugin={plugin} controls={content}>
        {wrapper}
      </RunnerSlot>
    ) : (
      <NativeControls.Provider value={content}>{wrapper}</NativeControls.Provider>
    );
  }
  return content;
}

async function startPlugins() {
  try {
    return await loadPlugins(await apiService.getWebPlugins());
  } catch (error) {
    console.error('Failed to list web plugins', error);
  }
}

export function WebPlugins({ children }: { children: React.ReactNode }) {
  // Latch safe mode before the router can change the query string.
  const [safeMode] = useState(isSafeMode);
  const [slots, setSlots] = useState<Replacements>({});
  const [workspace, setWorkspace] = useState<WorkspacePlugins | null>(null);
  const [styles, setStyles] = useState<{ plugin: string; css: string }[]>([]);
  const [changed, setChanged] = useState(false);
  const [dismissed, setDismissed] = useState(false);
  const startup = useRef<ReturnType<typeof startPlugins> | null>(null);

  useEffect(() => {
    if (safeMode) return;
    let active = true;
    let removeThemes: (() => void) | undefined;
    let checking = false;
    // A StrictMode effect replay must not activate page code twice.
    startup.current ??= startPlugins();
    const initial = startup.current;
    initial.then((result) => {
      if (!active || !result) return;
      removeThemes = setPluginThemes(result.themes);
      window.kodeletWebPlugins = result.statuses;
      setStyles(result.styles);
      setSlots(result.slots);
      if (result.statuses.length) {
        const activated = result.statuses.filter(({ error }) => !error);
        setWorkspace(workspacePlugins(result.revision, activated, result.panels));
      }
      for (const status of result.statuses) if (status.error) reportFailure(status, status.error);
    });
    const check = async () => {
      if (checking || document.hidden) return;
      checking = true;
      try {
        const loaded = await initial;
        const latest = await apiService.getWebPlugins();
        if (!active || !loaded) return;
        const revision = pluginRevision(latest);
        setChanged(revision !== loaded.revision);
        // Removing an installation retires live handles now, even before page reload.
        setWorkspace((current) => {
          if (!current || current.revision === revision) return current;
          return workspacePlugins(revision, latest, loaded.panels);
        });
      } catch {
        // The daemon may be restarting. Keep the running page intact and retry later.
      } finally {
        checking = false;
      }
    };
    const timer = window.setInterval(check, 30_000);
    window.addEventListener('focus', check);
    return () => {
      active = false;
      removeThemes?.();
      window.clearInterval(timer);
      window.removeEventListener('focus', check);
    };
  }, [safeMode]);

  return (
    <Slots.Provider value={slots}>
      {styles.map(({ plugin, css }) => (
        <style key={plugin} data-web-plugin={plugin}>
          {css}
        </style>
      ))}
      <WorkspacePluginsContext.Provider value={workspace}>
        {children}
      </WorkspacePluginsContext.Provider>
      <PluginDictation />
      {!dismissed && (changed || safeMode) ? (
        <output className="web-plugin-notice">
          {safeMode ? 'Safe mode: web plugins are off.' : 'Web plugins changed.'}
          {changed ? (
            <button
              className="panel-action-button"
              type="button"
              onClick={() => window.location.reload()}
            >
              Reload
            </button>
          ) : null}
          <button className="panel-action-button" type="button" onClick={() => setDismissed(true)}>
            Dismiss
          </button>
        </output>
      ) : null}
    </Slots.Provider>
  );
}
