import { Suspense, useCallback, useLayoutEffect, useRef, useState } from 'react';
import type { WorkspacePanelProps } from './api';
import { PluginBoundary } from './WebPlugins';
import type { RegisteredPanel } from './workspace';

/** A separate dock per open view preserves component and scroll state without
 * keeping the terminal, browser or sandboxed project panels alive. */
export function PluginPanelDock({
  panel,
  visible,
  insertText,
}: WorkspacePanelProps & { panel: RegisteredPanel }) {
  const [opened, setOpened] = useState(false);
  const insert = useRef<WorkspacePanelProps['insertText'] | null>(null);
  useLayoutEffect(() => {
    if (!visible) return;
    if (panel.keepMounted) setOpened(true);
    insert.current = insertText;
    return () => {
      insert.current = null;
    };
  }, [visible, insertText, panel.keepMounted]);
  const insertIfCurrent = useCallback((text: string) => insert.current?.(text) ?? false, []);
  if (!visible && (!panel.keepMounted || !opened)) return null;
  const Component = panel.component;
  return (
    <section
      className="workspace-tools-dock is-plugin-panel"
      aria-label={panel.title}
      data-testid={visible ? 'workspace-tools-dock' : undefined}
      data-web-plugin-panel={panel.view}
      hidden={!visible}
      inert={!visible}
    >
      <PluginBoundary
        plugin={panel.plugin}
        fallback={
          <output className="workspace-modal-placeholder">Could not display {panel.title}.</output>
        }
      >
        <Suspense
          fallback={<output className="workspace-modal-placeholder">Loading {panel.title}…</output>}
        >
          <Component visible={visible} insertText={insertIfCurrent} />
        </Suspense>
      </PluginBoundary>
    </section>
  );
}
