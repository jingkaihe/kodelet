import { type RefObject, useCallback, useEffect, useRef, useState } from 'react';
import apiService from '../../services/api';
import type { Conversation, Project } from '../../types';
import { getConversationTimestamp } from '../../utils';

export const SIDEBAR_CONVERSATION_LIMIT = 100;
const CONVERSATION_POLL_INTERVAL_MS = 5000;
const CONVERSATION_POLL_MAX_DELAY_MS = 30000;

export const upsertConversationSummary = (
  conversations: Conversation[],
  nextConversation: Conversation
): Conversation[] => {
  const merged = conversations.filter((conversation) => conversation.id !== nextConversation.id);
  merged.unshift(nextConversation);

  return merged.sort(
    (left, right) => getConversationTimestamp(right) - getConversationTimestamp(left)
  );
};

interface ConversationListOptions {
  /** Whether this page is submitting a turn of the conversation. */
  isSending: (id: string) => boolean;
  optimisticRemoteConversationRef: RefObject<{
    conversationId: string;
    confirmed: boolean;
  } | null>;
}

export const useConversationList = ({
  isSending,
  optimisticRemoteConversationRef,
}: ConversationListOptions) => {
  const [conversations, setConversations] = useState<Conversation[]>([]);
  const [projects, setProjects] = useState<Project[]>([]);
  const [hasMore, setHasMore] = useState(false);
  // Poll the requested window, independent of separately loaded project history.
  const recentLimitRef = useRef(SIDEBAR_CONVERSATION_LIMIT);
  // Projects whose older conversations were asked for, with how many to list.
  const projectLimitsRef = useRef(new Map<string, number>());
  const [total, setTotal] = useState(0);
  const [cwdOptions, setCWDOptions] = useState<string[]>([]);
  const [loading, setLoading] = useState(true);
  const conversationListControllerRef = useRef<AbortController | null>(null);
  const runningUpdatesRef = useRef<Record<string, boolean>>({});

  const setRunning = useCallback((id: string, isRunning: boolean) => {
    // Preserve live transitions when an older list snapshot arrives.
    runningUpdatesRef.current[id] = isRunning;
    setConversations((currentConversations) =>
      currentConversations.map((currentConversation) =>
        currentConversation.id === id ? { ...currentConversation, isRunning } : currentConversation
      )
    );
  }, []);

  const refreshConversations = useCallback(
    async ({ silent = false, limit = recentLimitRef.current } = {}) => {
      if (silent && conversationListControllerRef.current) {
        return true;
      }

      // Explicit refreshes take precedence over an older background snapshot.
      conversationListControllerRef.current?.abort();
      const controller = new AbortController();
      conversationListControllerRef.current = controller;
      const runningUpdates: Record<string, boolean> = {};
      runningUpdatesRef.current = runningUpdates;

      if (!silent) {
        setLoading(true);
      }
      try {
        const list = (filters: { limit: number; projectId?: string }) =>
          apiService.getConversations(
            { ...filters, sortBy: 'updated', sortOrder: 'desc' },
            controller.signal
          );
        const [response, nextProjects, ...older] = await Promise.all([
          list({ limit }),
          apiService.getProjects(controller.signal),
          ...Array.from(projectLimitsRef.current, ([projectId, limit]) =>
            list({ limit, projectId })
          ),
        ]);
        if (controller.signal.aborted) {
          return true;
        }

        recentLimitRef.current = limit;
        const nextConversations = [...(response.conversations || [])];
        const recentIds = new Set(nextConversations.map((conversation) => conversation.id));
        for (const page of older) {
          for (const conversation of page.conversations) {
            if (recentIds.has(conversation.id)) continue;
            recentIds.add(conversation.id);
            nextConversations.push(conversation);
          }
        }
        setProjects((currentProjects) =>
          JSON.stringify(currentProjects) === JSON.stringify(nextProjects)
            ? currentProjects
            : nextProjects
        );
        setConversations((currentConversations) => {
          const listedIds = new Set(nextConversations.map((conversation) => conversation.id));
          const optimisticConversation = optimisticRemoteConversationRef.current;
          // Keep new local sends, including failed attempts still available for retry.
          const pendingConversations = currentConversations.filter(
            (conversation) =>
              !listedIds.has(conversation.id) &&
              (isSending(conversation.id) ||
                (optimisticConversation?.conversationId === conversation.id &&
                  !optimisticConversation.confirmed))
          );
          const mergedConversations = [
            ...pendingConversations,
            ...nextConversations.map((conversation) => {
              const isRunning = isSending(conversation.id) ? true : runningUpdates[conversation.id];
              return isRunning === undefined ? conversation : { ...conversation, isRunning };
            }),
          ];
          // Keep the same array for unchanged snapshots: no tree rebuild or subscription churn.
          return JSON.stringify(currentConversations) === JSON.stringify(mergedConversations)
            ? currentConversations
            : mergedConversations;
        });
        setHasMore(response.hasMore && nextConversations.length < response.total);
        setTotal(response.total ?? nextConversations.length);
        const responseCWDs = (
          response.cwds?.length
            ? response.cwds
            : nextConversations.map((nextConversation) => nextConversation.cwd)
        )
          .map((cwd) => cwd?.trim())
          .filter((cwd): cwd is string => Boolean(cwd));
        const nextCWDs = Array.from(new Set(responseCWDs));
        setCWDOptions((currentCWDs) =>
          currentCWDs.length === nextCWDs.length &&
          currentCWDs.every((cwd, index) => cwd === nextCWDs[index])
            ? currentCWDs
            : nextCWDs
        );
        return true;
      } catch (error) {
        if (!controller.signal.aborted) {
          console.error('Failed to load conversations', error);
          return false;
        }
        return true;
      } finally {
        if (conversationListControllerRef.current === controller) {
          conversationListControllerRef.current = null;
          if (!silent) {
            setLoading(false);
          }
        }
      }
    },
    [optimisticRemoteConversationRef, isSending]
  );

  useEffect(() => {
    let disposed = false;
    let pending = false;
    let refreshQueued = false;
    let timer: number | undefined;
    let delay = CONVERSATION_POLL_INTERVAL_MS;

    const refresh = async (silent = true) => {
      if (disposed || pending || (silent && document.visibilityState === 'hidden')) {
        return;
      }

      pending = true;
      refreshQueued = false;
      const succeeded = await refreshConversations({ silent });
      pending = false;
      delay = succeeded
        ? CONVERSATION_POLL_INTERVAL_MS
        : Math.min(delay * 2, CONVERSATION_POLL_MAX_DELAY_MS);
      if (!disposed && document.visibilityState !== 'hidden') {
        if (refreshQueued) {
          void refresh();
        } else {
          timer = window.setTimeout(() => void refresh(), delay);
        }
      }
    };

    const handleVisibilityChange = () => {
      window.clearTimeout(timer);
      if (document.visibilityState !== 'hidden') {
        delay = CONVERSATION_POLL_INTERVAL_MS;
        refreshQueued = pending;
        void refresh();
      }
    };

    void refresh(false);
    document.addEventListener('visibilitychange', handleVisibilityChange);
    return () => {
      disposed = true;
      window.clearTimeout(timer);
      document.removeEventListener('visibilitychange', handleVisibilityChange);
      conversationListControllerRef.current?.abort();
      conversationListControllerRef.current = null;
    };
  }, [refreshConversations]);

  /** Lists a project's conversations that are too old for the recent list. */
  const loadOlderProjectConversations = (projectId: string) => {
    // Count from those listed, which can already include the project's newest page.
    const listed = conversations.filter((item) => item.projectId === projectId).length;
    projectLimitsRef.current.set(projectId, listed + SIDEBAR_CONVERSATION_LIMIT);
    return refreshConversations();
  };

  return {
    conversations,
    setConversations,
    projects,
    loadOlderConversations: hasMore
      ? () => refreshConversations({ limit: recentLimitRef.current + SIDEBAR_CONVERSATION_LIMIT })
      : undefined,
    loadOlderProjectConversations,
    total,
    cwdOptions,
    setCWDOptions,
    loading,
    refresh: refreshConversations,
    setRunning,
  };
};
