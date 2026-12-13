import { fireEvent, render, screen } from '@testing-library/react';
import { describe, expect, it, vi } from 'vitest';
import * as utils from '../../utils';
import { CopyButton, ExternalLink, formatJsonObjectOrArray } from './shared';

vi.mock('../../utils', async (importOriginal) => {
  const actual = await importOriginal<typeof import('../../utils')>();
  return { ...actual, copyToClipboard: vi.fn(), escapeUrl: vi.fn(actual.escapeUrl) };
});

describe('CopyButton', () => {
  it('copies the supplied content with a non-submit button', () => {
    render(<CopyButton content="Copy me" />);

    const button = screen.getByRole('button', { name: 'Copy to clipboard' });
    expect(button).toHaveClass('copy-button');
    expect(button).not.toHaveClass('panel-action-button');
    expect(button).toHaveAttribute('type', 'button');
    fireEvent.click(button);
    expect(utils.copyToClipboard).toHaveBeenCalledWith('Copy me');
  });

  it('uses the supplied label for both the accessible name and tooltip', () => {
    render(<CopyButton content="const value = 1;" className="custom-copy" label="Copy code" />);

    const button = screen.getByRole('button', { name: 'Copy code' });
    expect(button).toHaveAttribute('title', 'Copy code');
    expect(button).toHaveClass('copy-button', 'custom-copy');
  });
});

describe('ExternalLink', () => {
  it('opens the sanitized URL in a new tab without granting opener access', () => {
    vi.mocked(utils.escapeUrl).mockReturnValueOnce('https://safe-url.com');
    render(
      <ExternalLink href="https://example.com" className="custom-link">
        Example Link
      </ExternalLink>
    );

    const link = screen.getByRole('link', { name: 'Open in new tab' });
    expect(link).toHaveTextContent('Example Link');
    expect(link).toHaveClass('tool-action-link', 'custom-link');
    expect(link).toHaveAttribute('href', 'https://safe-url.com');
    expect(link).toHaveAttribute('target', '_blank');
    expect(link).toHaveAttribute('rel', 'noopener noreferrer');
  });

  it('rejects javascript URLs', () => {
    render(<ExternalLink href="javascript:alert(1)">Bad Link</ExternalLink>);

    expect(screen.getByText('Invalid URL')).toBeInTheDocument();
    expect(screen.queryByRole('link')).not.toBeInTheDocument();
  });
});

describe('formatJsonObjectOrArray', () => {
  it('formats valid JSON objects and arrays', () => {
    expect(formatJsonObjectOrArray('{"key":"value"}')?.formatted).toBe('{\n  "key": "value"\n}');
    expect(formatJsonObjectOrArray('[1,2]')?.formatted).toBe('[\n  1,\n  2\n]');
  });

  it('does not treat primitives or invalid JSON as formattable JSON output', () => {
    expect(formatJsonObjectOrArray('"hello"')).toBeNull();
    expect(formatJsonObjectOrArray('42')).toBeNull();
    expect(formatJsonObjectOrArray('not json')).toBeNull();
  });
});
