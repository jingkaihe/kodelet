import { fireEvent, render, renderHook, screen } from '@testing-library/react';
import { type PropsWithChildren, StrictMode } from 'react';
import { afterEach, expect, it, vi } from 'vitest';
import apiService from '../services/api';
import type { AuthPrincipal } from '../types';
import type { WebPlugin } from './api';
import * as loader from './loader';
import { PluginPanelDock } from './PluginPanelDock';
import { WebPlugins, WebSlot } from './WebPlugins';
import {
  registerPanel,
  useWebWorkspace,
  WorkspaceContext,
  type WorkspacePlugins,
  WorkspacePluginsContext,
} from './workspace';

const principal = { id: 'person', roles: ['terminal'] };
const plugins: WorkspacePlugins = {
  panels: [],
  versions: new Map([['example', 'v1']]),
  revision: 'v1',
};
registerPanel({ name: 'example', apiVersion: 1, digest: 'v1' }, plugins.panels, {
  id: 'local',
  title: 'Local',
  icon: 'note',
  component: () => null,
});

function useSelection(user: AuthPrincipal | null, id = 'saved') {
  return useWebWorkspace({
    runner: {
      id: 'runner',
      host: { instanceId: 'host', hostname: 'worker', os: 'linux', arch: 'arm64' },
      workspace: { path: '/work', name: 'work' },
      manifestChanged: false,
      status: 'idle',
      connected: true,
      generation: 1,
      workspaceRpc: true,
    },
    id,
    kind: 'saved',
    cwd: '/work',
    profile: '',
    environmentProfile: '',
    principal: user,
  });
}

it.each([
  null,
  { id: 'anonymous', roles: ['admin'] },
])('withholds workspace metadata and UI-only panels without a signed-in principal (%j)', (signedOut) => {
  const { result, rerender } = renderHook(useSelection, {
    initialProps: signedOut as AuthPrincipal | null,
    wrapper: ({ children }: PropsWithChildren) => (
      <WorkspacePluginsContext.Provider value={plugins}>
        {children}
      </WorkspacePluginsContext.Provider>
    ),
  });
  expect(result.current.scope).toBeNull();
  expect(result.current.pluginPanels).toEqual([]);

  rerender(principal);
  const live = result.current.scope;
  expect(live?.target).toMatchObject({ conversationId: 'saved' });
  expect(result.current.pluginPanels).toHaveLength(1);

  rerender(signedOut);
  expect(live?.signal.aborted).toBe(true);
  expect(result.current.scope).toBeNull();
  expect(result.current.pluginPanels).toEqual([]);

  rerender(principal);
  expect(result.current.scope?.signal.aborted).toBe(false);
  expect(result.current.scope?.key).not.toBe(live?.key);
});

afterEach(() => {
  vi.restoreAllMocks();
  delete window.kodeletWebPlugins;
  document.querySelector('.kodelet-toasts')?.remove();
});

function mount(activations: Record<string, WebPlugin>) {
  const manifests = Object.keys(activations).map((name) => ({
    name,
    apiVersion: 1,
    digest: 'a'.repeat(64),
    runnerRpc: name === 'runner',
  }));
  vi.spyOn(apiService, 'getWebPlugins').mockResolvedValue(manifests);
  const load = loader.loadPlugins;
  vi.spyOn(loader, 'loadPlugins').mockImplementation((list) =>
    load(list, async (url) => ({ default: activations[url.split('/')[3]] }))
  );
  function Host({ user, id }: { user: AuthPrincipal | null; id: string }) {
    const { scope, pluginPanels } = useSelection(user, id);
    return (
      <WorkspaceContext.Provider value={scope}>
        <textarea aria-label="Composer" />
        <WebSlot
          name="message.footer"
          data={{ conversationId: id, role: 'assistant', text: 'Hello', streaming: false }}
          actions={{ copy: vi.fn() }}
        >
          <input aria-label="Native control" />
        </WebSlot>
        {pluginPanels.map((panel) => (
          <PluginPanelDock panel={panel} key={panel.view} insertText={() => true} visible />
        ))}
      </WorkspaceContext.Provider>
    );
  }
  const page = (id: string, user: AuthPrincipal | null) => (
    <StrictMode>
      <WebPlugins>
        <Host id={id} user={user} />
      </WebPlugins>
    </StrictMode>
  );
  const view = render(page('first', principal));
  return (id: string, user: AuthPrincipal | null = principal) => view.rerender(page(id, user));
}

it('clears completed runner results without resetting the inner slot or native focus', async () => {
  const call = vi.fn().mockResolvedValue('private preview');
  vi.spyOn(apiService, 'pluginRunner').mockReturnValue({ call });
  const select = mount({
    ordinary: ({ React, replace }) => {
      replace('message.footer', function Ordinary({ BuiltIn }) {
        const [count, setCount] = React.useState(0);
        return (
          <>
            <BuiltIn />
            <button type="button" onClick={() => setCount(count + 1)}>
              Count {count}
            </button>
          </>
        );
      });
    },
    runner: ({ React, replace, useWorkspace }) => {
      if (!useWorkspace) throw new Error('Missing workspace hook');
      replace('message.footer', function Preview({ BuiltIn }) {
        const workspace = useWorkspace();
        const [preview, setPreview] = React.useState('');
        return (
          <section aria-label="Runner wrapper">
            <BuiltIn />
            <button
              type="button"
              disabled={!workspace?.runner}
              onClick={async () => setPreview(String(await workspace?.runner?.call('preview', {})))}
            >
              Read {workspace?.conversationId}
            </button>
            <output>{preview}</output>
          </section>
        );
      });
    },
  });

  fireEvent.click(await screen.findByText('Count 0'));
  fireEvent.click(screen.getByText('Read first'));
  await screen.findByText('private preview');
  const input = screen.getByLabelText('Native control');
  input.focus();
  select('first');
  expect(screen.getByText('private preview')).toBeVisible();

  select('second');
  expect(screen.queryByText('private preview')).toBeNull();
  expect(screen.getByText('Count 1')).toBeVisible();
  expect(screen.getByLabelText('Native control')).toBe(input);
  expect(input).toHaveFocus();
  expect(screen.getByLabelText('Runner wrapper')).toContainElement(input);

  fireEvent.click(screen.getByText('Read second'));
  await screen.findByText('private preview');
  const other = { ...principal, id: 'other' };
  select('second', other);
  expect(screen.queryByText('private preview')).toBeNull();
  expect(input).toHaveFocus();

  fireEvent.click(screen.getByText('Read second'));
  await screen.findByText('private preview');
  select('second', { ...other, roles: ['user'] });
  expect(screen.queryByText('private preview')).toBeNull();
  expect(screen.getByText('Read second')).toBeDisabled();
  expect(screen.getByText('Count 1')).toBeVisible();
  expect(input).toHaveFocus();
  select('second', null);
  expect(screen.queryByLabelText('Runner wrapper')).toBeNull();
  expect(screen.getByText('Count 1')).toBeVisible();
  expect(input).toHaveFocus();
});

it('retires replaced runner slots without stealing composer focus or reviving their results', async () => {
  const select = mount({
    runner: ({ React, replace }) => {
      replace('message.footer', function Wrapper({ BuiltIn }) {
        const [shown, setShown] = React.useState(false);
        return (
          <>
            <button type="button" onClick={() => setShown(true)}>
              Show native
            </button>
            {shown && <BuiltIn />}
          </>
        );
      });
    },
  });
  const show = await screen.findByText('Show native');
  expect(screen.queryByLabelText('Native control')).toBeNull();
  fireEvent.click(show);
  expect(screen.getByLabelText('Native control')).toBeVisible();
  const composer = screen.getByLabelText('Composer');
  composer.focus();
  select('next');
  expect(screen.queryByLabelText('Native control')).toBeNull();
  expect(composer).toHaveFocus();
  vi.mocked(apiService.getWebPlugins).mockResolvedValue([
    { name: 'runner', apiVersion: 1, digest: 'b'.repeat(64), runnerRpc: true },
  ]);
  fireEvent.focus(window);
  await screen.findByText('Reload');
  expect(screen.queryByText('Show native')).toBeNull();
  expect(screen.getByLabelText('Native control')).toBeVisible();
  expect(composer).toHaveFocus();
});

it('reports runner-bound render failures without sending private data from panels or slots', async () => {
  vi.spyOn(console, 'error').mockImplementation(() => {});
  const report = vi.spyOn(apiService, 'reportWebPluginError').mockResolvedValue();
  mount({
    runner: ({ registerWorkspacePanel, replace }) => {
      replace('message.footer', () => {
        throw new Error('secret preview');
      });
      registerWorkspacePanel?.({
        id: 'local',
        title: 'Local',
        icon: 'folder',
        component: () => {
          throw new Error('private filename');
        },
      });
    },
    ordinary: ({ registerWorkspacePanel }) => {
      registerWorkspacePanel?.({
        id: 'plain',
        title: 'Plain',
        icon: 'note',
        component: () => {
          throw new Error('ordinary diagnostic');
        },
      });
    },
  });
  await screen.findByText('Could not display Local.');
  expect(screen.getByLabelText('Native control')).toBeVisible();
  const reports = report.mock.calls.filter(([name]) => name === 'runner');
  expect(reports.length).toBeGreaterThanOrEqual(2);
  for (const [, , message] of reports)
    expect(message).toBe('Runner-bound web plugin failed to render.');
  expect(window.kodeletWebPlugins?.find(({ name }) => name === 'runner')?.error).toBe(
    'Runner-bound web plugin failed to render.'
  );
  expect(report).toHaveBeenCalledWith(
    'ordinary',
    expect.any(String),
    expect.stringContaining('ordinary diagnostic')
  );
});
