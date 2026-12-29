import { act, fireEvent, render, screen, waitFor } from '@testing-library/react';
import { Profiler } from 'react';
import { beforeEach, describe, expect, it, vi } from 'vitest';
import type { ChatStreamEvent, ConversationListResponse } from '../types';
import {
  ChatPage,
  captureSubmittedStreams,
  conversationList,
  createDeferred,
  flushAsyncUpdates,
  makeConversation,
  mockDeleteConversation,
  mockForkConversation,
  mockGetConversation,
  mockGetConversations,
  mockNavigate,
  mockStreamConversation,
  renderChatWithRunner,
  sendChatMessage,
  setRouteParams,
  setupChatPageTests,
  waitForComposer,
} from './ChatPage.testSupport';

const saved = makeConversation('conv-123', { summary: 'Saved task' });

const directoryChats = (cwd: string, count: number, start = 1) =>
  Array.from({ length: count }, (_, index) => {
    const number = start + index;
    const date = `2024-01-${String(number).padStart(2, '0')}T00:00:00Z`;
    return makeConversation(`conv-${number}`, {
      createdAt: date,
      updatedAt: date,
      summary: `Conversation ${number}`,
      cwd,
    });
  });

describe('ChatPage sidebar polling and conversation management', () => {
  setupChatPageTests();

  describe('sidebar polling', () => {
    const conversation = makeConversation('conv-123', {
      updatedAt: '2024-01-02T00:00:00Z',
      summary: 'Running task',
      cwd: '/runner/kodelet',
      isRunning: true,
    });
    const response = conversationList([conversation], { cwds: ['/runner/kodelet'] });

    beforeEach(() => {
      mockGetConversations.mockReset().mockResolvedValue(response);
      mockStreamConversation.mockImplementation(async () => new Promise(() => undefined));
    });

    it('discovers external conversations and nested subagents without reloading the transcript', async () => {
      vi.useFakeTimers();
      setRouteParams({ id: conversation.id });
      mockGetConversation.mockResolvedValue({
        ...conversation,
        messages: [{ role: 'assistant', content: 'Keep this transcript intact.' }],
      });
      mockGetConversations.mockResolvedValueOnce(response).mockResolvedValue({
        ...response,
        total: 3,
        conversations: [
          { ...conversation, id: 'conv-external', summary: 'Task from another browser' },
          {
            ...conversation,
            id: 'conv-child',
            summary: 'New subagent',
            parentConversationId: conversation.id,
          },
          conversation,
        ],
      });

      try {
        render(<ChatPage />);
        await flushAsyncUpdates();
        const transcript = screen.getByText('Keep this transcript intact.');
        const selectedRow = screen.getByTestId('conversation-row-conv-123');

        await act(async () => vi.advanceTimersByTimeAsync(5000));
        const externalRow = screen.getByTestId('conversation-row-conv-external');
        const childRow = screen.getByTestId('conversation-row-conv-child');
        expect(externalRow).toHaveAttribute('data-depth', '0');
        expect(childRow).toHaveAttribute('data-depth', '1');
        expect(screen.getByTestId('conversation-row-conv-123')).toBe(selectedRow);
        expect(selectedRow).toHaveClass('active');
        expect(screen.getByText('Keep this transcript intact.')).toBe(transcript);
        expect(mockGetConversation).toHaveBeenCalledTimes(1);
        expect(mockNavigate).not.toHaveBeenCalled();
      } finally {
        vi.useRealTimers();
      }
    });

    it('keeps unchanged polls silent without committing renders or restarting spinners and streams', async () => {
      vi.useFakeTimers();
      const intervalSpy = vi.spyOn(window, 'setInterval');
      const onRender = vi.fn();
      const pendingPoll = createDeferred<ConversationListResponse>();
      mockGetConversations.mockResolvedValueOnce(response).mockReturnValueOnce(pendingPoll.promise);

      try {
        render(
          <Profiler id="chat" onRender={onRender}>
            <ChatPage />
          </Profiler>
        );
        await flushAsyncUpdates();
        const indicator = screen.getByTestId('conversation-running-indicator-conv-123');
        const spinner = indicator.querySelector('.spinner-glyph');
        expect(spinner).not.toBeNull();
        const list = screen.getByTestId('chat-sidebar-shell').querySelector('.conversation-list');
        const subscriptionSignal = mockStreamConversation.mock.calls[0][1].signal as AbortSignal;
        const intervalCount = intervalSpy.mock.calls.length;

        await act(async () => vi.advanceTimersByTimeAsync(5000));
        expect(mockGetConversations).toHaveBeenCalledTimes(2);
        expect(list).toHaveAttribute('aria-busy', 'false');
        onRender.mockClear();

        await act(async () => {
          pendingPoll.resolve({
            ...response,
            conversations: [{ ...conversation }],
            cwds: [...(response.cwds || [])],
          });
        });

        expect(onRender).not.toHaveBeenCalled();
        expect(screen.getByTestId('conversation-running-indicator-conv-123')).toBe(indicator);
        expect(indicator.querySelector('.spinner-glyph')).toBe(spinner);
        expect(intervalSpy).toHaveBeenCalledTimes(intervalCount);
        expect(mockStreamConversation).toHaveBeenCalledTimes(1);
        expect(subscriptionSignal.aborted).toBe(false);
      } finally {
        intervalSpy.mockRestore();
        vi.useRealTimers();
      }
    });

    it('queues visibility refreshes without overlapping polls and aborts superseded or unmounted requests', async () => {
      vi.useFakeTimers();
      const visibility = vi.spyOn(document, 'visibilityState', 'get').mockReturnValue('visible');
      const pendingPoll = createDeferred<ConversationListResponse>();
      const queuedPoll = createDeferred<ConversationListResponse>();
      mockGetConversations
        .mockResolvedValueOnce(response)
        .mockReturnValueOnce(pendingPoll.promise)
        .mockReturnValueOnce(queuedPoll.promise)
        .mockReturnValueOnce(new Promise(() => {}));

      try {
        const { unmount } = render(<ChatPage />);
        await flushAsyncUpdates();

        visibility.mockReturnValue('hidden');
        fireEvent(document, new Event('visibilitychange'));
        await act(async () => vi.advanceTimersByTimeAsync(15000));
        expect(mockGetConversations).toHaveBeenCalledTimes(1);

        visibility.mockReturnValue('visible');
        fireEvent(document, new Event('visibilitychange'));
        await flushAsyncUpdates();
        expect(mockGetConversations).toHaveBeenCalledTimes(2);
        visibility.mockReturnValue('hidden');
        fireEvent(document, new Event('visibilitychange'));
        visibility.mockReturnValue('visible');
        fireEvent(document, new Event('visibilitychange'));
        await act(async () => vi.advanceTimersByTimeAsync(10000));
        expect(mockGetConversations).toHaveBeenCalledTimes(2);

        await act(async () => pendingPoll.resolve(response));
        expect(mockGetConversations).toHaveBeenCalledTimes(3);
        const pollSignal = mockGetConversations.mock.calls[2][1] as AbortSignal;
        fireEvent.click(screen.getByRole('button', { name: 'More actions for Running task' }));
        fireEvent.click(screen.getByRole('menuitem', { name: 'Copy' }));
        await flushAsyncUpdates();
        expect(mockGetConversations).toHaveBeenCalledTimes(4);
        expect(pollSignal.aborted).toBe(true);
        const signal = mockGetConversations.mock.calls[3][1] as AbortSignal;
        unmount();
        expect(signal.aborted).toBe(true);
        await act(async () => queuedPoll.resolve(response));
        fireEvent(document, new Event('visibilitychange'));
        await act(async () => vi.advanceTimersByTimeAsync(15000));
        expect(mockGetConversations).toHaveBeenCalledTimes(4);
        expect(vi.getTimerCount()).toBe(0);
      } finally {
        visibility.mockRestore();
        vi.useRealTimers();
      }
    });

    it('retains the list after a transient failure and resets the polling delay after recovery', async () => {
      vi.useFakeTimers();
      const consoleError = vi.spyOn(console, 'error').mockImplementation(() => undefined);
      mockGetConversations
        .mockResolvedValueOnce(response)
        .mockRejectedValueOnce(new Error('Temporarily offline'))
        .mockResolvedValue({
          ...response,
          conversations: [{ ...conversation, summary: 'Recovered task' }],
        });

      try {
        render(<ChatPage />);
        await flushAsyncUpdates();
        const row = screen.getByTestId('conversation-row-conv-123');

        await act(async () => vi.advanceTimersByTimeAsync(5000));
        expect(row).toHaveTextContent('Running task');
        expect(screen.queryByRole('alert')).not.toBeInTheDocument();

        await act(async () => vi.advanceTimersByTimeAsync(5000));
        expect(mockGetConversations).toHaveBeenCalledTimes(2);
        await act(async () => vi.advanceTimersByTimeAsync(5000));
        expect(row).toHaveTextContent('Recovered task');

        await act(async () => vi.advanceTimersByTimeAsync(5000));
        expect(mockGetConversations).toHaveBeenCalledTimes(4);
      } finally {
        consoleError.mockRestore();
        vi.useRealTimers();
      }
    });

    it('discovers new rows without overwriting newer stream running states during a poll', async () => {
      vi.useFakeTimers();
      setRouteParams({ id: conversation.id });
      const idleConversation = { ...conversation, isRunning: false };
      const initialResponse = {
        ...response,
        total: 2,
        conversations: [idleConversation, { ...conversation, id: 'conv-background' }],
      };
      const pendingPoll = createDeferred<ConversationListResponse>();
      const subscriptions: Record<string, { onEvent: (event: ChatStreamEvent) => void }> = {};
      mockGetConversations
        .mockResolvedValueOnce(initialResponse)
        .mockReturnValueOnce(pendingPoll.promise);
      mockGetConversation.mockResolvedValue({ ...idleConversation, messages: [], toolResults: {} });
      mockStreamConversation.mockImplementation(async (id, options) => {
        subscriptions[id] = options;
        return new Promise(() => undefined);
      });

      try {
        render(<ChatPage />);
        await flushAsyncUpdates();
        expect(
          screen.getByTestId('conversation-running-indicator-conv-background')
        ).toBeInTheDocument();
        expect(
          screen.queryByTestId('conversation-running-indicator-conv-123')
        ).not.toBeInTheDocument();
        await act(async () => vi.advanceTimersByTimeAsync(5000));

        await act(async () => {
          subscriptions['conv-background'].onEvent({
            kind: 'done',
            conversation_id: 'conv-background',
          });
          subscriptions['conv-123'].onEvent({ kind: 'conversation', conversation_id: 'conv-123' });
        });
        expect(
          screen.queryByTestId('conversation-running-indicator-conv-background')
        ).not.toBeInTheDocument();
        expect(screen.getByTestId('conversation-running-indicator-conv-123')).toBeInTheDocument();

        await act(async () => {
          pendingPoll.resolve({
            ...initialResponse,
            total: 3,
            conversations: [
              ...initialResponse.conversations,
              { ...idleConversation, id: 'conv-unrelated', summary: 'Another new task' },
            ],
          });
        });
        expect(screen.getByTestId('conversation-row-conv-unrelated')).toHaveTextContent(
          'Another new task'
        );
        expect(
          screen.queryByTestId('conversation-running-indicator-conv-background')
        ).not.toBeInTheDocument();
        expect(screen.getByTestId('conversation-running-indicator-conv-123')).toBeInTheDocument();
        expect(mockStreamConversation).toHaveBeenCalledTimes(2);
      } finally {
        vi.useRealTimers();
      }
    });
  });

  it('adds a newly started conversation to the sidebar before refresh', async () => {
    const existing = makeConversation('conv-456', { summary: 'Existing conversation' });
    mockGetConversations.mockResolvedValue(conversationList([existing]));
    mockGetConversation.mockImplementation(async (id: string) =>
      makeConversation(id, {
        messages: [
          {
            role: 'user',
            content: id === existing.id ? 'Existing conversation' : 'Brand new task',
          },
        ],
        toolResults: {},
      })
    );
    const streams = captureSubmittedStreams();
    const { rerender } = await renderChatWithRunner();

    await screen.findByTestId('conversation-row-conv-456');
    sendChatMessage('Brand new task');
    await waitFor(() => expect(streams).toHaveLength(1));
    await act(async () =>
      streams[0].onEvent({ kind: 'conversation', conversation_id: 'conv-123' })
    );

    expect(screen.getByTestId('conversation-row-conv-123')).toHaveTextContent('Brand new task');

    setRouteParams({ id: 'conv-456' });
    rerender(<ChatPage />);

    await waitFor(() => expect(mockGetConversation).toHaveBeenCalledWith('conv-456'));
    expect(screen.getByTestId('conversation-row-conv-123')).toHaveTextContent('Brand new task');
  });

  it('keeps a new runner conversation in its directory group while streaming', async () => {
    const existing = makeConversation('conv-existing', {
      summary: 'Existing conversation',
      cwd: '/runner/kodelet',
      runnerId: 'runner-1',
    });
    mockGetConversations.mockResolvedValue(conversationList([existing]));
    const streams = captureSubmittedStreams();
    const { container } = await renderChatWithRunner();

    await screen.findByTestId('conversation-row-conv-existing');
    sendChatMessage('Brand new task');
    await waitFor(() => expect(streams).toHaveLength(1));
    const [stream] = streams;
    await act(async () => {
      stream.onEvent({
        kind: 'conversation',
        conversation_id: stream.conversationId,
        cwd: '/runner/kodelet',
      });
    });

    expect(container.querySelectorAll('.conversation-group')).toHaveLength(1);
    expect(screen.getByRole('button', { name: /\/runner\/kodelet ?2/i })).toBeInTheDocument();
  });

  it('forks a conversation from the sidebar menu', async () => {
    mockGetConversations.mockResolvedValue(conversationList([saved]));
    render(<ChatPage />);

    fireEvent.click(await screen.findByRole('button', { name: 'More actions for Saved task' }));
    fireEvent.click(screen.getByRole('menuitem', { name: 'Copy' }));

    await waitFor(() => expect(mockForkConversation).toHaveBeenCalledWith('conv-123'));
    await waitFor(() => expect(mockNavigate).toHaveBeenCalledWith('/c/conv-copy-123'));
  });

  it('deletes the active conversation from the sidebar menu', async () => {
    setRouteParams({ id: saved.id });
    mockGetConversations.mockResolvedValue(conversationList([saved]));
    mockGetConversation.mockResolvedValue({ ...saved, messages: [], toolResults: {} });
    render(<ChatPage />);

    await waitFor(() => expect(mockGetConversation).toHaveBeenCalledWith(saved.id));
    fireEvent.click(await screen.findByRole('button', { name: 'More actions for Saved task' }));
    fireEvent.click(screen.getByRole('menuitem', { name: 'Delete' }));

    await waitFor(() => expect(mockDeleteConversation).toHaveBeenCalledWith('conv-123'));
    await waitFor(() => expect(mockNavigate).toHaveBeenCalledWith('/'));
  });

  it('groups recent chats by cwd and lets directories collapse independently', async () => {
    mockGetConversations.mockResolvedValueOnce(
      conversationList([
        ...directoryChats('/workspace/a', 6),
        ...directoryChats('/workspace/b', 4, 7),
        ...directoryChats('/workspace/c', 2, 11),
      ])
    );
    render(<ChatPage />);

    await waitFor(() => expect(mockGetConversations).toHaveBeenCalled());
    expect(screen.getByRole('button', { name: /\/workspace\/a ?6/i })).toBeInTheDocument();
    expect(screen.getByRole('button', { name: /\/workspace\/b ?4/i })).toBeInTheDocument();
    expect(screen.getByRole('button', { name: /\/workspace\/c ?2/i })).toBeInTheDocument();

    fireEvent.click(screen.getByRole('button', { name: /\/workspace\/a ?6/i }));
    await waitFor(() => expect(screen.getByText('Conversation 1')).toBeInTheDocument());

    fireEvent.click(screen.getByRole('button', { name: /\/workspace\/b ?4/i }));
    await waitFor(() => expect(screen.getByText('Conversation 7')).toBeInTheDocument());

    fireEvent.click(screen.getByRole('button', { name: /\/workspace\/b/i }));

    await waitFor(() => expect(screen.queryByText('Conversation 7')).not.toBeInTheDocument());
    expect(screen.getByText('Conversation 1')).toBeInTheDocument();

    fireEvent.click(screen.getByRole('button', { name: /\/workspace\/b/i }));
    await waitFor(() => expect(screen.getByText('Conversation 7')).toBeInTheDocument());
  });

  it('shows a compact home cwd label in recent chats and hides sidebar metadata', async () => {
    const chat = makeConversation('conv-123', {
      summary: 'Conversation 1',
      cwd: '~/workspace/kodelet',
    });
    mockGetConversation.mockResolvedValue({ ...chat, messages: [], toolResults: {} });
    mockGetConversations.mockResolvedValue(conversationList([chat]));

    setRouteParams({ id: chat.id });
    render(<ChatPage />);

    expect(
      await screen.findByRole('button', { name: /~\/workspace\/kodelet ?1/i })
    ).toBeInTheDocument();
    expect(screen.queryByText(/^ID:/)).not.toBeInTheDocument();
    expect(screen.queryByText(/^Mode:/)).not.toBeInTheDocument();
  });

  it('expands a directory in pages and can show less before the last page', async () => {
    mockGetConversations.mockResolvedValue(
      conversationList(directoryChats('/workspace/kodelet', 25))
    );
    render(<ChatPage />);

    expect(await screen.findByText('Conversation 10')).toBeInTheDocument();
    expect(screen.queryByText('Conversation 11')).not.toBeInTheDocument();
    fireEvent.click(screen.getByRole('button', { name: 'Show 10 more' }));
    expect(await screen.findByText('Conversation 20')).toBeInTheDocument();
    expect(screen.queryByText('Conversation 21')).not.toBeInTheDocument();
    expect(screen.getByRole('button', { name: 'Show 5 more' })).toBeInTheDocument();

    fireEvent.click(screen.getByRole('button', { name: 'Show less' }));
    expect(screen.queryByText('Conversation 11')).not.toBeInTheDocument();
    fireEvent.click(screen.getByRole('button', { name: 'Show 10 more' }));
    fireEvent.click(screen.getByRole('button', { name: 'Show 5 more' }));
    expect(await screen.findByText('Conversation 25')).toBeInTheDocument();
    expect(screen.queryByRole('button', { name: /Show \d+ more/ })).not.toBeInTheDocument();
    expect(screen.getByRole('button', { name: 'Show less' })).toBeInTheDocument();
  });

  it('loads older folders on demand and keeps them across polls without reopening collapsed groups', async () => {
    const recent = Array.from({ length: 100 }, (_, index) =>
      makeConversation(`recent-${index}`, { summary: `Recent ${index}`, cwd: '/workspace/current' })
    );
    const older = makeConversation('old', { summary: 'Old task', cwd: '/workspace/archive' });
    const page = createDeferred<ConversationListResponse>();
    mockGetConversations
      .mockResolvedValueOnce(conversationList(recent, { hasMore: true, total: 101 }))
      .mockReturnValueOnce(page.promise)
      .mockResolvedValue(conversationList([...recent, older]));

    render(<ChatPage />);
    const load = await screen.findByRole('button', { name: 'Load older chats' });
    expect(screen.queryByText('archive')).not.toBeInTheDocument();
    fireEvent.click(screen.getByRole('button', { name: /^current/, expanded: true }));
    fireEvent.click(load);
    expect(load).toBeDisabled();
    expect(mockGetConversations).toHaveBeenLastCalledWith(
      { limit: 200, sortBy: 'updated', sortOrder: 'desc' },
      expect.any(AbortSignal)
    );
    await act(async () => page.resolve(conversationList([...recent, older])));
    expect(screen.queryByRole('button', { name: 'Load older chats' })).not.toBeInTheDocument();
    fireEvent.click(screen.getByRole('button', { name: /^archive/, expanded: false }));
    expect(screen.getByText('Old task')).toBeVisible();

    fireEvent(document, new Event('visibilitychange'));
    await flushAsyncUpdates();
    expect(mockGetConversations).toHaveBeenCalledTimes(3);
    expect(mockGetConversations).toHaveBeenLastCalledWith(
      expect.objectContaining({ limit: 200 }),
      expect.any(AbortSignal)
    );
    expect(screen.getByText('Old task')).toBeVisible();
    expect(screen.queryByText('Recent 0')).not.toBeInTheDocument();
  });

  it('keeps the same history page available for retry after an error', async () => {
    const error = vi.spyOn(console, 'error').mockImplementation(() => undefined);
    mockGetConversations
      .mockResolvedValueOnce(conversationList([saved], { hasMore: true, total: 101 }))
      .mockRejectedValueOnce(new Error('Disconnected'))
      .mockResolvedValue(conversationList([saved]));
    try {
      render(<ChatPage />);
      fireEvent.click(await screen.findByRole('button', { name: 'Load older chats' }));
      const retry = await screen.findByRole('button', { name: 'Load older chats' });
      expect(screen.getByText('Saved task')).toBeVisible();
      expect(retry).toBeEnabled();
      fireEvent.click(retry);
      await flushAsyncUpdates();
      expect(mockGetConversations.mock.calls.map(([query]) => query.limit)).toEqual([
        100, 200, 200,
      ]);
    } finally {
      error.mockRestore();
    }
  });

  it('disables delete for the active conversation while it is streaming', async () => {
    setRouteParams({ id: saved.id });
    mockGetConversations.mockResolvedValue(conversationList([saved]));
    mockGetConversation.mockResolvedValue({
      ...saved,
      runnerId: 'runner-1',
      messages: [],
      toolResults: {},
    });
    const streams = captureSubmittedStreams();

    render(<ChatPage />);
    await waitFor(() => expect(mockGetConversation).toHaveBeenCalledWith(saved.id));
    await waitForComposer();
    sendChatMessage('continue');
    await waitFor(() => expect(streams).toHaveLength(1));
    await act(async () => streams[0].onEvent({ kind: 'conversation', conversation_id: saved.id }));

    fireEvent.click(screen.getByRole('button', { name: 'More actions for Saved task' }));
    expect(screen.getByRole('menuitem', { name: 'Delete' })).toBeDisabled();
    expect(mockDeleteConversation).not.toHaveBeenCalled();
  });
});
