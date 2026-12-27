// Utility functions for Kodelet Web UI

import type { Conversation, Runner, Usage } from '../types';

export const getConversationTimestamp = (conversation: Conversation): number => {
  const timestamp =
    conversation.updatedAt ??
    conversation.updated_at ??
    conversation.createdAt ??
    conversation.created_at;

  return timestamp ? new Date(timestamp).getTime() : 0;
};

export const formatCompactRelativeTime = (dateString: string | null | undefined): string => {
  if (!dateString) return '—';

  const date = new Date(dateString);
  if (Number.isNaN(date.getTime())) {
    return '—';
  }

  const diffMs = Math.max(0, Date.now() - date.getTime());
  const minute = 60 * 1000;
  const hour = 60 * minute;
  const day = 24 * hour;

  if (diffMs < minute) return 'just now';
  if (diffMs < hour) return `${Math.floor(diffMs / minute)}m ago`;
  if (diffMs < day) return `${Math.floor(diffMs / hour)}h ago`;
  if (diffMs < 7 * day) return `${Math.floor(diffMs / day)}d ago`;

  return new Intl.DateTimeFormat('en-US', { month: 'short', day: 'numeric' }).format(date);
};

// Cost formatting utility
export const formatCost = (usage: Usage | null | undefined): string => {
  if (!usage) return '$0.00';

  const total =
    (usage.inputCost || 0) +
    (usage.outputCost || 0) +
    (usage.cacheCreationCost || 0) +
    (usage.cacheReadCost || 0);

  return new Intl.NumberFormat('en-US', {
    style: 'currency',
    currency: 'USD',
    minimumFractionDigits: 4,
  }).format(total);
};

export const formatRunnerStatus = (
  runner: Pick<Runner, 'status' | 'activeRunIds'> | null | undefined
): string => {
  if (!runner) {
    return 'offline';
  }
  if (runner.status !== 'busy') {
    return runner.status;
  }

  const activeRunCount = runner.activeRunIds?.length || 1;
  return `${activeRunCount} active`;
};

export const runnerName = (runner: Runner): string =>
  runner.displayName || runner.workspace.name || runner.id;

export const isRunnerAvailable = (runner: Runner | undefined): boolean =>
  Boolean(runner?.connected && (runner.status === 'idle' || runner.status === 'busy'));

export const runnerOptionLabel = (runner: Runner): string =>
  `${runnerName(runner)} — ${runner.host.hostname} — ${formatRunnerStatus(runner)}`;

const fallbackCopyToClipboard = (text: string): boolean => {
  if (typeof document === 'undefined' || typeof document.execCommand !== 'function') {
    return false;
  }

  const textarea = document.createElement('textarea');
  textarea.value = text;
  textarea.setAttribute('readonly', '');
  textarea.style.position = 'fixed';
  textarea.style.top = '0';
  textarea.style.left = '0';
  textarea.style.opacity = '0';
  textarea.style.pointerEvents = 'none';

  const selection = document.getSelection();
  const previousRanges = selection
    ? Array.from({ length: selection.rangeCount }, (_, index) =>
        selection.getRangeAt(index).cloneRange()
      )
    : [];
  const activeElement =
    document.activeElement instanceof HTMLElement ? document.activeElement : null;

  document.body.appendChild(textarea);

  try {
    textarea.focus();
    textarea.select();
    textarea.setSelectionRange(0, textarea.value.length);
    return document.execCommand('copy');
  } finally {
    textarea.remove();

    if (selection) {
      selection.removeAllRanges();
      for (const range of previousRanges) {
        selection.addRange(range);
      }
    }

    activeElement?.focus();
  }
};

// Copy to clipboard utility
export const copyToClipboard = async (text: string): Promise<void> => {
  let clipboardError: unknown;

  try {
    if (navigator.clipboard?.writeText) {
      await navigator.clipboard.writeText(text);
      showToast('Copied to clipboard!', 'success');
      return;
    }
  } catch (err) {
    clipboardError = err;
  }

  if (fallbackCopyToClipboard(text)) {
    showToast('Copied to clipboard!', 'success');
    return;
  }

  console.error('Failed to copy:', clipboardError || new Error('Clipboard API unavailable'));
  showToast('Failed to copy to clipboard', 'error');
};

// Toast notification utility
export const showToast = (
  message: string,
  type: 'info' | 'success' | 'error' | 'neutral' = 'info',
  title?: string
): void => {
  const stack =
    document.querySelector<HTMLDivElement>('.kodelet-toasts') || document.createElement('div');
  if (!stack.isConnected) {
    stack.className = 'kodelet-toasts';
    stack.setAttribute('role', 'region');
    stack.setAttribute('aria-label', 'Notifications');
    document.body.appendChild(stack);
  }

  const toast = document.createElement('div');
  toast.className = 'kodelet-toast';
  toast.dataset.type = type;
  toast.setAttribute('role', type === 'error' ? 'alert' : 'status');
  toast.setAttribute('aria-atomic', 'true');

  const marker = { info: 'i', success: '✓', error: '!', neutral: '·' }[type];
  const trimmedTitle = title?.trim();
  const titleMarkup = trimmedTitle
    ? `<strong class="toast-title">${escapeHtml(trimmedTitle)}</strong>`
    : '';

  toast.innerHTML = `
    <span class="toast-marker" aria-hidden="true">${marker}</span>
    <div class="toast-content">
      ${titleMarkup}
      <span class="toast-message">${escapeHtml(message)}</span>
    </div>
    <button class="toast-dismiss" type="button" aria-label="Dismiss notification">
      <span aria-hidden="true">×</span>
    </button>
  `;

  let remaining = 3000;
  let startedAt = 0;
  let timer: ReturnType<typeof setTimeout> | undefined;
  let hovered = false;
  let focused = false;

  const dismiss = () => {
    clearTimeout(timer);
    toast.remove();
    if (stack.childElementCount === 0) {
      stack.remove();
    }
  };
  const pauseDismissal = () => {
    if (timer === undefined) return;
    clearTimeout(timer);
    timer = undefined;
    remaining = Math.max(0, remaining - (Date.now() - startedAt));
  };
  const resumeDismissal = () => {
    if (hovered || focused || timer !== undefined) return;
    startedAt = Date.now();
    timer = setTimeout(dismiss, remaining);
  };

  toast.querySelector('button')?.addEventListener('click', dismiss);
  toast.addEventListener('mouseenter', () => {
    hovered = true;
    pauseDismissal();
  });
  toast.addEventListener('mouseleave', () => {
    hovered = false;
    resumeDismissal();
  });
  toast.addEventListener('focusin', () => {
    focused = true;
    pauseDismissal();
  });
  toast.addEventListener('focusout', (event) => {
    if (event.relatedTarget instanceof Node && toast.contains(event.relatedTarget)) return;
    focused = false;
    resumeDismissal();
  });

  stack.appendChild(toast);
  resumeDismissal();
};

// HTML escape utility
export const escapeHtml = (text: string): string => {
  if (!text) return '';
  const div = document.createElement('div');
  div.textContent = text;
  return div.innerHTML;
};

// URL validation utility
export const escapeUrl = (url: string): string => {
  if (!url) return '';
  try {
    const parsed = new URL(url);
    // Only allow http(s) and file protocols
    if (!['http:', 'https:', 'file:'].includes(parsed.protocol)) {
      return '#';
    }
    return url;
  } catch {
    return '#';
  }
};

// File size formatting utility
export const formatFileSize = (bytes: number): string => {
  if (!bytes) return '';
  const sizes = ['B', 'KB', 'MB', 'GB'];
  let size = bytes;
  let unit = 0;
  while (size >= 1024 && unit < sizes.length - 1) {
    size /= 1024;
    unit++;
  }
  return `${size.toFixed(1)} ${sizes[unit]}`;
};

// Duration formatting utility.
// Numeric values come from Go time.Duration JSON payloads, which are nanoseconds.
export const formatDuration = (duration: number | string): string => {
  if (typeof duration === 'string') {
    return duration;
  }

  if (!Number.isFinite(duration) || duration < 0) {
    return '';
  }

  const milliseconds = duration / 1_000_000;

  if (milliseconds < 1) {
    return '<1ms';
  }

  if (milliseconds < 1000) {
    const roundedMilliseconds =
      milliseconds >= 100 ? Math.round(milliseconds) : Math.round(milliseconds * 10) / 10;

    return Number.isInteger(roundedMilliseconds)
      ? `${roundedMilliseconds}ms`
      : `${roundedMilliseconds.toFixed(1)}ms`;
  }

  return `${(duration / 1_000_000_000).toFixed(3)}s`;
};

// Language detection from file path
export const detectLanguageFromPath = (filePath: string): string => {
  if (!filePath) return '';
  const ext = filePath.split('.').pop()?.toLowerCase();
  const langMap: Record<string, string> = {
    'js': 'javascript',
    'ts': 'typescript',
    'py': 'python',
    'go': 'go',
    'java': 'java',
    'cpp': 'cpp',
    'c': 'c',
    'cs': 'csharp',
    'php': 'php',
    'rb': 'ruby',
    'rs': 'rust',
    'sh': 'bash',
    'html': 'html',
    'css': 'css',
    'json': 'json',
    'xml': 'xml',
    'yaml': 'yaml',
    'yml': 'yaml',
    'md': 'markdown',
    'sql': 'sql',
  };
  return langMap[ext || ''] || ext || '';
};

// Debounce utility
export type DebouncedFunction<T extends unknown[]> = ((...args: T) => void) & {
  cancel: () => void;
};

export const debounce = <T extends unknown[]>(
  func: (...args: T) => void,
  delay: number
): DebouncedFunction<T> => {
  let timeoutId: number | undefined;
  const debounced = ((...args: T) => {
    clearTimeout(timeoutId);
    timeoutId = window.setTimeout(() => func(...args), delay);
  }) as DebouncedFunction<T>;

  debounced.cancel = () => {
    clearTimeout(timeoutId);
    timeoutId = undefined;
  };

  return debounced;
};

// Class name utility (similar to clsx)
export const cn = (...inputs: (string | undefined | null | boolean)[]): string => {
  return inputs.filter(Boolean).join(' ');
};

/** Counts things in words, such as "1 item" and "2 items". */
export const plural = (count: number, singular: string, pluralForm = `${singular}s`): string =>
  `${count} ${count === 1 ? singular : pluralForm}`;

// Truncate text utility
export const truncateText = (text: string, maxLength: number): string => {
  if (text.length <= maxLength) return text;
  return `${text.substring(0, maxLength)}...`;
};
