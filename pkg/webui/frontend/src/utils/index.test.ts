import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import {
  cn,
  copyToClipboard,
  debounce,
  detectLanguageFromPath,
  escapeHtml,
  escapeUrl,
  formatCompactRelativeTime,
  formatCost,
  formatDuration,
  formatFileSize,
  showToast,
  truncateText,
} from './index';

afterEach(() => {
  vi.useRealTimers();
  vi.restoreAllMocks();
  vi.unstubAllGlobals();
  document.body.replaceChildren();
});

it('formats relative time up to a week and older dates in local time', () => {
  vi.useFakeTimers({ now: new Date('2023-01-10T12:00:00Z') });
  expect(formatCompactRelativeTime(null)).toBe('—');
  expect(formatCompactRelativeTime('invalid')).toBe('—');
  expect(formatCompactRelativeTime('2023-01-10T11:59:30Z')).toBe('just now');
  expect(formatCompactRelativeTime('2023-01-10T11:57:00Z')).toBe('3m ago');
  expect(formatCompactRelativeTime('2023-01-10T09:25:00Z')).toBe('2h ago');
  expect(formatCompactRelativeTime('2023-01-08T12:00:00Z')).toBe('2d ago');
  expect(formatCompactRelativeTime(new Date('2022-01-02T00:30:00').toISOString())).toBe('Jan 2');
  expect(formatCompactRelativeTime(new Date('2022-09-09T23:30:00').toISOString())).toBe('Sep 9');
});

it('sums usage costs including cache reads and creation, defaulting missing costs to zero', () => {
  expect(formatCost(null)).toBe('$0.00');
  expect(formatCost({ inputCost: 0.001 })).toBe('$0.0010');
  expect(
    formatCost({
      inputCost: 0.001,
      outputCost: 0.002,
      cacheCreationCost: 0.0005,
      cacheReadCost: 0.0001,
    })
  ).toBe('$0.0036');
});

describe('copyToClipboard', () => {
  const execCommand = vi.fn();

  beforeEach(() => {
    vi.useFakeTimers();
    const original = Object.getOwnPropertyDescriptor(document, 'execCommand');
    Object.defineProperty(document, 'execCommand', {
      value: execCommand.mockReset().mockReturnValue(true),
      configurable: true,
    });
    return () => {
      if (original) Object.defineProperty(document, 'execCommand', original);
      else Reflect.deleteProperty(document, 'execCommand');
    };
  });

  it('prefers the clipboard API', async () => {
    const writeText = vi.fn();
    vi.stubGlobal('navigator', { clipboard: { writeText } });
    await copyToClipboard('test text');
    expect(writeText).toHaveBeenCalledWith('test text');
    expect(execCommand).not.toHaveBeenCalled();
  });

  it.each([
    ['unavailable', undefined],
    ['denied', { writeText: vi.fn().mockRejectedValue(new Error('Denied')) }],
  ] as const)('falls back to copy when clipboard access is %s', async (_, clipboard) => {
    vi.stubGlobal('navigator', { clipboard });
    const button = document.body.appendChild(document.createElement('button'));
    button.focus();

    await copyToClipboard('test text');

    expect(execCommand).toHaveBeenCalledWith('copy');
    expect(button).toHaveFocus();
    expect(document.querySelector('textarea')).toBeNull();
    expect(document.querySelector('[role=status]')).toHaveTextContent('Copied to clipboard');
  });

  it('reports an error when both clipboard mechanisms fail', async () => {
    vi.stubGlobal('navigator', {});
    execCommand.mockReturnValue(false);
    vi.spyOn(console, 'error').mockImplementation(() => {});
    await copyToClipboard('test text');
    expect(document.querySelector('[role=alert]')).toHaveTextContent('Failed to copy');
  });
});

describe('showToast', () => {
  beforeEach(() => {
    vi.useFakeTimers();
  });

  it.each([
    ['info', 'i', 'status'],
    ['success', '✓', 'status'],
    ['error', '!', 'alert'],
    ['neutral', '·', 'status'],
  ] as const)('renders the %s variant with its marker and live role', (type, marker, role) => {
    showToast('Notification message', type);

    const toast = document.querySelector('.kodelet-toast');
    expect(toast).toHaveAttribute('data-type', type);
    expect(toast).toHaveAttribute('role', role);
    expect(toast).toHaveAttribute('aria-atomic', 'true');
    expect(toast?.querySelector('.toast-marker')).toHaveTextContent(marker);
    expect(toast?.querySelector('.toast-marker')).toHaveAttribute('aria-hidden', 'true');
    expect(toast?.querySelector('button')).toHaveAccessibleName('Dismiss notification');
  });

  it('defaults to info and omits an empty title', () => {
    showToast('Notification message', undefined, '  ');

    expect(document.querySelector('.kodelet-toast')).toHaveAttribute('data-type', 'info');
    expect(document.querySelector('.toast-title')).not.toBeInTheDocument();
  });

  it('stacks simultaneous notifications with independent expiration', () => {
    showToast('First notification');
    vi.advanceTimersByTime(1000);
    showToast('Second notification');

    const stack = document.querySelector('.kodelet-toasts');
    expect(document.querySelectorAll('.kodelet-toasts')).toHaveLength(1);
    expect(stack).toHaveAccessibleName('Notifications');
    expect(stack?.children).toHaveLength(2);

    vi.advanceTimersByTime(1999);
    expect(stack?.children).toHaveLength(2);
    vi.advanceTimersByTime(1);
    expect(stack?.children).toHaveLength(1);
    expect(stack).toHaveTextContent('Second notification');
    expect(stack).not.toHaveTextContent('First notification');

    vi.advanceTimersByTime(1000);
    expect(stack).not.toBeInTheDocument();
  });

  it('dismisses individual notifications and clears their timers', () => {
    showToast('First notification');
    showToast('Second notification');

    const buttons = document.querySelectorAll<HTMLButtonElement>('.toast-dismiss');
    buttons[0].click();

    expect(document.querySelectorAll('.kodelet-toast')).toHaveLength(1);
    expect(document.querySelector('.kodelet-toast')).toHaveTextContent('Second notification');
    expect(vi.getTimerCount()).toBe(1);

    buttons[1].click();
    expect(document.querySelector('.kodelet-toasts')).not.toBeInTheDocument();
    expect(vi.getTimerCount()).toBe(0);

    showToast('New notification');
    expect(document.querySelector('.kodelet-toast')).toHaveTextContent('New notification');
  });

  it.each([
    'hover',
    'focus',
  ])('pauses during %s and resumes with only the remaining time', (interaction) => {
    showToast('Read at your own pace');
    const toast = document.querySelector('.kodelet-toast');
    const dismiss = toast?.querySelector('button');

    vi.advanceTimersByTime(1000);
    if (interaction === 'hover') toast?.dispatchEvent(new MouseEvent('mouseenter'));
    else dismiss?.focus();
    vi.advanceTimersByTime(10000);
    expect(toast).toBeInTheDocument();

    if (interaction === 'hover') toast?.dispatchEvent(new MouseEvent('mouseleave'));
    else dismiss?.blur();
    vi.advanceTimersByTime(1999);
    expect(toast).toBeInTheDocument();
    vi.advanceTimersByTime(1);
    expect(toast).not.toBeInTheDocument();
  });

  it('waits until both hover and focus leave before resuming expiration', () => {
    showToast('Keep visible during interaction');
    const toast = document.querySelector('.kodelet-toast');
    const dismiss = toast?.querySelector('button');

    vi.advanceTimersByTime(1000);
    toast?.dispatchEvent(new MouseEvent('mouseenter'));
    dismiss?.focus();
    toast?.dispatchEvent(new MouseEvent('mouseleave'));
    vi.advanceTimersByTime(5000);
    expect(toast).toBeInTheDocument();

    toast?.dispatchEvent(new MouseEvent('mouseenter'));
    dismiss?.blur();
    vi.advanceTimersByTime(5000);
    expect(toast).toBeInTheDocument();

    toast?.dispatchEvent(new MouseEvent('mouseleave'));
    vi.advanceTimersByTime(2000);
    expect(toast).not.toBeInTheDocument();
  });

  it('renders the trimmed title and multiline message as separate, escaped text', () => {
    const title = '<img src=x onerror="alert(1)">';
    const message = '<script>alert("unsafe")</script>\n& <b>not markup</b>';
    showToast(message, 'info', `  ${title}  `);

    expect(document.querySelector('.toast-title')?.textContent).toBe(title);
    expect(document.querySelector('.toast-message')?.textContent).toBe(message);
    expect(document.querySelector('.kodelet-toast')?.querySelector('img, script, b')).toBeNull();
  });
});

it('escapes HTML for text content', () => {
  expect(escapeHtml('')).toBe('');
  expect(escapeHtml('<div>Test & "quotes"</div>')).toBe(
    '&lt;div&gt;Test &amp; "quotes"&lt;/div&gt;'
  );
});

it('allows HTTP(S) and file URLs but blocks invalid or unsafe links', () => {
  expect(escapeUrl('')).toBe('');
  expect(escapeUrl('http://example.com')).toBe('http://example.com');
  expect(escapeUrl('https://example.com')).toBe('https://example.com');
  expect(escapeUrl('file:///path/to/file')).toBe('file:///path/to/file');
  expect(escapeUrl('not a url')).toBe('#');
  expect(escapeUrl('javascript:alert(1)')).toBe('#');
  expect(escapeUrl('data:text/html,<script>alert(1)</script>')).toBe('#');
});

it('formats file sizes using powers of 1024 and one decimal place', () => {
  expect(formatFileSize(0)).toBe('');
  expect(formatFileSize(100)).toBe('100.0 B');
  expect(formatFileSize(1024)).toBe('1.0 KB');
  expect(formatFileSize(1536)).toBe('1.5 KB');
  expect(formatFileSize(1024 ** 2)).toBe('1.0 MB');
  expect(formatFileSize(1024 ** 3)).toBe('1.0 GB');
});

it('preserves duration strings and formats Go nanoseconds at the appropriate precision', () => {
  expect(formatDuration('1.5s')).toBe('1.5s');
  expect(formatDuration(-1)).toBe('');
  expect(formatDuration(500_000)).toBe('<1ms');
  expect(formatDuration(12_340_000)).toBe('12.3ms');
  expect(formatDuration(150_000_000)).toBe('150ms');
  expect(formatDuration(2_500_000_000)).toBe('2.500s');
});

it('detects language from the last extension, preserving unknown extensions', () => {
  expect(detectLanguageFromPath('')).toBe('');
  expect(detectLanguageFromPath('my.file.test.JS')).toBe('javascript');
  expect(detectLanguageFromPath('file.ts')).toBe('typescript');
  expect(detectLanguageFromPath('file.py')).toBe('python');
  expect(detectLanguageFromPath('file.go')).toBe('go');
  expect(detectLanguageFromPath('file.xyz')).toBe('xyz');
});

describe('debounce', () => {
  beforeEach(() => {
    vi.useFakeTimers();
  });

  it('waits for the full delay after the last call and uses only its arguments', () => {
    const fn = vi.fn();
    const debounced = debounce(fn, 100);
    debounced('first');
    vi.advanceTimersByTime(50);
    debounced('second');
    vi.advanceTimersByTime(99);
    expect(fn).not.toHaveBeenCalled();
    vi.advanceTimersByTime(1);
    expect(fn).toHaveBeenCalledExactlyOnceWith('second');
  });

  it('cancels pending calls', () => {
    const fn = vi.fn();
    const debounced = debounce(fn, 100);

    debounced('test');
    debounced.cancel();
    vi.advanceTimersByTime(100);

    expect(fn).not.toHaveBeenCalled();
  });
});

it('joins only truthy class names', () => {
  expect(cn('foo', null, undefined, false, 'bar', '')).toBe('foo bar');
  expect(cn(null, undefined, false, '')).toBe('');
});

it('appends an ellipsis only when text exceeds the limit', () => {
  expect(truncateText('short', 5)).toBe('short');
  expect(truncateText('very long text here', 10)).toBe('very long ...');
});
