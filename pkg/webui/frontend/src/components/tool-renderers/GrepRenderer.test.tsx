import { render, screen } from '@testing-library/react';
import { describe, expect, it } from 'vitest';
import type { GrepMetadata } from '../../types';
import GrepRenderer from './GrepRenderer';

describe('GrepRenderer', () => {
  const grep = (metadata: GrepMetadata) => (
    <GrepRenderer toolResult={{ toolName: 'grep_tool', success: true, metadata }} />
  );
  const renderGrep = (metadata: GrepMetadata) => render(grep(metadata));

  it('shows the search summary and highlights per-file matches', () => {
    const { container } = renderGrep({
      pattern: 'error',
      path: '/src',
      include: '*.ts',
      results: [
        {
          filePath: 'app.ts',
          matches: [
            { lineNumber: 10, content: '  console.error("failed")' },
            { lineNumber: 11, content: 'return error' },
          ],
        },
      ],
    });

    expect(screen.getByText('2 matches')).toBeInTheDocument();
    expect(screen.getByText('1 files')).toBeInTheDocument();
    expect(screen.getByText('/src')).toBeInTheDocument();
    expect(screen.getByText('*.ts')).toBeInTheDocument();
    expect(screen.getByText('app.ts')).toBeInTheDocument();
    expect(screen.getByText('10')).toBeInTheDocument();
    expect(container.querySelector('mark.grep-mark')?.textContent).toBe('error');
  });

  it('supports flat fallback results and unknown files', () => {
    const { container } = renderGrep({
      pattern: 'TODO',
      results: [{ filePath: '', lineNumber: 1, content: 'TODO: follow up' }],
    });

    expect(screen.getByText('Unknown')).toBeInTheDocument();
    expect(container.querySelector('.grep-line')?.textContent).toContain('TODO: follow up');
  });

  it.each([
    '[todo]',
    '&',
    '.*',
    '',
  ])('renders HTML as text while highlighting literal %j', (pattern) => {
    const content = '[todo] & .* <img src=x onerror="alert(1)">';
    const { container } = renderGrep({
      pattern,
      results: [{ filePath: 'app.ts', matches: [{ lineNumber: 1, content }] }],
    });
    const line = container.querySelector('.grep-line > span:last-child');

    expect(line?.textContent).toBe(content);
    expect(line?.querySelectorAll('mark')).toHaveLength(pattern ? 1 : 0);
    if (pattern) {
      expect(line?.querySelector('mark')).toHaveTextContent(pattern);
    }
    expect(container.querySelector('img')).toBeNull();
  });

  it('preserves case and highlights every occurrence except in context lines', () => {
    const matches = [
      { lineNumber: 9, content: 'function handleError() {', isContext: true },
      { lineNumber: 10, content: 'Error error ERROR' },
    ];
    const { container } = renderGrep({
      pattern: 'error',
      results: [{ filePath: 'app.ts', matches }],
    });

    expect(container.querySelector('.grep-line.context')).toHaveTextContent(
      'function handleError()'
    );
    expect(Array.from(container.querySelectorAll('mark'), (mark) => mark.textContent)).toEqual([
      'Error',
      'error',
      'ERROR',
    ]);
  });

  it('keeps flat results from the same file keyed by source line when reordered', () => {
    const results = [
      { filePath: 'app.ts', lineNumber: 1, content: 'TODO: first' },
      { filePath: 'app.ts', lineNumber: 2, content: 'TODO: second' },
    ];
    const { container, rerender } = renderGrep({ pattern: 'TODO', results });
    const blocks = container.querySelectorAll('.grep-block');
    rerender(grep({ pattern: 'TODO', results: [...results].reverse() }));

    const reordered = container.querySelectorAll('.grep-block');
    expect(reordered[0]).toBe(blocks[1]);
    expect(reordered[1]).toBe(blocks[0]);
  });

  it('renders truncation details when results are capped', () => {
    const { container } = renderGrep({
      pattern: 'test',
      truncated: true,
      truncationReason: 'file_limit',
      maxResults: 25,
      results: [{ filePath: 'file.ts', matches: [{ lineNumber: 1, content: 'test value' }] }],
    });

    expect(screen.getByText('Truncated: max 25 files')).toBeInTheDocument();
    expect(container.querySelector('.quiet-tool-warning')).toBeInTheDocument();
  });

  it('shows an empty state when no matches exist', () => {
    renderGrep({ pattern: 'nonexistent', results: [] });

    expect(screen.getByText('No matches found')).toBeInTheDocument();
  });
});
