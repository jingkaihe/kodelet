import './ChatPage.testSupport';
import { act, fireEvent, screen, waitFor, within } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { DaemonAPI } from 'kodelet/web';
import { StrictMode, useState } from 'react';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import type { PluginWorkspace, WebPlugin, WorkspacePanelProps } from '../plugins/api';
import * as loader from '../plugins/loader';
import { WebPlugins } from '../plugins/WebPlugins';
import type { AuthPrincipal } from '../types';
import {
  ChatPage,
  captureSubmittedStreams,
  createDeferred,
  flushAsyncUpdates,
  makeConversation,
  makeRunner,
  mockGetAuthPrincipal,
  mockGetConversation,
  mockGetRunners,
  mockGetWebPlugins,
  mockPluginRunner,
  mockReportWebPluginError,
  mockStreamChat,
  renderChatWithRunner,
  sendChatMessage,
  setRouteParams,
  setupChatPageTests,
} from './ChatPage.testSupport';

const principal = { id: 'person', roles: ['terminal'] };
const runner = makeRunner({
  workspaceRpc: true,
  workspaceTerminal: true,
  workspaceGitDiff: true,
  workspaceBrowser: true,
});
const manifest = { name: 'runner', apiVersion: 1, digest: 'a'.repeat(64), runnerRpc: true };
const loadPlugins = loader.loadPlugins;

async function openChat(plugins: Record<string, WebPlugin>) {
  mockGetWebPlugins.mockResolvedValue(
    Object.keys(plugins).map((name) => ({ ...manifest, name, runnerRpc: name === 'runner' }))
  );
  vi.spyOn(loader, 'loadPlugins').mockImplementation((list) =>
    loadPlugins(list, async (url) => ({ default: plugins[url.split('/')[3]] }))
  );
  const page = () => (
    <StrictMode>
      <WebPlugins>
        <ChatPage />
      </WebPlugins>
    </StrictMode>
  );
  const view = await renderChatWithRunner(page());
  return {
    unmount: view.unmount,
    navigate(id: string) {
      setRouteParams({ id });
      view.rerender(page());
    },
  };
}

async function openPanels() {
  let snapshot: PluginWorkspace | null = null;
  const insert: Record<'Files' | 'Local', WorkspacePanelProps['insertText']> = {
    Files: () => false,
    Local: () => false,
  };
  const chat = await openChat({
    runner({ registerWorkspacePanel: register, useWorkspace, replace }) {
      if (!register || !useWorkspace) throw new Error('No panel host');
      replace('composer.footer', function Footer({ BuiltIn }) {
        const workspace = useWorkspace();
        return (
          <>
            <span data-testid="slot-key">{workspace?.key}</span>
            <BuiltIn />
          </>
        );
      });
      register({
        id: 'files',
        title: 'Files',
        icon: 'folder',
        requiresRunner: true,
        keepMounted: true,
        component: function Files({ visible, insertText }) {
          snapshot = useWorkspace();
          insert.Files = insertText;
          const [count, setCount] = useState(0);
          const add = () => {
            setCount(count + 1);
            insertText('src/literal.ts');
          };
          return (
            <button type="button" data-testid="file" data-visible={visible} onClick={add}>
              Insert {count}
            </button>
          );
        },
      });
      register({
        id: 'local',
        title: 'Local',
        icon: 'note',
        component: ({ insertText }) => {
          insert.Local = insertText;
          return <input aria-label="Local state" />;
        },
      });
    },
  });
  return { ...chat, snapshot: () => snapshot, insert };
}

async function refreshPrincipal(user: AuthPrincipal | null) {
  mockGetAuthPrincipal.mockResolvedValue(user);
  fireEvent.focus(window);
  await flushAsyncUpdates();
}

const expectStale = (workspace: PluginWorkspace | null) =>
  expect(workspace?.runner?.call('files.read', {})).rejects.toMatchObject({ code: 'stale_target' });

describe('workspace plugins in chat', () => {
  setupChatPageTests();
  beforeEach(() => {
    mockGetRunners.mockResolvedValue({ runners: [runner] });
    mockGetAuthPrincipal.mockResolvedValue(principal);
    mockGetConversation.mockImplementation(async (id: string) =>
      makeConversation(id, { runnerId: runner.id, runner, cwd: runner.workspace.path })
    );
    mockReportWebPluginError.mockResolvedValue(undefined);
    const transport = new DaemonAPI();
    mockPluginRunner.mockImplementation(transport.pluginRunner.bind(transport));
  });
  afterEach(() => {
    vi.restoreAllMocks();
    delete window.kodeletWebPlugins;
  });

  it('opens from the keyboard after built-ins, preserves only opted-in views and inserts literally', async () => {
    const user = userEvent.setup();
    const chat = await openPanels();
    const rail = within(screen.getByTestId('workspace-tools-rail'));
    const files = await rail.findByRole('button', { name: 'Show Files' });
    expect(rail.getAllByRole('button').map((b) => b.title)).toEqual([
      '',
      'Terminal',
      'Changes',
      'Browser',
      'Files',
      'Local',
    ]);
    expect(screen.queryByTestId('file')).toBeNull();
    const editor = screen.getByTestId('composer-textarea') as HTMLTextAreaElement;
    fireEvent.change(editor, { target: { value: 'Check NAME today' } });
    editor.setSelectionRange(6, 10);
    files.focus();
    await user.keyboard('{Enter}');
    expect(files).toHaveAttribute('aria-pressed', 'true');
    expect(chat.snapshot()?.conversationId).toBeNull();
    expect(chat.snapshot()?.runnerId).toBe(runner.id);
    expect(chat.snapshot()?.key).toBe(screen.getByTestId('slot-key').textContent);
    expect(mockPluginRunner).toHaveBeenCalledWith(
      manifest,
      expect.objectContaining({
        kind: 'draft',
        draftId: expect.any(String),
        generation: 1,
        runnerId: runner.id,
        cwd: runner.workspace.path,
      }),
      expect.any(AbortSignal)
    );
    const file = screen.getByTestId('file');
    fireEvent.click(file);
    expect(editor).toHaveValue('Check src/literal.ts today');
    expect(editor.selectionStart).toBe(20);
    expect(mockStreamChat).not.toHaveBeenCalled();
    fireEvent.click(rail.getByRole('button', { name: 'Show Local' }));
    expect(file).toHaveAttribute('data-visible', 'false');
    expect(file.closest('section')).toHaveAttribute('inert');
    expect(file).not.toBeVisible();
    expect(chat.insert.Files('hidden')).toBe(false);
    fireEvent.change(screen.getByLabelText('Local state'), { target: { value: 'temporary' } });
    fireEvent.click(rail.getByRole('button', { name: 'Hide workspace panel' }));
    expect(screen.queryByLabelText('Local state')).toBeNull();
    expect(file).not.toBeVisible();
    fireEvent.click(files);
    expect(file).toBeVisible();
    expect(file).toHaveTextContent('Insert 1');
  });

  it.each([
    'Files',
    'Local',
  ] as const)('expires %s insertion handles even after reopening', async (title) => {
    const { insert, unmount } = await openPanels();
    const button = screen.getByRole('button', { name: `Show ${title}` });
    fireEvent.click(button);
    const first = insert[title];
    act(() => {
      expect(first('first')).toBe(true);
    });
    fireEvent.click(screen.getByRole('button', { name: 'Hide workspace panel' }));
    const hidden = insert[title];
    expect(first('hidden')).toBe(false);
    expect(hidden('hidden')).toBe(false);
    fireEvent.click(button);
    expect(first('stale')).toBe(false);
    expect(hidden('also stale')).toBe(false);
    act(() => {
      expect(insert[title]('current')).toBe(true);
    });
    expect(screen.getByTestId('composer-textarea')).toHaveValue('firstcurrent');
    unmount();
    expect(insert[title]('unmounted')).toBe(false);
  });

  it('retires draft handles and pending calls on navigation and on a plugin revision change', async () => {
    const chat = await openPanels();
    fireEvent.click(await screen.findByRole('button', { name: 'Show Files' }));
    const before = chat.snapshot();
    const insert = chat.insert.Files;
    const response = createDeferred<Response>();
    const fetch = vi.spyOn(globalThis, 'fetch').mockReturnValue(response.promise);
    const pending = before?.runner?.call('files.read', { path: 'x' });
    chat.navigate('other');
    await waitFor(() => expect(chat.snapshot()?.conversationId).toBe('other'));
    expect(chat.snapshot()?.key).not.toBe(before?.key);
    expect(insert('stale')).toBe(false);
    expect(fetch.mock.calls[0][1]?.signal?.aborted).toBe(true);
    response.resolve(Response.json({ result: 'late' }));
    await expect(pending).rejects.toMatchObject({ code: 'stale_target' });
    await expectStale(before);
    expect(fetch).toHaveBeenCalledTimes(1);
    const saved = chat.snapshot();
    mockGetWebPlugins.mockResolvedValue([]);
    fireEvent.focus(window);
    await waitFor(() => expect(screen.queryByTestId('file')).toBeNull());
    await expectStale(saved);
    expect(screen.queryByRole('button', { name: 'Show Files' })).toBeNull();
  });

  it('retires client access on permission loss without hiding local views', async () => {
    mockGetAuthPrincipal.mockResolvedValue({ ...principal, roles: ['admin'] });
    const chat = await openPanels();
    fireEvent.click(await screen.findByRole('button', { name: 'Show Files' }));
    const before = chat.snapshot();
    await refreshPrincipal({ ...principal, roles: ['user'] });
    expect(screen.queryByRole('button', { name: 'Show Files' })).toBeNull();
    await expectStale(before);
    fireEvent.click(screen.getByRole('button', { name: 'Show Local' }));
    expect(screen.getByLabelText('Local state')).toBeVisible();
  });

  it('rebinds to the confirmed saved workspace before the first turn finishes', async () => {
    const streams = captureSubmittedStreams();
    mockGetConversation.mockReset();
    const chat = await openPanels();
    fireEvent.click(await screen.findByRole('button', { name: 'Show Files' }));
    const draft = chat.snapshot();
    sendChatMessage('first turn');
    await waitFor(() => expect(streams).toHaveLength(1));
    const { conversationId, onEvent } = streams[0];
    chat.navigate(conversationId);
    await expectStale(draft);
    const event = { kind: 'conversation' as const, conversation_id: conversationId };
    await act(async () => onEvent(event));
    expect(screen.queryByTestId('file')).toBeNull();
    await act(async () => onEvent({ ...event, cwd: runner.workspace.path }));
    expect(await screen.findByTestId('file')).toBeVisible();
    expect(chat.snapshot()?.conversationId).toBe(conversationId);
    expect(chat.snapshot()?.key).not.toBe(draft?.key);
    expect(screen.getByRole('button', { name: 'Stop' })).toBeEnabled();
    expect(mockPluginRunner).toHaveBeenLastCalledWith(
      manifest,
      {
        kind: 'saved',
        runnerId: runner.id,
        generation: runner.generation,
        conversationId,
      },
      expect.any(AbortSignal)
    );
  });

  it('does not restore runner views from a saved chat when the live peer lacks RPC', async () => {
    mockGetRunners.mockResolvedValue({ runners: [{ ...runner, workspaceRpc: false }] });
    const chat = await openPanels();
    expect(await screen.findByRole('button', { name: 'Show Local' })).toBeVisible();
    expect(screen.queryByRole('button', { name: 'Show Files' })).toBeNull();
    chat.navigate('saved');
    await flushAsyncUpdates();
    expect(screen.queryByRole('button', { name: 'Show Files' })).toBeNull();
    expect(mockPluginRunner).not.toHaveBeenCalled();
  });

  it.each([
    null,
    { id: 'anonymous', roles: ['admin'] },
  ])('withholds workspace metadata and local panels when signed out (%j)', async (signedOut) => {
    mockGetAuthPrincipal.mockResolvedValue(signedOut);
    const chat = await openPanels();
    const expectSignedOut = () => {
      expect(screen.queryByTestId('slot-key')).toBeNull();
      expect(screen.queryByRole('button', { name: 'Show Local' })).toBeNull();
    };
    expectSignedOut();
    chat.navigate('saved');
    await flushAsyncUpdates();
    expectSignedOut();
    await refreshPrincipal(principal);
    const key = screen.getByTestId('slot-key').textContent;
    const signal = mockPluginRunner.mock.lastCall?.[2];
    expect(screen.getByRole('button', { name: 'Show Local' })).toBeVisible();
    await refreshPrincipal(signedOut);
    expectSignedOut();
    expect(signal.aborted).toBe(true);
    await refreshPrincipal(principal);
    expect(mockPluginRunner.mock.lastCall?.[2].aborted).toBe(false);
    expect(screen.getByTestId('slot-key').textContent).not.toBe(key);
  });

  it('clears completed runner results without resetting the inner slot or native focus', async () => {
    mockPluginRunner.mockReturnValue({ call: vi.fn().mockResolvedValue('private preview') });
    const chat = await openChat({
      ordinary: ({ replace }) => {
        replace('sidebar', function Ordinary({ BuiltIn }) {
          const [count, setCount] = useState(0);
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
      runner: ({ replace, useWorkspace }) => {
        if (!useWorkspace) throw new Error('Missing workspace hook');
        replace('sidebar', function Preview({ BuiltIn }) {
          const workspace = useWorkspace();
          const [preview, setPreview] = useState('');
          const read = async () => setPreview(String(await workspace?.runner?.call('preview', {})));
          return (
            <section aria-label="Runner wrapper">
              <BuiltIn />
              <button type="button" disabled={!workspace?.runner} onClick={read}>
                Read {workspace?.conversationId}
              </button>
              <output>{preview}</output>
            </section>
          );
        });
      },
    });
    const native = screen.getByTestId('sidebar-search-toggle');
    const read = async (name: string) => {
      fireEvent.click(screen.getByText(name));
      await screen.findByText('private preview');
    };
    const expectCleared = () => {
      expect(screen.queryByText('private preview')).toBeNull();
      expect(screen.getByText('Count 1')).toBeVisible();
      expect(native).toHaveFocus();
    };
    chat.navigate('first');
    await screen.findByText('Read first');
    fireEvent.click(screen.getByText('Count 0'));
    await read('Read first');
    native.focus();
    await refreshPrincipal({ ...principal, roles: [...principal.roles] });
    expect(screen.getByText('private preview')).toBeVisible();
    chat.navigate('second');
    await screen.findByText('Read second');
    expectCleared();
    expect(screen.getByLabelText('Runner wrapper')).toContainElement(native);
    await read('Read second');
    const other = { ...principal, id: 'other' };
    await refreshPrincipal(other);
    expectCleared();
    await read('Read second');
    await refreshPrincipal({ ...other, roles: ['user'] });
    expectCleared();
    expect(screen.getByText('Read second')).toBeDisabled();
    await refreshPrincipal(null);
    expectCleared();
    expect(screen.queryByLabelText('Runner wrapper')).toBeNull();
  });

  it('retires replaced runner slots without stealing composer focus or reviving their results', async () => {
    const chat = await openChat({
      runner: ({ replace }) => {
        replace('composer.footer', function Wrapper({ BuiltIn }) {
          const [shown, setShown] = useState(false);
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
    expect(screen.queryByLabelText('Add image')).toBeNull();
    fireEvent.click(screen.getByText('Show native'));
    expect(screen.getByLabelText('Add image')).toBeVisible();
    const composer = screen.getByTestId('composer-textarea');
    composer.focus();
    chat.navigate('next');
    await flushAsyncUpdates();
    expect(screen.queryByLabelText('Add image')).toBeNull();
    expect(composer).toHaveFocus();
    mockGetWebPlugins.mockResolvedValue([{ ...manifest, digest: 'b'.repeat(64) }]);
    fireEvent.focus(window);
    await screen.findByText('Reload');
    expect(screen.queryByText('Show native')).toBeNull();
    expect(screen.getByLabelText('Add image')).toBeVisible();
    expect(composer).toHaveFocus();
  });

  it('isolates failed views and redacts only runner-bound slot and panel diagnostics', async () => {
    vi.spyOn(console, 'error').mockImplementation(() => {});
    const crash = () => {
      throw new Error('private preview');
    };
    await openChat({
      runner: ({ registerWorkspacePanel: register, replace }) => {
        replace('composer.footer', crash);
        register?.({ id: 'broken', title: 'Broken', icon: 'folder', component: crash });
        register?.({
          id: 'ok',
          title: 'Other',
          icon: 'panel',
          component: () => <span>Still works</span>,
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
    expect(screen.getByLabelText('Add image')).toBeVisible();
    const slotFailures = mockReportWebPluginError.mock.calls.length;
    expect(slotFailures).toBeGreaterThan(0);
    fireEvent.click(screen.getByRole('button', { name: 'Show Broken' }));
    expect(screen.getByText('Could not display Broken.')).toBeVisible();
    expect(mockReportWebPluginError.mock.calls.length).toBeGreaterThan(slotFailures);
    fireEvent.click(screen.getByRole('button', { name: 'Show Other' }));
    expect(screen.getByText('Still works')).toBeVisible();
    fireEvent.click(screen.getByRole('button', { name: 'Show Plain' }));
    const redacted = 'Runner-bound web plugin failed to render.';
    for (const [name, , message] of mockReportWebPluginError.mock.calls) {
      if (name === 'runner') expect(message).toBe(redacted);
    }
    expect(window.kodeletWebPlugins?.find(({ name }) => name === 'runner')?.error).toBe(redacted);
    expect(mockReportWebPluginError).toHaveBeenCalledWith(
      'ordinary',
      expect.any(String),
      expect.stringContaining('ordinary diagnostic')
    );
  });

  it('returns from the small-screen overlay to the composer after insertion', async () => {
    vi.stubGlobal('matchMedia', (media: string) => ({
      media,
      matches: media === '(max-width: 1180px)',
      addEventListener: vi.fn(),
      removeEventListener: vi.fn(),
    }));
    await openPanels();
    fireEvent.click(screen.getByTestId('workspace-tools-toggle'));
    const overlay = await screen.findByRole('dialog', { name: 'Workspace tools' });
    fireEvent.click(within(overlay).getByRole('button', { name: 'Show Files' }));
    fireEvent.click(screen.getByTestId('file'));
    const editor = screen.getByTestId('composer-textarea');
    expect(editor).toHaveValue('src/literal.ts');
    expect(screen.queryByRole('dialog', { name: 'Workspace tools' })).toBeNull();
    await waitFor(() => expect(editor).toHaveFocus());
  });
});
