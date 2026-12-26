import type { KeyboardEvent, RefObject } from 'react';
import { useCallback, useEffect, useMemo, useRef, useState } from 'react';
import apiService from '../../services/api';
import type { CWDHint, Runner } from '../../types';
import { debounce, isRunnerAvailable } from '../../utils';

interface CWDSuggestionsOptions {
  /** Chosen when the input first appears, so it opens no suggestions. */
  initialPath?: string;
  /** The conversation shown, which has its directory already. */
  conversationId?: string | null;
  viewedConversationIdRef?: RefObject<string | null>;
  open: boolean;
  runnerId: string;
  environmentProfile: string;
  profile: string;
  runners: Runner[];
  onCommit: (path: string) => void;
}

interface CWDHintsResult {
  query: string;
  hints: CWDHint[];
}

// Mirror the runner: the directory part picks what is listed, the last segment filters names.
const splitDirectoryQuery = (value: string) => {
  const query = value.trim();
  if (query === '~') return { directory: '~/', filter: '' };
  const slash = query.lastIndexOf('/');
  return { directory: query.slice(0, slash + 1), filter: query.slice(slash + 1).toLowerCase() };
};

// The runner's subsequence match, so local narrowing keeps every hint it would return.
const matchesDirectoryFilter = (path: string, filter: string[]) => {
  let next = 0;
  for (const char of path.slice(path.lastIndexOf('/') + 1).toLowerCase()) {
    if (next === filter.length) break;
    if (char === filter[next]) next += 1;
  }
  return next === filter.length;
};

// Narrow the last response to the current query while its own request is pending, so
// typing never blanks the list and Tab always takes what is shown.
export const visibleCWDHints = (result: CWDHintsResult | null, query: string): CWDHint[] => {
  if (!result || !query.trim()) return [];
  if (result.query.trim() === query.trim()) return result.hints;
  const current = splitDirectoryQuery(query);
  if (current.directory !== splitDirectoryQuery(result.query).directory) return [];
  const filter = Array.from(current.filter);
  return result.hints.filter((hint) => matchesDirectoryFilter(hint.path, filter));
};

// Own the query, keyboard selection, and request lifetime together: a change of
// runner, dialog lifetime, or conversation must invalidate old suggestions.
export const useCWDSuggestions = ({
  initialPath = '',
  conversationId,
  viewedConversationIdRef,
  open,
  runnerId,
  environmentProfile,
  profile,
  runners,
  onCommit,
}: CWDSuggestionsOptions) => {
  const [query, setQuery] = useState(initialPath);
  const [result, setResult] = useState<CWDHintsResult | null>(null);
  const [suggestionsOpen, setSuggestionsOpen] = useState(false);
  // Track the highlighted path, not its index, so refreshed results keep the selection.
  const [activePath, setActivePath] = useState<string | null>(null);
  const requestRef = useRef(0);
  const blurTimerRef = useRef<number | undefined>(undefined);
  const skipQueryRef = useRef<string | null>(initialPath || null);

  // Depend on availability rather than the polled runner list, whose refreshes
  // would otherwise reset the open list every few seconds.
  const runner = runners.find((candidate) => candidate.id === runnerId);
  const enabled = Boolean(
    open && !conversationId && runnerId && runner?.workspaceDiscovery && isRunnerAvailable(runner)
  );
  const suggestions = useMemo(() => visibleCWDHints(result, query), [result, query]);
  const index = activePath
    ? suggestions.findIndex((suggestion) => suggestion.path === activePath)
    : -1;
  const listOpen = suggestionsOpen && suggestions.length > 0;

  const clearSuggestions = useCallback(() => {
    setResult(null);
    setSuggestionsOpen(false);
    setActivePath(null);
  }, []);

  const requestSuggestions = useMemo(
    () =>
      debounce((value: string) => {
        const requestId = ++requestRef.current;
        void apiService
          .getCWDHints(value, { runnerId, environmentProfile, profile })
          .then((response) => {
            if (requestRef.current !== requestId || viewedConversationIdRef?.current) return;
            setResult({ query: value, hints: response.hints || [] });
          })
          .catch((error) => {
            if (requestRef.current !== requestId || viewedConversationIdRef?.current) return;
            console.error('Failed to load cwd suggestions', error);
            setResult(null);
          });
      }, 150),
    [runnerId, environmentProfile, profile, viewedConversationIdRef]
  );

  const cancel = useCallback(() => {
    requestSuggestions.cancel();
    requestRef.current += 1;
    clearSuggestions();
  }, [requestSuggestions, clearSuggestions]);

  useEffect(() => {
    return () => {
      requestSuggestions.cancel();
      requestRef.current += 1;
    };
  }, [requestSuggestions]);

  useEffect(() => () => window.clearTimeout(blurTimerRef.current), []);

  // Another runner, environment, dialog, or conversation lists different
  // directories. A profile change re-requests below but keeps the visible list.
  // biome-ignore lint/correctness/useExhaustiveDependencies: The runner and environment are clear triggers.
  useEffect(() => {
    requestRef.current += 1;
    clearSuggestions();
  }, [enabled, runnerId, environmentProfile, clearSuggestions]);

  useEffect(() => {
    if (!enabled || !query.trim() || skipQueryRef.current === query) {
      if (!query.trim()) skipQueryRef.current = null;
      requestSuggestions.cancel();
      requestRef.current += 1;
      return;
    }
    skipQueryRef.current = null;
    requestSuggestions(query);
  }, [enabled, query, requestSuggestions]);

  const reset = (value: string, skipQuery: string | null = null) => {
    skipQueryRef.current = skipQuery;
    cancel();
    setQuery(value);
  };

  const selectSuggestion = (path: string) => {
    reset(path, path);
    onCommit(path.trim());
  };

  const onKeyDown = (event: KeyboardEvent<HTMLInputElement>) => {
    if (listOpen) {
      if (event.key === 'ArrowDown' || event.key === 'ArrowUp') {
        event.preventDefault();
        const last = suggestions.length - 1;
        const next =
          event.key === 'ArrowDown'
            ? index >= last
              ? 0
              : index + 1
            : index <= 0
              ? last
              : index - 1;
        setActivePath(suggestions[next].path);
        return;
      }
      if (!event.shiftKey && event.key === 'Tab') {
        event.preventDefault();
        selectSuggestion(suggestions[index >= 0 ? index : 0].path);
        return;
      }
      if (event.key === 'Enter' && index >= 0) {
        event.preventDefault();
        selectSuggestion(suggestions[index].path);
        return;
      }
    }
    if (event.key === 'Enter') {
      event.preventDefault();
      selectSuggestion(query.trim());
    } else if (event.key === 'Escape' && listOpen) {
      setSuggestionsOpen(false);
      setActivePath(null);
    }
  };

  return {
    query,
    reset,
    cancel,
    // Opening context preserves focus until the dialog's initial focus takes over.
    setQuery,
    props: {
      cwdQuery: query,
      cwdSuggestions: suggestions,
      cwdSuggestionsOpen: listOpen,
      cwdSuggestionIndex: index,
      onSelectCwdSuggestion: selectSuggestion,
      onCwdInputKeyDown: onKeyDown,
      onCwdInputChange: (value: string) => {
        skipQueryRef.current = null;
        setQuery(value);
        setSuggestionsOpen(true);
        setActivePath(null);
      },
      onCwdInputFocus: () => {
        // Refocusing soon after a blur must not let the pending close hide the list.
        window.clearTimeout(blurTimerRef.current);
        setSuggestionsOpen(true);
      },
      onCwdInputBlur: () => {
        onCommit(query.trim());
        window.clearTimeout(blurTimerRef.current);
        blurTimerRef.current = window.setTimeout(() => {
          setSuggestionsOpen(false);
          setActivePath(null);
        }, 120);
      },
    },
  };
};
