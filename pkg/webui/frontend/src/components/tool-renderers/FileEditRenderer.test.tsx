import { render, screen } from '@testing-library/react';
import { describe, expect, it } from 'vitest';
import FileEditRenderer from './FileEditRenderer';

describe('FileEditRenderer', () => {
  const renderEdit = (metadata: Record<string, unknown>) =>
    render(<FileEditRenderer toolResult={{ toolName: 'file_edit', success: true, metadata }} />);

  it('renders with the same operation, counts, and absolute line gutters as apply_patch', () => {
    const { container } = renderEdit({
      filePath: '/src/main.js',
      unifiedDiff:
        '--- /src/main.js\n+++ /src/main.js\n@@ -10 +10 @@\n-const x = 1;\n+const x = 2;\n',
      edits: [
        { startLine: 10, endLine: 10, oldContent: 'const x = 1;', newContent: 'const x = 2;' },
      ],
    });

    expect(screen.getByText('Edit')).toBeInTheDocument();
    expect(screen.getByText('/src/main.js')).toBeInTheDocument();
    expect(screen.getByText('+1')).toBeInTheDocument();
    expect(screen.getByText('-1')).toBeInTheDocument();
    expect(screen.queryByText('1 replacement')).not.toBeInTheDocument();
    expect(screen.queryByText('targeted edit')).not.toBeInTheDocument();

    const numbers = (selector: string) =>
      Array.from(container.querySelectorAll(selector), (node) => node.textContent);
    expect(numbers('.diff-line-removed .diff-line-number')).toEqual(['10', '']);
    expect(numbers('.diff-line-added .diff-line-number')).toEqual(['', '10']);
  });

  it('combines replace-all hunks under one file header', () => {
    const { container } = renderEdit({
      filePath: '/src/app.js',
      replaceAll: true,
      replacedCount: 2,
      unifiedDiff: '@@ -5 +5,2 @@\n-old\n+new\n+extra\n@@ -10 +11 @@\n-old2\n+new2\n',
      edits: [
        { startLine: 5, endLine: 5, oldContent: 'old', newContent: 'new\nextra' },
        { startLine: 10, endLine: 10, oldContent: 'old2', newContent: 'new2' },
      ],
    });

    expect(screen.getByText('/src/app.js')).toBeInTheDocument();
    expect(screen.getByText('+3')).toBeInTheDocument();
    expect(screen.getByText('-2')).toBeInTheDocument();
    expect(screen.getByText('@@ -5 +5,2 @@')).toBeInTheDocument();
    expect(screen.getByText('@@ -10 +11 @@')).toBeInTheDocument();

    const addedLines = container.querySelectorAll('.diff-line-added');
    expect(addedLines[2]?.querySelectorAll('.diff-line-number')[1]).toHaveTextContent('11');
  });

  it('renders without diff blocks when there are no edits', () => {
    const { container } = renderEdit({
      filePath: '/empty.txt',
      edits: [],
    });

    expect(screen.getByText('/empty.txt')).toBeInTheDocument();
    expect(screen.getByText('+0')).toBeInTheDocument();
    expect(screen.getByText('-0')).toBeInTheDocument();
    expect(container.querySelector('.diff-block')).not.toBeInTheDocument();
  });
});
