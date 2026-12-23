import { render, screen, within } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { describe, expect, it } from 'vitest';
import { applyChatStreamEvent, conversationToChatMessages } from '../../features/chat/state';
import type {
  ChatAssistantBlock,
  ChatRenderMessage,
  ChatRenderToolCall,
  ChatStreamEvent,
  CodeExecutionMetadata,
  ToolResult,
} from '../../types';
import ChatTranscript from './ChatTranscript';

const transcript = (messages: ChatRenderMessage[], isStreaming = false) => (
  <ChatTranscript isStreaming={isStreaming} messages={messages} />
);

const bash = (callId: string, command: string, output = ''): ChatRenderToolCall => ({
  callId,
  name: 'bash',
  input: JSON.stringify({ command }),
  result: { toolName: 'bash', success: true, metadata: { command, output } },
});

const summary = () => screen.queryByRole('button', { expanded: false });

describe('ActivityRun', () => {
  it('folds finished steps while live progress stays visible', () => {
    let messages: ChatRenderMessage[] = [];
    const { rerender } = render(transcript(messages, true));
    const stream = (...events: ChatStreamEvent[]) => {
      messages = events.reduce(applyChatStreamEvent, messages);
      rerender(transcript(messages, true));
    };
    const run = (id: string, command: string): [ChatStreamEvent, ChatStreamEvent] => [
      { kind: 'tool-use', tool_name: 'bash', tool_call_id: id, input: JSON.stringify({ command }) },
      { kind: 'tool-result', tool_call_id: id, tool_result: bash(id, command, 'ok').result },
    ];
    const [start, finish] = run('one', 'git status');

    stream(
      { kind: 'thinking-start' },
      { kind: 'thinking-delta', delta: 'Check the tree' },
      { kind: 'thinking-end' },
      start
    );
    expect(summary()).not.toBeInTheDocument();
    expect(screen.getByText('Had 1 thought')).toBeVisible();
    expect(screen.getByText('$ git status')).toBeVisible();

    stream(finish);
    expect(summary()).toHaveAccessibleName('Used 1 tool · had 1 thought');
    expect(screen.getByText('Had 1 thought')).not.toBeVisible();
    expect(screen.getByText('Ran 1 command')).not.toBeVisible();

    stream({ kind: 'thinking-start' }, { kind: 'thinking-delta', delta: 'Now run the tests' });
    expect(summary()).toHaveAccessibleName('Used 1 tool · had 1 thought');
    expect(screen.getByText('Now run the tests')).toBeVisible();

    stream(
      { kind: 'thinking-end' },
      { kind: 'text-delta', delta: '\n\n' },
      { kind: 'content-end' },
      ...run('two', 'go test')
    );
    expect(summary()).toHaveAccessibleName('Used 2 tools · had 2 thoughts');

    stream({ kind: 'text-delta', delta: 'All good.' }, ...run('three', 'git push'));
    expect(
      screen.getAllByRole('button', { expanded: false }).map((button) => button.ariaLabel)
    ).toEqual(['Used 2 tools · had 2 thoughts', 'Used 1 tool']);
    expect(screen.getByText('All good.')).toBeVisible();
  });

  it('keeps steps the user opened on screen and remembers the fold choice', async () => {
    const user = userEvent.setup();
    const thought: ChatAssistantBlock = { type: 'thinking', content: 'Reading this' };
    const blocks = (...tools: ChatRenderToolCall[]): ChatRenderMessage[] => [
      { role: 'assistant', blocks: tools.length ? [thought, { type: 'tools', tools }] : [thought] },
    ];
    const { rerender } = render(transcript(blocks(), true));
    await user.click(screen.getByText('Had 1 thought'));

    rerender(transcript(blocks(bash('one', 'pwd')), true));
    const button = screen.getByRole('button', { name: 'Used 1 tool · had 1 thought' });
    expect(button).toHaveAttribute('aria-expanded', 'true');
    expect(screen.getByText('Reading this')).toBeVisible();

    await user.click(screen.getByText('Had 1 thought'));
    expect(screen.getByText('Reading this')).not.toBeVisible();
    expect(screen.getByText('Ran 1 command')).toBeVisible();

    await user.click(button);
    expect(screen.getByText('Ran 1 command')).not.toBeVisible();
    rerender(transcript(blocks(bash('one', 'pwd'), bash('two', 'ls')), true));
    expect(button).toHaveAccessibleName('Used 2 tools · had 1 thought');
    expect(button).toHaveAttribute('aria-expanded', 'false');
  });

  it('keeps opened steps when saved history replaces the live transcript', async () => {
    const user = userEvent.setup();
    const calls = ['one', 'two', 'three'].map((id) => bash(id, `echo ${id}`, `${id} output`));
    const live = (
      [
        { kind: 'user-message', content: 'Go' },
        // Providers can stream a thought without its text, which is not saved.
        { kind: 'thinking-start' },
        { kind: 'thinking-end' },
        { kind: 'text-delta', delta: 'Starting.' },
        { kind: 'content-end' },
        ...calls.flatMap((call, index): ChatStreamEvent[] => [
          { kind: 'thinking-start' },
          { kind: 'thinking-delta', delta: `Thought ${index}` },
          { kind: 'thinking-end' },
          { kind: 'text-delta', delta: `Step ${index}.` },
          { kind: 'content-end' },
          { kind: 'tool-use', tool_name: 'bash', tool_call_id: call.callId, input: call.input },
          { kind: 'tool-result', tool_call_id: call.callId, tool_result: call.result },
          {
            kind: 'tool-use',
            tool_name: 'bash',
            tool_call_id: `${call.callId}-b`,
            input: call.input,
          },
          { kind: 'tool-result', tool_call_id: `${call.callId}-b`, tool_result: call.result },
        ]),
      ] as ChatStreamEvent[]
    ).reduce<ChatRenderMessage[]>(applyChatStreamEvent, []);
    const toolCall = (id: string, input: string) => ({
      id,
      function: { name: 'bash', arguments: input },
    });
    const saved = conversationToChatMessages({
      id: 'saved',
      createdAt: '',
      updatedAt: '',
      messageCount: 8,
      messages: [
        { role: 'user', content: 'Go' },
        { role: 'assistant', content: 'Starting.' },
        ...calls.flatMap((call, index) => [
          {
            role: 'assistant' as const,
            content: `Step ${index}.`,
            thinkingTexts: [`Thought ${index}`],
            toolCalls: [toolCall(call.callId, call.input)],
          },
          // A second provider message continues the same run.
          {
            role: 'assistant' as const,
            content: '',
            toolCalls: [toolCall(`${call.callId}-b`, call.input)],
          },
        ]),
      ],
      toolResults: Object.fromEntries(
        calls.flatMap((call) => [
          [call.callId, call.result as ToolResult],
          [`${call.callId}-b`, call.result as ToolResult],
        ])
      ),
    });

    const { rerender } = render(transcript(live, true));
    const runs = () => screen.getAllByRole('button', { name: 'Used 2 tools · had 1 thought' });
    expect(runs()).toHaveLength(2);
    await user.click(runs()[0]);
    const opened = within(runs()[0].parentElement as HTMLElement);
    await user.click(opened.getByText('Ran 2 commands'));
    await user.click(opened.getByText('Had 1 thought'));
    expect(screen.getAllByText('one output')[0]).toBeVisible();

    rerender(transcript(saved));
    expect(runs().map((run) => run.getAttribute('aria-expanded'))).toEqual(['true', 'false']);
    expect(screen.getAllByText('one output')[0]).toBeVisible();
    expect(screen.queryByText('two output')).not.toBeInTheDocument();
    expect(screen.getByText('Thought 1')).toBeVisible();
  });

  it('counts the calls made by code mode', () => {
    const call = (toolName: string, status: string, result?: ToolResult) => ({
      callId: `${toolName}-${status}`,
      toolName,
      status,
      durationMs: 1,
      result,
    });
    const script = (
      callId: string,
      success: boolean,
      calls: ReturnType<typeof call>[]
    ): ChatAssistantBlock => ({
      type: 'tools',
      tools: [
        {
          callId,
          name: 'code_execute',
          input: '{}',
          result: {
            toolName: 'code_execute',
            metadataType: 'code_execute',
            success,
            metadata: { calls } as CodeExecutionMetadata,
          },
        },
      ],
    });
    const thought: ChatAssistantBlock = { type: 'thinking', content: 'Plan' };
    render(
      transcript([
        {
          role: 'assistant',
          blocks: [
            thought,
            script('first', true, [
              call('bash', 'completed'),
              call('file_edit', 'completed', {
                toolName: 'file_edit',
                success: true,
                metadata: {
                  filePath: 'a.go',
                  unifiedDiff: '@@ -1 +1,2 @@\n-old\n+new\n+more\n',
                },
              }),
              call('web_search', 'completed'),
            ]),
            thought,
            script('second', false, [
              call('bash', 'failed'),
              call('file_edit', 'failed'),
              call('bash', 'blocked'),
            ]),
            thought,
            script('third', false, []),
          ],
        },
      ])
    );
    expect(summary()).toHaveAccessibleName(
      'Used 7 tools · had 3 thoughts, 2 lines added, 1 removed, 3 failed, 1 blocked'
    );
  });

  it('keeps generated images visible while their run is folded', () => {
    render(
      transcript([
        {
          role: 'assistant',
          blocks: [
            { type: 'thinking', content: 'Draw it' },
            {
              type: 'tools',
              tools: [
                bash('one', 'pwd'),
                {
                  callId: 'chart',
                  name: 'draw_chart',
                  input: '{}',
                  result: {
                    toolName: 'draw_chart',
                    success: true,
                    attachments: [
                      {
                        type: 'image',
                        artifactId: 'art_chart',
                        shortCode: 'chart',
                        filename: 'chart.png',
                        mimeType: 'image/png',
                      },
                    ],
                  },
                },
              ],
            },
          ],
        },
      ])
    );
    expect(summary()).toHaveAccessibleName('Used 1 tool · had 1 thought');
    expect(screen.getByText('Ran 1 command')).not.toBeVisible();
    expect(screen.getByRole('img', { name: 'chart.png' })).toBeVisible();
  });
});
