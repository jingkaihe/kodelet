import { render, screen } from '@testing-library/react';
import { describe, expect, it } from 'vitest';
import type { GlobMetadata } from '../../types';
import GlobRenderer from './GlobRenderer';

describe('GlobRenderer', () => {
  const renderGlob = (metadata: GlobMetadata) =>
    render(<GlobRenderer toolResult={{ toolName: 'glob_tool', success: true, metadata }} />);

  it('renders the glob summary and file metadata', () => {
    const { container } = renderGlob({
      pattern: '*.ts',
      truncated: true,
      path: '/src',
      files: [
        { path: 'src/app.ts', type: 'file', size: 1024, language: 'typescript' },
        { path: 'src/lib', type: 'directory', size: 0 },
      ],
    });

    expect(container.querySelector('.quiet-tool-warning')).toHaveTextContent('truncated');
    expect(screen.getByText('*.ts')).toBeInTheDocument();
    expect(screen.getByText('2 entries')).toBeInTheDocument();
    expect(screen.getByText('/src')).toBeInTheDocument();
    expect(screen.getByText('src/app.ts')).toBeInTheDocument();
    expect(screen.getByText('file · 1.0 KB · typescript')).toBeInTheDocument();
    expect(screen.getByText('src/lib')).toBeInTheDocument();
    expect(screen.getByText('directory')).toBeInTheDocument();
  });

  it('shows a note when more than 24 files are matched', () => {
    renderGlob({
      pattern: '*',
      files: Array.from({ length: 25 }, (_, index) => ({ path: `file${index}.ts` })),
    });

    expect(screen.getByText('file23.ts')).toBeInTheDocument();
    expect(screen.queryByText('file24.ts')).not.toBeInTheDocument();
    expect(screen.getByText('Showing first 24 of 25 matched entries.')).toBeInTheDocument();
  });

  it('shows an empty state when no files are found', () => {
    renderGlob({ pattern: '*.txt', files: [] });

    expect(screen.getByText('No files found')).toBeInTheDocument();
  });
});
