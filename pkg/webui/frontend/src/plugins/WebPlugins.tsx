import React, { createContext, useContext, useEffect, useRef, useState } from 'react';
import apiService from '../services/api';
import { isSafeMode, setPluginThemes } from '../theme';
import { showToast } from '../utils';
import type { SlotName, WebPluginSlots } from './api';
import { loadPlugins, pluginRevision, type Replacements } from './loader';
import { PluginDictation } from './voice';

const Slots = createContext<Replacements>({});
const NativeControls = createContext<React.ReactNode>(null);

// A stable component type keeps focus, open menus and other native state across renders.
function BuiltIn() {
  return useContext(NativeControls);
}

function reportFailure(name: string) {
  showToast(`Web plugin “${name}” failed. Using built-in controls.`, 'error');
}

class PluginBoundary extends React.Component<{
  plugin: string;
  children: React.ReactNode;
}> {
  state = { failed: false };

  static getDerivedStateFromError() {
    return { failed: true };
  }

  componentDidCatch(error: Error) {
    console.error(`Web plugin ${this.props.plugin} failed to render`, error);
    reportFailure(this.props.plugin);
  }

  render() {
    return this.state.failed ? <BuiltIn /> : this.props.children;
  }
}

export function useHasWebSlot(name: SlotName) {
  return Boolean(useContext(Slots)[name]);
}

export function WebSlot<K extends SlotName>({
  name,
  children,
  data,
  actions,
}: { name: K; children: React.ReactNode } & WebPluginSlots[K]) {
  const replacement = useContext(Slots)[name];
  if (!replacement) return children;
  const { component: Component, plugin } = replacement;
  return (
    <NativeControls.Provider value={children}>
      <PluginBoundary plugin={plugin}>
        <React.Suspense fallback={<BuiltIn />}>
          <Component BuiltIn={BuiltIn} data={data} actions={actions} />
        </React.Suspense>
      </PluginBoundary>
    </NativeControls.Provider>
  );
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
      setSlots(result.slots);
      result.failed.forEach(reportFailure);
    });
    const check = async () => {
      if (checking || document.hidden) return;
      checking = true;
      try {
        const revision = (await initial)?.revision;
        const latest = await apiService.getWebPlugins();
        if (active) setChanged(pluginRevision(latest) !== revision);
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
      {children}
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
