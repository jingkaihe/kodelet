import { render, screen } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import Prism from 'prismjs';
import { describe, expect, it, vi } from 'vitest';
import type { CodeExecutionMetadata, ToolResult } from '../../types';
import ChatToolActivity from '../chat/ChatToolActivity';
import ToolRenderer from '../ToolRenderer';
import CodeExecutionRenderer, { codeExecutionSummary } from './CodeExecutionRenderer';

type Call = CodeExecutionMetadata['calls'][number];
const child = (toolName: string, status: string, overrides: Partial<Call> = {}): Call => ({
  callId: toolName,
  toolName,
  status,
  durationMs: 0,
  ...overrides,
});

const invocation = { callId: 'code', name: 'code_execute', input: '{}' };
const result = {
  toolName: 'code_execute',
  metadataType: 'code_execute',
  success: true,
  metadata: {
    status: 'completed',
    durationMs: 12,
    outputs: ['Selected output'],
    calls: [
      child('search', 'completed', { durationMs: 4 }),
      child('write', 'blocked', { errorKind: 'blocked' }),
    ],
  },
} satisfies ToolResult;
const previous = { ...invocation, callId: 'prev', result };

const imageShapedJSON = { type: 'image', artifactId: 'art_unselected' };
const typedResult: ToolResult = {
  ...result,
  metadata: {
    ...result.metadata,
    items: [
      { type: 'json', value: 'Before' },
      { type: 'image', artifactId: 'art_viewed', detail: 'original' },
      { type: 'json', value: imageShapedJSON },
      { type: 'artifact', artifactId: 'art_retained' },
      { type: 'json', value: 'After' },
    ],
  },
  attachments: ['viewed', 'retained', 'unselected'].map((name) => ({
    type: 'image',
    artifactId: `art_${name}`,
    shortCode: name,
    mimeType: 'image/png',
    alt: name,
  })),
};

describe('CodeExecutionRenderer', () => {
  it('counts child outcomes separately and warns even on a folded cancelled parent', async () => {
    const calls = [
      child('bash', 'unknown', {
        outcome: 'cancelled',
        input: { command: 'echo test' },
        result: { toolName: 'bash', success: true },
      }),
      child('file_read', 'blocked', {
        result: {
          toolName: 'file_read',
          success: false,
          outcome: 'blocked_by_recipe',
          error: 'policy denied',
        },
      }),
      child('file_edit', 'failed', { outcome: 'blocked_by_extension', detailsOmitted: true }),
      child('file_write', 'failed', { errorKind: 'cancelled' }),
      child('clock_sleep', 'failed', { errorKind: 'invalid_input' }),
    ];
    const parent = {
      ...invocation,
      result: {
        ...result,
        success: false,
        outcome: 'cancelled',
        error: 'script cancelled',
        metadata: { status: 'cancelled', durationMs: 12, calls },
      },
    };
    render(<ChatToolActivity tools={[previous, parent]} />);
    const title = screen.getByText('Run code · Cancelled');
    const group = title.closest('details');
    expect(group).not.toHaveAttribute('open');
    expect(group).not.toHaveClass('activity-card-error');
    expect(group).toHaveTextContent(
      '5 tool calls · 1 failed · 2 blocked · 1 cancelled · 1 unknown'
    );
    expect(group).not.toHaveTextContent('execution failed');
    expect(screen.getByText('1 unknown')).toHaveClass('code-execution-warning');
    expect(group?.querySelector('.activity-marker')).toHaveTextContent('!');
    await userEvent.click(title);
    expect(screen.getByText('script cancelled')).toBeVisible();
    for (const label of [
      'Bash · Outcome unknown',
      'Read file · Blocked by recipe',
      'Edit file · Blocked by extension',
      'Write file · Cancelled',
      'Wait · Invalid input',
    ]) {
      const child = screen.getByText(label);
      expect(child).toBeVisible();
      expect(child.closest('details')).not.toHaveAttribute('open');
    }
    const unknown = screen.getByText('Bash · Outcome unknown');
    expect(unknown.closest('summary')?.querySelector('.activity-marker')).toHaveTextContent('!');
    await userEvent.click(unknown);
    expect(group).not.toHaveTextContent('Check for side effects before retrying.');
    expect(screen.getByText(/echo test/)).toBeVisible();
    await userEvent.click(screen.getByText('Read file · Blocked by recipe'));
    expect(screen.getByText('policy denied')).toBeVisible();
  });

  it('defers code and output until opened, then preserves nested folds', async () => {
    const user = userEvent.setup();
    const highlight = vi.spyOn(Prism, 'highlight');
    const toolResult: ToolResult = {
      ...result,
      metadata: {
        ...result.metadata,
        items: [{ type: 'json', value: { output: 'Latest output' } }],
        calls: [],
      },
    };
    const view = (code: string) => (
      <ChatToolActivity
        tools={[{ ...invocation, input: JSON.stringify({ code }), result: toolResult }]}
      />
    );
    try {
      const { container, rerender } = render(view('return "old";'));
      const parentSummary = screen.getByText('Code execution');
      expect(screen.queryByText('Code')).not.toBeInTheDocument();
      expect(highlight).not.toHaveBeenCalled();

      await user.click(parentSummary);
      expect(screen.getByText('Code')).toBeVisible();
      expect(container.querySelector('pre')).not.toBeInTheDocument();
      rerender(view('return "latest";'));
      expect(highlight).not.toHaveBeenCalled();

      await user.click(screen.getByText('Code'));
      const code = container.querySelector('code.language-javascript');
      expect(code).toHaveTextContent('return "latest";');
      expect(highlight).toHaveBeenCalledTimes(1);
      expect(container.querySelector('code.language-json')).toHaveTextContent('Latest output');
      const nestedDetails = code?.closest('details');

      await user.click(parentSummary);
      expect(nestedDetails).toHaveAttribute('open');
      expect(code).toBeInTheDocument();
      expect(code).not.toBeVisible();
      await user.click(parentSummary);
      expect(container.querySelector('code.language-javascript')).toBe(code);
      expect(code).toBeVisible();
      expect(highlight).toHaveBeenCalledTimes(1);
    } finally {
      highlight.mockRestore();
    }
  });

  it('renders selected output and handled child failures after history reload', async () => {
    const restored = JSON.parse(JSON.stringify(result));
    restored.metadata.calls[1].detailsOmitted = true;
    render(<CodeExecutionRenderer toolResult={restored} />);
    expect(screen.queryByText('Selected output')).not.toBeInTheDocument();
    await userEvent.click(screen.getByText('Code'));
    expect(screen.getByText('Selected output', { selector: 'code' })).toBeInTheDocument();
    await userEvent.click(screen.getByText('search · completed'));
    await userEvent.click(screen.getByText('Write · Not permitted for this turn'));
    expect(
      screen.getByText('Child tool details were not saved for this invocation.')
    ).toBeInTheDocument();
    expect(screen.getByText('Child tool details exceeded the storage limit.')).toBeInTheDocument();
    expect(codeExecutionSummary(restored)).toBe('Code execution · 2 tool calls · 1 blocked');
  });

  it.each([
    [[], 'Code execution'],
    [['completed'], 'Code execution · 1 tool call'],
    [['blocked'], 'Code execution · 1 tool call · 1 blocked'],
    [['unknown', 'cancelled'], 'Code execution · 2 tool calls · 1 cancelled · 1 unknown'],
    [['queued', 'running'], 'Code execution · 2 tool calls · 2 running'],
  ])('omits zero counts for %j', (statuses, expected) => {
    const calls = statuses.map((status) => child('bash', status, { callId: status }));
    expect(codeExecutionSummary({ ...result, metadata: { ...result.metadata, calls } })).toBe(
      expected
    );
  });

  it('renders parent errors and live snapshots', async () => {
    render(
      <CodeExecutionRenderer
        isPartial
        toolResult={{ ...result, success: false, error: 'Timed out' }}
      />
    );
    await userEvent.click(screen.getByText('search · completed'));
    await userEvent.click(screen.getByText('Write · Not permitted for this turn'));
    expect(
      screen.getAllByText('Child tool details were not saved for this invocation.')
    ).toHaveLength(2);
    expect(screen.getByText('Timed out')).toBeInTheDocument();
  });

  it('shows spinners only for queued and running children', () => {
    const calls = ['queued', 'running', 'completed'].map((status) =>
      child('bash', status, { callId: status, input: { description: `${status} command` } })
    );
    const snapshot = { ...result, metadata: { status: 'running', durationMs: 0, calls } };
    const { container, rerender } = render(
      <CodeExecutionRenderer isPartial toolResult={snapshot} />
    );
    for (const status of ['queued', 'running']) {
      const summary = screen.getByText(`bash · ${status} command`).closest('summary');
      expect(summary?.querySelector('.spinner-glyph')).toBeInTheDocument();
      expect(summary?.querySelector('.lucide-check')).not.toBeInTheDocument();
    }
    expect(container.querySelectorAll('.spinner-glyph')).toHaveLength(2);
    expect(container.querySelectorAll('.lucide-check')).toHaveLength(1);

    rerender(<CodeExecutionRenderer toolResult={result} />);
    expect(container.querySelector('.spinner-glyph')).not.toBeInTheDocument();
    expect(container.querySelectorAll('.lucide-check')).toHaveLength(1);
    expect(container.querySelectorAll('.lucide-minus')).toHaveLength(1);
  });

  it('shows code for a pending invocation without metadata', async () => {
    expect(codeExecutionSummary()).toBe('Code execution');
    const pending = { ...invocation, input: '{"code":"return 42;"}' };
    const { container } = render(<ChatToolActivity tools={[pending]} />);
    await userEvent.click(screen.getByText('Code'));
    expect(container.querySelector('code.language-javascript')).toBeVisible();
    expect(container.querySelector('code.language-javascript')).toHaveTextContent('return 42;');
  });

  it('shows a withheld result when policy strips metadata', () => {
    const toolResult = {
      toolName: 'code_execute',
      success: false,
      error: 'Output withheld by policy',
    };
    render(<CodeExecutionRenderer toolResult={toolResult} />);
    expect(screen.getByText('Output withheld by policy')).toBeInTheDocument();
  });

  it('renders ordered typed outputs once, without interpreting ordinary JSON as media', () => {
    const restored = JSON.parse(
      JSON.stringify({ ...typedResult, toolName: 'Code_execute', metadataType: undefined })
    );
    const { container } = render(<ToolRenderer toolResult={restored} />);

    expect(
      Array.from(container.querySelectorAll('pre, img'), (node) =>
        node.tagName === 'IMG' ? node.getAttribute('src') : node.textContent
      )
    ).toEqual([
      'Before',
      '/i/viewed',
      JSON.stringify(imageShapedJSON, null, 2),
      '/i/retained',
      'After',
    ]);
    expect(screen.getByText('Image sent to model · Original detail')).toBeVisible();
    expect(screen.getByText('Retained artifact (not sent to model)')).toBeVisible();
    expect(screen.getByRole('link', { name: 'Download image: retained' })).toHaveAttribute(
      'href',
      '/i/retained?download=1'
    );
    expect(screen.queryByText('Selected output', { selector: 'code' })).not.toBeInTheDocument();
  });

  it('requires matching authorized attachments and hides transient image previews', () => {
    const { rerender } = render(<ToolRenderer toolResult={typedResult} isPartial />);
    expect(screen.queryByRole('img')).not.toBeInTheDocument();
    rerender(<ToolRenderer toolResult={{ ...typedResult, attachments: [] }} />);
    expect(screen.queryByRole('img')).not.toBeInTheDocument();
    expect(screen.queryByRole('link')).not.toBeInTheDocument();
    expect(screen.getAllByText('Image preview unavailable.')).toHaveLength(2);
  });

  it.each([
    false,
    true,
  ])('keeps a single inline gallery when code cards are toggled (after another script: %s)', async (consecutive) => {
    const user = userEvent.setup();
    const current = { ...invocation, result: typedResult };
    const { container } = render(
      <ChatToolActivity tools={consecutive ? [previous, current] : [current]} />
    );
    const cards = Array.from(container.querySelectorAll('.activity-code-group'));
    const details = cards.pop();
    for (const card of cards) expect(card).not.toHaveAttribute('open');
    const summary = details?.querySelector('summary');
    expect(details).toHaveAttribute('open');
    expect(container.querySelectorAll('img')).toHaveLength(2);
    const preview = screen.getByRole('img', { name: 'retained' });
    expect(preview.closest('details')?.querySelector('summary')).toHaveTextContent('Code');
    expect(preview).toBeVisible();
    if (!summary) throw new Error('Expected a code execution card');
    await user.click(summary);
    expect(details).not.toHaveAttribute('open');
    expect(preview).not.toBeVisible();
    expect(container.querySelectorAll('img')).toHaveLength(2);
    await user.click(summary);
    expect(preview).toBeVisible();
    expect(container.querySelectorAll('img')).toHaveLength(2);
  });

  it('nests highlighted code and ordinary child visuals without expanding text output', async () => {
    const user = userEvent.setup();
    const code = 'const reply = await tools.bash({command: "echo done"});';
    const command = child('bash', 'failed', {
      input: { command: 'echo done', description: 'Confirm command' },
      result: {
        toolName: 'bash',
        success: true,
        metadata: { command: 'echo done', output: 'done', exitCode: 0 },
      },
    });
    const patch = child('apply_patch', 'completed', {
      result: {
        toolName: 'apply_patch',
        success: true,
        metadata: {
          changes: [
            { path: 'test.js', operation: 'update', unifiedDiff: '@@ -1 +1 @@\n-old\n+new\n' },
          ],
        },
      },
    });
    const metadata: CodeExecutionMetadata = {
      ...result.metadata,
      items: [{ type: 'json', value: 'Selected' }],
      calls: [
        command,
        { ...command, callId: 'command-2' },
        patch,
        { ...command, callId: 'command-3' },
      ],
    };
    const tool = {
      ...invocation,
      name: 'Code_execute',
      input: JSON.stringify({ code }),
      result: { toolName: 'Code_execute', success: true, metadata },
    };
    const { container } = render(<ChatToolActivity tools={[tool]} />);
    expect(screen.queryByText('Show raw data')).not.toBeInTheDocument();
    await user.click(screen.getByText('Edited 1 file · ran 3 commands'));
    expect(screen.queryByText('Selected')).not.toBeInTheDocument();
    await user.click(screen.getByText('Code'));
    expect(container.querySelector('code.language-javascript')).toHaveTextContent(code);
    expect(container.querySelector('.token.keyword')).toBeVisible();
    expect(screen.getByText('Selected')).toBeVisible();
    expect(screen.queryByText('Selected output')).not.toBeInTheDocument();
    expect(screen.getByText('Selected').closest('details')).toBe(
      screen.getByText('Code').closest('details')
    );
    expect(container.querySelector('.tool-terminal')).not.toBeInTheDocument();
    expect(
      Array.from(container.querySelectorAll('summary[title]'), (node) =>
        node.getAttribute('title')
      ).filter((text) => /^(bash|Edit file)/.test(text ?? ''))
    ).toEqual([
      'bash · Confirm command',
      'bash · Confirm command',
      'Edit file: test.js',
      'bash · Confirm command',
    ]);
    await user.click(screen.getAllByText('bash · Confirm command')[0]);
    expect(container.querySelector('.tool-terminal')).toBeVisible();
    expect(container.querySelector('.bash-tool-badge')).toHaveClass('is-error');
    expect(screen.getByText('Confirm command')).toBeVisible();
    expect(screen.queryByText('Apply patch', { exact: true })).not.toBeInTheDocument();
    expect(screen.getByText('test.js')).toBeVisible();
    await user.click(screen.getByText('test.js'));
    expect(container.querySelector('.diff-block')).toBeVisible();
  });

  it('streams bash and extension rows independently and preserves nested folds through completion', async () => {
    const user = userEvent.setup();
    const command = child('bash', 'running', {
      input: { command: 'npm run tests', description: 'Run tests' },
    });
    const withOutput = (status: string, output: string): Call => ({
      ...command,
      status,
      result: {
        toolName: 'bash',
        success: true,
        metadata: { command: 'npm run tests', output, exitCode: 0 },
      },
    });
    const presentation = {
      summary: 'Streaming extension',
      body: 'partial extension',
      format: 'markdown',
    };
    const stream = child('stream_tool', 'running', {
      result: {
        toolName: 'stream_tool',
        metadataType: 'extension_tool',
        success: true,
        metadata: { data: { presentation } },
      },
    });
    const view = (calls: Call[], inProgress = true) => {
      const metadata = { status: inProgress ? 'running' : 'completed', durationMs: 10, calls };
      const tool = { ...invocation, inProgress, result: { ...result, metadata } };
      return <ChatToolActivity tools={[tool]} />;
    };
    const { container, rerender } = render(view([command, stream]));
    const parent = container.querySelector('details');
    const tests = screen.getByText('bash · Run tests').closest('details');
    const extension = screen.getByText('Streaming extension').closest('details');
    expect(parent).toHaveAttribute('open');
    expect(tests).not.toHaveAttribute('open');
    expect(extension).not.toHaveAttribute('open');
    await user.click(screen.getByText('bash · Run tests'));
    expect(screen.getByText('$ npm run tests')).toBeVisible();
    rerender(view([withOutput('running', 'partial tests'), stream]));
    expect(screen.getByText('partial tests')).toBeVisible();
    expect(screen.queryByText('partial extension')).not.toBeInTheDocument();
    expect(tests?.querySelector('.bash-tool-badge')).toHaveTextContent('running');
    const finished = withOutput('completed', 'tests finished');
    rerender(view([finished, stream]));
    expect(screen.getByText('tests finished')).toBeVisible();
    expect(screen.queryByText('partial tests')).not.toBeInTheDocument();
    expect(tests?.querySelector('.bash-tool-badge')).toHaveTextContent('exit 0');
    await user.click(screen.getByText('bash · Run tests'));
    await user.click(screen.getByText('Streaming extension'));
    expect(screen.getByText('partial extension')).toBeVisible();
    rerender(view([finished, { ...stream, status: 'completed' }], false));
    expect(container.querySelector('details')).toBe(parent);
    expect(parent).not.toHaveAttribute('open');
    expect(tests).not.toHaveAttribute('open');
    expect(extension).toHaveAttribute('open');
    await user.click(screen.getByText('Ran 1 command · used 1 tool'));
    expect(parent).toHaveAttribute('open');
    expect(screen.getByText('partial extension')).toBeVisible();
    expect(screen.getByText('tests finished')).not.toBeVisible();
  });

  it.each([
    false,
    true,
  ])('preserves a user-selected parent fold (open: %s) through completion', async (open) => {
    const user = userEvent.setup();
    const view = (inProgress: boolean) => {
      const tool = { ...invocation, inProgress, result: inProgress ? undefined : result };
      return <ChatToolActivity tools={[tool]} />;
    };
    const { rerender } = render(view(true));
    const summary = screen.getByText(/^Code execution/);
    const parent = summary.closest('details') as HTMLDetailsElement;
    expect(parent.open).toBe(true);
    await user.click(summary);
    if (open) await user.click(summary);
    rerender(view(true));
    expect(parent.open).toBe(open);
    rerender(view(false));
    expect(screen.getByText(/^Code execution/).closest('details')).toBe(parent);
    expect(parent.open).toBe(open);
  });

  it('preserves a nested file row when its live result completes', async () => {
    const user = userEvent.setup();
    const view = (status: string) => {
      const call = child('file_read', status, {
        result: {
          toolName: 'file_read',
          success: true,
          metadata: { filePath: 'notes.txt', lines: ['file content'], offset: 1 },
        },
      });
      const metadata = { status: 'running', durationMs: 1, calls: [call] };
      return <CodeExecutionRenderer isPartial toolResult={{ ...result, metadata }} />;
    };
    const { container, rerender } = render(view('running'));
    const details = container.querySelector('details.activity-file');
    expect(details).not.toHaveAttribute('open');
    await user.click(screen.getByText('Read file: notes.txt'));
    expect(screen.getByText('file content')).toBeVisible();
    rerender(view('completed'));
    expect(container.querySelector('details.activity-file')).toBe(details);
    expect(screen.getByText('file content')).toBeVisible();
  });
});
