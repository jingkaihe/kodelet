import { Copy, ExternalLink as ExternalLinkIcon } from 'lucide-react';
import type React from 'react';
import type { ToolResult } from '../../types';
import { copyToClipboard, escapeUrl } from '../../utils';

// Shared components for tool renderers

interface CopyButtonProps {
  content: string;
  className?: string;
  label?: string;
}

export const CopyButton: React.FC<CopyButtonProps> = ({
  content,
  className = '',
  label = 'Copy to clipboard',
}) => {
  const handleCopy = () => {
    copyToClipboard(content);
  };

  return (
    <button
      type="button"
      className={`copy-button ${className}`.trim()}
      onClick={handleCopy}
      title={label}
      aria-label={label}
    >
      <Copy aria-hidden="true" className="h-4 w-4" strokeWidth={2} />
    </button>
  );
};

// Streaming tool arguments can be incomplete until the final event.
export const parseToolInput = (input?: string): Record<string, unknown> | null => {
  if (!input) return null;
  try {
    const value: unknown = JSON.parse(input);
    return value && typeof value === 'object' && !Array.isArray(value)
      ? (value as Record<string, unknown>)
      : null;
  } catch {
    return null;
  }
};

export const getMetadataRecord = (toolResult?: ToolResult): Record<string, unknown> | null => {
  const metadata = toolResult?.metadata;
  return metadata && typeof metadata === 'object' ? (metadata as Record<string, unknown>) : null;
};

export const getStringField = (
  source: Record<string, unknown> | null,
  ...keys: string[]
): string | undefined => {
  for (const key of keys) {
    const value = source?.[key];
    if (typeof value === 'string' && value.trim()) return value.trim();
  }
};

export const stringItems = (value: unknown): string[] =>
  Array.isArray(value)
    ? value
        .filter((item): item is string => typeof item === 'string')
        .map((item) => item.trim())
        .filter(Boolean)
    : [];

type JsonObjectOrArray = Record<string, unknown> | unknown[];

export const safeStringify = (obj: unknown): string => {
  const seen = new WeakSet();
  return JSON.stringify(
    obj,
    (_key, val) => {
      if (val != null && typeof val === 'object') {
        if (seen.has(val)) {
          return '[Circular]';
        }
        seen.add(val);
      }
      return val;
    },
    2
  );
};

export interface FormattedJson {
  formatted: string;
  parsed: JsonObjectOrArray;
}

export const formatJsonObjectOrArray = (value?: string | null): FormattedJson | null => {
  if (!value?.trim()) {
    return null;
  }

  try {
    const parsed = JSON.parse(value);
    if (!parsed || typeof parsed !== 'object') {
      return null;
    }

    return {
      formatted: JSON.stringify(parsed, null, 2),
      parsed: parsed as JsonObjectOrArray,
    };
  } catch {
    return null;
  }
};

interface ExternalLinkProps {
  href: string;
  children: React.ReactNode;
  className?: string;
}

export const ExternalLink: React.FC<ExternalLinkProps> = ({ href, children, className = '' }) => {
  const safeUrl = escapeUrl(href);

  if (safeUrl === '#') {
    return <span className="text-base-content/60">Invalid URL</span>;
  }

  return (
    <a
      href={safeUrl}
      target="_blank"
      rel="noopener noreferrer"
      className={`tool-action-link normal-case tracking-normal ${className}`.trim()}
      aria-label="Open in new tab"
    >
      {children}
      <ExternalLinkIcon aria-hidden="true" className="ml-1 inline h-4 w-4" strokeWidth={2} />
    </a>
  );
};
