import { render, screen } from '@testing-library/react';
import { describe, expect, it } from 'vitest';
import type { FileMetadata } from '../../types';
import FileReadRenderer from './FileReadRenderer';

describe('FileReadRenderer', () => {
  const renderFileRead = (metadata: FileMetadata) =>
    render(<FileReadRenderer toolResult={{ toolName: 'file_read', success: true, metadata }} />);

  it('shows the file language and trims trailing but not interior blank lines', () => {
    const { container } = renderFileRead({
      filePath: '/src/main.js',
      lines: ['const x = 1;', '', 'const y = 2;', '', ''],
    });

    expect(screen.getByText('/src/main.js')).toBeInTheDocument();
    expect(screen.getByText('javascript')).toBeInTheDocument();
    expect(screen.getByText('3 lines')).toBeInTheDocument();
    expect(container.querySelector('.tool-code-block code')?.textContent).toBe(
      'const x = 1;\n\nconst y = 2;'
    );
  });

  it('shows warning and continuation details for truncated reads', () => {
    const { container } = renderFileRead({
      filePath: '/test.txt',
      lines: ['line 1', 'line 2'],
      offset: 10,
      lineLimit: 2,
      remainingLines: 25,
      truncated: true,
    });

    expect(screen.getByText('25 more')).toBeInTheDocument();
    expect(screen.getByText('Use offset=12 to continue reading this file.')).toBeInTheDocument();
    expect(container.querySelector('.quiet-tool-warning')).toBeInTheDocument();
  });

  it('renders an empty file cleanly', () => {
    const { container } = renderFileRead({ filePath: '/empty.txt', lines: [] });

    expect(screen.getByText('/empty.txt')).toBeInTheDocument();
    expect(screen.getByText('0 lines')).toBeInTheDocument();
    expect(container.querySelector('.tool-code-block')).toBeInTheDocument();
  });
});
