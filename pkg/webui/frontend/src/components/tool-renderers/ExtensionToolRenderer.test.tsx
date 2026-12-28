import { act, fireEvent, render, screen } from '@testing-library/react';
import { afterEach, describe, expect, it, vi } from 'vitest';
import type { ExtensionToolMetadata, TaskRunSnapshot } from '../../types';
import ExtensionToolRenderer from './ExtensionToolRenderer';

const renderExtension = (metadata: ExtensionToolMetadata, error?: string) => {
  const toolResult = { toolName: 'extension_tool', success: !error, error, metadata };
  return render(<ExtensionToolRenderer toolResult={toolResult} />);
};

describe('ExtensionToolRenderer', () => {
  it('isolates a card, passes result data literally, and keeps the ordinary output accessible', () => {
    const attack = '</script><img src=x onerror=alert(1)>';
    const { container } = renderExtension({
      toolName: 'weather',
      output: 'Sunny',
      data: { city: attack },
      cardHtml: '<p>Forecast</p>',
    });
    const frame = screen.getByTitle('extension_tool result') as HTMLIFrameElement;
    expect(frame.getAttribute('sandbox')).toBe('allow-scripts');
    expect(frame.getAttribute('referrerpolicy')).toBe('no-referrer');
    expect(frame.srcdoc).toContain("default-src 'none'");
    expect(frame.srcdoc).toContain("form-action 'none'");
    expect(frame.srcdoc).not.toContain(attack);
    const doc = new DOMParser().parseFromString(frame.srcdoc, 'text/html');
    expect(JSON.parse(doc.getElementById('card-data')?.textContent ?? '').result).toEqual({
      tool: 'weather',
      success: true,
      output: 'Sunny',
      data: { city: attack },
    });
    expect(container.querySelector('details')).toHaveTextContent('Sunny');
    expect(container.querySelector('img')).toBeNull();
    const data = { kodelet: 'card-size', height: 100000 };
    act(() => window.dispatchEvent(new MessageEvent('message', { source: window, data })));
    expect(frame.height).toBe('160');
    act(() =>
      window.dispatchEvent(new MessageEvent('message', { source: frame.contentWindow, data }))
    );
    expect(frame.height).toBe('480');
    fireEvent.load(frame);
    fireEvent.load(frame);
    expect(screen.getByRole('alert')).toHaveTextContent('another page');
    expect(container.querySelector('iframe')).toBeNull();
  });

  it('stays on the normal renderer for incomplete and oversized cards', () => {
    const toolResult = {
      toolName: 'weather',
      success: true,
      metadata: { output: 'Pending', cardHtml: '<p>Card</p>' },
    };
    const { container, rerender } = render(
      <ExtensionToolRenderer toolResult={toolResult} isPartial />
    );
    expect(container.querySelector('iframe')).toBeNull();
    rerender(
      <ExtensionToolRenderer
        toolResult={{ ...toolResult, metadata: { output: 'Done', cardHtml: '🌳'.repeat(16385) } }}
      />
    );
    expect(container.querySelector('iframe')).toBeNull();
    expect(container).toHaveTextContent('Done');
  });

  it('renders markdown without exposing the summary, internal IDs or raw output', () => {
    const { container } = renderExtension({
      toolName: 'send_instruction',
      executionTime: 125000000,
      output: 'Started run run_456.',
      data: {
        agent_id: 'agt_123',
        run_id: 'run_456',
        conversation_id: 'conv_789',
        presentation: {
          summary: 'Follow up parser-reviewer',
          body: 'Review **parser recovery** and the retry path.',
          format: 'markdown',
        },
      },
    });

    expect(container).toHaveTextContent(/^Review parser recovery and the retry path\.$/);
    expect(container.querySelector('.extension-presentation-body strong')).toHaveTextContent(
      'parser recovery'
    );
    expect(container.querySelector('.tool-terminal')).toBeNull();
  });

  it('renders markdown presentation tables and code blocks safely', () => {
    const { container } = renderExtension({
      output: 'model-facing rows',
      data: {
        presentation: {
          summary: 'Queried memory (events) · 2 rows',
          body: [
            '```sql',
            'SELECT entry_index, kind FROM events',
            '```',
            '',
            '| entry\\_index | kind |',
            '| ---: | --- |',
            '| 3 | tool-result |',
            '| 4 | \\<img src=x onerror=alert(1)\\> |',
          ].join('\n'),
          format: 'markdown',
        },
      },
    });

    const body = container.querySelector('.tool-compact-markdown');
    expect(body?.querySelector('pre code')).toHaveTextContent(
      'SELECT entry_index, kind FROM events'
    );
    const texts = (selector: string) =>
      Array.from(body?.querySelectorAll(selector) ?? [], (cell) => cell.textContent);
    expect(texts('th')).toEqual(['entry_index', 'kind']);
    expect(body?.querySelector('th')).toHaveAttribute('align', 'right');
    expect(texts('td')).toEqual(['3', 'tool-result', '4', '<img src=x onerror=alert(1)>']);
    expect(body?.querySelector('img')).toBeNull();
    expect(screen.queryByText('model-facing rows')).not.toBeInTheDocument();
  });

  it('sanitizes generic markdown presentation bodies', () => {
    const { container } = renderExtension({
      data: {
        presentation: {
          summary: 'Steer parser-reviewer',
          body: '<img src=x onerror="alert(1)">Focus on [unsafe](javascript:alert(1)) handling.',
          format: 'markdown',
        },
      },
    });

    expect(container.querySelector('.extension-presentation-body')).toHaveTextContent(
      'Focus on unsafe handling.'
    );
    expect(container.querySelector('img, a')).toBeNull();
  });

  it('uses plain output, not markdown, when presentation omits the body', () => {
    const { container } = renderExtension({
      output: '**Inspection complete.**',
      data: { presentation: { summary: 'Wait for parser-reviewer', format: 'markdown' } },
    });

    expect(screen.queryByText('Wait for parser-reviewer')).not.toBeInTheDocument();
    expect(container.querySelector('.tool-terminal')).toHaveTextContent('**Inspection complete.**');
    expect(container.querySelector('strong')).toBeNull();
  });

  it('pretty-prints JSON when presentation falls back to extension output', () => {
    const { container } = renderExtension({
      output: '{"branch":"main","changes":0}',
      data: { presentation: { summary: 'Inspect branch' } },
    });

    expect(container.querySelector('.tool-code-block code')?.textContent).toBe(
      '{\n  "branch": "main",\n  "changes": 0\n}'
    );
  });

  it('does not fall back to extension output for an explicitly empty body', () => {
    renderExtension({
      output: 'Internal worker details.',
      data: { presentation: { summary: 'Wait for parser-reviewer', body: '' } },
    });

    expect(
      screen.getByText('Extension tool completed without presentation details.')
    ).toBeInTheDocument();
    expect(screen.queryByText('Internal worker details.')).not.toBeInTheDocument();
  });

  it('keeps host errors visible alongside presentation content', () => {
    const error = 'The worker is no longer running.';
    const presentation = { summary: 'Steer parser-reviewer', body: 'Focus on parser recovery.' };
    renderExtension({ output: 'Internal worker details.', data: { presentation } }, error);

    expect(screen.queryByText(presentation.summary)).not.toBeInTheDocument();
    expect(screen.getByText(error)).toBeInTheDocument();
    expect(screen.getByText(presentation.body)).toBeInTheDocument();
    expect(screen.queryByText('Internal worker details.')).not.toBeInTheDocument();
  });

  it('does not repeat a host error through the presentation fallback body', () => {
    const error = 'The worker could not be canceled.';
    renderExtension({ output: error, data: { presentation: { summary: 'Cancel task' } } }, error);

    expect(screen.getAllByText(error)).toHaveLength(1);
    expect(
      screen.queryByText('Extension tool completed without presentation details.')
    ).not.toBeInTheDocument();
  });

  it('falls back to normal rendering for unsafe presentation metadata', () => {
    const presentation = {
      summary: 'Follow up \u202eparser-reviewer',
      body: 'This body must not replace normal output.',
    };
    renderExtension({
      toolName: 'send_instruction',
      output: 'Normal extension output.',
      data: { presentation },
    });

    expect(screen.getByText('send_instruction')).toBeInTheDocument();
    expect(screen.getByText('Normal extension output.')).toBeInTheDocument();
    expect(screen.queryByText(presentation.body)).not.toBeInTheDocument();
  });

  it('shows errors for generic failed extension tools', () => {
    renderExtension({ toolName: 'weather', output: '' }, 'extension timed out');

    expect(screen.getByText('extension timed out')).toBeInTheDocument();
    expect(screen.queryByText('Extension tool completed without output.')).not.toBeInTheDocument();
  });
});

describe('Extension task runs', () => {
  const completed: TaskRunSnapshot = {
    version: 1,
    revision: 2,
    kind: 'subagent',
    status: 'completed',
    phase: 'completed',
    title: 'Delegated task',
    elapsedMs: 1000,
    counts: { succeeded: 1, failed: 0, running: 0 },
    activities: [],
  };

  afterEach(() => {
    vi.useRealTimers();
  });

  it('tracks elapsed time across live snapshots and stops ticking on completion', () => {
    vi.useFakeTimers();
    const snapshot: TaskRunSnapshot = {
      version: 1,
      revision: 7,
      kind: 'code_search',
      status: 'running',
      phase: 'working',
      title: 'Searching code',
      detail: '2 actions running',
      elapsedMs: 68000,
      counts: { succeeded: 10, failed: 0, running: 2 },
      activities: [
        {
          id: 'search-1',
          sequence: 1,
          kind: 'grep_tool',
          label: 'Search "HandleToolUpdate" in pkg/',
          status: 'succeeded',
        },
        {
          id: 'read-1',
          sequence: 2,
          kind: 'file_read',
          label: 'Read pkg/llm/base/tool_execution.go',
          status: 'running',
        },
      ],
      omittedSucceeded: 9,
    };
    const view = (taskRun: TaskRunSnapshot, isPartial = true) => {
      const metadata = { output: 'Searching code - 2 actions running', data: { taskRun } };
      const toolResult = { toolName: 'code_search', success: true, metadata };
      return <ExtensionToolRenderer isPartial={isPartial} toolResult={toolResult} />;
    };
    const { container, rerender } = render(view(snapshot));

    expect(screen.queryByText('Searching code')).not.toBeInTheDocument();
    expect(container.querySelector('.task-run-headline')).not.toBeInTheDocument();
    expect(screen.getByText('10 done · 2 running · 1m 08s')).toBeInTheDocument();
    expect(screen.getByText('Search "HandleToolUpdate" in pkg/')).toBeInTheDocument();
    expect(screen.getByText('+9 earlier completed')).toBeInTheDocument();
    expect(container.querySelector('.task-run-activity.is-running')).toBeInTheDocument();

    act(() => vi.advanceTimersByTime(1000));
    expect(screen.getByText('10 done · 2 running · 1m 09s')).toBeInTheDocument();

    act(() => vi.advanceTimersByTime(1000));
    expect(screen.getByText('10 done · 2 running · 1m 10s')).toBeInTheDocument();

    const updated = { ...snapshot, revision: 8, elapsedMs: 75000 };
    rerender(view(updated));
    expect(screen.getByText('10 done · 2 running · 1m 15s')).toBeInTheDocument();

    act(() => vi.advanceTimersByTime(1000));
    expect(screen.getByText('10 done · 2 running · 1m 16s')).toBeInTheDocument();

    rerender(view({ ...updated }));
    act(() => vi.advanceTimersByTime(1000));
    expect(screen.getByText('10 done · 2 running · 1m 17s')).toBeInTheDocument();

    rerender(view(updated, false));
    expect(vi.getTimerCount()).toBe(0);
  });

  it('hides Markdown fence-only failed activity previews', () => {
    const taskRun: TaskRunSnapshot = {
      ...completed,
      status: 'failed',
      phase: 'failed',
      title: 'Delegated task failed',
      counts: { succeeded: 0, failed: 2, running: 0 },
      activities: [
        {
          id: 'test-1',
          sequence: 1,
          kind: 'bash',
          label: 'Bash: Run TypeScript SDK unit tests',
          status: 'failed',
          preview: '```',
        },
        {
          id: 'test-2',
          sequence: 2,
          kind: 'bash',
          label: 'Bash: Run Go tests',
          status: 'failed',
          preview: '```text\nGo tests failed\n```',
        },
      ],
    };
    renderExtension({ output: 'tests failed', data: { taskRun } }, 'tests failed');

    expect(screen.getAllByText('tests failed')).toHaveLength(1);
    expect(screen.getByText('Bash: Run TypeScript SDK unit tests')).toBeInTheDocument();
    expect(screen.getByText('Go tests failed')).toBeInTheDocument();
    expect(screen.queryByText('```')).not.toBeInTheDocument();
  });

  it('renders the completed response as markdown and toggles activity', async () => {
    const taskRun = { ...completed, omittedSucceeded: 1 };
    const { container } = renderExtension({
      output: '## Findings\n\nTests now **pass**.',
      data: { taskRun },
    });

    expect(screen.queryByText('Delegated task')).not.toBeInTheDocument();
    expect(screen.getByRole('heading', { name: 'Findings' })).toBeInTheDocument();
    expect(container.querySelector('.task-run-response strong')).toHaveTextContent('pass');
    fireEvent.click(screen.getByText('Show activity'));
    const hide = await screen.findByText('Hide activity');
    expect(screen.getByText('+1 earlier completed')).toBeVisible();
    fireEvent.click(hide);
    expect(await screen.findByText('Show activity')).toBeInTheDocument();
    expect(screen.getByText('+1 earlier completed')).not.toBeVisible();
  });

  it('sanitizes raw HTML and unsafe links in task markdown', () => {
    const { container } = renderExtension({
      output: [
        '<img src=x onerror="alert(1)">',
        '',
        '[unsafe](javascript:alert(1))',
        '',
        '[encoded](jav&#x61;script&colon;alert(1))',
      ].join('\n'),
      data: { taskRun: completed },
    });

    expect(container.querySelector('img')).not.toBeInTheDocument();
    expect(screen.getByText('unsafe').closest('a')).toBeNull();
    expect(screen.getByText('encoded').closest('a')).toBeNull();
  });

  it.each([
    { reason: 'malformed', taskRun: { version: 1 } },
    {
      reason: 'oversized',
      taskRun: {
        ...completed,
        counts: { succeeded: 15, failed: 0, running: 0 },
        activities: Array.from({ length: 15 }, (_, index) => ({
          id: `activity-${index}`,
          sequence: index + 1,
          kind: 'file_read',
          label: `Read file-${index}.go`,
          status: 'succeeded',
        })),
      },
    },
  ])('falls back to generic output for $reason task snapshots', ({ taskRun }) => {
    const { container } = renderExtension({ output: 'plain fallback', data: { taskRun } });

    expect(container.querySelector('.tool-terminal')).toHaveTextContent('plain fallback');
    expect(container.querySelector('.task-run-result, .task-run-progress')).toBeNull();
  });
});
