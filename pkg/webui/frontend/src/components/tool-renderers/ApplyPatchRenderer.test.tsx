import { render, screen } from '@testing-library/react';
import { describe, expect, it } from 'vitest';
import type { ApplyPatchChange } from '../../types';
import ApplyPatchRenderer from './ApplyPatchRenderer';

const renderPatch = (changes: ApplyPatchChange[]) => {
  const toolResult = { toolName: 'apply_patch', success: true, metadata: { changes } };
  return render(<ApplyPatchRenderer toolResult={toolResult} />);
};

describe('ApplyPatchRenderer', () => {
  it('renders structured changes with operations, counts, and line gutters', () => {
    const { container } = renderPatch([
      {
        path: '/tmp/new.txt',
        operation: 'add',
        unifiedDiff: '--- /dev/null\n+++ /tmp/new.txt\n@@ -0,0 +1,1 @@\n+hello\n',
      },
      {
        path: '/tmp/edit.txt',
        operation: 'update',
        unifiedDiff:
          '--- /tmp/edit.txt\n+++ /tmp/edit.txt\n@@ -1,2 +1,2 @@\n-old\n+new\n context\n',
      },
      {
        path: '/tmp/old.txt',
        operation: 'delete',
        unifiedDiff: '--- /tmp/old.txt\n+++ /dev/null\n@@ -1,1 +0,0 @@\n-bye\n',
      },
      {
        path: '/tmp/old-name.txt',
        movePath: '/tmp/new-name.txt',
        operation: 'update',
        unifiedDiff:
          '--- /tmp/old-name.txt\n+++ /tmp/new-name.txt\n@@ -1 +1 @@\n-old name\n+new name\n',
      },
    ]);

    for (const label of ['0 changes', 'A 1', 'M 1', 'D 1', 'Change: Update']) {
      expect(screen.queryByText(label)).not.toBeInTheDocument();
    }
    const texts = (selector: string) =>
      Array.from(container.querySelectorAll(selector), (node) => node.textContent);
    expect(texts('.apply-patch-path')).toEqual([
      '/tmp/new.txt',
      '/tmp/edit.txt',
      '/tmp/old.txt',
      '/tmp/old-name.txt → /tmp/new-name.txt',
    ]);
    expect(texts('.apply-patch-operation')).toEqual(['Write', 'Edit', 'Delete', 'Move']);
    expect(texts('.apply-patch-count-added')).toEqual(['+1', '+1', '+0', '+1']);
    expect(texts('.apply-patch-count-removed')).toEqual(['-0', '-1', '-1', '-1']);

    expect(screen.getByText('@@ -1,2 +1,2 @@')).toBeInTheDocument();
    expect(screen.getByText('old')).toBeInTheDocument();
    expect(screen.getByText('new')).toBeInTheDocument();
    expect(screen.getByText('context')).toBeInTheDocument();
    expect(texts('.diff-line-added .diff-line-number').slice(0, 2)).toEqual(['', '1']);
    expect(texts('.diff-line-removed .diff-line-number').slice(0, 2)).toEqual(['1', '']);
  });

  it('preserves diff content lines that look like file headers', () => {
    renderPatch([
      {
        path: '/tmp/edit.txt',
        operation: 'update',
        unifiedDiff:
          '--- /tmp/edit.txt\n+++ /tmp/edit.txt\n@@ -1,2 +1,2 @@\n--- removed-literal\n+++ added-literal\n context',
      },
    ]);

    expect(screen.queryByText('--- /tmp/edit.txt')).not.toBeInTheDocument();
    expect(screen.queryByText('+++ /tmp/edit.txt')).not.toBeInTheDocument();
    expect(screen.getByText('-- removed-literal')).toBeInTheDocument();
    expect(screen.getByText('++ added-literal')).toBeInTheDocument();
  });

  it('renders large added files without truncating the diff', () => {
    const lines = Array.from({ length: 20 }, (_, index) => `line${index + 1}`);
    renderPatch([
      {
        path: '/tmp/large.txt',
        operation: 'add',
        unifiedDiff: [
          '--- /dev/null',
          '+++ /tmp/large.txt',
          '@@ -0,0 +1,20 @@',
          ...lines.map((line) => `+${line}`),
        ].join('\n'),
      },
    ]);

    expect(screen.getAllByText(/^line\d+$/).map((line) => line.textContent)).toEqual(lines);
    expect(screen.queryByText('... 6 more diff lines omitted ...')).not.toBeInTheDocument();
  });
});
