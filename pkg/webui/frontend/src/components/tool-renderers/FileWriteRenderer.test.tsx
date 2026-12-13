import { render, screen } from '@testing-library/react';
import { describe, expect, it } from 'vitest';
import FileWriteRenderer from './FileWriteRenderer';

describe('FileWriteRenderer', () => {
  const renderWrite = (metadata: Record<string, unknown>) =>
    render(<FileWriteRenderer toolResult={{ toolName: 'file_write', success: true, metadata }} />);

  const lineNumbers = (text: string) => {
    const line = screen.getByText(text).closest('.diff-line');
    return Array.from(
      line?.querySelectorAll('.diff-line-number') ?? [],
      (node) => node.textContent
    );
  };

  it('renders new-file additions with the shared Write header, counts, and line gutters', () => {
    const { container } = renderWrite({
      filePath: '/src/app.js',
      size: 1536,
      language: 'javascript',
      unifiedDiff:
        '--- /dev/null\n+++ /src/app.js\n@@ -0,0 +1,2 @@\n+const x = 1;\n+const y = 2;\n',
    });

    expect(screen.getByText('/src/app.js')).toBeInTheDocument();
    expect(screen.getByText('Write')).toHaveClass('apply-patch-operation-write');
    expect(screen.getByText('+2')).toBeInTheDocument();
    expect(screen.getByText('-0')).toBeInTheDocument();
    expect(screen.queryByText('written')).not.toBeInTheDocument();
    expect(screen.queryByText('javascript')).not.toBeInTheDocument();
    expect(screen.queryByText('1.5 KB')).not.toBeInTheDocument();
    expect(container.querySelector('.diff-block')).toBeInTheDocument();
    expect(container.querySelectorAll('.diff-line-added')).toHaveLength(2);
    expect(lineNumbers('const x = 1;')).toEqual(['', '1']);
    expect(lineNumbers('const y = 2;')).toEqual(['', '2']);
  });

  it('renders overwrites with real additions, removals, and absolute line numbers', () => {
    const { container } = renderWrite({
      filePath: '/test.js',
      content: 'const x = 1;\nconst y = 2;',
      unifiedDiff: '@@ -10,2 +10,3 @@\n-const x = 0;\n+const x = 1;\n+const y = 2;\n unchanged\n',
    });

    expect(screen.getByText('Write')).toBeInTheDocument();
    expect(screen.getByText('+2')).toBeInTheDocument();
    expect(screen.getByText('-1')).toBeInTheDocument();
    expect(container.querySelectorAll('.diff-line-added')).toHaveLength(2);
    expect(lineNumbers('const x = 0;')).toEqual(['10', '']);
    expect(lineNumbers('const x = 1;')).toEqual(['', '10']);
    expect(lineNumbers('const y = 2;')).toEqual(['', '11']);
    expect(lineNumbers('unchanged')).toEqual(['11', '12']);
    expect(container.querySelector('.tool-code-block')).not.toBeInTheDocument();
  });

  it.each([
    '',
    undefined,
  ])('renders no diff or legacy content fallback for unifiedDiff %s', (unifiedDiff) => {
    const { container } = renderWrite({
      filePath: '/test.txt',
      content: 'unchanged content',
      unifiedDiff,
    });

    expect(container.querySelector('.tool-code-block')).not.toBeInTheDocument();
    expect(container.querySelector('.diff-block')).not.toBeInTheDocument();
    expect(screen.getByText('Write')).toBeInTheDocument();
    expect(screen.getByText('/test.txt')).toBeInTheDocument();
    expect(screen.getByText('+0')).toBeInTheDocument();
    expect(screen.getByText('-0')).toBeInTheDocument();
    expect(screen.queryByText('unchanged content')).not.toBeInTheDocument();
  });
});
