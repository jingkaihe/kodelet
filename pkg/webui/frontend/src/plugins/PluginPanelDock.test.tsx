import { render } from '@testing-library/react';
import { StrictMode } from 'react';
import { expect, it, vi } from 'vitest';
import type { WorkspacePanelProps } from './api';
import { PluginPanelDock } from './PluginPanelDock';
import type { RegisteredPanel } from './workspace';

it.each([
  true,
  false,
])('expires insertion handles on hide, including after reopen (keepMounted: %s)', (keepMounted) => {
  let insert: WorkspacePanelProps['insertText'] = () => false;
  const panel: RegisteredPanel = {
    plugin: 'example',
    runnerBound: true,
    id: 'files',
    view: 'plugin:example:files',
    title: 'Files',
    icon: 'folder',
    keepMounted,
    component: ({ insertText }) => {
      insert = insertText;
      return null;
    },
  };
  const editor = vi.fn(() => true);
  const dock = (visible: boolean) => (
    <StrictMode>
      <PluginPanelDock panel={panel} visible={visible} insertText={editor} />
    </StrictMode>
  );
  const view = render(dock(true));
  const first = insert;
  expect(first('first')).toBe(true);
  view.rerender(dock(false));
  const hidden = insert;
  expect(first('hidden')).toBe(false);
  view.rerender(dock(true));
  expect(first('stale')).toBe(false);
  expect(hidden('also stale')).toBe(false);
  expect(insert('current')).toBe(true);
  view.unmount();
  expect(insert('unmounted')).toBe(false);
  expect(editor.mock.calls).toEqual([['first'], ['current']]);
});
