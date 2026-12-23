import { render, screen } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { describe, expect, it } from 'vitest';
import type { ChatAssistantBlock, ChatRenderToolCall, ToolResult } from '../../types';
import ChatTranscript from './ChatTranscript';

const transcript = (blocks: ChatAssistantBlock[], isStreaming = false) => (
  <ChatTranscript isStreaming={isStreaming} messages={[{ role: 'assistant', blocks }]} />
);

const thought = (content: string, inProgress = false): ChatAssistantBlock => ({
  type: 'thinking',
  content,
  inProgress,
});

const text = (content: string): ChatAssistantBlock => ({ type: 'message', content });

const calls = (...tools: ChatRenderToolCall[]): ChatAssistantBlock => ({ type: 'tools', tools });

const tool = (callId: string, name: string, result?: Partial<ToolResult>): ChatRenderToolCall => ({
  callId,
  name,
  input: '{}',
  result: result && { toolName: name, success: true, ...result },
});

const bash = (command: string) =>
  tool(command, 'bash', { metadata: { command, output: `${command} output` } });

const summaries = () => screen.queryAllByRole('button', { expanded: false });

describe('ActivityRun', () => {
  it('folds finished steps while live progress stays visible', () => {
    const plan = thought('Check the tree');
    const { rerender } = render(transcript([plan, calls(tool('pwd', 'bash'))], true));
    expect(summaries()).toHaveLength(0);
    expect(screen.getByText('Had 1 thought')).toBeVisible();
    expect(screen.getByText('Running 1 command')).toBeVisible();

    rerender(transcript([plan, calls(bash('pwd')), thought('Now run the tests', true)], true));
    expect(summaries()[0]).toHaveAccessibleName('Used 1 tool · had 1 thought');
    expect(screen.getByText('· had 1 thought')).toHaveClass('activity-run-thoughts');
    expect(screen.getByText('Ran 1 command')).not.toBeVisible();
    expect(screen.getByText('Now run the tests')).toBeVisible();

    rerender(
      transcript(
        [
          plan,
          calls(bash('pwd')),
          text('\n\n'),
          calls(bash('ls')),
          text('Done.'),
          calls(bash('id')),
        ],
        true
      )
    );
    expect(summaries().map((button) => button.ariaLabel)).toEqual([
      'Used 2 tools · had 1 thought',
      'Used 1 tool',
    ]);
    expect(screen.getByText('Done.')).toBeVisible();
  });

  it('keeps steps the user opened on screen and remembers the fold choice', async () => {
    const user = userEvent.setup();
    const plan = thought('Reading this');
    const { rerender } = render(transcript([plan], true));
    await user.click(screen.getByText('Had 1 thought'));

    rerender(transcript([plan, calls(bash('pwd'))], true));
    const button = screen.getByRole('button', { name: 'Used 1 tool · had 1 thought' });
    expect(button).toHaveAttribute('aria-expanded', 'true');
    expect(screen.getByText('Reading this')).toBeVisible();

    await user.click(screen.getByText('Had 1 thought'));
    expect(screen.getByText('Reading this')).not.toBeVisible();
    expect(screen.getByText('Ran 1 command')).toBeVisible();

    await user.click(button);
    rerender(transcript([plan, calls(bash('pwd'), bash('ls'))], true));
    expect(button).toHaveAccessibleName('Used 2 tools · had 1 thought');
    expect(button).toHaveAttribute('aria-expanded', 'false');
  });

  it('keeps opened steps when saved history replaces the live transcript', async () => {
    const user = userEvent.setup();
    const rest = [thought('Plan'), calls(bash('cat')), text('Next.'), calls(bash('id'))];
    // Saved history omits blank thoughts and splits calls by provider message.
    const live = [thought(''), text('Starting.'), calls(bash('pwd'), bash('ls')), ...rest];
    const saved = [text('Starting.'), calls(bash('pwd')), calls(bash('ls')), ...rest];

    const { rerender } = render(transcript(live, true));
    await user.click(screen.getByRole('button', { name: 'Used 3 tools · had 1 thought' }));
    await user.click(screen.getAllByText('Ran 1 command')[0]);
    await user.click(screen.getAllByText('Had 1 thought').slice(-1)[0]);

    rerender(transcript(saved));
    expect(screen.getByRole('button', { expanded: true })).toHaveAccessibleName(
      'Used 3 tools · had 1 thought'
    );
    expect(screen.getByText('cat output')).toBeVisible();
    expect(screen.getByText('Plan')).toBeVisible();
    expect(screen.queryByText('id output')).not.toBeInTheDocument();
  });

  it('counts the calls made by code mode', () => {
    const script = (id: string, metadata: object) => tool(id, 'code_execute', { metadata });
    const edit = {
      toolName: 'file_edit',
      success: true,
      metadata: { filePath: 'a.go', unifiedDiff: '@@ -1 +1,2 @@\n-old\n+new\n+more\n' },
    };
    render(
      transcript([
        calls(
          script('first', {
            calls: [
              { callId: 'a', toolName: 'bash', status: 'completed' },
              { callId: 'b', toolName: 'file_edit', status: 'completed', result: edit },
              { callId: 'c', toolName: 'bash', status: 'failed' },
              { callId: 'd', toolName: 'bash', status: 'blocked' },
            ],
          }),
          script('second', { calls: [] })
        ),
      ])
    );
    expect(summaries()[0]).toHaveAccessibleName(
      'Used 5 tools, 2 lines added, 1 removed, 1 failed, 1 blocked'
    );
  });

  it('keeps generated images visible while their run is folded', () => {
    const image = {
      type: 'image' as const,
      artifactId: 'art_chart',
      shortCode: 'chart',
      filename: 'chart.png',
      mimeType: 'image/png',
    };
    render(transcript([calls(bash('pwd'), tool('chart', 'draw_chart', { attachments: [image] }))]));
    expect(summaries()[0]).toHaveAccessibleName('Used 1 tool');
    expect(screen.getByText('Ran 1 command')).not.toBeVisible();
    expect(screen.getByRole('img', { name: 'chart.png' })).toBeVisible();
  });

  it.each([
    ['image', 'Used 2 tools', false],
    ['artifact', 'Used 1 tool', true],
  ])('folds a script that emits an %s unless it is for the user', (type, label, visible) => {
    const script = tool('script', 'code_execute', {
      metadata: { status: 'completed', calls: [], items: [{ type, artifactId: 'art_page' }] },
      attachments: [
        { type: 'image', artifactId: 'art_page', shortCode: 'page', mimeType: 'image/png' },
      ],
    });
    render(transcript([calls(bash('pwd'), script)]));
    expect(summaries()[0]).toHaveAccessibleName(label);
    const card = screen.getByText('Code execution').closest('details');
    expect(card?.hidden).toBe(!visible);
    expect(card).not.toHaveAttribute('open');
    expect(screen.queryAllByRole('img')).toHaveLength(visible ? 1 : 0);
  });
});
