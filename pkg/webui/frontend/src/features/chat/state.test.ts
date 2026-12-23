import { describe, expect, it } from 'vitest';
import type {
  ChatRenderMessage,
  ChatStreamEvent,
  CompactionMarker,
  ContentBlock,
  Conversation,
  Message,
} from '../../types';
import { applyChatStreamEvent, applyRealtimeTranscript, conversationToChatMessages } from './state';

describe('live conversation projection', () => {
  it('upserts cumulative captions by ID while retaining coding prose and tools', () => {
    let messages = applyRealtimeTranscript([], {
      kind: 'transcript',
      id: 'spoken',
      role: 'user',
      text: 'Fix it',
      final: true,
    });
    messages = applyChatStreamEvent(messages, {
      kind: 'user-message',
      content: 'Expanded coding task',
      delegatedUser: true,
    });
    messages = applyChatStreamEvent(messages, { kind: 'text-delta', delta: 'I found ' });
    messages = applyRealtimeTranscript(messages, {
      kind: 'transcript',
      id: 'reply',
      role: 'assistant',
      text: 'Let me',
    });
    messages = applyChatStreamEvent(messages, { kind: 'text-delta', delta: 'the bug.' });
    messages = applyChatStreamEvent(messages, { kind: 'content-end' });
    messages = applyChatStreamEvent(messages, { kind: 'text', content: 'I found the bug.' });
    messages = applyRealtimeTranscript(messages, {
      kind: 'transcript',
      id: 'reply',
      role: 'assistant',
      text: 'Let me check that.',
      final: true,
    });
    messages = applyChatStreamEvent(messages, {
      kind: 'tool-use',
      tool_call_id: 'edit',
      tool_name: 'apply_patch',
      input: '{}',
    });
    messages = applyChatStreamEvent(messages, {
      kind: 'tool-result',
      tool_call_id: 'edit',
      tool_result: { toolName: 'apply_patch', success: true },
    });
    expect(messages).toHaveLength(3);
    expect(messages[0]).toMatchObject({ id: 'spoken', role: 'user', content: 'Fix it' });
    expect(messages[1].blocks).toEqual([
      { type: 'message', content: 'I found the bug.', inProgress: false },
      {
        type: 'tools',
        tools: [
          expect.objectContaining({
            callId: 'edit',
            result: { toolName: 'apply_patch', success: true },
          }),
        ],
      },
    ]);
    expect(messages[2]).toMatchObject({
      id: 'reply',
      blocks: [{ type: 'message', content: 'Let me check that.', inProgress: false }],
    });
    // Genuine typing stays visible even when it repeats spoken words exactly.
    expect(
      applyChatStreamEvent(messages, {
        kind: 'user-message-display',
        content: 'Expanded coding task',
        delegatedUser: true,
      })
    ).toBe(messages);
    messages = applyChatStreamEvent(messages, { kind: 'user-message', content: 'Fix it' });
    expect(messages.filter((message) => message.role === 'user')).toHaveLength(2);
  });

  it.each([
    false,
    true,
  ])('uses checkpoint anchors before coding output (already streaming: %s) and preserves order on reload', (alreadyStreaming) => {
    const saved: Conversation = {
      id: 'chat',
      createdAt: '',
      updatedAt: '',
      messageCount: 4,
      messages: [
        { role: 'user', content: 'Fix it' },
        { id: 'reply', anchor: 1, role: 'assistant', content: 'Let me check that.' },
        { id: 'spoken', anchor: 1, role: 'user', content: 'Keep going.' },
        { role: 'assistant', content: 'Fixed.' },
      ],
    };
    let live = applyChatStreamEvent([], { kind: 'user-message', content: 'Fix it' });
    live = applyChatStreamEvent(live, {
      kind: 'user-message',
      delegatedUser: true,
      content: 'Hidden delegation',
    });
    if (alreadyStreaming) live = applyChatStreamEvent(live, { kind: 'text-delta', delta: 'Fix' });
    live = applyRealtimeTranscript(live, {
      kind: 'transcript',
      id: 'reply',
      role: 'assistant',
      anchor: 1,
      text: 'Let me',
    });
    live = applyRealtimeTranscript(live, {
      kind: 'transcript',
      id: 'spoken',
      role: 'user',
      anchor: 1,
      text: 'Keep going.',
      final: true,
    });
    live = applyChatStreamEvent(live, {
      kind: 'text-delta',
      delta: alreadyStreaming ? 'ed.' : 'Fixed.',
    });
    expect(live.map((message) => message.id)).toEqual([undefined, 'reply', 'spoken', undefined]);
    live = applyChatStreamEvent(live, { kind: 'content-end' });
    live = applyRealtimeTranscript(live, {
      kind: 'transcript',
      id: 'reply',
      role: 'assistant',
      anchor: 99, // Later updates cannot change the first occurrence's anchor.
      text: 'Let me check that.',
      final: true,
    });
    expect(live).toEqual(conversationToChatMessages(saved));
  });
});

describe('conversationToChatMessages', () => {
  it.each([
    'CustomTool',
    undefined,
  ])('preserves extension name casing with result name %s', (resultName) => {
    const conversation: Conversation = {
      id: 'subscription-history',
      createdAt: '',
      updatedAt: '',
      messageCount: 1,
      messages: [
        {
          role: 'assistant',
          content: '',
          toolCalls: [{ id: 'tool-1', function: { name: 'CustomTool', arguments: '{}' } }],
        },
      ],
      toolResults: resultName ? { 'tool-1': { toolName: resultName, success: true } } : undefined,
    };

    expect(conversationToChatMessages(conversation)[0].blocks?.[0]).toMatchObject({
      type: 'tools',
      tools: [{ name: 'CustomTool' }],
    });
    expect(conversation.messages?.[0].toolCalls?.[0].function.name).toBe('CustomTool');
  });

  it('orders saved thinking, content, and tool calls as they streamed', () => {
    const conversation: Conversation = {
      id: 'conv-123',
      createdAt: '2026-03-08T00:00:00Z',
      updatedAt: '2026-03-08T00:00:00Z',
      messageCount: 2,
      messages: [
        {
          role: 'user',
          content: 'hello',
        },
        {
          role: 'assistant',
          content: 'Let me check.',
          thinkingText: 'thinking',
          toolCalls: [
            {
              id: 'tool-1',
              function: {
                name: 'bash',
                arguments: '{"command":"pwd"}',
              },
            },
          ],
        },
      ],
      toolResults: {
        'tool-1': {
          toolName: 'bash',
          success: true,
          timestamp: '2026-03-08T00:00:00Z',
        },
      },
    };

    const messages = conversationToChatMessages(conversation);

    expect(messages).toHaveLength(2);
    expect(messages[0]).toEqual({
      role: 'user',
      content: 'hello',
    });
    expect(messages[1].blocks).toEqual([
      {
        type: 'thinking',
        content: 'thinking',
        inProgress: false,
      },
      {
        type: 'message',
        content: 'Let me check.',
        inProgress: false,
      },
      {
        type: 'tools',
        tools: [
          {
            callId: 'tool-1',
            name: 'bash',
            input: '{"command":"pwd"}',
            result: {
              toolName: 'bash',
              success: true,
              timestamp: '2026-03-08T00:00:00Z',
            },
          },
        ],
      },
    ]);

    const events: ChatStreamEvent[] = [
      { kind: 'thinking-start' },
      { kind: 'thinking-delta', delta: 'thinking' },
      { kind: 'thinking-end' },
      { kind: 'text-delta', delta: 'Let me check.' },
      { kind: 'content-end' },
      { kind: 'tool-use', tool_name: 'bash', tool_call_id: 'tool-1', input: '{"command":"pwd"}' },
      {
        kind: 'tool-result',
        tool_call_id: 'tool-1',
        tool_result: conversation.toolResults?.['tool-1'],
      },
    ];
    const live = events.reduce(applyChatStreamEvent, messages.slice(0, 1));
    expect(live[1].blocks?.map((block) => block.type)).toEqual(
      messages[1].blocks?.map((block) => block.type)
    );
  });

  it('groups assistant fragments while keeping their boundaries for voice insertion', () => {
    const conversation: Conversation = {
      id: 'conv-merged',
      createdAt: '2026-03-08T00:00:00Z',
      updatedAt: '2026-03-08T00:00:00Z',
      messageCount: 4,
      messages: [
        {
          role: 'user',
          content: 'summarize the machine',
        },
        {
          role: 'assistant',
          content: '',
          thinkingText: 'Gathering system overview',
        },
        {
          role: 'assistant',
          content: '',
          toolCalls: [
            {
              id: 'tool-1',
              function: {
                name: 'bash',
                arguments: '{"command":"uname -a"}',
              },
            },
          ],
        },
        {
          role: 'assistant',
          content: 'Here is the summary.',
        },
      ],
      toolResults: {
        'tool-1': {
          toolName: 'bash',
          success: true,
          timestamp: '2026-03-08T00:00:00Z',
        },
      },
    };

    const messages = conversationToChatMessages(conversation);

    expect(messages).toHaveLength(2);
    expect(messages[1]).toEqual({
      role: 'assistant',
      codingMessageEnds: [1, 2, 3],
      blocks: [
        {
          type: 'thinking',
          content: 'Gathering system overview',
          inProgress: false,
        },
        {
          type: 'tools',
          tools: [
            {
              callId: 'tool-1',
              name: 'bash',
              input: '{"command":"uname -a"}',
              result: {
                toolName: 'bash',
                success: true,
                timestamp: '2026-03-08T00:00:00Z',
              },
            },
          ],
        },
        {
          type: 'message',
          content: 'Here is the summary.',
          inProgress: false,
        },
      ],
    });

    const inserted = applyRealtimeTranscript(messages, {
      kind: 'transcript',
      id: 'between',
      role: 'user',
      text: 'Question',
      anchor: 3,
    });
    expect(inserted.map((message) => message.id)).toEqual([
      undefined,
      undefined,
      'between',
      undefined,
    ]);
    expect(inserted[1].blocks).toEqual(messages[1].blocks?.slice(0, 2));
    expect(inserted[3].blocks).toEqual([
      { type: 'message', content: 'Here is the summary.', inProgress: false },
    ]);
  });

  it('preserves multiple persisted thinking texts as separate adjacent blocks', () => {
    const conversation: Conversation = {
      id: 'conv-thoughts',
      createdAt: '2026-03-08T00:00:00Z',
      updatedAt: '2026-03-08T00:00:00Z',
      messageCount: 2,
      messages: [
        {
          role: 'user',
          content: 'think through this',
        },
        {
          role: 'assistant',
          content: 'Done.',
          thinkingText: 'legacy combined thought',
          thinkingTexts: ['First thought', 'Second thought', 'Third thought'],
        },
      ],
    };

    const messages = conversationToChatMessages(conversation);

    expect(messages[1].blocks).toEqual([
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
      {
        type: 'message',
        content: 'Done.',
        inProgress: false,
      },
    ]);
  });
});

describe('applyChatStreamEvent', () => {
  const freeze = <T>(value: T): T => {
    if (value && typeof value === 'object') {
      Object.values(value).forEach(freeze);
      Object.freeze(value);
    }
    return value;
  };

  const history = (type: 'message' | 'thinking' = 'message'): ChatRenderMessage[] => [
    { role: 'user', content: 'Earlier request' },
    {
      role: 'assistant',
      blocks: [
        { type: 'message', content: 'Earlier answer' },
        {
          type: 'tools',
          tools: [
            { callId: 'old-tool', name: 'bash', input: '{}' },
            { callId: 'other-tool', name: 'bash', input: '{}' },
          ],
        },
      ],
    },
    { role: 'user', content: 'Current request' },
    {
      role: 'assistant',
      blocks: [
        { type: 'thinking', content: 'Considering', inProgress: true },
        { type: 'tools', tools: [{ callId: 'new-tool', name: 'bash', input: '{}' }] },
        { type, content: 'Answer', inProgress: true },
      ],
    },
  ];

  it.each([
    'message',
    'thinking',
  ] as const)('shares unchanged history while streaming %s', (type) => {
    const messages = freeze(history(type));
    const next = freeze(
      applyChatStreamEvent(messages, {
        kind: type === 'message' ? 'text-delta' : 'thinking-delta',
        delta: ' more',
      })
    );
    expect(next[0]).toBe(messages[0]);
    expect(next[1]).toBe(messages[1]);
    expect(next[2]).toBe(messages[2]);
    expect(next[3]).not.toBe(messages[3]);
    expect(next[3].blocks?.[0]).toBe(messages[3].blocks?.[0]);
    expect(next[3].blocks?.[1]).toBe(messages[3].blocks?.[1]);
    expect(next[3].blocks?.[2]).toEqual({
      type,
      content: 'Answer more',
      inProgress: true,
    });
    const finished = applyChatStreamEvent(next, {
      kind: type === 'message' ? 'content-end' : 'thinking-end',
    });
    expect(finished[3].blocks?.[0]).toBe(next[3].blocks?.[0]);
    expect(finished[3].blocks?.[1]).toBe(next[3].blocks?.[1]);
    expect(finished[3].blocks?.[2]).toMatchObject({ inProgress: false });
    expect(next[3].blocks?.[2]).toMatchObject({ inProgress: true });
  });

  it('copies only the matching older tool path for late results', () => {
    const messages = freeze(history());
    const result = freeze({ toolName: 'bash', success: true, metadata: { output: 'done' } });
    const next = applyChatStreamEvent(messages, {
      kind: 'tool-result',
      tool_call_id: 'old-tool',
      tool_result: result,
    });
    expect(next[3]).toBe(messages[3]);
    expect(next[1].blocks?.[0]).toBe(messages[1].blocks?.[0]);
    const original = messages[1].blocks?.[1];
    const updated = next[1].blocks?.[1];
    expect(updated).not.toBe(original);
    if (original?.type !== 'tools' || updated?.type !== 'tools') throw new Error('Expected tools');
    expect(updated.tools[0].result).toBe(result);
    expect(updated.tools[1]).toBe(original.tools[1]);
    expect(original.tools[0].result).toBeUndefined();
  });

  it('copies the preceding assistant when compaction is inserted before the current user', () => {
    const messages = freeze(history());
    const next = applyChatStreamEvent(messages, {
      kind: 'context-compacted',
      before_current_user: true,
      compaction: { id: 'compact-1', method: 'summary', summary: 'Summary', createdAt: '' },
    });
    expect(next[1]).not.toBe(messages[1]);
    expect(next[1].blocks?.[0]).toBe(messages[1].blocks?.[0]);
    expect(next[1].blocks?.[2]).toMatchObject({ type: 'compaction' });
    expect(next[2]).toBe(messages[2]);
    expect(next[3]).toBe(messages[3]);
    expect(messages[1].blocks).toHaveLength(2);
  });

  it('copies a tools block when appending another invocation', () => {
    const messages = history().slice(0, 2);
    freeze(messages);
    const next = applyChatStreamEvent(messages, {
      kind: 'tool-use',
      tool_call_id: 'added',
      tool_name: 'bash',
    });
    const original = messages[1].blocks?.[1];
    const updated = next[1].blocks?.[1];
    if (original?.type !== 'tools' || updated?.type !== 'tools') throw new Error('Expected tools');
    expect(original.tools).toHaveLength(2);
    expect(updated.tools).toHaveLength(3);
    expect(updated.tools[0]).toBe(original.tools[0]);
  });

  const project = (events: ChatStreamEvent[], initial: ChatRenderMessage[] = []) =>
    events.reduce(applyChatStreamEvent, initial);

  it.each([
    {
      form: 'streamed deltas',
      thinking: [
        { kind: 'thinking-start' },
        { kind: 'thinking-delta', delta: 'Looking around' },
        { kind: 'thinking-end' },
      ],
      reply: [
        { kind: 'text-delta', delta: 'All ' },
        { kind: 'text-delta', delta: 'set.' },
        { kind: 'content-end' },
      ],
    },
    {
      form: 'complete blocks',
      thinking: [{ kind: 'thinking', content: 'Looking around' }],
      reply: [{ kind: 'text', content: 'All set.' }],
    },
  ] as const)('keeps thoughts, tools and $form in a single assistant reply', ({
    thinking,
    reply,
  }) => {
    const input = '{"command":"ls"}';
    const result = freeze({ toolName: 'bash', success: true, timestamp: '2026-03-08T00:00:00Z' });
    const messages = project(
      [
        ...thinking,
        { kind: 'tool-use', tool_call_id: 'tool-1', tool_name: 'bash', input },
        { kind: 'tool-result', tool_call_id: 'tool-1', tool_result: result },
        ...reply,
      ],
      [{ role: 'user', content: 'inspect the repo' }]
    );

    expect(messages).toEqual([
      { role: 'user', content: 'inspect the repo' },
      {
        role: 'assistant',
        blocks: [
          { type: 'thinking', content: 'Looking around', inProgress: false },
          { type: 'tools', tools: [{ callId: 'tool-1', name: 'bash', input, result }] },
          { type: 'message', content: 'All set.', inProgress: false },
        ],
      },
    ]);
  });

  it('replaces tool updates with the final result using canonical names', () => {
    const call = { tool_call_id: 'tool-1', tool_name: 'Bash' };
    const input = '{"command":"printf hello"}';
    const tool = { callId: 'tool-1', name: 'bash', input };
    const result = (output: string) =>
      freeze({
        toolName: 'bash',
        success: true,
        metadata: { command: 'printf hello', output, exitCode: 0 },
      });
    const partial = project([
      { kind: 'tool-use', ...call, input },
      { kind: 'tool-update', ...call, tool_result: result('hel') },
    ]);
    expect(partial[0].blocks).toEqual([
      { type: 'tools', tools: [{ ...tool, inProgress: true, result: result('hel') }] },
    ]);

    const complete = applyChatStreamEvent(partial, {
      kind: 'tool-result',
      ...call,
      tool_result: result('hello'),
    });
    expect(complete[0].blocks).toEqual([
      { type: 'tools', tools: [{ ...tool, result: result('hello') }] },
    ]);
  });

  it('tracks interleaved parallel subagent updates independently', () => {
    const first = { tool_call_id: 'subagent-1', tool_name: 'subagent' };
    const second = { tool_call_id: 'subagent-2', tool_name: 'subagent' };
    const task = (title: string, detail: string, status: string, output = '') =>
      freeze({
        toolName: 'subagent',
        success: true,
        metadata: {
          extensionId: 'subagent',
          toolName: 'subagent',
          output,
          data: { taskRun: { title, detail, status } },
        },
      });
    const running = task('First task', 'testing', 'running');
    const finished = task('Second task complete', '', 'completed', 'second result');
    const messages = project([
      { kind: 'tool-use', ...first, input: '{"task":"first"}' },
      { kind: 'tool-use', ...second, input: '{"task":"second"}' },
      { kind: 'tool-update', ...second, tool_result: task('Second task', 'reviewing', 'running') },
      { kind: 'tool-update', ...first, tool_result: running },
      { kind: 'tool-result', ...second, tool_result: finished },
    ]);
    expect(messages[0].blocks).toStrictEqual([
      {
        type: 'tools',
        tools: [
          {
            callId: 'subagent-1',
            name: 'subagent',
            input: '{"task":"first"}',
            inProgress: true,
            result: running,
          },
          { callId: 'subagent-2', name: 'subagent', input: '{"task":"second"}', result: finished },
        ],
      },
    ]);
  });

  it.each([
    { kind: 'tool-update' as const, command: 'echo hello' },
    { kind: 'tool-result' as const, command: undefined },
  ])('upserts $kind with a canonical name when a reconnect missed tool-use', ({
    kind,
    command,
  }) => {
    const result = {
      toolName: 'bash',
      success: true,
      metadata: command ? { command, output: 'hello' } : undefined,
    };
    const messages = applyChatStreamEvent([], {
      kind,
      tool_call_id: 'tool-1',
      tool_name: 'Bash',
      role: 'assistant',
      tool_result: result,
    });

    expect(messages).toEqual([
      {
        role: 'assistant',
        blocks: [
          {
            type: 'tools',
            tools: [
              {
                callId: 'tool-1',
                name: 'bash',
                input: command ? JSON.stringify({ command }) : '{}',
                ...(kind === 'tool-update' ? { inProgress: true } : {}),
                result,
              },
            ],
          },
        ],
      },
    ]);
  });

  it('ignores usage events for transcript rendering', () => {
    const messages: ChatRenderMessage[] = [{ role: 'user', content: 'hello' }];
    const next = applyChatStreamEvent(messages, {
      kind: 'usage',
      usage: { inputTokens: 100, outputTokens: 50 },
    });
    expect(next).toBe(messages);
  });

  it('preserves streamed user text and images together', () => {
    const content = freeze<ContentBlock[]>([
      { type: 'text', text: 'Use this image' },
      { type: 'image', source: { data: 'aGVsbG8=', media_type: 'image/png' } },
    ]);
    expect(applyChatStreamEvent([], { kind: 'user-message', role: 'user', content })).toEqual([
      { role: 'user', content },
    ]);
  });

  it('replaces the latest user message display without duplicating it', () => {
    const messages = applyChatStreamEvent(
      [
        { role: 'assistant', content: 'Earlier response' },
        { role: 'user', content: '/dictate' },
      ],
      {
        kind: 'user-message-display',
        role: 'user',
        content: 'What should I make for breakfast?',
      }
    );

    expect(messages).toEqual([
      { role: 'assistant', content: 'Earlier response' },
      { role: 'user', content: 'What should I make for breakfast?' },
    ]);
  });

  it('appends a user message display when loaded history ends with an assistant', () => {
    let messages: ChatRenderMessage[] = [
      { role: 'user', content: 'Earlier question' },
      { role: 'assistant', content: 'Earlier response' },
    ];

    messages = applyChatStreamEvent(messages, {
      kind: 'user-message-display',
      role: 'user',
      content: 'What should I make for breakfast?',
    });
    messages = applyChatStreamEvent(messages, {
      kind: 'text-delta',
      role: 'assistant',
      delta: 'Try pancakes.',
    });

    expect(messages).toEqual([
      { role: 'user', content: 'Earlier question' },
      { role: 'assistant', content: 'Earlier response' },
      { role: 'user', content: 'What should I make for breakfast?' },
      {
        role: 'assistant',
        blocks: [{ type: 'message', content: 'Try pancakes.', inProgress: true }],
      },
    ]);
  });

  it('renders repeated non-streamed assistant replies in later turns', () => {
    const reply: ChatRenderMessage = {
      role: 'assistant',
      blocks: [{ type: 'message', content: 'Done.', inProgress: false }],
    };
    const history: ChatRenderMessage[] = [
      { role: 'user', content: 'first check' },
      reply,
      { role: 'user', content: 'second check' },
    ];
    const messages = applyChatStreamEvent(freeze(history), { kind: 'text', content: 'Done.' });
    expect(messages).toEqual([...history, reply]);
  });
});

describe('resource reload history and streaming', () => {
  it('preserves markers and subsequent text while deduplicating history replay', () => {
    let live = applyChatStreamEvent([], { kind: 'text', content: 'Continuing.' });
    expect(applyChatStreamEvent(live, { kind: 'resources-reloaded' })).toEqual(live);
    const persisted: Message[] = [{ role: 'assistant', content: 'Continuing.' }];
    const outcomes = [
      { id: 'reload-1', kind: 'resources-reloaded', text: 'Resources reloaded' },
      {
        id: 'reload-2',
        kind: 'resource-reload-refused',
        text: 'Resource reload refused: workers retained',
      },
    ] as const;

    for (const { id, kind, text } of outcomes) {
      const event = { kind, resource_reload_id: id, content: text };
      live = applyChatStreamEvent(live, event);
      expect(applyChatStreamEvent(live, event)).toEqual(live);
      live = applyChatStreamEvent(live, { kind: 'text', content: 'Continuing.' });
      persisted.push(
        { role: 'assistant', kind, resourceReloadId: id, content: text },
        { role: 'assistant', content: 'Continuing.' }
      );
    }

    const replayed = conversationToChatMessages({
      id: 'reloaded',
      createdAt: '',
      updatedAt: '',
      messageCount: persisted.length,
      messages: persisted,
    });
    // Saved history additionally retains coding-message offsets for voice anchors.
    expect(replayed).toMatchObject(live);
    expect(live[0].blocks).toEqual([
      { type: 'message', content: 'Continuing.', inProgress: false },
      { type: 'resources-reloaded', id: 'reload-1', text: 'Resources reloaded' },
      { type: 'message', content: 'Continuing.', inProgress: false },
      {
        type: 'resources-reloaded',
        id: 'reload-2',
        text: 'Resource reload refused: workers retained',
        refused: true,
      },
      { type: 'message', content: 'Continuing.', inProgress: false },
    ]);
    expect(
      applyChatStreamEvent(replayed, {
        kind: 'resources-reloaded',
        resource_reload_id: 'reload-1',
      })
    ).toEqual(replayed);
  });
});

describe('compaction history and streaming', () => {
  const apiCompaction: CompactionMarker = {
    id: 'compact-1',
    method: 'api',
    createdAt: '2026-09-20T12:00:00Z',
  };
  const summaryCompaction: CompactionMarker = {
    id: 'compact-2',
    method: 'summary',
    summary: '**Progress**\n\nThe repository has been inspected.',
    createdAt: '2026-09-20T12:10:00Z',
  };
  const conversation: Conversation = {
    id: 'compacted-history',
    createdAt: '',
    updatedAt: '',
    messageCount: 2,
    messages: [
      { role: 'user', content: 'Inspect the repository.' },
      {
        role: 'assistant',
        content: 'Done.',
        thinkingTexts: ['Inspecting files.'],
        toolCalls: [{ id: 'tool-1', function: { name: 'bash', arguments: '{"command":"ls"}' } }],
      },
    ],
    toolResults: {
      'tool-1': { toolName: 'bash', success: true, metadata: { output: 'README.md' } },
    },
  };

  it.each([
    false,
    true,
  ])('preserves all history across repeated compactions and replay (before current user: %s)', (beforeCurrentUser) => {
    const original = conversationToChatMessages(conversation);
    const originalSnapshot = JSON.stringify(original);
    let live = original;
    const persisted: Message[] = [...(conversation.messages || [])];

    for (const [index, compaction] of [apiCompaction, summaryCompaction].entries()) {
      const user: Message = { role: 'user', content: `Continue ${index + 1}.` };
      const marker: Message = {
        role: 'assistant',
        kind: 'context-compacted',
        content: 'Context compacted',
        compaction,
      };
      live = applyChatStreamEvent(live, { kind: 'user-message', content: user.content });
      const event = {
        kind: 'context-compacted' as const,
        compaction,
        before_current_user: beforeCurrentUser,
      };
      live = applyChatStreamEvent(live, event);
      expect(applyChatStreamEvent(live, event)).toEqual(live);
      live = applyChatStreamEvent(live, { kind: 'text-delta', delta: 'Done.' });
      live = applyChatStreamEvent(live, { kind: 'content-end' });

      persisted.push(...(beforeCurrentUser ? [marker, user] : [user, marker]));
      persisted.push({ role: 'assistant', content: 'Done.' });
    }

    const replayed = conversationToChatMessages({ ...conversation, messages: persisted });
    expect(live).toEqual(replayed);
    expect(JSON.stringify(original)).toBe(originalSnapshot);
    expect(replayed[0]).toEqual(original[0]);
    expect(replayed[1].blocks?.slice(0, 3)).toEqual(original[1].blocks);
    expect(
      replayed
        .flatMap((message) => message.blocks || [])
        .filter((block) => block.type === 'compaction')
    ).toEqual([
      { type: 'compaction', compaction: apiCompaction },
      { type: 'compaction', compaction: summaryCompaction },
    ]);

    // An older completion arriving after reload must not move or duplicate its marker.
    expect(
      applyChatStreamEvent(replayed, {
        kind: 'context-compacted',
        compaction: apiCompaction,
        before_current_user: true,
      })
    ).toEqual(replayed);
    expect(
      conversationToChatMessages({
        ...conversation,
        messages: [
          ...persisted,
          { role: 'assistant', kind: 'context-compacted', compaction: apiCompaction, content: '' },
        ],
      })
    ).toEqual(replayed);
  });

  it('inserts a pre-turn marker before the latest user even with an assistant tail', () => {
    const submittedUser: Message = { role: 'user', content: 'Continue.' };
    const answer: Message = { role: 'assistant', content: 'Already streaming.' };
    const previous = conversationToChatMessages({
      ...conversation,
      messages: [...(conversation.messages || []), submittedUser, answer],
    });
    const updated = applyChatStreamEvent(previous, {
      kind: 'context-compacted',
      compaction: apiCompaction,
      before_current_user: true,
    });
    expect(updated[1].blocks?.[3]).toEqual({ type: 'compaction', compaction: apiCompaction });
    expect(updated.slice(2)).toEqual(previous.slice(2));
    expect(updated).toEqual(
      conversationToChatMessages({
        ...conversation,
        messages: [
          ...(conversation.messages || []),
          { role: 'assistant', kind: 'context-compacted', compaction: apiCompaction, content: '' },
          submittedUser,
          answer,
        ],
      })
    );
  });

  it('can insert a pre-turn marker before the first visible user', () => {
    const user: ChatRenderMessage = { role: 'user', content: 'Continue.' };
    const updated = applyChatStreamEvent([user], {
      kind: 'context-compacted',
      compaction: apiCompaction,
      before_current_user: true,
    });
    expect(updated).toEqual([
      { role: 'assistant', blocks: [{ type: 'compaction', compaction: apiCompaction }] },
      user,
    ]);
  });

  it.each([
    'text',
    'thinking',
  ] as const)('does not deduplicate repeated %s across a compaction boundary', (kind) => {
    const blockType = kind === 'text' ? 'message' : 'thinking';
    let messages = applyChatStreamEvent([], { kind, content: 'Done.' });
    messages = applyChatStreamEvent(messages, {
      kind: 'context-compacted',
      compaction: summaryCompaction,
    });
    messages = applyChatStreamEvent(messages, { kind, content: 'Done.' });
    expect(messages[0].blocks).toEqual([
      { type: blockType, content: 'Done.', inProgress: false },
      { type: 'compaction', compaction: summaryCompaction },
      { type: blockType, content: 'Done.', inProgress: false },
    ]);
  });

  it('ignores a compaction event without a marker', () => {
    const messages = conversationToChatMessages(conversation);
    expect(applyChatStreamEvent(messages, { kind: 'context-compacted' })).toEqual(messages);
  });
});
