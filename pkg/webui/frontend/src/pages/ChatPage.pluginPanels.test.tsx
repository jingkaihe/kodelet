import './ChatPage.testSupport';
import { act, fireEvent, screen, waitFor, within } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { DaemonAPI } from 'kodelet/web';
import { useState } from 'react';
import { afterEach, describe, expect, it, vi } from 'vitest';
import type { PluginWorkspace, WorkspacePanelProps } from '../plugins/api';
import * as loader from '../plugins/loader';
import { WebPlugins } from '../plugins/WebPlugins';
import {
  ChatPage,
  captureSubmittedStreams,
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

const manifest = { name: 'example', apiVersion: 1, digest: 'a'.repeat(64), runnerRpc: true };
const loadPlugins = loader.loadPlugins;

async function openChat(roles = ['terminal'], rpc = true) {
  const runner = makeRunner({
    workspaceRpc: rpc,
    workspaceTerminal: true,
    workspaceGitDiff: true,
    workspaceBrowser: true,
  });
  mockGetRunners.mockResolvedValue({ runners: [runner] });
  mockGetAuthPrincipal.mockResolvedValue({ id: 'person', roles });
  mockGetWebPlugins.mockResolvedValue([manifest]);
  mockReportWebPluginError.mockResolvedValue(undefined);
  const transport = new DaemonAPI();
  mockPluginRunner.mockImplementation(transport.pluginRunner.bind(transport));
  let snapshot: PluginWorkspace | null = null;
  let insert: WorkspacePanelProps['insertText'] = () => false;
  vi.spyOn(loader, 'loadPlugins').mockImplementation((plugins) =>
    loadPlugins(plugins, async () => ({
      default({ registerWorkspacePanel, useWorkspace: useTarget, replace }) {
        if (!registerWorkspacePanel || !useTarget) throw new Error('No panel host');
        const useWorkspace = useTarget;
        replace('composer.footer', function Footer({ BuiltIn }) {
          const workspace = useWorkspace();
          return (
            <>
              <span data-testid="slot-key">{workspace?.key}</span>
              <BuiltIn />
            </>
          );
        });
        registerWorkspacePanel({
          id: 'files',
          title: 'Files',
          icon: 'folder',
          requiresRunner: true,
          keepMounted: true,
          component: function Files({ visible, insertText }) {
            snapshot = useWorkspace();
            insert = insertText;
            const [count, setCount] = useState(0);
            return (
              <button
                type="button"
                data-testid="file"
                data-visible={visible}
                onClick={() => {
                  setCount(count + 1);
                  insertText('src/literal.ts');
                }}
              >
                Insert {count}
              </button>
            );
          },
        });
        registerWorkspacePanel({
          id: 'local',
          title: 'Local',
          icon: 'note',
          component: () => <input aria-label="Local state" />,
        });
        registerWorkspacePanel({
          id: 'broken',
          title: 'Broken',
          icon: 'panel',
          component: () => {
            throw new Error('plugin render error');
          },
        });
      },
    }))
  );
  const page = () => (
    <WebPlugins>
      <ChatPage />
    </WebPlugins>
  );
  const view = await renderChatWithRunner(page());
  return {
    ...view,
    runner,
    snapshot: () => snapshot,
    insert: () => insert,
    update: () => view.rerender(page()),
  };
}

describe('workspace plugin panels in chat', () => {
  setupChatPageTests();
  afterEach(() => {
    vi.restoreAllMocks();
    delete window.kodeletWebPlugins;
  });

  it('opens from the keyboard after built-ins, preserves only opted-in views and inserts literally', async () => {
    const user = userEvent.setup();
    const chat = await openChat();
    const rail = within(screen.getByTestId('workspace-tools-rail'));
    const files = await rail.findByRole('button', { name: 'Show Files' });
    expect(rail.getAllByRole('button').map((b) => b.title)).toEqual([
      '',
      'Terminal',
      'Changes',
      'Browser',
      'Files',
      'Local',
      'Broken',
    ]);
    expect(screen.queryByTestId('file')).toBeNull();
    const editor = screen.getByTestId('composer-textarea') as HTMLTextAreaElement;
    fireEvent.change(editor, { target: { value: 'Check NAME today' } });
    editor.setSelectionRange(6, 10);
    files.focus();
    await user.keyboard('{Enter}');
    expect(files).toHaveAttribute('aria-pressed', 'true');
    expect(chat.snapshot()?.conversationId).toBeNull();
    expect(chat.snapshot()?.runnerId).toBe(chat.runner.id);
    expect(chat.snapshot()?.key).toBe(screen.getByTestId('slot-key').textContent);
    expect(mockPluginRunner).toHaveBeenCalledWith(
      manifest,
      expect.objectContaining({
        kind: 'draft',
        draftId: expect.any(String),
        generation: 1,
        runnerId: chat.runner.id,
        cwd: chat.runner.workspace.path,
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
    expect(chat.insert()('bad')).toBe(false);
    fireEvent.change(screen.getByLabelText('Local state'), { target: { value: 'temporary' } });
    fireEvent.click(rail.getByRole('button', { name: 'Hide workspace panel' }));
    expect(screen.queryByLabelText('Local state')).toBeNull();
    expect(file).not.toBeVisible();
    fireEvent.click(files);
    expect(file).toBeVisible();
    expect(file).toHaveTextContent('Insert 1');
  });

  it('retires draft handles and pending calls on navigation and on a plugin revision change', async () => {
    const chat = await openChat();
    fireEvent.click(await screen.findByRole('button', { name: 'Show Files' }));
    const before = chat.snapshot();
    const insert = chat.insert();
    let finish: (response: Response) => void = () => {};
    const fetch = vi.spyOn(globalThis, 'fetch').mockImplementation(
      () =>
        new Promise((resolve) => {
          finish = resolve;
        })
    );
    const pending = before?.runner?.call('files.read', { path: 'x' });
    mockGetConversation.mockResolvedValue(
      makeConversation('other', {
        runnerId: chat.runner.id,
        runner: chat.runner,
        cwd: chat.runner.workspace.path,
      })
    );
    setRouteParams({ id: 'other' });
    chat.update();
    await waitFor(() => expect(chat.snapshot()?.conversationId).toBe('other'));
    expect(chat.snapshot()?.key).not.toBe(before?.key);
    expect(insert('stale')).toBe(false);
    expect(fetch.mock.calls[0][1]?.signal?.aborted).toBe(true);
    finish(Response.json({ result: 'late' }));
    await expect(pending).rejects.toMatchObject({ code: 'stale_target' });
    await expect(before?.runner?.call('files.read', {})).rejects.toMatchObject({
      code: 'stale_target',
    });
    expect(fetch).toHaveBeenCalledTimes(1);
    const saved = chat.snapshot();
    mockGetWebPlugins.mockResolvedValue([]);
    fireEvent.focus(window);
    await waitFor(() => expect(screen.queryByTestId('file')).toBeNull());
    await expect(saved?.runner?.call('files.read', {})).rejects.toMatchObject({
      code: 'stale_target',
    });
    expect(screen.queryByRole('button', { name: 'Show Files' })).toBeNull();
  });

  it('retires client access on permission loss and isolates a failed view', async () => {
    vi.spyOn(console, 'error').mockImplementation(() => {});
    const chat = await openChat(['admin']);
    fireEvent.click(await screen.findByRole('button', { name: 'Show Files' }));
    const before = chat.snapshot();
    mockGetAuthPrincipal.mockResolvedValue({ id: 'person', roles: ['user'] });
    fireEvent.focus(window);
    await flushAsyncUpdates();
    expect(screen.queryByRole('button', { name: 'Show Files' })).toBeNull();
    await expect(before?.runner?.call('files.read', {})).rejects.toMatchObject({
      code: 'stale_target',
    });
    fireEvent.click(screen.getByRole('button', { name: 'Show Broken' }));
    expect(screen.getByText('Could not display Broken.')).toBeVisible();
    expect(mockReportWebPluginError).toHaveBeenCalled();
    fireEvent.click(screen.getByRole('button', { name: 'Show Local' }));
    expect(screen.getByLabelText('Local state')).toBeVisible();
  });

  it('rebinds to the confirmed saved workspace before the first turn finishes', async () => {
    const streams = captureSubmittedStreams();
    const chat = await openChat();
    fireEvent.click(await screen.findByRole('button', { name: 'Show Files' }));
    const draft = chat.snapshot();
    sendChatMessage('first turn');
    await waitFor(() => expect(streams).toHaveLength(1));
    const { conversationId, onEvent } = streams[0];
    setRouteParams({ id: conversationId });
    chat.update();
    await expect(draft?.runner?.call('files.list', {})).rejects.toMatchObject({
      code: 'stale_target',
    });
    const event = { kind: 'conversation' as const, conversation_id: conversationId };
    await act(async () => onEvent(event));
    expect(screen.queryByTestId('file')).toBeNull();
    await act(async () => onEvent({ ...event, cwd: chat.runner.workspace.path }));
    expect(await screen.findByTestId('file')).toBeVisible();
    expect(chat.snapshot()?.conversationId).toBe(conversationId);
    expect(chat.snapshot()?.key).not.toBe(draft?.key);
    expect(screen.getByRole('button', { name: 'Stop' })).toBeEnabled();
    expect(mockPluginRunner).toHaveBeenLastCalledWith(
      manifest,
      {
        kind: 'saved',
        runnerId: chat.runner.id,
        generation: chat.runner.generation,
        conversationId,
      },
      expect.any(AbortSignal)
    );
  });

  it('does not offer runner views on older peers', async () => {
    await openChat(['admin'], false);
    expect(await screen.findByRole('button', { name: 'Show Local' })).toBeVisible();
    expect(screen.queryByRole('button', { name: 'Show Files' })).toBeNull();
    expect(mockPluginRunner).not.toHaveBeenCalled();
  });

  it('returns from the small-screen overlay to the composer after insertion', async () => {
    vi.stubGlobal('matchMedia', (media: string) => ({
      media,
      matches: media === '(max-width: 1180px)',
      addEventListener: vi.fn(),
      removeEventListener: vi.fn(),
    }));
    await openChat();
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
