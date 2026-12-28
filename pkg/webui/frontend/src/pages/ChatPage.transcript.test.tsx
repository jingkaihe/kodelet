import { act, fireEvent, render, screen, waitFor } from '@testing-library/react';
import { describe, expect, it, vi } from 'vitest';
import type { CompactionMarker, Conversation } from '../types';
import {
  ChatPage,
  captureConversationStreams,
  createDeferred,
  flushAsyncUpdates,
  makeConversation,
  mockGetConversation,
  mockStreamConversation,
  setRouteParams,
  setupChatPageTests,
} from './ChatPage.testSupport';

describe('ChatPage transcript statistics and scrolling', () => {
  setupChatPageTests();

  it('keeps the selected transcript and session when another tab finishes loading late', async () => {
    const slow = createDeferred<Conversation>();
    const chat = (id: string) =>
      makeConversation(id, {
        runnerId: 'runner-1',
        messages: [{ role: 'user', content: `Message for ${id}` }],
        session: { metadata: { 'composer.placeholder': `Ask ${id}` } },
      });
    mockGetConversation.mockResolvedValue(chat('next')).mockReturnValueOnce(slow.promise);
    setRouteParams({ id: 'first' });
    const { rerender } = render(<ChatPage />);
    setRouteParams({ id: 'next' });
    rerender(<ChatPage />);
    await screen.findByText('Message for next');
    await act(async () => slow.resolve(chat('first')));
    expect(screen.getByText('Message for next')).toBeVisible();
    expect(screen.getByTestId('composer-textarea')).toHaveAttribute('placeholder', 'Ask next');
  });

  it('preserves extension attribution on load, live updates, and completion reload', async () => {
    setRouteParams({ id: 'conv-123' });
    const saved: Conversation = {
      id: 'conv-123',
      createdAt: '',
      updatedAt: '',
      messageCount: 2,
      messages: [
        { role: 'user', content: 'same words', extensionId: 'reminders' },
        { role: 'user', content: 'same words' },
      ],
    };
    mockGetConversation.mockResolvedValueOnce(saved).mockResolvedValue({
      ...saved,
      messageCount: 3,
      messages: [
        ...(saved.messages || []),
        { role: 'user', content: 'new notice', extensionId: 'reminders' },
      ],
    });
    const streams = captureConversationStreams();
    render(<ChatPage />);
    await waitFor(() => expect(streams).toHaveLength(1));
    expect(screen.getByText('Extension: reminders')).toBeVisible();
    expect(screen.getAllByText('You')).toHaveLength(1);
    expect(screen.getAllByText('same words')).toHaveLength(2);
    await act(async () => {
      streams[0].onEvent({ kind: 'conversation', conversation_id: 'conv-123' });
      streams[0].onEvent({
        kind: 'user-message',
        content: 'new notice',
        extensionId: 'reminders',
      });
    });
    expect(screen.getAllByText('Extension: reminders')).toHaveLength(2);
    await act(async () => {
      streams[0].onEvent({ kind: 'done', conversation_id: 'conv-123' });
    });
    await waitFor(() => expect(mockGetConversation).toHaveBeenCalledTimes(2));
    expect(screen.getAllByText('Extension: reminders')).toHaveLength(2);
    expect(screen.getAllByText('You')).toHaveLength(1);
    expect(screen.getAllByText('new notice')).toHaveLength(1);
  });

  it('preserves compaction markers and old chat through live updates and completion reload', async () => {
    setRouteParams({ id: 'conv-123' });
    const apiCompaction: CompactionMarker = { id: 'compact-1', method: 'api', createdAt: '' };
    const summaryCompaction: CompactionMarker = {
      id: 'compact-2',
      method: 'summary',
      summary: '**Progress**\n\nThe work continues.',
      createdAt: '',
    };
    const conversation: Conversation = {
      id: 'conv-123',
      createdAt: '',
      updatedAt: '',
      messageCount: 3,
      messages: [
        { role: 'user', content: 'First question.' },
        { role: 'assistant', content: 'First answer.' },
        { role: 'assistant', kind: 'context-compacted', compaction: apiCompaction, content: '' },
      ],
    };
    mockGetConversation.mockResolvedValueOnce(conversation).mockResolvedValue({
      ...conversation,
      messageCount: 6,
      messages: [
        ...(conversation.messages || []),
        {
          role: 'assistant',
          kind: 'context-compacted',
          compaction: summaryCompaction,
          content: '',
        },
        { role: 'user', content: 'Second question.' },
        { role: 'assistant', content: 'Second answer.' },
      ],
    });
    const streams = captureConversationStreams();

    const { container } = render(<ChatPage />);
    await waitFor(() => expect(streams).toHaveLength(1));
    expect(screen.getByText('Context compacted')).toBeVisible();
    expect(screen.getByText('First answer.')).toBeVisible();

    await act(async () => {
      streams[0].onEvent({ kind: 'conversation', conversation_id: 'conv-123' });
      streams[0].onEvent({ kind: 'user-message', content: 'Second question.' });
      streams[0].onEvent({
        kind: 'context-compacted',
        compaction: summaryCompaction,
        before_current_user: true,
      });
      streams[0].onEvent({ kind: 'text-delta', delta: 'Second answer.' });
      streams[0].onEvent({ kind: 'content-end' });
    });

    expect(screen.getAllByText('Context compacted')).toHaveLength(2);
    expect(screen.getByText('Progress')).not.toBeVisible();
    const marker = container.querySelector('[data-compaction-id="compact-2"]');
    expect(marker?.compareDocumentPosition(screen.getByText('Second question.'))).toBe(
      Node.DOCUMENT_POSITION_FOLLOWING
    );

    await act(async () => {
      streams[0].onEvent({ kind: 'done', conversation_id: 'conv-123' });
    });
    await waitFor(() => expect(mockGetConversation).toHaveBeenCalledTimes(2));
    expect(screen.getAllByText('Context compacted')).toHaveLength(2);
    expect(screen.getAllByText('First question.')).toHaveLength(1);
    expect(screen.getAllByText('First answer.')).toHaveLength(1);
    expect(screen.getAllByText('Second question.')).toHaveLength(1);
    expect(screen.getAllByText('Second answer.')).toHaveLength(1);
    fireEvent.click(screen.getAllByText('Context compacted')[1]);
    expect(screen.getByText('Progress')).toBeVisible();
  });

  it('shows compact statistics with expandable exact usage and cost', async () => {
    setRouteParams({ id: 'conv-123' });
    const updatedAt = new Date(Date.now() - 3 * 60 * 1000).toISOString();
    mockGetConversation.mockResolvedValue({
      id: 'conv-123',
      createdAt: '2023-01-02T11:00:00Z',
      updatedAt,
      messageCount: 1,
      messages: [
        {
          role: 'user',
          content: 'hello',
        },
      ],
      toolResults: {},
      usage: {
        currentContextWindow: 14200,
        maxContextWindow: 272000,
        inputTokens: 1200,
        outputTokens: 340,
        cacheReadInputTokens: 8000,
        cacheCreationInputTokens: 2200,
        inputCost: 4,
        outputCost: 2,
        cacheCreationCost: 0,
        cacheReadCost: 2.2509,
      },
    });

    render(<ChatPage />);

    await waitFor(() => expect(mockGetConversation).toHaveBeenCalledWith('conv-123'));

    const meta = await screen.findByTestId('transcript-meta-strip');
    expect(meta).toHaveAttribute('aria-label', 'Conversation statistics');
    expect(meta).toHaveTextContent('ctx 5%');
    expect(meta).toHaveTextContent('in 1.2K');
    expect(meta).toHaveTextContent('out 340');
    expect(meta).toHaveTextContent('cache 8K');
    expect(meta).toHaveTextContent('cache write 2.2K');
    expect(meta).toHaveTextContent('$8.25');
    expect(meta.textContent).toContain('ctx 5% · in 1.2K · out 340 · cache 8K · cache write 2.2K');
    expect(meta.textContent).toMatch(/\d+m ago|just now/);

    const details = screen.getByTestId('transcript-meta-details');
    expect(meta.closest('details')).not.toHaveAttribute('open');
    expect(details).not.toBeVisible();
    expect(meta).not.toHaveTextContent('$8.2509');
    fireEvent.click(meta);
    expect(details).toBeVisible();
    expect(details).toHaveTextContent('14,200 / 272,000 tokens (5%)');
    expect(details).toHaveTextContent('1,200');
    expect(details).toHaveTextContent('8,000');
    expect(details).toHaveTextContent('2,200');
    expect(details).toHaveTextContent('$8.2509');
    fireEvent.click(meta);
    expect(details).not.toBeVisible();
  });

  it('updates relative conversation time without reloading the conversation', async () => {
    vi.useFakeTimers();
    vi.setSystemTime(new Date('2026-09-12T12:00:00Z'));
    setRouteParams({ id: 'conv-123' });
    mockGetConversation.mockResolvedValue({
      id: 'conv-123',
      updatedAt: '2026-09-12T11:58:30Z',
      messages: [{ role: 'user', content: 'hello' }],
      toolResults: {},
    });

    try {
      render(<ChatPage />);
      await flushAsyncUpdates();
      expect(screen.getByTestId('transcript-meta-strip')).toHaveTextContent('1m ago');

      await act(async () => {
        vi.advanceTimersByTime(30000);
      });
      expect(screen.getByTestId('transcript-meta-strip')).toHaveTextContent('2m ago');
      expect(mockGetConversation).toHaveBeenCalledTimes(1);
    } finally {
      vi.useRealTimers();
    }
  });

  it('updates compact usage metadata when a streamed usage event arrives', async () => {
    setRouteParams({ id: 'conv-123' });
    mockGetConversation.mockResolvedValue({
      id: 'conv-123',
      createdAt: '2023-01-02T11:00:00Z',
      updatedAt: '2023-01-02T11:05:00Z',
      messageCount: 1,
      messages: [
        {
          role: 'user',
          content: 'hello',
        },
      ],
      toolResults: {},
      usage: {
        currentContextWindow: 1000,
        maxContextWindow: 272000,
        inputTokens: 100,
        outputTokens: 20,
        inputCost: 0,
        outputCost: 0,
        cacheCreationCost: 0,
        cacheReadCost: 0,
      },
    });

    const streams = captureConversationStreams();

    render(<ChatPage />);

    await waitFor(() => expect(mockGetConversation).toHaveBeenCalledWith('conv-123'));
    await waitFor(() =>
      expect(mockStreamConversation).toHaveBeenCalledWith('conv-123', expect.any(Object))
    );
    expect(streams).toHaveLength(1);

    expect(screen.getByTestId('transcript-meta-strip')).toHaveTextContent('in 100');
    expect(screen.getByTestId('transcript-meta-strip')).toHaveTextContent('$0.00');
    fireEvent.click(screen.getByTestId('transcript-meta-strip'));
    expect(screen.getByTestId('transcript-meta-details')).toBeVisible();

    await act(async () => {
      streams[0].onEvent({
        kind: 'usage',
        conversation_id: 'conv-123',
        usage: {
          currentContextWindow: 2400,
          maxContextWindow: 272000,
          inputTokens: 100,
          outputTokens: 140,
          cacheReadInputTokens: 50,
          inputCost: 0.0001,
          outputCost: 0.0002,
          cacheCreationCost: 0,
          cacheReadCost: 0,
        },
      });
    });

    await waitFor(() => {
      const meta = screen.getByTestId('transcript-meta-strip');
      expect(meta).toHaveTextContent('ctx 1%');
      expect(meta).toHaveTextContent('in 100');
      expect(meta).toHaveTextContent('out 140');
      expect(meta).toHaveTextContent('cache 50');
      expect(meta).toHaveTextContent('<$0.01');
      const details = screen.getByTestId('transcript-meta-details');
      expect(details).toBeVisible();
      expect(details).toHaveTextContent('2,400 / 272,000 tokens (1%)');
      expect(details).toHaveTextContent('$0.0003');
    });

    expect(mockStreamConversation).toHaveBeenCalledTimes(1);

    await act(async () => {
      streams[0].onEvent({
        kind: 'text-delta',
        conversation_id: 'conv-123',
        delta: 'stream continues',
      });
    });

    expect(screen.getByText('stream continues')).toBeInTheDocument();
  });

  const renderScrollingTranscript = async () => {
    setRouteParams({ id: 'conv-123' });

    mockGetConversation.mockResolvedValue({
      id: 'conv-123',
      createdAt: '2024-01-01T00:00:00Z',
      updatedAt: '2024-01-01T00:00:00Z',
      messageCount: 1,
      messages: [
        {
          role: 'user',
          content: 'Existing conversation',
        },
      ],
      toolResults: {},
    });

    const streams = captureConversationStreams();

    render(<ChatPage />);

    await waitFor(() => expect(streams).toHaveLength(1));

    const scrollIntoView = vi.mocked(window.HTMLElement.prototype.scrollIntoView);
    scrollIntoView.mockClear();

    const transcriptScroll = screen.getByTestId('chat-transcript-scroll');
    const dimensions = { height: 1500, viewport: 500 };
    Object.defineProperties(transcriptScroll, {
      clientHeight: { configurable: true, get: () => dimensions.viewport },
      scrollHeight: { configurable: true, get: () => dimensions.height },
    });
    const emitText = async (delta: string) =>
      act(async () => {
        streams[0].onEvent({ kind: 'text-delta', conversation_id: 'conv-123', delta });
      });
    await emitText('Initial response. ');
    expect(transcriptScroll.scrollTop).toBe(1000);
    return { transcriptScroll, dimensions, emitText, scrollIntoView };
  };

  it('only follows streamed updates while the reader is near the bottom', async () => {
    const { transcriptScroll, dimensions, emitText, scrollIntoView } =
      await renderScrollingTranscript();
    transcriptScroll.scrollTop = 200;
    fireEvent.scroll(transcriptScroll);

    dimensions.height = 2500;
    await emitText('while reading earlier content');
    expect(screen.getByText(/while reading earlier content/)).toBeInTheDocument();
    expect(transcriptScroll.scrollTop).toBe(200);

    transcriptScroll.scrollTop = 1950;
    fireEvent.scroll(transcriptScroll);
    dimensions.height = 3500;
    await emitText(' after returning to bottom');
    expect(transcriptScroll.scrollTop).toBe(3000);
    expect(scrollIntoView).not.toHaveBeenCalled();
  });

  it('keeps following through queued scroll events and content growth or shrinkage', async () => {
    const { transcriptScroll, dimensions, emitText, scrollIntoView } =
      await renderScrollingTranscript();
    for (const height of [5500, 9000]) {
      dimensions.height = height;
      // An event queued by the previous bottom adjustment sees the newer content height.
      fireEvent.scroll(transcriptScroll);
      await emitText(' more streamed text');
      expect(transcriptScroll.scrollTop).toBe(height - dimensions.viewport);
      fireEvent.scroll(transcriptScroll);
    }
    // Browser clamping after reflow is not the reader scrolling away either.
    dimensions.height = 800;
    transcriptScroll.scrollTop = 300;
    fireEvent.scroll(transcriptScroll);
    dimensions.height = 2000;
    await emitText(' content grows again');
    expect(transcriptScroll.scrollTop).toBe(1500);
    expect(scrollIntoView).not.toHaveBeenCalled();
  });

  it('pauses and resumes following when compositor movement precedes the wheel handler', async () => {
    const { transcriptScroll, dimensions, emitText } = await renderScrollingTranscript();
    transcriptScroll.scrollTop = 970;
    fireEvent.wheel(transcriptScroll, { deltaY: -30 });
    dimensions.height = 2500;
    await emitText(' while reading above');
    expect(transcriptScroll.scrollTop).toBe(970);
    fireEvent.scroll(transcriptScroll);
    dimensions.height = 3000;
    await emitText(' still reading above');
    expect(transcriptScroll.scrollTop).toBe(970);

    transcriptScroll.scrollTop = 2500;
    fireEvent.wheel(transcriptScroll, { deltaY: 1530 });
    dimensions.height = 3500;
    await emitText(' after returning to the old bottom');
    expect(transcriptScroll.scrollTop).toBe(3000);
    fireEvent.scroll(transcriptScroll);
    dimensions.height = 4000;
    await emitText(' with following resumed');
    expect(transcriptScroll.scrollTop).toBe(3500);
  });

  it('pauses on upward input even when a stream commit precedes native scrolling', async () => {
    const { transcriptScroll, dimensions, emitText } = await renderScrollingTranscript();
    fireEvent.wheel(transcriptScroll, { deltaY: -350 });
    dimensions.height = 2500;
    await emitText(' before native movement');
    expect(transcriptScroll.scrollTop).toBe(1000);
    transcriptScroll.scrollTop = 650;
    fireEvent.scroll(transcriptScroll);
    dimensions.height = 3500;
    await emitText(' after native movement');
    expect(transcriptScroll.scrollTop).toBe(650);
  });
  const makeNestedScroller = (scrollTop: number) => {
    const nested = screen.getByText('Existing conversation');
    nested.style.overflowY = 'auto';
    Object.defineProperties(nested, {
      clientHeight: { configurable: true, value: 200 },
      scrollHeight: { configurable: true, value: 400 },
      scrollTop: { configurable: true, writable: true, value: scrollTop },
    });
    return nested;
  };

  it.each([
    ['a nested scroller takes it', () => makeNestedScroller(50)],
    ['a horizontal swipe drifts vertically', null],
    ['a short transcript is already at the top', null],
  ])('keeps following when upward input cannot move the transcript because %s', async (reason, nestedTarget) => {
    const { transcriptScroll, dimensions, emitText } = await renderScrollingTranscript();
    if (reason.startsWith('a short')) {
      dimensions.height = 500;
      await emitText(' short');
      expect(transcriptScroll.scrollTop).toBe(0);
    }
    fireEvent.wheel(nestedTarget?.() ?? transcriptScroll, {
      deltaX: reason.startsWith('a horizontal') ? -80 : 0,
      deltaY: -30,
    });
    dimensions.height = 2500;
    await emitText(' more streamed text');
    expect(transcriptScroll.scrollTop).toBe(2000);
  });

  it('catches up once upward input has moved nothing within the grace period', async () => {
    const { transcriptScroll, dimensions, emitText } = await renderScrollingTranscript();
    vi.useFakeTimers();
    try {
      // A nested scroller already at its top no longer consumes upward input.
      fireEvent.wheel(makeNestedScroller(0), { deltaY: -30 });
      dimensions.height = 2500;
      await emitText(' held while input may still move the transcript');
      expect(transcriptScroll.scrollTop).toBe(1000);
      await act(async () => {
        await vi.advanceTimersByTimeAsync(250);
      });
      expect(transcriptScroll.scrollTop).toBe(2000);
    } finally {
      vi.useRealTimers();
    }
  });

  it('drops downward input that never moved the transcript before the reader scrolls up', async () => {
    const { transcriptScroll, dimensions, emitText } = await renderScrollingTranscript();
    fireEvent.wheel(transcriptScroll, { deltaY: 100 });
    transcriptScroll.scrollTop = 200;
    fireEvent.scroll(transcriptScroll);
    dimensions.height = 2500;
    await emitText(' while reading above');
    expect(transcriptScroll.scrollTop).toBe(200);
  });

  it('holds following while the transcript scrollbar is pressed', async () => {
    const { transcriptScroll, dimensions, emitText } = await renderScrollingTranscript();
    fireEvent.pointerDown(transcriptScroll);
    dimensions.height = 2500;
    await emitText(' during the press');
    expect(transcriptScroll.scrollTop).toBe(1000);
    act(() => {
      fireEvent.pointerUp(window);
    });
    expect(transcriptScroll.scrollTop).toBe(2000);

    fireEvent.pointerDown(transcriptScroll);
    dimensions.height = 3000;
    await emitText(' before the drag reaches the scroll event');
    transcriptScroll.scrollTop = 400;
    fireEvent.scroll(transcriptScroll);
    act(() => {
      fireEvent.pointerUp(window);
    });
    dimensions.height = 3500;
    await emitText(' after the drag');
    expect(transcriptScroll.scrollTop).toBe(400);

    // Pressing transcript content is not a scrollbar drag.
    transcriptScroll.scrollTop = 3000;
    fireEvent.scroll(transcriptScroll);
    fireEvent.pointerDown(screen.getByText('Existing conversation'));
    dimensions.height = 4000;
    await emitText(' while pressing content');
    expect(transcriptScroll.scrollTop).toBe(3500);
  });

  it('treats scroll keys without a focused control as transcript input', async () => {
    const { transcriptScroll, dimensions, emitText } = await renderScrollingTranscript();
    const composer = document.querySelector('textarea');
    expect(composer).not.toBeNull();
    fireEvent.keyDown(composer as HTMLTextAreaElement, { key: 'PageUp' });
    dimensions.height = 2000;
    await emitText(' while typing');
    expect(transcriptScroll.scrollTop).toBe(1500);

    fireEvent.keyDown(document.body, { key: 'PageUp' });
    dimensions.height = 2500;
    await emitText(' before the key scrolls');
    expect(transcriptScroll.scrollTop).toBe(1500);
    transcriptScroll.scrollTop = 1100;
    fireEvent.scroll(transcriptScroll);
    dimensions.height = 3000;
    await emitText(' after the key scrolls');
    expect(transcriptScroll.scrollTop).toBe(1100);
  });

  it('scrolls with vim keys outside text entry and settles following', async () => {
    const { transcriptScroll, dimensions, emitText } = await renderScrollingTranscript();
    const press = (key: string, target: Element = document.body, init: object = {}) =>
      fireEvent.keyDown(target, { key, ...init });

    // Moving up from the bottom stops following, even within the near-bottom threshold.
    press('k');
    expect(transcriptScroll.scrollTop).toBe(940);
    dimensions.height = 2000;
    await emitText(' after k');
    expect(transcriptScroll.scrollTop).toBe(940);

    press('u');
    expect(transcriptScroll.scrollTop).toBe(690);
    press('d');
    expect(transcriptScroll.scrollTop).toBe(940);
    press('j');
    expect(transcriptScroll.scrollTop).toBe(1000);

    // A lone g waits for the second; another key in between cancels it.
    press('g');
    press('j');
    press('g');
    expect(transcriptScroll.scrollTop).toBe(1060);
    press('g');
    expect(transcriptScroll.scrollTop).toBe(0);

    press('G', document.body, { shiftKey: true });
    expect(transcriptScroll.scrollTop).toBe(1500);
    dimensions.height = 2500;
    await emitText(' after G');
    expect(transcriptScroll.scrollTop).toBe(2000);

    // Text entry and modified keys keep their usual meaning.
    const composer = document.querySelector('textarea') as HTMLTextAreaElement;
    press('k', composer);
    press('k', document.body, { ctrlKey: true });
    press('u', document.body, { metaKey: true });
    expect(transcriptScroll.scrollTop).toBe(2000);
  });
});
