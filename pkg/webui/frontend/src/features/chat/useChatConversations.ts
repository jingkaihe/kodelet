import { useCallback, useEffect, useRef, useState } from 'react';
import { useNavigate } from 'react-router';
import type { ProjectDialogRequest } from '../../components/chat/ProjectDialogs';
import type { OptimisticRemoteConversation } from './conversationModel';
import { useRunStreams } from './runStreams';
import { SIDEBAR_CONVERSATION_LIMIT, useConversationList } from './useConversationList';
import { useConversationSearch } from './useConversationSearch';
import { useConversationTabs } from './useConversationTabs';

/** What finished in a conversation while its tab was in the background. */
type TabActivity = 'unread' | 'error';

const withoutKey = <T>(record: Record<string, T>, key: string): Record<string, T> => {
  if (!(key in record)) return record;
  const next = { ...record };
  delete next[key];
  return next;
};

/** The shared conversation index, open tabs and sidebar survive individual chat switches. */
export function useChatConversations(conversationId: string | null) {
  const navigate = useNavigate();
  const [providerSettingsOpen, setProviderSettingsOpen] = useState(false);
  const [projectDialog, setProjectDialog] = useState<ProjectDialogRequest | null>(null);
  const [infoDialog, setInfoDialog] = useState<'about' | 'shortcuts' | null>(null);
  const runStreams = useRunStreams();
  const isSending = useCallback((id: string) => Boolean(runStreams.sends[id]), []);
  const viewedConversationIdRef = useRef<string | null>(conversationId);
  const optimisticRemoteConversationRef = useRef<OptimisticRemoteConversation | null>(null);
  const {
    conversations,
    setConversations,
    projects,
    loadOlderConversations,
    loadOlderProjectConversations,
    total: conversationTotal,
    cwdOptions: conversationCWDOptions,
    setCWDOptions: setConversationCWDOptions,
    loading: sidebarLoading,
    refresh: refreshConversations,
    setRunning,
  } = useConversationList({ isSending, optimisticRemoteConversationRef });
  const conversationPathOverrideRef = useRef<string | null>(null);
  const routerConversationIdRef = useRef<string | null>(conversationId);
  const conversationTabs = useConversationTabs(conversationId);
  const tabKey = conversationTabs.activeId;
  const openTabIdsRef = useRef(new Set<string>());
  openTabIdsRef.current = new Set(conversationTabs.tabs.map((tab) => tab.id));
  const [tabActivity, setTabActivity] = useState<Record<string, TabActivity>>({});
  const conversationSearch = useConversationSearch({
    conversations,
    total: conversationTotal,
    loading: sidebarLoading,
    limit: SIDEBAR_CONVERSATION_LIMIT,
    setCWDOptions: setConversationCWDOptions,
  });
  const { isOpen: sidebarSearchOpen, close: handleCloseConversationSearch } = conversationSearch;

  // Flags a run that finished while its tab was open but not shown.
  const noteBackgroundRunFinished = useCallback((id: string, activity: TabActivity) => {
    if (viewedConversationIdRef.current === id || !openTabIdsRef.current.has(id)) return;
    setTabActivity((current) =>
      current[id] === activity ? current : { ...current, [id]: activity }
    );
  }, []);

  useEffect(() => {
    if (conversationId) setTabActivity((current) => withoutKey(current, conversationId));
  }, [conversationId]);

  useEffect(() => {
    viewedConversationIdRef.current = conversationId;
    routerConversationIdRef.current = conversationId;
  }, [conversationId]);

  const clearTabActivity = (id: string) => setTabActivity((current) => withoutKey(current, id));
  return {
    conversationId,
    navigate,
    conversations,
    setConversations,
    projects,
    loadOlderConversations,
    loadOlderProjectConversations,
    conversationCWDOptions,
    sidebarLoading,
    refreshConversations,
    setRunning,
    runStreams,
    viewedConversationIdRef,
    optimisticRemoteConversationRef,
    conversationPathOverrideRef,
    routerConversationIdRef,
    conversationTabs,
    tabKey,
    openTabIdsRef,
    tabActivity,
    noteBackgroundRunFinished,
    clearTabActivity,
    conversationSearch,
    sidebarSearchOpen,
    handleCloseConversationSearch,
    providerSettingsOpen,
    setProviderSettingsOpen,
    projectDialog,
    setProjectDialog,
    infoDialog,
    setInfoDialog,
  };
}

export type ChatConversations = ReturnType<typeof useChatConversations>;
