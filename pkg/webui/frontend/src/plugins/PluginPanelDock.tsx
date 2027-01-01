import { createRef, Suspense, useCallback, useLayoutEffect, useMemo, useState } from 'react';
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
  // Each opening owns a fresh ref. Never reconnect a callback from an earlier opening.
  const insert = useMemo(
    () => (visible ? createRef<WorkspacePanelProps['insertText']>() : null),
    [visible]
  );
  useLayoutEffect(() => {
    if (!insert) return;
    if (panel.keepMounted) setOpened(true);
    insert.current = insertText;
    return () => {
      insert.current = null;
    };
  }, [insert, insertText, panel.keepMounted]);
  const insertIfCurrent = useCallback((text: string) => insert?.current?.(text) ?? false, [insert]);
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
        runnerBound={panel.runnerBound}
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
