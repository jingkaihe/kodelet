import { act, fireEvent, render, screen, waitFor } from '@testing-library/react';
import { describe, expect, it } from 'vitest';
import {
  ChatPage,
  captureSubmittedStreams,
  flushAsyncUpdates,
  getActiveTab,
  makeConversation,
  makeRunner,
  mockDiscardDraftWorkspace,
  mockGetChatSettings,
  mockGetConversation,
  mockGetConversations,
  mockGetCWDHints,
  mockGetGitDiff,
  mockGetRunners,
  mockHeartbeatDraftWorkspace,
  mockNavigate,
  mockStopConversation,
  mockStreamChat,
  openNewChatSettings,
  renderChatWithRunner,
  selectWorkspaceRunner,
  sendChatMessage,
  setRouteParams,
  setupChatPageTests,
  startOptimisticRemoteConversation,
  waitForTerminalAccess,
} from './ChatPage.testSupport';

describe('ChatPage optimistic conversations and route handoff', () => {
  setupChatPageTests();

  it.each([
    'browser',
    'terminal',
  ])('keeps the draft $0 identity and live panel through submission, route handoff and later turns', async (view) => {
    const cwd = '/runner/other-project';
    const runner = makeRunner({
      workspaceGitDiff: true,
      workspaceTerminal: true,
      workspaceBrowser: true,
      workspaceCwd: true,
    });
    mockGetRunners.mockResolvedValue({
      runners: [runner],
    });
    const streams = captureSubmittedStreams();

    mockGetConversation.mockImplementation(async (id: string) => ({
      id,
      createdAt: '2026-09-14T00:00:00Z',
      updatedAt: '2026-09-14T00:00:00Z',
      messageCount: 1,
      cwd,
      runnerId: runner.id,
      runner,
      messages: [{ role: 'user', content: 'hello remotely' }],
      toolResults: {},
    }));

    const { rerender } = await renderChatWithRunner();
    await waitForTerminalAccess();
    openNewChatSettings();
    fireEvent.change(screen.getByLabelText('Working directory'), {
      target: { value: cwd },
    });
    await flushAsyncUpdates();
    fireEvent.click(screen.getByRole('button', { name: 'Start' }));
    await flushAsyncUpdates();
    fireEvent.click(screen.getByTestId('workspace-tools-toggle'));
    fireEvent.click(screen.getByRole('button', { name: `Show ${view}` }));
    const draftPanel = await screen.findByTestId(`${view}-panel`);
    const draftId = draftPanel.dataset.conversationId;
    expect(draftId).toMatch(/^\d{8}T\d{6}-[a-f0-9]{16}$/);
    let expireHeartbeat = () => {};
    mockHeartbeatDraftWorkspace.mockImplementationOnce(
      () =>
        new Promise<void>((_, reject) => {
          expireHeartbeat = () => reject(Object.assign(new Error('Expired'), { status: 410 }));
        })
    );
    window.dispatchEvent(new Event('pageshow'));
    sendChatMessage('hello remotely');

    await waitFor(() => expect(mockStreamChat).toHaveBeenCalled());
    const preallocatedId = streams[0].conversationId;
    expect(preallocatedId).toBe(draftId);
    await act(async () => expireHeartbeat());
    window.dispatchEvent(new Event('pageshow'));
    expect(mockHeartbeatDraftWorkspace).toHaveBeenCalledOnce();
    expect(mockDiscardDraftWorkspace).not.toHaveBeenCalled();
    expect(screen.getByTestId(`${view}-panel`)).toBe(draftPanel);
    expect(screen.getByRole('button', { name: 'Stop' })).toBeEnabled();
    expect(mockNavigate).toHaveBeenCalledWith(`/c/${draftId}`, { replace: true });
    setRouteParams({ id: preallocatedId });
    rerender(<ChatPage />);
    expect(screen.getByTestId(`${view}-panel`)).toBe(draftPanel);

    fireEvent.click(screen.getByRole('button', { name: 'Show terminal' }));
    const terminal = await screen.findByTestId('terminal-panel');
    expect(terminal).toHaveAttribute('data-conversation-id', draftId);
    expect(terminal).toHaveAttribute('data-runner-id', 'runner-1');
    expect(terminal).toHaveAttribute('data-cwd', cwd);
    fireEvent.click(screen.getByTestId('workspace-tools-diff-tab'));
    await waitFor(() =>
      expect(mockGetGitDiff).toHaveBeenCalledWith({
        kind: 'runner',
        runnerId: 'runner-1',
        cwd,
      })
    );
    expect(mockGetConversation).not.toHaveBeenCalledWith(preallocatedId);

    fireEvent.click(screen.getByRole('button', { name: `Show ${view}` }));
    const pendingPanel = await screen.findByTestId(`${view}-panel`);
    expect(pendingPanel).toHaveAttribute('data-conversation-id', draftId);
    await act(async () => streams[0].resolve());
    await waitFor(() => expect(mockGetConversation).toHaveBeenCalledWith(draftId));
    expect(screen.getByTestId(`${view}-panel`)).toBe(pendingPanel);

    sendChatMessage('second turn');
    await waitFor(() => expect(mockStreamChat).toHaveBeenCalledTimes(2));
    expect(streams[1].conversationId).toBe(draftId);
    expect(screen.getByTestId(`${view}-panel`)).toBe(pendingPanel);
    expect(mockStopConversation).not.toHaveBeenCalled();

    await act(async () => streams[1].resolve());
    window.dispatchEvent(new Event('pageshow'));
    expect(mockHeartbeatDraftWorkspace).toHaveBeenCalledOnce();
    setRouteParams({});
    rerender(<ChatPage />);
    const newDraftPanel = await screen.findByTestId(`${view}-panel`);
    expect(newDraftPanel).not.toBe(pendingPanel);
    expect(newDraftPanel.dataset.conversationId).not.toBe(draftId);
    expect(newDraftPanel.dataset.conversationId).toMatch(/^\d{8}T\d{6}-[a-f0-9]{16}$/);
  });

  it('allows correcting runner context before retrying a failed optimistic conversation', async () => {
    mockStreamChat
      .mockRejectedValueOnce(new Error('runner unavailable'))
      .mockImplementationOnce(async () => new Promise(() => undefined));

    const preallocatedId = await startOptimisticRemoteConversation({
      runner: makeRunner({ workspaceGitDiff: true, workspaceTerminal: true }),
    });
    await waitFor(() =>
      expect(screen.getAllByText('runner unavailable').length).toBeGreaterThan(0)
    );
    expect(mockGetConversation).not.toHaveBeenCalledWith(preallocatedId);

    const row = screen.getByTestId(`conversation-row-${preallocatedId}`);
    const listRequests = mockGetConversations.mock.calls.length;
    fireEvent(document, new Event('visibilitychange'));
    await flushAsyncUpdates();
    expect(mockGetConversations).toHaveBeenCalledTimes(listRequests + 1);
    expect(screen.getByTestId(`conversation-row-${preallocatedId}`)).toBe(row);

    fireEvent.click(screen.getByTestId('composer-context-button'));
    await screen.findByTestId('new-chat-dialog');
    fireEvent.change(screen.getByLabelText('Working directory'), {
      target: { value: '../corrected-project' },
    });
    await flushAsyncUpdates();
    fireEvent.click(screen.getByRole('button', { name: 'Start' }));

    await flushAsyncUpdates();
    sendChatMessage('retry');

    await waitFor(() => expect(mockStreamChat).toHaveBeenCalledTimes(2));
    expect(mockStreamChat.mock.calls[1]?.[0]).toEqual(
      expect.objectContaining({
        conversationId: preallocatedId,
        runnerId: 'runner-1',
        cwd: '../corrected-project',
      })
    );
    const retryRow = screen.getByTestId(`conversation-row-${preallocatedId}`);
    fireEvent(document, new Event('visibilitychange'));
    await flushAsyncUpdates();
    expect(screen.getByTestId(`conversation-row-${preallocatedId}`)).toBe(retryRow);
    expect(
      screen.getByTestId(`conversation-running-indicator-${preallocatedId}`)
    ).toBeInTheDocument();
  });

  it('keeps context editable until the server supplies a canonical cwd', async () => {
    const streams = captureSubmittedStreams();
    const id = await startOptimisticRemoteConversation({ message: 'confirm context' });
    const confirmation = { kind: 'conversation', conversation_id: id } as const;
    await act(async () => streams[0].onEvent(confirmation));
    expect(screen.getByTestId('composer-context-button')).toBeInTheDocument();

    await act(async () =>
      streams[0].onEvent({ ...confirmation, cwd: '/runner/canonical-project' })
    );
    expect(getActiveTab().title).toContain('/runner/canonical-project');
    expect(screen.getByTestId('composer-inline-context')).toHaveTextContent(/^medium$/);
    expect(screen.queryByTestId('composer-context-button')).not.toBeInTheDocument();
  });

  it.each([
    'error event',
    'rejection',
  ])('drops optimistic parameters on a confirmed %s before route handoff', async (failure) => {
    mockGetConversation.mockRejectedValue(new Error('conversation refresh failed'));
    const message = 'Failed after confirmation';
    mockStreamChat
      .mockImplementationOnce(async ({ conversationId }, { onEvent }) => {
        onEvent({
          kind: 'conversation',
          conversation_id: conversationId,
          cwd: '/runner/canonical-project',
        });
        if (failure === 'rejection') throw new Error(message);
        onEvent({ kind: 'error', conversation_id: conversationId, error: message });
      })
      .mockImplementationOnce(() => new Promise(() => {}));

    const conversationId = await startOptimisticRemoteConversation();
    await screen.findAllByText(message);
    await waitFor(() => expect(mockGetConversation).toHaveBeenCalledWith(conversationId));

    sendChatMessage('retry established conversation');
    await waitFor(() => expect(mockStreamChat).toHaveBeenCalledTimes(2));
    const [retry] = mockStreamChat.mock.calls[1];
    expect(retry.conversationId).toBe(conversationId);
    expect(retry.runnerId).toBeUndefined();
    expect(retry.environmentProfile).toBeUndefined();
    expect(retry.cwd).toBeUndefined();
  });

  it('clears optimistic runner parameters after a successful stream even when refresh fails', async () => {
    mockGetRunners.mockResolvedValue({
      runners: [makeRunner({ workspaceGitDiff: true, workspaceTerminal: true })],
    });
    mockStreamChat.mockResolvedValue(undefined);
    mockGetConversation.mockRejectedValue(new Error('conversation refresh failed'));

    const { rerender } = render(<ChatPage />);
    await waitFor(() => expect(mockGetRunners).toHaveBeenCalled());
    await waitForTerminalAccess();
    fireEvent.click(screen.getByTestId('sidebar-new-chat-button'));
    selectWorkspaceRunner();
    await flushAsyncUpdates();
    fireEvent.click(screen.getByRole('button', { name: 'Start' }));
    sendChatMessage('first message');

    await waitFor(() => expect(mockStreamChat).toHaveBeenCalledTimes(1));
    const conversationId = mockStreamChat.mock.calls[0]?.[0]?.conversationId;
    expect(conversationId).toBeTruthy();
    await waitFor(() => expect(mockGetConversation).toHaveBeenCalledWith(conversationId));

    setRouteParams({ id: conversationId });
    rerender(<ChatPage />);
    fireEvent.click(screen.getByTestId('workspace-tools-toggle'));
    const terminal = await screen.findByTestId('terminal-panel');
    expect(terminal).toHaveAttribute('data-conversation-id', conversationId);
    expect(terminal).toHaveAttribute('data-show-pop-out', 'true');

    sendChatMessage('second message');

    await waitFor(() => expect(mockStreamChat).toHaveBeenCalledTimes(2));
    expect(mockStreamChat.mock.calls[1]?.[0]).toEqual(expect.objectContaining({ conversationId }));
    expect(mockStreamChat.mock.calls[1]?.[0]?.runnerId).toBeUndefined();
    expect(mockStreamChat.mock.calls[1]?.[0]?.environmentProfile).toBeUndefined();
  });

  it('updates the URL as soon as a new chat receives a conversation id', async () => {
    const streams = captureSubmittedStreams();

    await renderChatWithRunner();

    await waitFor(() => expect(mockGetConversations).toHaveBeenCalled());

    sendChatMessage('hello');

    await waitFor(() => expect(mockStreamChat).toHaveBeenCalled());
    expect(mockNavigate).not.toHaveBeenCalledWith('/c/conv-123', expect.anything());

    await act(async () => {
      streams[0].onEvent({
        kind: 'conversation',
        conversation_id: 'conv-123',
      });
    });

    expect(mockNavigate).toHaveBeenCalledWith('/c/conv-123', {
      replace: true,
    });
    await waitFor(() => expect(screen.getByTestId('sidebar-new-chat-button')).toBeEnabled());
  });

  it('keeps using the selected cwd while a started conversation record is still loading', async () => {
    const streams = captureSubmittedStreams();
    mockGetConversation.mockResolvedValue(
      makeConversation('conv-123', {
        messages: [],
        toolResults: {},
        cwd: '/workspace/from-server',
      })
    );

    const { rerender } = render(<ChatPage />);

    await waitFor(() => expect(mockGetChatSettings).toHaveBeenCalled());

    fireEvent.click(screen.getByTestId('sidebar-new-chat-button'));
    selectWorkspaceRunner();
    fireEvent.change(screen.getByLabelText('Working directory'), {
      target: { value: '/workspace/alt' },
    });
    await waitFor(() =>
      expect(mockGetCWDHints).toHaveBeenCalledWith('/workspace/alt', {
        runnerId: 'runner-1',
        environmentProfile: '',
        profile: 'work',
      })
    );
    fireEvent.click(screen.getByRole('button', { name: 'Start' }));

    await flushAsyncUpdates();
    sendChatMessage('hello');

    await waitFor(() => expect(mockStreamChat).toHaveBeenCalled());

    await act(async () => {
      streams[0].onEvent({
        kind: 'conversation',
        conversation_id: 'conv-123',
      });
    });

    await waitFor(() =>
      expect(mockNavigate).toHaveBeenCalledWith('/c/conv-123', {
        replace: true,
      })
    );

    setRouteParams({ id: 'conv-123' });
    rerender(<ChatPage />);

    expect(getActiveTab().title).toContain('/workspace/alt');
    expect(screen.getByTestId('composer-context-button')).toHaveTextContent(/^medium$/);
    expect(screen.queryByTestId('workspace-tools-toggle')).not.toBeInTheDocument();
    expect(mockGetGitDiff).not.toHaveBeenCalled();
  });
});
