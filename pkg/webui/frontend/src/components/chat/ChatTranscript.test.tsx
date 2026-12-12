import { act, fireEvent, render, screen, within } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { marked } from 'marked';
import { afterEach, assert, beforeEach, describe, expect, it, vi } from 'vitest';
import { applyChatStreamEvent, conversationToChatMessages } from '../../features/chat/state';
import type { ChatAssistantBlock, ChatRenderMessage, ChatStreamEvent } from '../../types';
import ChatTranscript from './ChatTranscript';

const { copyToClipboardMock } = vi.hoisted(() => ({
  copyToClipboardMock: vi.fn(),
}));

vi.mock('../../utils', async (importOriginal) => {
  const actual = await importOriginal<typeof import('../../utils')>();
  return {
    ...actual,
    copyToClipboard: copyToClipboardMock,
  };
});

describe('ChatTranscript', () => {
  it('shows the same folded outcomes from live events and saved tool results', async () => {
    const time = '2026-01-01T12:00:00Z';
    const input = '{"seconds":60}';
    const sleep = {
      toolName: 'clock_sleep',
      success: true,
      outcome: 'interrupted_by_user',
      data: time,
    };
    const legacy = {
      toolName: 'unknown',
      success: false,
      metadataType: 'blocked',
      error: 'blocked by extension: policy',
    };
    let messages = applyChatStreamEvent([], {
      kind: 'tool-use',
      tool_name: 'clock_sleep',
      tool_call_id: 'sleep',
      input,
    });
    const { rerender } = render(<ChatTranscript isStreaming messages={messages} />);
    expect(screen.getByText('Waiting up to 60 seconds').closest('details')).not.toHaveAttribute(
      'open'
    );
    messages = applyChatStreamEvent(messages, {
      kind: 'tool-result',
      tool_call_id: 'sleep',
      tool_result: sleep,
    });
    messages = applyChatStreamEvent(messages, {
      kind: 'tool-use',
      tool_call_id: 'read',
      tool_name: 'file_read',
      input: '{}',
    });
    messages = applyChatStreamEvent(messages, {
      kind: 'tool-result',
      tool_call_id: 'read',
      tool_result: legacy,
    });
    const saved = conversationToChatMessages({
      id: 'outcomes',
      createdAt: '',
      updatedAt: '',
      messageCount: 1,
      messages: [
        {
          role: 'assistant',
          content: '',
          toolCalls: [
            { id: 'sleep', function: { name: 'Clock_sleep', arguments: input } },
            { id: 'read', function: { name: 'file_read', arguments: '{}' } },
          ],
        },
      ],
      toolResults: { sleep, read: legacy },
    });
    for (const transcript of [messages, saved]) {
      rerender(<ChatTranscript isStreaming={false} messages={transcript} />);
      for (const title of [
        'Wait interrupted by user message',
        'Read file · Not permitted for this turn',
      ]) {
        const row = screen.getByText(title);
        expect(row).toBeVisible();
        expect(row.closest('details')).not.toHaveAttribute('open');
        expect(row.closest('details')).not.toHaveClass('activity-card-error');
      }
      expect(screen.queryByText(/blocked by extension/i)).not.toBeInTheDocument();
      expect(screen.queryByText(time)).not.toBeInTheDocument();
    }
    await userEvent.click(screen.getByText('Wait interrupted by user message'));
    expect(screen.getByText(time)).toBeVisible();
  });

  it('labels live extension input exactly as history without attributing identical human text to it', () => {
    const messages = conversationToChatMessages({
      id: 'extensions',
      createdAt: '',
      updatedAt: '',
      messageCount: 2,
      messages: [
        { role: 'user', content: 'same words', extensionId: 'reminders' },
        { role: 'user', content: 'same words' },
      ],
    });
    expect(messages[0].extensionId).toBe('reminders');
    expect(messages[1].extensionId).toBeUndefined();
    expect(
      applyChatStreamEvent([messages[0]], {
        kind: 'user-message-display',
        content: 'same words',
      })
    ).toEqual(messages);
    let live = applyChatStreamEvent([], {
      kind: 'user-message',
      content: 'same words',
      extensionId: 'reminders',
    });
    live = applyChatStreamEvent(live, { kind: 'user-message', content: 'same words' });
    expect(live).toEqual(messages);
    const { container, rerender } = render(<ChatTranscript isStreaming messages={live} />);
    const panels = container.querySelectorAll('article');
    expect(panels).toHaveLength(2);
    expect(within(panels[0]).getByText('Extension: reminders')).toBeVisible();
    expect(within(panels[0]).queryByText('You')).not.toBeInTheDocument();
    expect(within(panels[1]).getByText('You')).toBeVisible();
    expect(screen.getAllByText('same words')).toHaveLength(2);
    rerender(<ChatTranscript isStreaming={false} messages={messages} />);
    expect(screen.getByText('Extension: reminders')).toBeVisible();
  });

  beforeEach(() => {
    copyToClipboardMock.mockReset();
  });

  it('keeps later messages mounted when a voice caption is inserted before them', () => {
    const user: ChatRenderMessage = { role: 'user', content: 'Fix it' };
    const reply: ChatRenderMessage = {
      role: 'assistant',
      blocks: [{ type: 'message', content: 'Working on it', inProgress: false }],
    };
    const { rerender } = render(<ChatTranscript isStreaming={false} messages={[user, reply]} />);
    const before = screen.getByText('Working on it');
    const caption: ChatRenderMessage = {
      id: 'call:utterance',
      anchor: 1,
      role: 'user',
      content: 'Keep going',
    };
    rerender(<ChatTranscript isStreaming={false} messages={[user, caption, reply]} />);
    expect(screen.getByText('Keep going')).toBeInTheDocument();
    expect(screen.getByText('Working on it')).toBe(before);
  });

  it('parses only changed content while streaming, including within the active turn', () => {
    let messages: ChatRenderMessage[] = [
      { role: 'user', content: 'First request' },
      { role: 'assistant', blocks: [{ type: 'message', content: 'Earlier answer' }] },
      { role: 'user', content: 'Next request' },
      {
        role: 'assistant',
        blocks: [
          { type: 'thinking', content: 'Completed thought', inProgress: false },
          { type: 'message', content: 'Completed paragraph', inProgress: false },
          { type: 'message', content: 'Streaming', inProgress: true },
        ],
      },
    ];
    const { rerender } = render(<ChatTranscript isStreaming messages={messages} />);
    const parse = vi.spyOn(marked, 'parse');
    try {
      messages = applyChatStreamEvent(messages, { kind: 'text-delta', delta: ' answer' });
      rerender(<ChatTranscript isStreaming messages={messages} />);
      expect(parse).toHaveBeenCalledTimes(1);
      expect(parse.mock.calls[0][0]).toBe('Streaming answer');
      expect(screen.getByText('Earlier answer')).toBeInTheDocument();
      expect(screen.getByText('Streaming answer')).toBeInTheDocument();
    } finally {
      parse.mockRestore();
    }
  });

  it('renders capitalized Anthropic history calls as folded inspections rather than generated images', async () => {
    const user = userEvent.setup();
    const filename = 'transcript-ansi-colors-dark.png';
    const path = `/workspace/${filename}`;
    const attachment = {
      type: 'image' as const,
      artifactId: 'art_image',
      shortCode: 'inspected_image',
      filename,
      mimeType: 'image/png',
    };
    const messages = conversationToChatMessages({
      id: 'anthropic-view-image-history',
      createdAt: '',
      updatedAt: '',
      messageCount: 2,
      provider: 'anthropic',
      messages: [
        {
          role: 'assistant',
          content: '',
          toolCalls: [
            {
              id: 'view-path',
              function: { name: 'View_image', arguments: JSON.stringify({ path }) },
            },
          ],
        },
        {
          role: 'assistant',
          content: '',
          toolCalls: [
            {
              id: 'view-artifact',
              function: {
                name: 'View_image',
                arguments: '{"artifactId":"art_image","detail":"original"}',
              },
            },
          ],
        },
      ],
      toolResults: {
        'view-path': {
          toolName: 'view_image',
          metadataType: 'view_image',
          success: true,
          metadata: { path },
          attachments: [attachment],
        },
        'view-artifact': {
          toolName: 'view_image',
          metadataType: 'view_image',
          success: true,
          metadata: { path: '', artifactId: 'art_image', detail: 'original' },
          attachments: [attachment],
        },
      },
    });
    const { container } = render(<ChatTranscript isStreaming={false} messages={messages} />);
    const labels = screen.getAllByText(`Viewed image ${filename}`);
    expect(labels).toHaveLength(2);
    expect(screen.queryByText('Generated image')).not.toBeInTheDocument();
    expect(screen.queryByText('Ran 2 tools')).not.toBeInTheDocument();
    expect(screen.queryByRole('img', { name: filename })).not.toBeInTheDocument();
    expect(labels[0].closest('details')).not.toHaveAttribute('open');
    expect(labels[1].closest('details')).not.toHaveAttribute('open');

    await user.click(labels[0]);

    expect(await screen.findByRole('img', { name: filename })).toBeVisible();
    expect(labels[1].closest('details')).not.toHaveAttribute('open');
    expect(container).not.toHaveTextContent('Artifact ID:');
  });

  describe('empty welcome', () => {
    beforeEach(() => {
      vi.useFakeTimers();
      vi.stubGlobal(
        'ResizeObserver',
        class {
          observe() {}
          disconnect() {}
        }
      );
    });

    afterEach(() => {
      vi.useRealTimers();
      vi.restoreAllMocks();
      vi.unstubAllGlobals();
    });

    it('reveals, spins and settles the particle mark only on request', () => {
      const { rerender } = render(<ChatTranscript isStreaming={false} messages={[]} />);
      const greeting = screen.getByRole('button', {
        name: 'Hello! What would you like me to work on?',
      });
      expect(vi.getTimerCount()).toBe(0);
      expect(screen.queryByRole('button', { name: /Spin the kodelet/ })).not.toBeInTheDocument();

      fireEvent.click(greeting);
      const logo = screen.getByRole('button', { name: 'Spin the kodelet particle logo' });
      const front = logo.textContent;
      act(() => vi.advanceTimersByTime(1200));
      expect(logo.textContent).not.toBe(front);
      const turning = logo.textContent;
      fireEvent.click(logo);
      expect(logo.textContent).toBe(turning);
      expect(vi.getTimerCount()).toBe(1);
      act(() => vi.advanceTimersByTime(5000));
      expect(logo.textContent).toBe(front);
      expect(vi.getTimerCount()).toBe(0);

      fireEvent.click(logo);
      act(() => vi.advanceTimersByTime(1200));
      expect(logo.textContent).not.toBe(front);
      rerender(
        <ChatTranscript isStreaming={false} messages={[{ role: 'user', content: 'Hello' }]} />
      );
      expect(vi.getTimerCount()).toBe(0);
      expect(logo).not.toBeInTheDocument();
      rerender(<ChatTranscript isStreaming={false} messages={[]} />);
      expect(screen.getByRole('button', { name: /Hello!/ })).toBeVisible();
    });

    it('maps pointer clicks to the particle raster, not the larger button', () => {
      const frames: Array<string | null> = [];
      for (const detail of [0, 1]) {
        const { container, unmount } = render(<ChatTranscript isStreaming={false} messages={[]} />);
        fireEvent.click(screen.getByRole('button', { name: /Hello!/ }));
        act(() => vi.advanceTimersByTime(6100));
        const raster = container.querySelector('.chat-welcome-particles > span');
        assert(raster);
        vi.spyOn(raster, 'getBoundingClientRect').mockReturnValue(new DOMRect(100, 60, 400, 240));
        const logo = screen.getByRole('button', { name: /Spin the kodelet/ });
        act(() => vi.advanceTimersToNextFrame());
        fireEvent.click(logo, { detail, clientX: 300, clientY: 180 });
        act(() => vi.advanceTimersByTime(200));
        frames.push(logo.textContent);
        unmount();
      }
      expect(frames[1]).toBe(frames[0]);
    });

    it('settles and cancels animation when the tab becomes hidden', () => {
      render(<ChatTranscript isStreaming={false} messages={[]} />);
      fireEvent.click(screen.getByRole('button', { name: /Hello!/ }));
      const logo = screen.getByRole('button', { name: /Spin the kodelet/ });
      const front = logo.textContent;
      act(() => vi.advanceTimersByTime(1200));
      expect(logo.textContent).not.toBe(front);
      vi.spyOn(document, 'hidden', 'get').mockReturnValue(true);
      fireEvent(document, new Event('visibilitychange'));
      expect(logo.textContent).toBe(front);
      expect(vi.getTimerCount()).toBe(0);
    });

    it.each([
      true,
      false,
    ])('allows explicit replay after reduced-motion reveal or preference change (initially %s)', (initiallyReduced) => {
      const motion = {
        ...window.matchMedia('(prefers-reduced-motion: reduce)'),
        matches: initiallyReduced,
        addEventListener: vi.fn(),
        removeEventListener: vi.fn(),
      };
      vi.mocked(window.matchMedia).mockReturnValueOnce(motion);
      const { unmount } = render(<ChatTranscript isStreaming={false} messages={[]} />);
      fireEvent.click(screen.getByRole('button', { name: /Hello!/ }));
      const logo = screen.getByRole('button', { name: /Spin the kodelet/ });
      const front = logo.textContent;
      act(() => vi.advanceTimersByTime(1200));
      const onChange = vi.mocked(motion.addEventListener).mock.calls[0][1] as EventListener;
      if (!initiallyReduced) {
        expect(logo.textContent).not.toBe(front);
        motion.matches = true;
        act(() => onChange(new Event('change')));
      }
      expect(logo.textContent).toBe(front);
      expect(vi.getTimerCount()).toBe(0);

      fireEvent.click(logo);
      act(() => vi.advanceTimersByTime(1600));
      expect(logo.textContent).not.toBe(front);
      unmount();
      expect(vi.getTimerCount()).toBe(0);
      expect(motion.removeEventListener).toHaveBeenCalledWith('change', onChange);
    });

    it('does not offer the welcome interaction while a turn is running', () => {
      render(<ChatTranscript isStreaming={true} messages={[]} />);
      expect(screen.queryByRole('button', { name: /Hello!/ })).not.toBeInTheDocument();
      expect(screen.getByRole('status', { name: 'Kodelet is working' })).toBeVisible();
    });
  });

  it.each([
    ['user question', 'user question'],
    ['earlier answer', 'earlier answer'],
    ['follow-up question', 'follow-up question'],
    ['completed thought', 'completed thought'],
    ['completed block', 'completed block'],
    ['user question', 'earlier answer'],
  ])('preserves selection from %s to %s while other blocks stream', (startText, endText) => {
    let messages: ChatRenderMessage[] = [
      { role: 'user', content: 'Keep this **user question** selected.' },
      {
        role: 'assistant',
        blocks: [{ type: 'message', content: 'Keep this **earlier answer** selected.' }],
      },
      {
        role: 'user',
        content: [{ type: 'text', text: 'Keep this **follow-up question** selected.' }],
      },
      {
        role: 'assistant',
        blocks: [
          { type: 'thinking', content: 'Keep this **completed thought** selected.' },
          {
            type: 'message',
            content: [{ type: 'text', text: 'Keep this **completed block** selected.' }],
          },
          { type: 'thinking', content: 'Current reasoning', inProgress: true },
        ],
      },
    ];
    const { container, rerender } = render(
      <ChatTranscript isStreaming={true} messages={messages} />
    );
    const thoughts = container.querySelector('details');
    assert(thoughts);
    thoughts.open = true;

    const selection = window.getSelection();
    assert(selection);
    const startNode = screen.getByText(startText).firstChild;
    const endNode = screen.getByText(endText).firstChild;
    assert(startNode);
    assert(endNode);
    const range = document.createRange();
    range.setStart(startNode, 1);
    range.setEnd(endNode, endText.length - 1);
    selection.removeAllRanges();
    selection.addRange(range);
    const selectedText = selection.toString();
    const events: ChatStreamEvent[] = [
      { kind: 'thinking-delta', delta: ' continues' },
      { kind: 'thinking-end' },
      { kind: 'text-delta', delta: 'A live ' },
      { kind: 'text-delta', delta: '**response**.' },
      { kind: 'content-end' },
      { kind: 'done' },
    ];

    try {
      expect(selectedText).not.toBe('');
      for (const event of events) {
        messages = applyChatStreamEvent(messages, event);
        rerender(<ChatTranscript isStreaming={event.kind !== 'done'} messages={messages} />);

        expect(selection.toString()).toBe(selectedText);
        expect(selection.anchorNode).toBe(startNode);
        expect(selection.focusNode).toBe(endNode);
        expect(startNode.isConnected).toBe(true);
        expect(endNode.isConnected).toBe(true);
      }

      expect(screen.getByText('Current reasoning continues')).toBeInTheDocument();
      expect(screen.getByText('response').tagName).toBe('STRONG');
    } finally {
      selection.removeAllRanges();
    }
  });

  it('renders completed thinking blocks collapsed by default', () => {
    const { container } = render(
      <ChatTranscript
        isStreaming={false}
        messages={[
          {
            role: 'assistant',
            blocks: [
              {
                type: 'thinking',
                content: '**Plan**\n\n- inspect repo',
                inProgress: false,
              },
            ],
          },
        ]}
      />
    );

    expect(screen.getByText('Had 1 thought')).toBeVisible();
    expect(container.querySelector('details')).not.toHaveAttribute('open');
    expect(container.querySelector('.lucide-brain')).not.toBeInTheDocument();
    expect(container.querySelector('.activity-dot-thinking')).not.toBeInTheDocument();
    expect(screen.getByText('Plan')).not.toBeVisible();
    expect(container.querySelector('strong')?.textContent).toBe('Plan');
    expect(screen.getByText('inspect repo')).toBeInTheDocument();
  });

  it('renders resource reloads as non-expandable completion markers', () => {
    const { container } = render(
      <ChatTranscript
        isStreaming={false}
        messages={[
          {
            role: 'assistant',
            blocks: [{ type: 'resources-reloaded', id: 'reload-1' }],
          },
        ]}
      />
    );
    expect(screen.getByText('Resources reloaded')).toBeVisible();
    expect(
      container.querySelector('[data-resource-reload-id="reload-1"] .lucide-check')
    ).toBeInTheDocument();
    expect(container.querySelector('details')).not.toBeInTheDocument();
  });

  it('renders refused resource reloads with their reason', () => {
    const { container } = render(
      <ChatTranscript
        isStreaming={false}
        messages={[
          {
            role: 'assistant',
            blocks: [
              {
                type: 'resources-reloaded',
                id: 'reload-2',
                text: 'Resource reload refused: workers retained',
                refused: true,
              },
            ],
          },
        ]}
      />
    );
    expect(screen.getByText('Resource reload refused: workers retained')).toBeVisible();
    expect(screen.queryByText('Resources reloaded')).not.toBeInTheDocument();
    expect(
      container.querySelector('[data-resource-reload-id="reload-2"] .lucide-circle-x')
    ).toBeInTheDocument();
  });

  it.each([
    undefined,
    'Not a readable API summary',
  ])('renders API compaction with only Completed details (summary: %s)', async (summary) => {
    const user = userEvent.setup();
    render(
      <ChatTranscript
        isStreaming={false}
        messages={[
          {
            role: 'assistant',
            blocks: [
              {
                type: 'compaction',
                compaction: { id: 'compact-api', method: 'api', summary, createdAt: '' },
              },
            ],
          },
        ]}
      />
    );

    const label = screen.getByText('Context compacted');
    expect(label).toBeVisible();
    expect(label.closest('details')).not.toHaveAttribute('open');
    expect(screen.getByText('Completed')).not.toBeVisible();
    expect(screen.queryByText('Not a readable API summary')).not.toBeInTheDocument();

    await user.click(label);
    expect(screen.getByText('Completed')).toBeVisible();
  });

  it('keeps repeated summary compactions independently expandable while the chat continues', async () => {
    const user = userEvent.setup();
    const compaction = {
      id: 'compact-summary-1',
      method: 'summary' as const,
      summary:
        '**Progress**\n\n- Inspected files.\n\n<script>alert(1)</script>\n\n[bad](javascript:alert(1))',
      createdAt: '',
    };
    let messages = conversationToChatMessages({
      id: 'compacted',
      createdAt: '',
      updatedAt: '',
      messageCount: 7,
      messages: [
        { role: 'user', content: 'First question.' },
        { role: 'assistant', content: 'First answer.' },
        { role: 'assistant', kind: 'context-compacted', compaction, content: '' },
        { role: 'user', content: 'Second question.' },
        { role: 'assistant', content: 'Second answer.' },
        {
          role: 'assistant',
          kind: 'context-compacted',
          compaction: { ...compaction, id: 'compact-summary-2' },
          content: '',
        },
        { role: 'user', content: 'Third question.' },
      ],
    });
    const { container, rerender } = render(
      <ChatTranscript messages={messages} isStreaming={false} />
    );
    const labels = screen.getAllByText('Context compacted');
    const progress = screen.getAllByText('Progress');
    expect(labels).toHaveLength(2);
    expect(screen.getByText('First answer.')).toBeVisible();
    expect(screen.getByText('Second answer.')).toBeVisible();
    expect(progress[0]).not.toBeVisible();
    expect(progress[1]).not.toBeVisible();
    expect(progress[0].tagName).toBe('STRONG');
    expect(container.querySelector('script')).not.toBeInTheDocument();
    expect(container.querySelector('a[href^="javascript:"]')).not.toBeInTheDocument();

    await user.click(labels[0]);
    expect(progress[0]).toBeVisible();
    expect(progress[1]).not.toBeVisible();

    messages = applyChatStreamEvent(messages, { kind: 'context-compacted', compaction });
    messages = applyChatStreamEvent(messages, { kind: 'text-delta', delta: 'Third answer.' });
    rerender(<ChatTranscript messages={messages} isStreaming={true} />);

    expect(screen.getAllByText('Context compacted')).toHaveLength(2);
    expect(progress[0]).toBeVisible();
    expect(progress[1]).not.toBeVisible();
    expect(screen.getByText('Third answer.')).toBeVisible();
    await user.click(screen.getAllByText('Context compacted')[1]);
    expect(progress[1]).toBeVisible();
  });

  it('normalizes persisted thinking markdown so summary headings are split onto separate paragraphs', () => {
    const { container } = render(
      <ChatTranscript
        isStreaming={false}
        messages={[
          {
            role: 'assistant',
            blocks: [
              {
                type: 'thinking',
                content:
                  'I can use sentence case and prettify the tool names.**Improving tool text clarity**\n\nI should focus on the essence.',
                inProgress: false,
              },
            ],
          },
        ]}
      />
    );

    const paragraphs = container.querySelectorAll('details .chat-prose p');

    expect(paragraphs).toHaveLength(3);
    expect(paragraphs[0]?.textContent).toBe('I can use sentence case and prettify the tool names.');
    expect(paragraphs[1]?.textContent).toBe('Improving tool text clarity');
    expect(paragraphs[2]?.textContent).toBe('I should focus on the essence.');
  });

  it('renders inline backtick markdown as inline code within prose', () => {
    const { container } = render(
      <ChatTranscript
        isStreaming={false}
        messages={[
          {
            role: 'assistant',
            blocks: [
              {
                type: 'message',
                content:
                  'Run `go test ./pkg/controlplane -run TestServer_convertToWebMessages -count=1` and inspect `pkg/controlplane/server.go`.',
              },
            ],
          },
        ]}
      />
    );

    const paragraph = container.querySelector('.chat-prose p');
    const codeSpans = container.querySelectorAll('.chat-prose p code');

    expect(paragraph).toBeInTheDocument();
    expect(codeSpans).toHaveLength(2);
    expect(codeSpans[0]?.textContent).toBe(
      'go test ./pkg/controlplane -run TestServer_convertToWebMessages -count=1'
    );
    expect(codeSpans[1]?.textContent).toBe('pkg/controlplane/server.go');
    expect(container.querySelector('.chat-prose pre')).toBeNull();
  });

  it('highlights fenced TypeScript and copies code separately from the full message', () => {
    const code = '// Keep the source intact.\nconst theme: string = "warm";\n';
    const content = `Here is the example:\n\n\`\`\`typescript\n${code}\`\`\``;
    const { container } = render(
      <ChatTranscript
        isStreaming={false}
        messages={[{ role: 'assistant', blocks: [{ type: 'message', content }] }]}
      />
    );

    const block = container.querySelector('.chat-code-block');
    const codeElement = block?.querySelector('pre > code');
    const copyCode = screen.getByRole('button', { name: 'Copy code' });
    expect(codeElement).toHaveClass('language-typescript');
    expect(codeElement?.textContent).toBe(code);
    expect(codeElement?.querySelector('.token.keyword')).toHaveTextContent('const');
    expect(codeElement?.querySelector('.token.string')).toHaveTextContent('"warm"');
    expect(block).toContainElement(copyCode);
    expect(container.querySelector('.chat-prose')).not.toHaveClass('pr-12');

    fireEvent.click(copyCode);
    expect(copyToClipboardMock).toHaveBeenLastCalledWith(code);
    fireEvent.click(screen.getByRole('button', { name: 'Copy to clipboard' }));
    expect(copyToClipboardMock).toHaveBeenLastCalledWith(content);
  });

  it.each(['html', 'unknown-language', ''])('keeps %j code escaped and copyable', (language) => {
    const code = '<img src=x onerror="alert(1)"> & <script>alert(2)</script>\n';
    const { container } = render(
      <ChatTranscript
        isStreaming={false}
        messages={[{ role: 'user', content: `\`\`\`${language}\n${code}\`\`\`` }]}
      />
    );

    expect(container.querySelector('.chat-code-block code')?.textContent).toBe(code);
    expect(container.querySelector('img, script, [onerror]')).not.toBeInTheDocument();
    fireEvent.click(screen.getByRole('button', { name: 'Copy code' }));
    expect(copyToClipboardMock).toHaveBeenCalledWith(code);
  });

  it('updates code copy targets as fences stream and removes stale buttons', () => {
    const messages = (content: string): ChatRenderMessage[] => [
      { role: 'assistant', blocks: [{ type: 'message', content, inProgress: true }] },
    ];
    const { container, rerender } = render(
      <ChatTranscript isStreaming messages={messages('```ts\nconst value =')} />
    );
    fireEvent.click(screen.getByRole('button', { name: 'Copy code' }));
    expect(copyToClipboardMock).toHaveBeenLastCalledWith('const value =\n');

    rerender(
      <ChatTranscript
        isStreaming
        messages={messages('```ts\nconst value = 42;\n```\n\n```text\nsecond block\n```')}
      />
    );
    const buttons = screen.getAllByRole('button', { name: 'Copy code' });
    expect(buttons).toHaveLength(2);
    fireEvent.click(buttons[0]);
    expect(copyToClipboardMock).toHaveBeenLastCalledWith('const value = 42;\n');
    fireEvent.click(buttons[1]);
    expect(copyToClipboardMock).toHaveBeenLastCalledWith('second block\n');
    expect(container.querySelector('.token.number')).toHaveTextContent('42');

    rerender(<ChatTranscript isStreaming={false} messages={messages('No code now.')} />);
    expect(screen.queryByRole('button', { name: 'Copy code' })).not.toBeInTheDocument();
    expect(container.querySelector('.chat-code-block')).not.toBeInTheDocument();
  });

  it('preserves highlighted code and selection when unrelated blocks update', () => {
    const messages: ChatRenderMessage[] = [
      {
        role: 'assistant',
        blocks: [
          { type: 'message', content: '```ts\nconst value = "warm";\n```' },
          { type: 'message', content: 'Working', inProgress: true },
        ],
      },
    ];
    const { container, rerender } = render(<ChatTranscript isStreaming messages={messages} />);
    const node = container.querySelector('.token.string')?.firstChild;
    const selection = window.getSelection();
    assert(node);
    assert(selection);
    const range = document.createRange();
    range.selectNodeContents(node);
    selection.removeAllRanges();
    selection.addRange(range);

    try {
      rerender(
        <ChatTranscript
          isStreaming
          messages={applyChatStreamEvent(messages, { kind: 'text-delta', delta: ' on it.' })}
        />
      );
      expect(container.querySelector('.token.string')?.firstChild).toBe(node);
      expect(selection.toString()).toBe('"warm"');
      expect(screen.getAllByRole('button', { name: 'Copy code' })).toHaveLength(1);
    } finally {
      selection.removeAllRanges();
    }
  });

  it.each([
    ['top-level', ''],
    ['quoted', '> '],
  ])('does not reparse earlier %s bullets for marker-only streaming tails', (_, quote) => {
    const base = `${quote}* First point: ordinary text.\n${quote}* Second point: more text.\n${quote.trim()}\n`;
    const messages = (tail: string): ChatRenderMessage[] => [
      { role: 'assistant', blocks: [{ type: 'message', content: base + tail, inProgress: true }] },
    ];
    const { container, rerender } = render(<ChatTranscript isStreaming messages={messages('')} />);
    const list = screen.getByRole('list');
    const initialHTML = list.innerHTML;
    for (const tail of [quote.trim(), `${quote}* `, `${quote}* **`].filter(Boolean)) {
      rerender(<ChatTranscript isStreaming messages={messages(tail)} />);
      expect(screen.getByRole('list')).toBe(list);
      expect(list.innerHTML).toBe(initialHTML);
      expect(container.querySelector('hr')).not.toBeInTheDocument();
    }
    rerender(
      <ChatTranscript isStreaming messages={messages(`${quote}* **Next point**: more text.`)} />
    );
    expect(screen.getAllByRole('listitem')).toHaveLength(3);
    expect(screen.getByText('Next point')).toHaveProperty('tagName', 'STRONG');
  });

  it.each([
    'newline',
    'content-end',
    'stopped',
  ])('defers an ambiguous heading marker until %s', (ending) => {
    const messages = (content: string, inProgress = true): ChatRenderMessage[] => [
      { role: 'assistant', blocks: [{ type: 'message', content, inProgress }] },
    ];
    const { container, rerender } = render(
      <ChatTranscript isStreaming messages={messages('Paragraph\n---')} />
    );
    expect(screen.queryByRole('heading')).not.toBeInTheDocument();
    rerender(
      <ChatTranscript
        isStreaming={ending !== 'stopped'}
        messages={messages(
          ending === 'newline' ? 'Paragraph\n---\n' : 'Paragraph\n---',
          ending !== 'content-end'
        )}
      />
    );
    expect(container.querySelector('h2')).toHaveTextContent('Paragraph');
  });

  it.each([
    ['a list', '- Item\n\n  ```text\n  * **'],
    ['a quote', '> ```text\n> * **'],
  ])('does not hide literal markers in streamed code nested inside %s', (_, content) => {
    const { container } = render(
      <ChatTranscript
        isStreaming
        messages={[{ role: 'assistant', blocks: [{ type: 'message', content, inProgress: true }] }]}
      />
    );
    expect(container.querySelector('pre code')).toHaveTextContent('* **');
  });

  it.each([
    ['unordered', '* first item\n* second item', 'UL'],
    ['ordered', '1. first item\n2. second item', 'OL'],
  ])('renders %s markdown lists', (_, content, tagName) => {
    render(
      <ChatTranscript
        isStreaming={false}
        messages={[
          {
            role: 'assistant',
            blocks: [
              {
                type: 'message',
                content,
              },
            ],
          },
        ]}
      />
    );

    const list = screen.getByRole('list');

    expect(list.tagName).toBe(tagName);
    expect(
      within(list)
        .getAllByRole('listitem')
        .map((item) => item.textContent)
    ).toEqual(['first item', 'second item']);
  });

  it('renders markdown tables inside the bordered table surface', () => {
    render(
      <ChatTranscript
        isStreaming={false}
        messages={[
          {
            role: 'assistant',
            blocks: [
              {
                type: 'message',
                content:
                  '| Item | Status | Count |\n| --- | :--- | ---: |\n| Frontend | Complete | 2 |',
              },
            ],
          },
        ]}
      />
    );

    const table = screen.getByRole('table');

    expect(table).toHaveClass('chat-markdown-table');
    expect(table.parentElement).toHaveClass('chat-markdown-table-shell');
    expect(screen.getByRole('columnheader', { name: 'Status' })).toHaveAttribute('align', 'left');
    expect(screen.getByRole('cell', { name: '2' })).toHaveAttribute('align', 'right');
  });

  it('renders long markdown links inside chat prose', () => {
    const longURL = `https://example.com/${'very-long-path-segment'.repeat(12)}`;
    const { container } = render(
      <ChatTranscript
        isStreaming={false}
        messages={[
          {
            role: 'assistant',
            blocks: [
              {
                type: 'message',
                content: `[${longURL}](${longURL})`,
              },
            ],
          },
        ]}
      />
    );

    const link = container.querySelector('.chat-prose a');

    expect(link).toBeInTheDocument();
    expect(link).toHaveTextContent(longURL);
    expect(link).toHaveAttribute('href', longURL);
  });

  it('escapes raw HTML and rejects unsafe Markdown URLs in user and assistant content', () => {
    const content = [
      '<img src="x" onerror="alert(1)">',
      '',
      '[Unsafe link](javascript:alert%281%29)',
      '',
      '[Encoded link](java&#x73;cript:alert%281%29)',
      '',
      '![Unsafe image](javascript:alert%281%29)',
      '',
      '[Safe link](https://example.com)',
    ].join('\n');
    const { container } = render(
      <ChatTranscript
        isStreaming={false}
        messages={[
          { role: 'user', content },
          { role: 'assistant', blocks: [{ type: 'message', content }] },
        ]}
      />
    );

    expect(container.querySelector('img, script, [onerror]')).not.toBeInTheDocument();
    expect(screen.getAllByText('<img src="x" onerror="alert(1)">')).toHaveLength(2);
    expect(screen.getAllByRole('link')).toHaveLength(2);
    for (const link of screen.getAllByRole('link', { name: 'Safe link' })) {
      expect(link).toHaveAttribute('href', 'https://example.com');
    }
  });

  it('auto-collapses a thinking block when streaming finishes', () => {
    const { container, rerender } = render(
      <ChatTranscript
        isStreaming={true}
        messages={[
          {
            role: 'assistant',
            blocks: [
              {
                type: 'thinking',
                content: 'Inspecting the repo',
                inProgress: true,
              },
            ],
          },
        ]}
      />
    );

    expect(screen.getByText('Thinking')).toBeInTheDocument();
    expect(container.querySelector('.chat-streaming-spinner')).toHaveTextContent('⣾');
    expect(screen.getByText('Inspecting the repo')).toBeVisible();

    rerender(
      <ChatTranscript
        isStreaming={false}
        messages={[
          {
            role: 'assistant',
            blocks: [
              {
                type: 'thinking',
                content: 'Inspecting the repo',
                inProgress: false,
              },
            ],
          },
        ]}
      />
    );

    expect(screen.getByText('Had 1 thought')).toBeVisible();
    expect(container.querySelector('details')).not.toHaveAttribute('open');
    expect(screen.getByText('Inspecting the repo')).not.toBeVisible();
    expect(container.querySelector('.chat-streaming-spinner')).not.toBeInTheDocument();
  });

  it('uses the shared TUI dot spinner on in-progress thinking blocks', () => {
    const { container } = render(
      <ChatTranscript
        isStreaming={true}
        messages={[
          {
            role: 'assistant',
            blocks: [
              {
                type: 'thinking',
                content: 'Inspecting the repo',
                inProgress: true,
              },
            ],
          },
        ]}
      />
    );

    expect(screen.getByText('Thinking')).toBeInTheDocument();
    expect(container.querySelector('.chat-streaming-spinner')).toHaveTextContent('⣾');
  });

  it('groups code executions across saved provider messages without crossing thoughts, messages or turns', () => {
    const execution = (id: string) => ({
      role: 'assistant' as const,
      content: '',
      toolCalls: [{ id, function: { name: 'code_execute', arguments: '{}' } }],
    });
    const ids = ['one', 'two', 'three', 'four', 'five', 'six'];
    const messages = conversationToChatMessages({
      id: 'consecutive-code',
      createdAt: '',
      updatedAt: '',
      messageCount: 9,
      messages: [
        execution('one'),
        execution('two'),
        { role: 'assistant', content: '', thinkingTexts: ['Check the result'] },
        execution('three'),
        { role: 'assistant', content: 'Now run the tests' },
        execution('four'),
        { role: 'user', content: 'Try again' },
        execution('five'),
        execution('six'),
      ],
      toolResults: Object.fromEntries(
        ids.map((id) => [id, { toolName: 'code_execute', success: true }])
      ),
    });
    render(<ChatTranscript messages={messages} isStreaming={false} />);
    expect(screen.getAllByText('2 code executions')).toHaveLength(2);
    expect(screen.getAllByText('Code execution', { exact: true })).toHaveLength(2);
    expect(screen.getByText('Had 1 thought')).toBeVisible();
    expect(screen.getByText('Now run the tests')).toBeVisible();
  });

  it('groups consecutive completed thinking blocks into one lightweight disclosure', async () => {
    const user = userEvent.setup();
    const { container } = render(
      <ChatTranscript
        isStreaming={false}
        messages={[
          {
            role: 'assistant',
            blocks: [
              {
                type: 'thinking',
                content: 'First thought',
                inProgress: false,
              },
              {
                type: 'thinking',
                content: 'Second thought',
                inProgress: false,
              },
              {
                type: 'thinking',
                content: 'Third thought',
                inProgress: false,
              },
            ],
          },
        ]}
      />
    );

    expect(screen.getByText('Had 3 thoughts')).toBeVisible();
    expect(screen.queryByText('thought 1')).not.toBeInTheDocument();
    expect(screen.queryByText('thought 2')).not.toBeInTheDocument();
    expect(screen.queryByText('thought 3')).not.toBeInTheDocument();
    expect(screen.getByText('First thought')).not.toBeVisible();
    expect(screen.getByText('Second thought')).not.toBeVisible();
    expect(screen.getByText('Third thought')).not.toBeVisible();
    expect(container.querySelectorAll('details')).toHaveLength(1);
    expect(container.querySelector('.lucide-brain')).not.toBeInTheDocument();

    await user.click(screen.getByText('Had 3 thoughts'));

    expect(screen.getByText('First thought')).toBeVisible();
    expect(screen.getByText('Second thought')).toBeVisible();
    expect(screen.getByText('Third thought')).toBeVisible();

    await user.click(screen.getByText('Had 3 thoughts'));
    expect(screen.getByText('First thought')).not.toBeVisible();
  });

  it('shows a streaming thinking indicator between assistant blocks', () => {
    render(
      <ChatTranscript
        isStreaming={true}
        messages={[
          {
            role: 'assistant',
            blocks: [
              {
                type: 'tools',
                tools: [],
              },
            ],
          },
        ]}
      />
    );

    expect(screen.getByLabelText('Kodelet is working')).toBeInTheDocument();
    expect(screen.getByText('Following the thread…')).toBeInTheDocument();
  });

  it('does not start the fallback label timer while an activity block is visible', () => {
    const setIntervalSpy = vi.spyOn(window, 'setInterval');

    try {
      render(
        <ChatTranscript
          isStreaming={true}
          messages={[
            {
              role: 'assistant',
              blocks: [
                {
                  type: 'tools',
                  tools: [
                    {
                      callId: 'bash-1',
                      name: 'bash',
                      input: '{"command":"sleep 10"}',
                    },
                  ],
                },
              ],
            },
          ]}
        />
      );

      expect(screen.queryByLabelText('Kodelet is working')).not.toBeInTheDocument();
      expect(setIntervalSpy).toHaveBeenCalled();
      expect(setIntervalSpy.mock.calls.every(([, delay]) => delay === 125)).toBe(true);
    } finally {
      setIntervalSpy.mockRestore();
    }
  });

  it('does not show a fallback working indicator alongside streamed tool output', () => {
    render(
      <ChatTranscript
        isStreaming={true}
        messages={[
          {
            role: 'assistant',
            blocks: [
              {
                type: 'tools',
                tools: [
                  {
                    callId: 'bash-1',
                    name: 'bash',
                    input: '{"command":"npm test"}',
                    inProgress: true,
                    result: {
                      toolName: 'bash',
                      success: true,
                      metadata: { command: 'npm test', output: 'Tests in progress' },
                    },
                  },
                ],
              },
            ],
          },
        ]}
      />
    );

    expect(screen.getByText('Running 1 command')).toBeVisible();
    expect(screen.getByText('Tests in progress')).toBeVisible();
    expect(screen.getByLabelText('Tool running')).toBeVisible();
    expect(screen.queryByLabelText('Kodelet is working')).not.toBeInTheDocument();
  });

  it('renders embedded base64 images in user content', () => {
    const { container } = render(
      <ChatTranscript
        isStreaming={false}
        messages={[
          {
            role: 'user',
            content: [
              { type: 'text', text: 'what is in the image?' },
              {
                type: 'image',
                source: {
                  data: 'aGVsbG8=',
                  media_type: 'image/png',
                },
              },
            ],
          },
        ]}
      />
    );

    expect(screen.getByAltText('Uploaded content')).toHaveAttribute(
      'src',
      'data:image/png;base64,aGVsbG8='
    );
    expect(container.querySelector('.chat-uploaded-image-media')).toBeInTheDocument();
  });

  it.each([
    'javascript:alert(1)',
    'data:text/html;base64,PHNjcmlwdD4=',
    'http://[',
  ])('rejects unsafe or invalid uploaded image URLs: %s', (url) => {
    render(
      <ChatTranscript
        isStreaming={false}
        messages={[{ role: 'user', content: [{ type: 'image', image_url: { url } }] }]}
      />
    );

    expect(screen.queryByAltText('Uploaded content')).not.toBeInTheDocument();
  });

  it('escapes uploaded image URL attributes without changing the URL', () => {
    const url = 'https://example.com/image.png?x=" onerror="alert(1)&y=2';
    render(
      <ChatTranscript
        isStreaming={false}
        messages={[{ role: 'user', content: [{ type: 'image', image_url: { url } }] }]}
      />
    );

    const image = screen.getByAltText('Uploaded content');
    expect(image).toHaveAttribute('src', url);
    expect(image).not.toHaveAttribute('onerror');
  });

  it('renders slash commands as compact command cards', () => {
    const { container } = render(
      <ChatTranscript
        isStreaming={false}
        messages={[
          {
            role: 'user',
            content: [
              {
                type: 'slash-command',
                text: '/intro my name is jingkai',
                command: 'intro',
              },
            ],
          },
        ]}
      />
    );

    expect(screen.getByTestId('slash-command-card')).toBeInTheDocument();
    expect(screen.getByText('/intro my name is jingkai')).toBeInTheDocument();
    expect(container.querySelector('.lucide-square-slash')).toBeInTheDocument();
  });

  it('renders user text display overrides without command cards', () => {
    const { container } = render(
      <ChatTranscript
        isStreaming={false}
        messages={[
          {
            role: 'user',
            content: [
              {
                type: 'text',
                text: 'Inspect server resources',
              },
            ],
          },
        ]}
      />
    );

    expect(screen.queryByTestId('slash-command-card')).not.toBeInTheDocument();
    expect(screen.getByText('Inspect server resources')).toBeInTheDocument();
    expect(container.querySelector('.chat-prose')).toBeInTheDocument();
  });

  it('renders streamed steering as a regular user block', () => {
    render(
      <ChatTranscript
        isStreaming={false}
        messages={[
          {
            role: 'user',
            content: [
              { type: 'text', text: 'Use this image' },
              {
                type: 'image',
                source: {
                  data: 'aGVsbG8=',
                  media_type: 'image/png',
                },
              },
            ],
          },
        ]}
      />
    );

    expect(screen.getByText('You')).toBeInTheDocument();
    expect(screen.getByText('Use this image')).toBeInTheDocument();
    expect(screen.queryByText(/User steering/)).not.toBeInTheDocument();
    expect(screen.getByAltText('Uploaded content')).toHaveAttribute(
      'src',
      'data:image/png;base64,aGVsbG8='
    );
  });

  it('uses an icon-only copy button with an accessible label', () => {
    render(
      <ChatTranscript
        isStreaming={false}
        messages={[
          {
            role: 'assistant',
            blocks: [
              {
                type: 'message',
                content: 'Ready to copy',
              },
            ],
          },
        ]}
      />
    );

    const button = screen.getByRole('button', { name: 'Copy to clipboard' });

    expect(button).toBeInTheDocument();
    expect(button).toHaveClass(
      'opacity-0',
      'transition-opacity',
      'group-hover/message:opacity-100',
      'group-focus-within/message:opacity-100'
    );
    expect(screen.queryByRole('button', { name: 'Copy' })).not.toBeInTheDocument();
  });

  it('copies each assistant message block independently', () => {
    render(
      <ChatTranscript
        isStreaming={false}
        messages={[
          {
            role: 'assistant',
            blocks: [
              {
                type: 'message',
                content: 'First assistant message',
              },
              {
                type: 'tools',
                tools: [
                  {
                    callId: 'bash-1',
                    name: 'bash',
                    input: '{"command":"pwd"}',
                  },
                ],
              },
              {
                type: 'message',
                content: 'Second assistant message',
              },
            ],
          },
        ]}
      />
    );

    const copyButtons = screen.getAllByRole('button', { name: 'Copy to clipboard' });

    expect(copyButtons).toHaveLength(2);

    fireEvent.click(copyButtons[1]);

    expect(copyToClipboardMock).toHaveBeenCalledWith('Second assistant message');
    expect(copyToClipboardMock).not.toHaveBeenCalledWith(
      expect.stringContaining('First assistant message')
    );
    expect(copyToClipboardMock).not.toHaveBeenCalledWith(expect.stringContaining('Bash'));
  });

  it('uses a friendly transcript label for native OpenAI search tool calls', async () => {
    const { container } = render(
      <ChatTranscript
        isStreaming={false}
        messages={[
          {
            role: 'assistant',
            blocks: [
              {
                type: 'tools',
                tools: [
                  {
                    callId: 'search-1',
                    name: 'openai_web_search',
                    input: '{"type":"search","queries":["kodelet web ui"]}',
                    result: {
                      toolName: 'openai_web_search',
                      success: true,
                      metadata: {
                        status: 'completed',
                        action: 'search',
                        queries: ['kodelet web ui'],
                      },
                    },
                  },
                ],
              },
            ],
          },
        ]}
      />
    );

    await userEvent.click(screen.getByText('Ran 1 tool'));
    expect(await screen.findByText('Web search: kodelet web ui')).toBeInTheDocument();
    expect(screen.getAllByText('kodelet web ui')).toHaveLength(1);
    expect(screen.queryByText('Tools (1)')).not.toBeInTheDocument();
    expect(container.querySelectorAll('details')).toHaveLength(1);
  });

  it('shows the searched or opened target for native OpenAI search actions', async () => {
    render(
      <ChatTranscript
        isStreaming={false}
        messages={[
          {
            role: 'assistant',
            blocks: [
              {
                type: 'tools',
                tools: [
                  {
                    callId: 'search-1',
                    name: 'openai_web_search',
                    input: '{"type":"open_page","url":"https://example.com/story"}',
                    result: {
                      toolName: 'openai_web_search',
                      success: true,
                      metadata: {
                        status: 'completed',
                        action: 'open_page',
                      },
                    },
                  },
                ],
              },
            ],
          },
        ]}
      />
    );

    await userEvent.click(screen.getByText('Ran 1 tool'));
    expect(await screen.findByText('Open page: https://example.com/story')).toBeInTheDocument();
    expect(screen.getAllByText('https://example.com/story')).toHaveLength(1);
  });

  it('makes missing OpenAI open-page URLs explicit', async () => {
    render(
      <ChatTranscript
        isStreaming={false}
        messages={[
          {
            role: 'assistant',
            blocks: [
              {
                type: 'tools',
                tools: [
                  {
                    callId: 'search-1',
                    name: 'openai_web_search',
                    input: '{"type":"open_page","status":"completed"}',
                    result: {
                      toolName: 'openai_web_search',
                      success: true,
                      metadata: {
                        status: 'completed',
                        action: 'open_page',
                      },
                    },
                  },
                ],
              },
            ],
          },
        ]}
      />
    );

    await userEvent.click(screen.getByText('Ran 1 tool'));
    expect(await screen.findByText('Open page: URL unavailable')).toBeInTheDocument();
  });

  it('keeps live bash and other builtin tools in separate compact groups', () => {
    const { container } = render(
      <ChatTranscript
        isStreaming={false}
        messages={[
          {
            role: 'assistant',
            blocks: [
              {
                type: 'tools',
                tools: [
                  {
                    callId: 'bash-1',
                    name: 'bash',
                    input:
                      '{"command":"rg -n \\"ChatTranscript\\" pkg/webui/frontend/src","timeout":30,"description":"Search transcript component"}',
                  },
                  {
                    callId: 'read-1',
                    name: 'file_read',
                    input:
                      '{"file_path":"/home/jingkaihe/workspace/kodelet/pkg/webui/frontend/src/components/chat/ChatTranscript.tsx","offset":1,"line_limit":200}',
                  },
                ],
              },
            ],
          },
        ]}
      />
    );

    expect(screen.getByText('Running 1 command')).toBeVisible();
    expect(screen.queryByText('Running 1 tool')).not.toBeInTheDocument();
    expect(screen.getByText('$ rg -n "ChatTranscript" pkg/webui/frontend/src')).toBeVisible();
    expect(
      screen.getByText(
        'Read file: /home/jingkaihe/workspace/kodelet/pkg/webui/frontend/src/components/chat/ChatTranscript.tsx'
      )
    ).toBeInTheDocument();
    expect(screen.queryByText('Tools (2)')).not.toBeInTheDocument();
    expect(container.querySelectorAll('details')).toHaveLength(2);
    expect(container.querySelector('.tool-summary-text')?.textContent).not.toContain('timeout');
  });

  it('uses shared TUI spinners with dedicated skill rows and no semantic icons', () => {
    const { container } = render(
      <ChatTranscript
        isStreaming={false}
        messages={[
          {
            role: 'assistant',
            blocks: [
              {
                type: 'tools',
                tools: [
                  {
                    callId: 'bash-1',
                    name: 'bash',
                    input: '{"command":"pwd"}',
                  },
                  {
                    callId: 'patch-1',
                    name: 'apply_patch',
                    input:
                      '{"input":"*** Begin Patch\\n*** Update File: README.md\\n*** End Patch"}',
                  },
                  {
                    callId: 'skill-1',
                    name: 'skill',
                    input: '{"skill_name":"frontend-design"}',
                  },
                ],
              },
            ],
          },
        ]}
      />
    );

    expect(screen.getByText('Running 1 command')).toBeVisible();
    expect(screen.getByText('Loading skill')).toBeVisible();
    expect(screen.queryByText('Running 1 tool')).not.toBeInTheDocument();
    expect(screen.getByText('Edit file: README.md')).toBeVisible();
    expect(container.querySelectorAll('details')).toHaveLength(3);
    expect(container.querySelector('details details')).not.toBeInTheDocument();
    expect(container.querySelectorAll('summary .spinner-glyph')).toHaveLength(3);
    expect(
      container.querySelector('.tool-summary-text svg, .tool-summary-icon')
    ).not.toBeInTheDocument();
    expect(screen.getAllByLabelText('Tool running')).toHaveLength(3);
  });

  it('uses the shared spinner as the running command marker', () => {
    const { container } = render(
      <ChatTranscript
        isStreaming={false}
        messages={[
          {
            role: 'assistant',
            blocks: [
              {
                type: 'tools',
                tools: [
                  {
                    callId: 'bash-1',
                    name: 'bash',
                    input: '{"command":"sleep 10"}',
                  },
                ],
              },
            ],
          },
        ]}
      />
    );

    expect(screen.getByLabelText('Tool running')).toHaveTextContent('running');
    expect(container.querySelector('.activity-dot')).not.toBeInTheDocument();
    expect(container.querySelector('summary .spinner-glyph')).toHaveTextContent('⣾');
    expect(
      container.querySelector('.tool-summary-text svg, .tool-summary-icon')
    ).not.toBeInTheDocument();
  });

  it('keeps long running tool input previews compact', () => {
    const longPrompt = 'x'.repeat(700);
    const { container } = render(
      <ChatTranscript
        isStreaming={false}
        messages={[
          {
            role: 'assistant',
            blocks: [
              {
                type: 'tools',
                tools: [
                  {
                    callId: 'web-fetch-1',
                    name: 'web_fetch',
                    input: JSON.stringify({ url: 'https://example.com/news', prompt: longPrompt }),
                  },
                ],
              },
            ],
          },
        ]}
      />
    );

    expect(container.querySelector('.running-tool-input-preview')).toBeInTheDocument();
    expect(screen.getByText(/more characters/)).toBeInTheDocument();
    expect(screen.queryByText(longPrompt)).not.toBeInTheDocument();
  });

  it('uses bash duration as the completed activity status', async () => {
    const { container } = render(
      <ChatTranscript
        isStreaming={false}
        messages={[
          {
            role: 'assistant',
            blocks: [
              {
                type: 'tools',
                tools: [
                  {
                    callId: 'bash-1',
                    name: 'bash',
                    input: '{"command":"pwd","description":"Print working directory"}',
                    result: {
                      toolName: 'bash',
                      success: true,
                      metadata: {
                        command: 'pwd',
                        exitCode: 0,
                        output: '/workspace/kodelet',
                        executionTime: 119000000,
                        workingDir: '/workspace/kodelet',
                      },
                    },
                  },
                ],
              },
            ],
          },
        ]}
      />
    );

    await userEvent.click(screen.getByText('Ran 1 command'));
    expect(await screen.findByLabelText('Tool 119ms')).toHaveTextContent('119ms');
    expect(screen.queryByLabelText('Tool done')).not.toBeInTheDocument();
    expect(container.querySelector('.activity-dot')).not.toBeInTheDocument();
  });

  it('uses the exit code instead of duration for unsuccessful bash results', async () => {
    const { container } = render(
      <ChatTranscript
        isStreaming={false}
        messages={[
          {
            role: 'assistant',
            blocks: [
              {
                type: 'tools',
                tools: [
                  {
                    callId: 'bash-1',
                    name: 'bash',
                    input: '{"command":"false","description":"Run failing command"}',
                    result: {
                      toolName: 'bash',
                      success: false,
                      metadata: {
                        command: 'false',
                        exitCode: 1,
                        output: '',
                        executionTime: 119000000,
                        workingDir: '/workspace/kodelet',
                      },
                    },
                  },
                ],
              },
            ],
          },
        ]}
      />
    );

    expect(container.querySelector('.activity-command-group')).not.toHaveAttribute('open');
    await userEvent.click(screen.getByText('Ran 1 command'));
    expect(await screen.findByText('exit 1')).toBeInTheDocument();
    expect(screen.queryByLabelText('Tool failed')).not.toBeInTheDocument();
    expect(container.querySelector('.activity-dot')).not.toBeInTheDocument();
    expect(container.querySelector('summary .lucide-x')).toBeInTheDocument();
    expect(container.querySelector('summary')).toHaveTextContent('1 failed');
    expect(screen.queryByLabelText('Tool 119ms')).not.toBeInTheDocument();
  });

  it('renders plain role labels without avatars or rounded-card utilities', () => {
    const { container } = render(
      <ChatTranscript
        isStreaming={false}
        messages={[
          { role: 'user', content: 'Inspect the repository.' },
          { role: 'assistant', blocks: [{ type: 'message', content: 'I will read the files.' }] },
        ]}
      />
    );

    expect(screen.getByText('You')).toBeVisible();
    expect(screen.getByText('Kodelet')).toBeVisible();
    expect(screen.getByText('Inspect the repository.')).toBeVisible();
    expect(screen.getByText('I will read the files.')).toBeVisible();
    expect(screen.getByText('You')).toHaveClass('chat-message-role');
    expect(screen.getByText('Kodelet')).toHaveClass('chat-message-role');
    for (const panel of container.querySelectorAll('.chat-message-panel')) {
      expect(panel.className).not.toMatch(/rounded-|shadow-|border-/);
    }
    expect(container.querySelector('.message-avatar')).not.toBeInTheDocument();
  });

  it.each([
    'message',
    'thinking',
  ] as const)('does not merge command or builtin groups across a %s block', (type) => {
    const toolsBlock = (suffix: string, name: string): ChatAssistantBlock => ({
      type: 'tools',
      tools: [
        {
          callId: `${name}-${suffix}`,
          name,
          input: JSON.stringify(
            name === 'bash' ? { command: `echo ${suffix}` } : { file_path: `${suffix}.md` }
          ),
          result: { toolName: name, success: true },
        },
      ],
    });
    const { container } = render(
      <ChatTranscript
        isStreaming={false}
        messages={[
          {
            role: 'assistant',
            blocks: [
              toolsBlock('first', 'bash'),
              { type, content: 'Between commands' },
              toolsBlock('second', 'bash'),
              toolsBlock('first', 'file_read'),
              { type, content: 'Between tools' },
              toolsBlock('second', 'file_read'),
            ],
          },
        ]}
      />
    );

    expect(screen.getAllByText('Ran 1 command')).toHaveLength(2);
    expect(screen.getByText('Read file: first.md')).toBeVisible();
    expect(screen.getByText('Read file: second.md')).toBeVisible();
    expect(container.querySelectorAll('.activity-command-group')).toHaveLength(2);
    expect(container.querySelectorAll('.activity-file')).toHaveLength(2);
    expect(screen.queryByText('Ran 2 commands')).not.toBeInTheDocument();
    expect(screen.queryByText('Ran 2 tools')).not.toBeInTheDocument();
  });

  it('does not merge command or thought groups across conversation turns', () => {
    const assistant: ChatRenderMessage = {
      role: 'assistant',
      blocks: [
        { type: 'thinking', content: 'Inspecting the repository' },
        {
          type: 'tools',
          tools: [
            {
              callId: 'bash-1',
              name: 'bash',
              input: '{"command":"pwd"}',
              result: { toolName: 'bash', success: true },
            },
          ],
        },
      ],
    };
    const { container } = render(
      <ChatTranscript
        isStreaming={false}
        messages={[assistant, { role: 'user', content: 'Please check again.' }, { ...assistant }]}
      />
    );

    expect(screen.getAllByText('Ran 1 command')).toHaveLength(2);
    expect(screen.getAllByText('Had 1 thought')).toHaveLength(2);
    expect(container.querySelectorAll('.activity-command-group')).toHaveLength(2);
    expect(screen.queryByText('Ran 2 commands')).not.toBeInTheDocument();
    expect(screen.queryByText('Had 2 thoughts')).not.toBeInTheDocument();
  });

  it('preserves a manually expanded thought while another block streams', async () => {
    const user = userEvent.setup();
    const messages: ChatRenderMessage[] = [
      {
        role: 'assistant',
        blocks: [
          { type: 'thinking', content: 'Completed reasoning' },
          { type: 'message', content: 'Working', inProgress: true },
        ],
      },
    ];
    const { container, rerender } = render(
      <ChatTranscript isStreaming={true} messages={messages} />
    );

    await user.click(screen.getByText('Had 1 thought'));
    const thoughts = container.querySelector('details');
    expect(thoughts).toHaveAttribute('open');

    rerender(
      <ChatTranscript
        isStreaming={true}
        messages={applyChatStreamEvent(messages, {
          kind: 'text-delta',
          delta: ' on the implementation',
        })}
      />
    );

    expect(container.querySelector('details')).toBe(thoughts);
    expect(thoughts).toHaveAttribute('open');
    expect(screen.getByText('Completed reasoning')).toBeVisible();
    expect(screen.getByText('Working on the implementation')).toBeVisible();
  });
});
