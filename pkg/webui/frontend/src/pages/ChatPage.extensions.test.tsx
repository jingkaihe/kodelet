import { act, fireEvent, render, screen, waitFor } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { assert, describe, expect, it, vi } from 'vitest';
import type { ChatStreamEvent, UIWidgetEvent } from '../types';
import {
  ChatPage,
  captureConversationStreams,
  captureSubmittedStreams,
  conversationList,
  makeConversation,
  mockGetConversation,
  mockGetConversations,
  mockNavigate,
  mockRespondToUIInput,
  mockStopConversation,
  mockStreamChat,
  mockStreamConversation,
  renderChatWithRunner,
  sendChatMessage,
  setRouteParams,
  setupChatPageTests,
  waitForTerminalAccess,
} from './ChatPage.testSupport';

const agentWidget = {
  key: 'subagent-widget',
  extension_id: 'subagent',
  id: 'background-agents',
};

const task = makeConversation('conv-123', {
  summary: 'Running task',
  updatedAt: '2024-01-03T00:00:00Z',
});
const running = { ...task, isRunning: true };
const inputRequest: ChatStreamEvent = {
  kind: 'ui-input-request',
  conversation_id: task.id,
  ui_input: {
    id: 'input-1',
    title: 'Need background input',
    message: 'Answer for background run',
  },
};

const openTask = async (source: 'resumed' | 'submitted') => {
  if (source === 'resumed') {
    const observers = captureConversationStreams();
    setRouteParams({ id: task.id });
    const { rerender } = render(<ChatPage />);
    await waitFor(() => expect(observers).toHaveLength(1));
    expect(observers[0].conversationId).toBe(task.id);
    return { rerender, stream: observers[0] };
  }

  const streams = captureSubmittedStreams();
  const { rerender } = await renderChatWithRunner();
  sendChatMessage('start running task');
  await waitFor(() => expect(streams).toHaveLength(1));
  const [stream] = streams;
  await act(async () => stream.onEvent({ kind: 'conversation', conversation_id: task.id }));
  return { rerender, stream };
};

const submitAnswer = async (value: string) => {
  fireEvent.change(screen.getByTestId('ui-input-response'), { target: { value } });
  fireEvent.click(screen.getByRole('button', { name: 'Submit' }));
  await waitFor(() =>
    expect(mockRespondToUIInput).toHaveBeenCalledWith('conv-123', 'input-1', {
      status: 'submitted',
      value,
    })
  );
};

describe('ChatPage extension widgets and UI requests', () => {
  setupChatPageTests();

  it.each([
    'aboveComposer',
    'belowComposer',
  ])('restores %s extension widgets folded by default and preserves fold state', async (placement) => {
    setRouteParams({ id: 'conv-123' });
    mockGetConversation.mockResolvedValue(
      makeConversation('conv-123', { messages: [], toolResults: {} })
    );
    const streams = captureConversationStreams();
    const widget: UIWidgetEvent = {
      ...agentWidget,
      placement,
      frame: {
        sequence: 4,
        lines: [
          {
            spans: [
              { text: 'Background agents', style: { bold: true } },
              { text: '  1 active', style: { dim: true } },
            ],
          },
          {
            spans: [
              { text: '● Inspect authentication', style: { foreground: 'cyan' } },
              { text: '  running', style: { foreground: '#179299', italic: true } },
            ],
          },
        ],
      },
    };

    render(<ChatPage />);

    await waitFor(() => expect(streams).toHaveLength(1));
    const [stream] = streams;
    await act(async () => {
      stream.onEvent({
        kind: 'ui-widgets',
        conversation_id: 'conv-123',
        ui_widgets: [widget],
      });
    });

    expect(screen.getByTestId(`extension-widgets-${placement}`)).toBeInTheDocument();
    expect(screen.getByTestId('extension-widget-subagent-widget')).toHaveClass(
      'extension-widget-frame'
    );
    expect(screen.getByText(/Background agents/).closest('.extension-widget-line')).toHaveClass(
      'extension-widget-line-header'
    );
    const widgetToggle = screen.getByRole('button', { name: /Background agents/ });
    expect(widgetToggle).toHaveAttribute('aria-expanded', 'false');
    expect(screen.queryByText(/Inspect authentication/)).not.toBeInTheDocument();
    fireEvent.click(widgetToggle);
    expect(widgetToggle).toHaveAttribute('aria-expanded', 'true');
    expect(screen.getByText(/Inspect authentication/)).toHaveStyle({ color: 'var(--tui-teal)' });
    expect(screen.getByText('running')).toHaveStyle({ color: '#179299', fontStyle: 'italic' });
    expect(document.getElementById(widgetToggle.getAttribute('aria-controls') || '')).toHaveClass(
      'extension-widget-content'
    );

    const update = (ui_widget: UIWidgetEvent) => {
      stream.onEvent({ kind: 'ui-widget', conversation_id: 'conv-123', ui_widget });
    };
    const header = widget.frame.lines[0];
    await act(async () => {
      update({ ...widget, frame: { sequence: 5, lines: [header, 'Expanded widget update'] } });
    });
    expect(widgetToggle).toHaveAttribute('aria-expanded', 'true');
    expect(screen.getByText('Expanded widget update')).toBeVisible();

    widgetToggle.focus();
    await userEvent.keyboard('{Enter}');
    await act(async () => {
      update({ ...widget, frame: { sequence: 6, lines: [header, 'Collapsed widget update'] } });
    });
    expect(widgetToggle).toHaveAttribute('aria-expanded', 'false');
    expect(screen.queryByText('Collapsed widget update')).not.toBeInTheDocument();
    await userEvent.keyboard('{Enter}');
    expect(widgetToggle).toHaveAttribute('aria-expanded', 'true');
    expect(screen.getByText('Collapsed widget update')).toBeVisible();

    const restarted = {
      ...widget,
      generation: '0:2',
      frame: { sequence: 1, lines: ['Restarted agent generation'] },
    };
    await act(async () => {
      update(restarted);
      update({ ...widget, generation: '0:1', frame: { sequence: 5, lines: [] }, removed: true });
    });

    expect(screen.getByText('Restarted agent generation')).toBeInTheDocument();
    expect(
      screen.queryByRole('button', { name: 'Restarted agent generation' })
    ).not.toBeInTheDocument();
    expect(
      screen
        .getByTestId('extension-widget-subagent-widget')
        .querySelector('.extension-widget-content')
    ).toBeNull();

    await act(async () => {
      update({ ...restarted, frame: { sequence: 3, lines: [] }, removed: true });
      update({ ...restarted, frame: { sequence: 2, lines: ['Delayed stale update'] } });
    });

    expect(screen.queryByText('Restarted agent generation')).not.toBeInTheDocument();
    expect(screen.queryByText('Delayed stale update')).not.toBeInTheDocument();
  });

  it('keeps a background-agent widget visible after the parent turn completes', async () => {
    setRouteParams({ id: 'conv-123' });
    const streams = captureConversationStreams();
    mockGetConversation.mockResolvedValue(
      makeConversation('conv-123', {
        runnerId: 'runner-1',
        messages: [],
        toolResults: {},
      })
    );
    const widget: UIWidgetEvent = {
      ...agentWidget,
      placement: 'aboveComposer',
      frame: { sequence: 1, lines: ['Background agents  1 active'] },
    };
    mockStreamChat.mockImplementation(async (_request, options) => {
      const onEvent = (options as { onEvent: (event: ChatStreamEvent) => void }).onEvent;
      onEvent({
        kind: 'ui-widget',
        conversation_id: 'conv-123',
        ui_widget_revision: '100:1',
        ui_widget: widget,
      });
      onEvent({ kind: 'done', conversation_id: 'conv-123' });
    });

    render(<ChatPage />);
    await waitFor(() => expect(mockGetConversation).toHaveBeenCalledWith('conv-123'));
    sendChatMessage('delegate this task');

    await waitFor(() => expect(mockStreamChat).toHaveBeenCalled());
    await waitFor(() =>
      expect(screen.getByTestId('extension-widgets-aboveComposer')).toHaveTextContent(
        'Background agents 1 active'
      )
    );
    expect(screen.queryByRole('button', { name: 'Stop' })).not.toBeInTheDocument();
    await waitFor(() => expect(streams.length).toBeGreaterThanOrEqual(2));
    const observer = streams[streams.length - 1];
    const clearWidgets = (revision: string) =>
      act(async () => {
        observer.onEvent({
          kind: 'ui-widgets',
          conversation_id: 'conv-123',
          ui_widget_revision: revision,
          ui_widgets: [],
        });
      });
    await clearWidgets('100:0');

    expect(screen.getByTestId('extension-widgets-aboveComposer')).toHaveTextContent(
      'Background agents 1 active'
    );

    await clearWidgets('100:2');

    expect(screen.queryByTestId('extension-widgets-aboveComposer')).not.toBeInTheDocument();

    await act(async () => {
      observer.onEvent({
        kind: 'ui-widget',
        conversation_id: 'conv-123',
        ui_widget_revision: '100:1',
        ui_widget: {
          ...widget,
          frame: { sequence: 1, lines: ['Delayed stale widget'] },
        },
      });
    });

    expect(screen.queryByText('Delayed stale widget')).not.toBeInTheDocument();
  });

  it('closes conversation search when a blocking UI request arrives', async () => {
    mockGetConversations.mockResolvedValue(conversationList([running]));
    const streams = captureConversationStreams();
    render(<ChatPage />);

    await waitFor(() => expect(streams).toHaveLength(1));
    const [stream] = streams;
    fireEvent.click(screen.getByTestId('sidebar-search-toggle'));
    expect(screen.getByRole('dialog', { name: 'Search conversations' })).toBeInTheDocument();

    await act(async () => stream.onEvent(inputRequest));

    expect(screen.queryByTestId('conversation-search-dialog')).not.toBeInTheDocument();
    expect(screen.getByTestId('ui-input-dialog')).toBeInTheDocument();
    await waitFor(() => expect(screen.getByTestId('ui-input-response')).toHaveFocus());

    const endRequest = (conversationId: string, requestId: string) =>
      act(async () => {
        stream.onEvent({
          kind: 'ui-request-end',
          conversation_id: conversationId,
          ui_request_id: requestId,
        });
      });
    await endRequest('other-conversation', 'input-1');
    expect(screen.getByTestId('ui-input-dialog')).toBeInTheDocument();
    await endRequest('conv-123', 'old-input');
    expect(screen.getByTestId('ui-input-dialog')).toBeInTheDocument();
    await endRequest('conv-123', 'input-1');
    expect(screen.queryByTestId('ui-input-dialog')).not.toBeInTheDocument();
    expect(mockRespondToUIInput).not.toHaveBeenCalled();
    expect(mockStopConversation).not.toHaveBeenCalled();
  });

  it('shows blocking UI prompts from background running conversations', async () => {
    vi.stubGlobal(
      'matchMedia',
      vi.fn().mockImplementation((query: string) => ({
        matches: query === '(max-width: 1023px)' || query === '(max-width: 1180px)',
        media: query,
        onchange: null,
        addEventListener: vi.fn(),
        removeEventListener: vi.fn(),
        addListener: vi.fn(),
        removeListener: vi.fn(),
        dispatchEvent: vi.fn(),
      }))
    );
    const current = makeConversation('conv-456', {
      summary: 'Current task',
      updatedAt: '2024-01-02T00:00:00Z',
    });
    mockGetConversations.mockResolvedValue(conversationList([running, current]));
    mockGetConversation.mockResolvedValue({
      ...current,
      runnerId: 'runner-1',
      messages: [],
      toolResults: {},
    });
    const streams = captureConversationStreams();

    setRouteParams({ id: 'conv-456' });
    render(<ChatPage />);

    await waitFor(() =>
      expect(mockStreamConversation).toHaveBeenCalledWith('conv-123', expect.any(Object))
    );
    await waitForTerminalAccess();
    fireEvent.click(screen.getByTestId('workspace-tools-toggle'));
    await screen.findByTestId('terminal-panel');

    const background = streams.find((stream) => stream.conversationId === task.id);
    assert.isDefined(background);
    await act(async () => background.onEvent(inputRequest));

    expect(screen.getByTestId('ui-input-dialog')).toBeInTheDocument();
    expect(screen.getByText('Need background input')).toBeInTheDocument();
    expect(screen.getByTestId('chat-layout')).toHaveAttribute('inert');
    await waitFor(() => expect(screen.getByTestId('ui-input-response')).toHaveFocus());
    fireEvent.keyDown(screen.getByTestId('ui-input-response'), { key: 'Tab' });
    expect(screen.getByTestId('ui-input-response')).toHaveFocus();

    await submitAnswer('yes');
  });

  it.each([
    'resumed',
    'submitted',
  ] as const)('answers a blocking prompt from a %s stream after switching conversations', async (source) => {
    const other = makeConversation('conv-456', {
      summary: 'Other task',
      updatedAt: '2024-01-02T00:00:00Z',
    });
    mockGetConversations.mockResolvedValue(conversationList([task, other]));
    mockGetConversation.mockImplementation(async (id: string) => ({
      ...(id === other.id ? other : task),
      messages: [],
      toolResults: {},
    }));

    const { rerender, stream } = await openTask(source);
    fireEvent.click(screen.getByText('Other task'));
    expect(mockNavigate).toHaveBeenCalledWith('/c/conv-456');
    setRouteParams({ id: other.id });
    rerender(<ChatPage />);
    await waitFor(() => expect(mockGetConversation).toHaveBeenCalledWith(other.id));

    await act(async () => stream.onEvent(inputRequest));
    expect(screen.getByTestId('ui-input-dialog')).toBeInTheDocument();
    expect(screen.getByText('Need background input')).toBeInTheDocument();
    await submitAnswer('ok');
  });
});
