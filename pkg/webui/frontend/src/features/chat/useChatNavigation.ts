import { startTransition, useEffect, useEffectEvent, useMemo, useRef, useState } from 'react';
import { previewConversation } from '../../components/chat/ChatSidebar';
import type { ConversationTab } from '../../components/chat/ConversationTabs';
import apiService from '../../services/api';
import { showToast } from '../../utils';
import { generateConversationId, normalizeConversation } from './conversationModel';
import type { ChatConversations } from './useChatConversations';
import type { ChatContextSeed, useChatSettings } from './useChatSettings';
import type { ComposerDraft } from './useComposerDraft';
import { upsertConversationSummary } from './useConversationList';
import { NEW_CHAT_TAB_ID } from './useConversationTabs';
import type { CurrentChat } from './useCurrentChat';
import type { WorkspaceSession } from './useWorkspaceSession';

/** All entry points (sidebar, tabs, keyboard and search) use the same navigation rules. */
export function useChatNavigation({
  index,
  current,
  composer,
  session,
  contextSettings,
  closeMobileSidebar,
}: {
  index: ChatConversations;
  current: CurrentChat;
  composer: ComposerDraft;
  session: WorkspaceSession;
  contextSettings: ReturnType<typeof useChatSettings>;
  closeMobileSidebar: () => void;
}) {
  const {
    conversationId,
    navigate,
    conversations,
    setConversations,
    refreshConversations,
    runStreams,
    optimisticRemoteConversationRef,
    conversationTabs,
    tabActivity,
    clearTabActivity,
    conversationSearch,
    handleCloseConversationSearch,
  } = index;
  const {
    conversation,
    setConversation,
    activeConversationId,
    setActiveConversationId,
    setMessages,
    resetExtensionWidgets,
    setConversationError,
    setStreamError,
    runningConversationIds,
    clearRunningConversation,
    conversationLoading,
    uiRequestDialog,
    activeRunningConversationId,
  } = current;
  const { draft, setDraft, attachments, setAttachments, forgetDraft, replaceConversationTab } =
    composer;
  const { runners, draftWorkspaceRef, discardDraftWorkspace, setDraftConversationId } = session;
  const {
    settings: chatSettings,
    selected: { profile: selectedProfile, runnerId: selectedRunnerID, cwd: selectedCWD },
  } = contextSettings;

  const navigateToTab = (id: string) => {
    startTransition(() => {
      navigate(id === NEW_CHAT_TAB_ID ? '/' : `/c/${id}`);
    });
  };

  const startNewChat = (seed?: ChatContextSeed) => {
    if (conversationId && conversationTabs.tabs.some((tab) => tab.id === NEW_CHAT_TAB_ID)) {
      // One new chat at a time: return to it with its unsent text, and its
      // settings unless a conversation seeds new ones.
      closeMobileSidebar();
      setStreamError(null);
      navigateToTab(NEW_CHAT_TAB_ID);
      if (seed) contextSettings.resetForNewChat(seed);
      return;
    }
    discardDraftWorkspace();
    closeMobileSidebar();
    setConversation(null);
    optimisticRemoteConversationRef.current = null;
    setActiveConversationId(null);
    setDraftConversationId(generateConversationId());
    setMessages([]);
    resetExtensionWidgets();
    setConversationError(null);
    setStreamError(null);
    contextSettings.resetForNewChat(seed);
    startTransition(() => {
      navigate('/');
    });
  };

  // Click handlers pass their event, so never forward arguments as a seed.
  const handleNewChat = () => startNewChat();

  // Starts an empty chat on a saved conversation's runner, directory and model
  // settings. The seed is applied by an effect so a fetched conversation
  // starts from the current page state.
  const [newChatSeed, setNewChatSeed] = useState<ChatContextSeed | null>(null);
  const startFreshChatRequestRef = useRef(0);
  const handleStartFreshChat = async (sourceConversationId: string) => {
    const requestId = ++startFreshChatRequestRef.current;
    try {
      const source =
        conversation?.id === sourceConversationId
          ? conversation
          : normalizeConversation(await apiService.getConversation(sourceConversationId));
      if (requestId !== startFreshChatRequestRef.current) return;
      // The list is newer than an open conversation, whose project may have changed since.
      const listed = conversations.find((item) => item.id === sourceConversationId);
      setNewChatSeed({
        projectId: (listed ?? source).projectId,
        runnerId: source.runnerId,
        environmentProfile: source.environmentProfile,
        cwd: source.cwd,
        profile: source.profile,
        model: source.model,
        reasoningEffort: source.reasoningEffort,
      });
    } catch (error) {
      if (requestId !== startFreshChatRequestRef.current) return;
      showToast(
        error instanceof Error ? error.message : 'Failed to load the conversation settings',
        'error'
      );
    }
  };
  const startSeededNewChat = useEffectEvent((seed: ChatContextSeed) => startNewChat(seed));
  useEffect(() => {
    if (!newChatSeed) return;
    setNewChatSeed(null);
    startSeededNewChat(newChatSeed);
  }, [newChatSeed]);

  const handleSelectConversation = (nextConversationId: string) => {
    closeMobileSidebar();
    if (nextConversationId === conversationId) {
      return;
    }

    setStreamError(null);
    startTransition(() => {
      navigate(`/c/${nextConversationId}`);
    });
  };

  /** Releases the new chat's terminal and browser sessions and gives the next one a fresh identity. */
  const abandonNewChat = () => {
    discardDraftWorkspace();
    setDraftConversationId(generateConversationId());
    forgetDraft(NEW_CHAT_TAB_ID);
  };

  // Opening from the sidebar or search replaces an untouched new chat, like a browser's new tab page.
  const handleOpenConversation = (nextConversationId: string) => {
    if (
      !conversationId &&
      !session.draftSession &&
      !draft.trim() &&
      attachments.length === 0 &&
      !draftWorkspaceRef.current?.runnerIds.size
    ) {
      if (conversationTabs.tabs.some((tab) => tab.id === nextConversationId)) {
        conversationTabs.close(NEW_CHAT_TAB_ID);
      } else {
        replaceConversationTab(NEW_CHAT_TAB_ID, nextConversationId);
      }
    }
    handleSelectConversation(nextConversationId);
  };

  const handleSelectTab = (id: string) => {
    if (id !== NEW_CHAT_TAB_ID) {
      handleSelectConversation(id);
    } else if (conversationId) {
      closeMobileSidebar();
      setStreamError(null);
      navigateToTab(NEW_CHAT_TAB_ID);
    }
  };

  // Closing a tab only hides the conversation; a running agent keeps running.
  const handleCloseTab = (id: string) => {
    const nextTabId = conversationTabs.close(id);
    forgetDraft(id);
    clearTabActivity(id);
    if (id === NEW_CHAT_TAB_ID) abandonNewChat();
    if (nextTabId === undefined) return;
    if (nextTabId === NEW_CHAT_TAB_ID && !conversationId) {
      // The only tab was the new chat: start it over.
      setDraft('');
      setAttachments([]);
      return;
    }
    if (nextTabId === NEW_CHAT_TAB_ID) {
      setStreamError(null);
      navigateToTab(NEW_CHAT_TAB_ID);
      return;
    }
    handleSelectConversation(nextTabId);
  };

  const [tabConfigRequested, setTabConfigRequested] = useState(false);
  const handleOpenTabConfig = (id: string) => {
    if (id !== NEW_CHAT_TAB_ID) return;
    // Open the new chat settings once the new chat is shown.
    setTabConfigRequested(true);
    if (conversationId) handleSelectTab(id);
  };

  const handleSelectSearchResult = (nextConversationId: string) => {
    const selectedConversation = conversationSearch.results.find(
      (searchResult) => searchResult.id === nextConversationId
    );
    if (selectedConversation) {
      setConversations((currentConversations) => {
        const existingConversation = currentConversations.find(
          (currentConversation) => currentConversation.id === nextConversationId
        );
        const nextConversation = existingConversation?.isRunning
          ? { ...selectedConversation, isRunning: true }
          : selectedConversation;
        return upsertConversationSummary(currentConversations, nextConversation);
      });
    }
    handleCloseConversationSearch();
    handleOpenConversation(nextConversationId);
  };

  const handleForkConversation = async (sourceConversationId: string) => {
    try {
      const response = await apiService.forkConversation(sourceConversationId);
      await refreshConversations();
      showToast('Conversation copied', 'success');
      closeMobileSidebar();
      startTransition(() => {
        navigate(`/c/${response.conversation_id}`);
      });
    } catch (error) {
      const message = error instanceof Error ? error.message : 'Failed to copy conversation';
      showToast(message, 'error');
    }
  };

  const handleDeleteConversation = async (targetConversationId: string) => {
    if (runningConversationIds.includes(targetConversationId)) {
      showToast('Stop the active conversation before deleting it', 'info');
      return;
    }

    try {
      await apiService.deleteConversation(targetConversationId);
      const nextTabId = conversationTabs.close(targetConversationId);
      forgetDraft(targetConversationId);
      clearTabActivity(targetConversationId);

      if (
        targetConversationId === conversationId ||
        targetConversationId === activeConversationId ||
        runningConversationIds.includes(targetConversationId)
      ) {
        if (optimisticRemoteConversationRef.current?.conversationId === targetConversationId) {
          optimisticRemoteConversationRef.current = null;
        }
        const sendController = runStreams.sends[targetConversationId];
        if (sendController) {
          sendController.abort();
          delete runStreams.sends[targetConversationId];
          if (runStreams.viewedSend === sendController) {
            runStreams.viewedSend = null;
          }
        }
        runStreams.viewed?.abort();
        setConversation(null);
        setActiveConversationId(null);
        setMessages([]);
        setConversationError(null);
        setStreamError(null);
        clearRunningConversation(targetConversationId);
        navigateToTab(nextTabId ?? NEW_CHAT_TAB_ID);
      }

      await refreshConversations();
      showToast('Conversation deleted', 'neutral');
    } catch (error) {
      const message = error instanceof Error ? error.message : 'Failed to delete conversation';
      showToast(message, 'error');
    }
  };

  const handleOpenSidebarSearch = () => {
    closeMobileSidebar();
    conversationSearch.open();
  };

  const openRequestedTabConfig = useEffectEvent(() => contextSettings.openDialog(selectedProfile));
  useEffect(() => {
    if (!tabConfigRequested || conversationId) return;
    setTabConfigRequested(false);
    openRequestedTabConfig();
  }, [tabConfigRequested, conversationId]);

  const conversationSummaries = useMemo(
    () => new Map(conversations.map((listed) => [listed.id, listed])),
    [conversations]
  );
  const draftTabRunner = runners.find((runner) => runner.id === selectedRunnerID);
  const draftTabCWD = selectedRunnerID
    ? selectedCWD || draftTabRunner?.workspace.path || ''
    : selectedCWD || chatSettings.defaultCWD || '';
  const tabSummaries = useMemo(
    () =>
      conversationTabs.tabs.flatMap((tab) => {
        const summary =
          conversationSummaries.get(tab.id) ?? (conversation?.id === tab.id ? conversation : null);
        return summary
          ? [{ id: tab.id, title: previewConversation(summary), cwd: summary.cwd }]
          : [];
      }),
    [conversation, conversationSummaries, conversationTabs.tabs]
  );
  const { remember: rememberConversationTabs } = conversationTabs;
  useEffect(() => {
    // Keep titles for tabs whose conversation later leaves the sidebar list.
    rememberConversationTabs(tabSummaries);
  }, [rememberConversationTabs, tabSummaries]);
  const knownTabSummaries = new Map(tabSummaries.map((summary) => [summary.id, summary]));
  const conversationTabItems: ConversationTab[] = conversationTabs.tabs.map((tab) => {
    if (tab.id === NEW_CHAT_TAB_ID) {
      return { id: tab.id, title: 'New chat', cwd: draftTabCWD || undefined, draft: true };
    }
    const summary = knownTabSummaries.get(tab.id);
    return {
      id: tab.id,
      title:
        summary?.title ||
        tab.title ||
        (conversationLoading && tab.id === conversationId ? 'Loading…' : 'Untitled conversation'),
      cwd: summary?.cwd || tab.cwd,
      status:
        uiRequestDialog?.request.conversationId === tab.id
          ? 'attention'
          : runningConversationIds.includes(tab.id) || activeRunningConversationId === tab.id
            ? 'running'
            : (tabActivity[tab.id] ?? 'idle'),
    };
  });

  return {
    startNewChat,
    handleNewChat,
    handleStartFreshChat,
    handleOpenConversation,
    handleSelectTab,
    handleCloseTab,
    handleOpenTabConfig,
    handleSelectSearchResult,
    handleForkConversation,
    handleDeleteConversation,
    handleOpenSidebarSearch,
    conversationTabItems,
  };
}
