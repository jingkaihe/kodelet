import { act, fireEvent, render, screen } from '@testing-library/react';
import { afterEach, describe, expect, it, vi } from 'vitest';
import type { ConversationListResponse } from '../types';
import {
  ChatPage,
  captureConversationStreams,
  conversationList,
  createDeferred,
  flushAsyncUpdates,
  makeConversation,
  mockGetConversations,
  mockNavigate,
  setupChatPageTests,
} from './ChatPage.testSupport';

const alpha = makeConversation('conv-a', {
  summary: 'Alpha conversation',
  updatedAt: '2024-01-02T00:00:00Z',
});
const beta = makeConversation('conv-b', { summary: 'Beta conversation' });
const recent = makeConversation('conv-recent', {
  summary: 'Recent conversation',
  updatedAt: '2024-01-02T00:00:00Z',
});

const openSearch = async () => {
  vi.useFakeTimers();
  render(<ChatPage />);
  await flushAsyncUpdates();
  fireEvent.click(screen.getByTestId('sidebar-search-toggle'));
  return screen.getByRole('searchbox', { name: 'Search conversations' });
};

const runSearchDebounce = () => act(async () => vi.advanceTimersByTimeAsync(200));

const searchFor = async (term: string) => {
  const input = await openSearch();
  fireEvent.change(input, { target: { value: term } });
  await runSearchDebounce();
  expect(mockGetConversations).toHaveBeenLastCalledWith(
    expect.objectContaining({ searchTerm: term })
  );
  return input;
};

describe('ChatPage conversation search', () => {
  setupChatPageTests();
  afterEach(() => {
    vi.useRealTimers();
  });

  it('searches conversations and filters them by workspace', async () => {
    const match = { ...beta, cwd: '/workspace/b' };
    mockGetConversations
      .mockResolvedValueOnce(
        conversationList([{ ...alpha, cwd: '/workspace/a' }, match], {
          cwds: ['/workspace/a', '/workspace/b', '/workspace/archive'],
        })
      )
      .mockResolvedValue(conversationList([match]));

    const input = await openSearch();
    const filters = { limit: 100, sortBy: 'updated', sortOrder: 'desc' };
    expect(mockGetConversations).toHaveBeenCalledWith(filters, expect.any(AbortSignal));
    expect(screen.getByRole('dialog', { name: 'Search conversations' })).toBeInTheDocument();
    expect(screen.getByRole('option', { name: '/workspace/archive' })).toBeInTheDocument();
    fireEvent.change(input, { target: { value: 'beta' } });
    await runSearchDebounce();

    expect(mockGetConversations).toHaveBeenLastCalledWith({
      ...filters,
      searchTerm: 'beta',
      cwd: '',
    });
    expect(screen.getByText('Beta conversation')).toBeInTheDocument();
    expect(screen.getByTestId('conversation-row-conv-a')).toBeInTheDocument();

    fireEvent.change(screen.getByLabelText('Search workspace'), {
      target: { value: '/workspace/b' },
    });
    await flushAsyncUpdates();
    expect(mockGetConversations).toHaveBeenLastCalledWith({
      ...filters,
      searchTerm: 'beta',
      cwd: '/workspace/b',
    });

    fireEvent.click(screen.getByRole('button', { name: /Beta conversation/i }));
    await flushAsyncUpdates();
    expect(screen.queryByTestId('conversation-search-dialog')).not.toBeInTheDocument();
    expect(mockNavigate).toHaveBeenCalledWith('/c/conv-b');
    expect(mockGetConversations).toHaveBeenCalledTimes(3);
  });

  it('ignores an in-flight search after the search term changes', async () => {
    const pending = createDeferred<ConversationListResponse>();
    mockGetConversations
      .mockResolvedValueOnce(conversationList([]))
      .mockReturnValueOnce(pending.promise)
      .mockResolvedValueOnce(conversationList([beta]));

    const input = await searchFor('alpha');
    fireEvent.change(input, { target: { value: 'beta' } });
    await act(async () => pending.resolve(conversationList([alpha])));
    expect(mockGetConversations).toHaveBeenCalledTimes(2);
    expect(screen.queryByText('Alpha conversation')).not.toBeInTheDocument();

    await runSearchDebounce();
    expect(screen.getByText('Beta conversation')).toBeInTheDocument();
  });

  it('loads additional pages of conversation search results', async () => {
    mockGetConversations
      .mockResolvedValueOnce(conversationList([]))
      .mockResolvedValueOnce(conversationList([alpha], { total: 2, hasMore: true }))
      .mockResolvedValueOnce(conversationList([beta], { total: 2, offset: 1 }));

    await searchFor('conversation');
    expect(screen.getByRole('button', { name: /Alpha conversation/i })).toBeInTheDocument();
    fireEvent.click(screen.getByRole('button', { name: 'Load more' }));
    await flushAsyncUpdates();
    expect(mockGetConversations).toHaveBeenLastCalledWith({
      searchTerm: 'conversation',
      cwd: '',
      limit: 100,
      offset: 1,
      sortBy: 'updated',
      sortOrder: 'desc',
    });
    expect(screen.getByRole('button', { name: /Alpha conversation/i })).toBeInTheDocument();
    expect(screen.getByRole('button', { name: /Beta conversation/i })).toBeInTheDocument();
    expect(screen.queryByRole('button', { name: 'Load more' })).not.toBeInTheDocument();
  });

  it('clears the indexing notice and restores recent conversations without an empty search', async () => {
    const filtered = makeConversation('conv-filtered', { summary: 'Filtered conversation' });
    mockGetConversations
      .mockResolvedValueOnce(conversationList([recent]))
      .mockResolvedValueOnce(conversationList([filtered], { searchPending: 42 }));

    await searchFor('filtered');
    expect(screen.getByText('Filtered conversation')).toBeInTheDocument();
    expect(screen.getByRole('status')).toHaveTextContent(
      'Still indexing 42 saved conversations, so some matches may be missing.'
    );
    expect(mockGetConversations).toHaveBeenCalledTimes(2);
    fireEvent.click(screen.getByRole('button', { name: 'Clear conversation search' }));
    expect(screen.queryByRole('status')).not.toBeInTheDocument();
    await runSearchDebounce();
    expect(screen.getAllByText('Recent conversation')).toHaveLength(2);
    expect(mockGetConversations).toHaveBeenCalledTimes(2);
  });

  it('keeps background stream subscriptions active while search results are filtered', async () => {
    const running = makeConversation('conv-running', {
      summary: 'Running conversation',
      updatedAt: '2024-01-02T00:00:00Z',
      cwd: '/workspace/a',
      isRunning: true,
    });
    const match = { ...beta, cwd: '/workspace/b' };
    mockGetConversations
      .mockResolvedValueOnce(conversationList([running, match]))
      .mockResolvedValueOnce(conversationList([match]));
    const subscriptions = captureConversationStreams();

    const input = await openSearch();
    const [subscription] = subscriptions;
    expect(subscription.conversationId).toBe('conv-running');
    fireEvent.change(input, { target: { value: 'beta' } });
    await runSearchDebounce();

    expect(mockGetConversations).toHaveBeenLastCalledWith({
      searchTerm: 'beta',
      cwd: '',
      limit: 100,
      sortBy: 'updated',
      sortOrder: 'desc',
    });
    expect(subscription.signal.aborted).toBe(false);
    expect(screen.getByTestId('conversation-row-conv-running')).toBeInTheDocument();
    expect(screen.getByRole('button', { name: /Beta conversation/i })).toBeInTheDocument();
  });

  it('shows conversation search failures without replacing the sidebar list', async () => {
    const consoleError = vi.spyOn(console, 'error').mockImplementation(() => undefined);
    mockGetConversations
      .mockResolvedValueOnce(conversationList([alpha]))
      .mockRejectedValueOnce(new Error('Search is temporarily unavailable'));

    try {
      await searchFor('needle');
      expect(screen.getByRole('alert')).toHaveTextContent('Search is temporarily unavailable');
      expect(screen.getByTestId('conversation-row-conv-a')).toBeInTheDocument();
      expect(
        screen.queryByRole('button', { name: /Alpha conversation · No directory/i })
      ).not.toBeInTheDocument();
    } finally {
      consoleError.mockRestore();
    }
  });

  it('keeps a selected search result visible in the recent conversation list', async () => {
    const found = makeConversation('conv-found', {
      summary: 'Found conversation',
      updatedAt: '2024-01-03T00:00:00Z',
      cwd: '/workspace/a',
    });
    mockGetConversations
      .mockResolvedValueOnce(conversationList([{ ...recent, cwd: '/workspace/a' }], { total: 2 }))
      .mockResolvedValueOnce(conversationList([found]));

    await searchFor('found');
    fireEvent.click(screen.getByRole('button', { name: /Found conversation/i }));
    expect(screen.getByTestId('conversation-row-conv-found')).toBeInTheDocument();
    expect(mockNavigate).toHaveBeenCalledWith('/c/conv-found');
  });
});
