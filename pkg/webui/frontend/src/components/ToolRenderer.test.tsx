import { fireEvent, render, screen } from '@testing-library/react';
import { describe, expect, it } from 'vitest';
import type { ToolResult } from '../types';
import ToolRenderer from './ToolRenderer';

describe('ToolRenderer', () => {
  const circular: Record<string, unknown> = { key: 'value' };
  circular.self = circular;

  it.each([
    {
      name: 'object',
      metadata: { key: 'value', number: 42 },
      expected: '{\n  "key": "value",\n  "number": 42\n}',
    },
    { name: 'empty object', metadata: {}, expected: '{}' },
    { name: 'null', metadata: null, expected: 'null' },
    {
      name: 'circular object',
      metadata: circular,
      expected: '{\n  "key": "value",\n  "self": "[Circular]"\n}',
    },
  ])('reveals an unknown tool’s $name metadata on demand', ({ metadata, expected }) => {
    const toolResult = {
      toolName: 'unregistered-tool',
      success: true,
      metadata: metadata as Record<string, unknown>,
    };
    const { container } = render(<ToolRenderer toolResult={toolResult} />);

    expect(screen.getByText('completed')).toBeInTheDocument();
    const button = screen.getByRole('button', { name: 'Show raw data' });
    expect(button).toHaveAttribute('type', 'button');
    expect(container.querySelector('pre')).toBeNull();
    fireEvent.click(button);
    expect(button).not.toBeInTheDocument();
    expect(container.querySelector('pre code')?.textContent).toBe(expected);
  });

  it.each([
    'apply_patch',
    'bash',
    'file_edit',
    'file_read',
    'file_write',
    'glob_tool',
    'grep_tool',
    'skill',
  ])('renders nothing for %s without metadata', (toolName) => {
    const { container } = render(<ToolRenderer toolResult={{ toolName, success: true }} />);
    expect(container).toBeEmptyDOMElement();
  });

  it('uses the bash renderer for failed bash commands so output is still visible', () => {
    const toolResult: ToolResult = {
      toolName: 'bash',
      success: false,
      error: 'Command exited with status 1',
      metadata: {
        command: 'cat missing-file',
        exitCode: 1,
        output: 'cat: missing-file: No such file or directory',
      },
    };

    const { container } = render(<ToolRenderer toolResult={toolResult} />);

    expect(screen.queryByText('cat missing-file')).not.toBeInTheDocument();
    expect(screen.getByRole('button', { name: 'Copy to clipboard' })).toBeInTheDocument();
    expect(screen.getByText('exit 1')).toBeInTheDocument();
    expect(screen.getByText('cat: missing-file: No such file or directory')).toBeInTheDocument();
    expect(container.querySelector('.tool-terminal')).toBeInTheDocument();
    expect(screen.queryByText('Error (bash):')).not.toBeInTheDocument();
  });

  it.each([
    {
      toolName: 'file_read',
      error: 'permission denied',
      metadata: { filePath: '/tmp/secret.txt' },
    },
    { toolName: 'bash', error: undefined, metadata: undefined },
  ])('falls back to an alert when $toolName cannot render a failure', (failure) => {
    render(<ToolRenderer toolResult={{ ...failure, success: false }} />);

    const alert = screen.getByRole('alert');
    expect(alert).toHaveTextContent(`Error (${failure.toolName}):`);
    expect(alert).toHaveTextContent(failure.error ?? 'Unknown error');
  });

  const filePath = '/tmp/edit.go';
  const unifiedDiff = '@@ -7 +7 @@\n-old\n+new\n';
  it.each([
    {
      toolName: 'file_edit',
      operation: 'Edit',
      metadata: {
        filePath,
        unifiedDiff,
        edits: [{ startLine: 7, endLine: 7, oldContent: 'old', newContent: 'new' }],
      },
    },
    { toolName: 'file_write', operation: 'Write', metadata: { filePath, unifiedDiff } },
    {
      toolName: 'apply_patch',
      operation: 'Edit',
      metadata: { changes: [{ path: filePath, operation: 'update', unifiedDiff }] },
    },
  ])('keeps the diff and error for failed $toolName', ({ toolName, operation, metadata }) => {
    const error = 'failed to write file';
    const { container } = render(
      <ToolRenderer toolResult={{ toolName, success: false, error, metadata }} />
    );

    expect(container.firstChild).toHaveClass('apply-patch-result-failed');
    expect(screen.queryByRole('alert')).not.toBeInTheDocument();
    expect(screen.getByText(error)).toBeInTheDocument();
    expect(screen.getByText(operation)).toBeInTheDocument();
    expect(screen.getByText(filePath)).toBeInTheDocument();
    expect(container.querySelector('.diff-line-removed')).toHaveTextContent('old');
    expect(container.querySelector('.diff-line-added')).toHaveTextContent('new');
  });

  it('uses the native search renderer for failed OpenAI web search results', () => {
    const toolResult: ToolResult = {
      toolName: 'openai_web_search',
      success: false,
      error: 'OpenAI web search failed',
      metadata: {
        status: 'failed',
        action: 'search',
        queries: ['kodelet web ui search'],
        sources: ['https://example.com/source'],
      },
    };

    render(<ToolRenderer toolResult={toolResult} />);

    expect(screen.queryByText('kodelet web ui search')).not.toBeInTheDocument();
    expect(screen.getByText('https://example.com/source')).toBeInTheDocument();
    expect(screen.getByText('OpenAI web search failed')).toBeInTheDocument();
    expect(screen.queryByText('Error (openai_web_search):')).not.toBeInTheDocument();
  });

  it('routes extension tools by metadata type instead of registered tool name', () => {
    const toolResult: ToolResult = {
      toolName: 'workspace_summary',
      metadataType: 'extension_tool',
      success: true,
      metadata: {
        extensionId: 'workspace',
        toolName: 'workspace_summary',
        output: '{"files":3}',
      },
    };

    const { container } = render(<ToolRenderer toolResult={toolResult} />);

    expect(screen.getByText('workspace_summary')).toBeInTheDocument();
    expect(screen.queryByText('Show raw data')).not.toBeInTheDocument();
    expect(container.querySelector('.tool-code-block code')?.textContent).toBe(
      '{\n  "files": 3\n}'
    );
  });
});
