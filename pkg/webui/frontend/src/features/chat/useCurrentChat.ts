import {
  startTransition,
  useCallback,
  useEffect,
  useLayoutEffect,
  useMemo,
  useRef,
  useState,
} from 'react';
import apiService from '../../services/api';
import type { ChatStreamEvent, Conversation, RealtimeEvent } from '../../types';
import { showToast } from '../../utils';
import { normalizeConversation } from './conversationModel';
import { createMessageSender } from './messageSender';
import { abortRunStreams, type QueuedCommand, type StreamError } from './runStreams';
import { applyRealtimeTranscript, conversationToChatMessages } from './state';
import { useBackgroundRunMonitors } from './useBackgroundRunMonitors';
import { buildUserContent } from './useChatAttachments';
import type { ChatConversations } from './useChatConversations';
import type { useChatSettings } from './useChatSettings';
import { useChatWorkspace } from './useChatWorkspace';
import type { ComposerDraft } from './useComposerDraft';
import { upsertConversationSummary } from './useConversationList';
import { routeTabKey } from './useConversationTabs';
import { useExtensionWidgets } from './useExtensionWidgets';
import type { useRealtime } from './useRealtime';
import { useTranscriptAutoScroll } from './useTranscriptAutoScroll';
import { useUIRequestDialog } from './useUIRequestDialog';
import { useViewedConversationStream } from './useViewedConversationStream';
import type { WorkspaceSession } from './useWorkspaceSession';

/** Own the loaded conversation, its live projection, and the runs observed in this window. */
export function useCurrentChat(
  index: ChatConversations,
  session: WorkspaceSession,
  composer: ComposerDraft,
  contextSettings: ReturnType<typeof useChatSettings>
) {
  const {
    conversationId,
    conversations,
    setConversations,
    setRunning,
    refreshConversations,
    runStreams,
    viewedConversationIdRef,
    routerConversationIdRef,
    conversationPathOverrideRef,
    optimisticRemoteConversationRef,
    noteBackgroundRunFinished,
    handleCloseConversationSearch,
    navigate,
  } = index;
  const { sessionConversationId, draftWorkspaceRef, draftConversationId } = session;
  const { replaceConversationTab, setAttachments } = composer;
  const [conversation, setConversation] = useState<Conversation | null>(null);
  const [messages, setMessages] = useState(() => conversationToChatMessages(null));
  const {
    widgets: extensionWidgets,
    handleEvent: handleExtensionWidgetEvent,
    reset: resetExtensionWidgets,
  } = useExtensionWidgets();
  const [activeConversationId, setActiveConversationId] = useState<string | null>(conversationId);
  // Live captions by ID, with the order in which they arrived.
  const realtimeCaptions = useRef(new Map<string, { event: RealtimeEvent; seq: number }>());
  const realtimeCaptionSeq = useRef(0);
  const conversationRunVersion = useRef(0);
  const realtimeTurn = useRef<{ conversationId: string; turnId?: string } | null>(null);
  // The server saves each caption before streaming it, so a GET requested after
  // a caption arrived has that text or newer. Reapply only this target's captions
  // received after the request (captionSeq), which may have raced it; the saved
  // history replaces the rest, and persistence and ordering stay server-owned.
  const projectConversation = useCallback((saved: Conversation, captionSeq: number) => {
    let projected = conversationToChatMessages(saved);
    for (const { event, seq } of realtimeCaptions.current.values()) {
      if (seq > captionSeq && event.conversationId === saved.id) {
        projected = applyRealtimeTranscript(projected, event);
      }
    }
    return projected;
  }, []);
  useLayoutEffect(() => {
    void sessionConversationId;
    realtimeCaptions.current.clear();
    realtimeTurn.current = null;
    conversationRunVersion.current += 1;
  }, [sessionConversationId]);
  const [conversationLoading, setConversationLoading] = useState(false);
  const [conversationError, setConversationError] = useState<string | null>(null);
  const [streamError, setStreamError] = useState<StreamError | null>(null);
  const [conversationStreamVersion, setConversationStreamVersion] = useState(0);
  const [steering, setSteering] = useState(false);
  const [reasoningEffortChoices, setReasoningEffortChoices] = useState<Record<string, string>>({});
  const [queuedCommands, setQueuedCommands] = useState<Record<string, QueuedCommand[]>>({});
  const queuedCommandsRef = useRef(queuedCommands);
  const [resourceVersions, setResourceVersions] = useState<Record<string, number>>({});
  const [locallyRunningConversationIds, setLocallyRunningConversationIds] = useState<string[]>([]);
  const loadedConversationId = conversation?.id ?? null;
  const { followTranscript, resetTranscriptScroll, transcriptScrollProps } =
    useTranscriptAutoScroll();
  const uiRequest = useUIRequestDialog({
    fallbackConversationId: activeConversationId || conversationId,
    onBlockingRequest: () => {
      contextSettings.interruptDialog();
      handleCloseConversationSearch();
    },
  });
  const uiRequestDialog = uiRequest.dialog;

  const setConversationRunning = useCallback(
    (id: string | null | undefined, isRunning: boolean) => {
      if (!id) {
        return;
      }

      setRunning(id, isRunning);
      setLocallyRunningConversationIds((currentIds) => {
        if (isRunning) {
          return currentIds.includes(id) ? currentIds : [...currentIds, id];
        }

        return currentIds.filter((currentId) => currentId !== id);
      });

      setConversation((currentConversation) =>
        currentConversation?.id === id ? { ...currentConversation, isRunning } : currentConversation
      );
    },
    [setRunning]
  );

  const markConversationRunning = useCallback(
    (id: string | null | undefined) => setConversationRunning(id, true),
    [setConversationRunning]
  );

  const clearRunningConversation = useCallback(
    (id: string | null | undefined) => setConversationRunning(id, false),
    [setConversationRunning]
  );

  // Resolves to whether the saved conversation replaced the transcript.
  const reconcileCompletedConversation = useCallback(
    async (id: string, isCurrent: () => boolean): Promise<boolean> => {
      try {
        const captionSeq = realtimeCaptionSeq.current;
        const data = await apiService.getConversation(id);
        if (!isCurrent()) return false;
        if (data.isRunning) {
          // Another turn may already have started server-side before its stream
          // header reaches us. Do not replace its live output with a checkpoint.
          markConversationRunning(id);
          return false;
        }
        const normalized = normalizeConversation(data);
        setConversation(normalized);
        setMessages(projectConversation(normalized, captionSeq));
        setConversationRunning(id, Boolean(normalized.isRunning));
        void refreshConversations();
        return true;
      } catch (error) {
        console.error('Failed to refresh completed conversation', error);
        return false;
      }
    },
    [markConversationRunning, projectConversation, refreshConversations, setConversationRunning]
  );

  const replaceRunningConversation = useCallback(
    (previousId: string | null | undefined, nextId: string | null | undefined) => {
      clearRunningConversation(previousId);
      markConversationRunning(nextId);
    },
    [clearRunningConversation, markConversationRunning]
  );

  const registerSendController = useCallback(
    (id: string | null | undefined, controller: AbortController) => {
      if (!id) {
        return;
      }

      runStreams.sends[id] = controller;
    },
    [runStreams]
  );

  const clearRunningConversationForController = useCallback(
    (id: string | null | undefined, controller: AbortController) => {
      if (!id) {
        return;
      }

      if (runStreams.sends[id] === controller) {
        delete runStreams.sends[id];
        clearRunningConversation(id);
      }
    },
    [clearRunningConversation, runStreams]
  );

  const replaceQueuedCommands = useCallback((id: string, commands: QueuedCommand[]) => {
    const next = { ...queuedCommandsRef.current };
    if (commands.length > 0) next[id] = commands;
    else delete next[id];
    queuedCommandsRef.current = next;
    setQueuedCommands(next);
  }, []);

  const discardQueuedCommands = useCallback(
    (id: string, reason: string) => {
      if (!queuedCommandsRef.current[id]?.length) return;
      replaceQueuedCommands(id, []);
      const observer = runStreams.commandObservers[id];
      if (observer && observer !== runStreams.viewed) observer.abort();
      delete runStreams.commandObservers[id];
      showToast(`Queued commands for ${id} were discarded: ${reason}`, 'info');
    },
    [replaceQueuedCommands, runStreams]
  );

  const handleResourcesReloaded = useCallback((event: ChatStreamEvent, id: string) => {
    if (event.kind === 'resources-reloaded') {
      setResourceVersions((current) => ({ ...current, [id]: (current[id] || 0) + 1 }));
    }
  }, []);

  useEffect(() => {
    return () => {
      conversationRunVersion.current += 1;
      queuedCommandsRef.current = {};
      abortRunStreams(runStreams);
    };
  }, [runStreams]);

  const runningConversationIds = useMemo(() => {
    const runningIds = conversations
      .filter((listedConversation) => listedConversation.isRunning)
      .map((listedConversation) => listedConversation.id);

    return Array.from(new Set([...runningIds, ...locallyRunningConversationIds]));
  }, [conversations, locallyRunningConversationIds]);

  const selectedConversationId = conversationId || activeConversationId;
  const activeRunningConversationId =
    selectedConversationId &&
    (runningConversationIds.includes(selectedConversationId) ||
      (conversation?.id === selectedConversationId && conversation.isRunning))
      ? selectedConversationId
      : null;
  const currentConversationIsStreaming = Boolean(activeRunningConversationId);

  useEffect(() => {
    const optimisticRemoteConversation = optimisticRemoteConversationRef.current;
    if (
      optimisticRemoteConversation &&
      optimisticRemoteConversation.conversationId !== conversationId
    ) {
      optimisticRemoteConversationRef.current = null;
    }
    if (
      conversationId &&
      (conversationPathOverrideRef.current === `/c/${conversationId}` ||
        optimisticRemoteConversation?.conversationId === conversationId)
    ) {
      return;
    }
    conversationPathOverrideRef.current = null;
    resetTranscriptScroll();

    runStreams.viewedGeneration += 1;
    setActiveConversationId(conversationId);
    resetExtensionWidgets();
    setSteering(false);
    setStreamError(null);

    if (
      runStreams.viewed &&
      !Object.values(runStreams.commandObservers).includes(runStreams.viewed)
    ) {
      runStreams.viewed.abort();
    }
    runStreams.viewed = null;

    setConversationLoading(Boolean(conversationId));
    setConversationError(null);
    if (!conversationId) {
      setConversation(null);
      setMessages([]);
      return;
    }

    let active = true;
    const captionSeq = realtimeCaptionSeq.current;
    void apiService
      .getConversation(conversationId)
      .then((data) => {
        if (!active) return;
        const normalizedConversation = normalizeConversation(data);
        setActiveConversationId(normalizedConversation.id);
        setConversation(normalizedConversation);
        setMessages(projectConversation(normalizedConversation, captionSeq));
      })
      .catch((error: unknown) => {
        if (active)
          setConversationError(
            error instanceof Error ? error.message : 'Failed to load conversation'
          );
      })
      .finally(() => {
        if (active) setConversationLoading(false);
      });
    return () => {
      active = false;
    };
  }, [
    conversationId,
    resetExtensionWidgets,
    resetTranscriptScroll,
    projectConversation,
    runStreams,
    optimisticRemoteConversationRef,
    conversationPathOverrideRef,
  ]);

  // biome-ignore lint/correctness/useExhaustiveDependencies(messages): New transcript content triggers scrolling when the reader is following the bottom.
  // biome-ignore lint/correctness/useExhaustiveDependencies(currentConversationIsStreaming): Starting or stopping the streaming indicator changes the transcript height.
  // biome-ignore lint/correctness/useExhaustiveDependencies(conversationLoading): Replacing the loading view with the transcript changes its height.
  useLayoutEffect(() => {
    followTranscript();
  }, [messages, currentConversationIsStreaming, conversationLoading, followTranscript]);

  const updatePathForStartedConversation = (streamedId: string) => {
    const nextPath = `/c/${streamedId}`;

    // The new chat tab becomes the started conversation in place.
    replaceConversationTab(routeTabKey(routerConversationIdRef.current), streamedId);

    conversationPathOverrideRef.current = nextPath;
    viewedConversationIdRef.current = streamedId;
    routerConversationIdRef.current = streamedId;
    startTransition(() => {
      navigate(nextPath, { replace: true });
    });
  };
  const handleUIInputRequest = uiRequest.handleEvent;

  const realtimeHandlers: Pick<Parameters<typeof useRealtime>[0], 'onStarted' | 'onEvent'> = {
    onStarted: async (id, signal) => {
      if (conversationId) return;
      const captionSeq = realtimeCaptionSeq.current;
      const saved = normalizeConversation(await apiService.getConversation(id, signal));
      if (signal.aborted) return;
      if (draftWorkspaceRef.current?.conversationId === id) {
        draftWorkspaceRef.current.submitted = true;
      }
      setActiveConversationId(id);
      setConversation(saved);
      setMessages(projectConversation(saved, captionSeq));
      setConversationError(null);
      setConversations((current) => upsertConversationSummary(current, saved));
      updatePathForStartedConversation(id);
    },
    onEvent: (event) => {
      const viewedId = viewedConversationIdRef.current;
      if (event.conversationId && event.conversationId !== viewedId) return;
      if (event.kind === 'transcript') {
        if (event.id) {
          const previous = realtimeCaptions.current.get(event.id);
          realtimeCaptionSeq.current += 1;
          realtimeCaptions.current.set(event.id, {
            event: {
              ...event,
              anchor: previous ? previous.event.anchor : event.anchor,
              conversationId: viewedId || undefined,
            },
            seq: realtimeCaptionSeq.current,
          });
        }
        setMessages((current) => applyRealtimeTranscript(current, event));
      } else if (event.kind === 'agent-started' && event.conversationId) {
        if (
          realtimeTurn.current?.conversationId !== event.conversationId ||
          realtimeTurn.current?.turnId !== event.turnId
        ) {
          conversationRunVersion.current += 1;
          realtimeTurn.current = { conversationId: event.conversationId, turnId: event.turnId };
        }
        markConversationRunning(event.conversationId);
        // Healthy idle watchers already observe future turns. Reuse the normal
        // attachment effect only when that observer has actually gone away.
        if (
          (!runStreams.viewed || runStreams.viewed.signal.aborted) &&
          !runStreams.sends[event.conversationId]
        ) {
          setStreamError(null);
          setConversationStreamVersion((version) => version + 1);
        }
      } else if (
        event.kind === 'agent-completed' &&
        event.conversationId &&
        realtimeTurn.current?.conversationId === event.conversationId &&
        realtimeTurn.current?.turnId === event.turnId
      ) {
        const id = event.conversationId;
        const runVersion = conversationRunVersion.current;
        void reconcileCompletedConversation(
          id,
          () =>
            viewedConversationIdRef.current === id &&
            conversationRunVersion.current === runVersion &&
            !runStreams.sends[id]
        );
      }
    },
  };
  const handleStop = () => {
    const conversationToStop = activeRunningConversationId;
    if (!conversationToStop) {
      return;
    }

    discardQueuedCommands(conversationToStop, 'the run was stopped');
    const sendController = runStreams.sends[conversationToStop];
    if (sendController) {
      sendController.abort();
      delete runStreams.sends[conversationToStop];
      if (runStreams.viewedSend === sendController) {
        runStreams.viewedSend = null;
      }
    } else {
      runStreams.viewed?.abort();
    }
    setSteering(false);
    clearRunningConversation(conversationToStop);
    uiRequest.close();
    void apiService.stopConversation(conversationToStop).catch((error) => {
      console.error('Failed to stop conversation', error);
    });
    showToast('Stopped the active conversation', 'info');
  };

  const pendingSteerMessages = conversation?.pendingSteer || [];
  const pendingCommandMessages = (queuedCommands[selectedConversationId || ''] || []).map(
    (command) => ({
      role: 'user' as const,
      content: buildUserContent(command.prompt, command.attachments),
    })
  );

  const workspace = useChatWorkspace(
    index,
    session,
    contextSettings,
    conversation,
    reasoningEffortChoices
  );
  const { draftTarget, currentCWDLabel, currentRunner, isRemoteConversation } = workspace;
  const {
    loaded: chatSettingsLoaded,
    selected: {
      runnerId: selectedRunnerID,
      environmentProfile: selectedEnvironmentProfile,
      profile: selectedProfile,
      model: selectedModel,
      reasoningEffort: selectedReasoningEffort,
    },
  } = contextSettings;
  const { sendMessage, runNextQueuedCommand } = createMessageSender({
    conversationId,
    draftConversationId,
    draftTarget,
    selectedRunnerID,
    selectedEnvironmentProfile,
    selectedProfile,
    selectedModel,
    selectedReasoningEffort,
    chatSettingsLoaded,
    reasoningEffortChoices,
    currentCWDLabel,
    currentRunner,
    isRemoteConversation,
    runStreams,
    queuedCommandsRef,
    viewedConversationIdRef,
    routerConversationIdRef,
    conversationPathOverrideRef,
    optimisticRemoteConversationRef,
    draftWorkspaceRef,
    conversationRunVersion,
    realtimeCaptionSeq,
    markConversationRunning,
    replaceRunningConversation,
    registerSendController,
    clearRunningConversationForController,
    noteBackgroundRunFinished,
    replaceQueuedCommands,
    discardQueuedCommands,
    handleResourcesReloaded,
    handleUIInputRequest,
    handleExtensionWidgetEvent,
    projectConversation,
    setActiveConversationId,
    setConversation,
    setConversations,
    setMessages,
    setStreamError,
    setAttachments,
    setConversationStreamVersion,
    refreshConversations,
    updatePathForStartedConversation,
    replaceConversationTab,
    navigate,
  });

  // Ends a run this page saw start, then runs or discards its queued commands.
  const finishObservedRun = (id: string, event: ChatStreamEvent, controller: AbortController) => {
    const owner = runStreams.commandObservers[id];
    if (owner && owner !== controller) return;
    if (event.kind === 'error') noteBackgroundRunFinished(id, 'error');
    else if (!event.cancelled) noteBackgroundRunFinished(id, 'unread');
    if (runStreams.observers[id] === controller) {
      delete runStreams.observers[id];
    }
    clearRunningConversation(id);
    if (event.kind === 'done' && !event.cancelled) runNextQueuedCommand(id);
    else discardQueuedCommands(id, 'the run failed or was cancelled');
  };

  useBackgroundRunMonitors({
    streams: runStreams,
    runningConversationIds,
    viewedConversationId: conversationId,
    markRunning: markConversationRunning,
    clearRunning: clearRunningConversation,
    onResourcesReloaded: handleResourcesReloaded,
    onUIRequest: uiRequest.handleEvent,
    onRunFinished: finishObservedRun,
    discardQueuedCommands,
  });

  useViewedConversationStream({
    conversationId,
    loaded: !conversationLoading && loadedConversationId === conversationId,
    conversationStreamVersion,
    runStreams,
    viewedConversationIdRef,
    conversationRunVersion,
    markConversationRunning,
    clearRunningConversation,
    discardQueuedCommands,
    handleResourcesReloaded,
    finishObservedRun,
    reconcileCompletedConversation,
    handleUIRequest: uiRequest.handleEvent,
    handleExtensionWidgetEvent,
    setActiveConversationId,
    setConversation,
    setMessages,
    setStreamError,
  });

  return {
    conversation,
    setConversation,
    messages,
    setMessages,
    activeConversationId,
    setActiveConversationId,
    conversationError,
    setConversationError,
    conversationLoading,
    streamError,
    setStreamError,
    resetExtensionWidgets,
    extensionWidgets,
    transcriptScrollProps,
    uiRequest,
    uiRequestDialog,
    steering,
    setSteering,
    reasoningEffortChoices,
    setReasoningEffortChoices,
    resourceVersions,
    queuedCommandsRef,
    replaceQueuedCommands,
    selectedConversationId,
    runningConversationIds,
    activeRunningConversationId,
    currentConversationIsStreaming,
    clearRunningConversation,
    handleStop,
    pendingCommandMessages,
    pendingSteerMessages,
    realtimeHandlers,
    workspace,
    sendMessage,
  };
}
export type CurrentChat = ReturnType<typeof useCurrentChat>;
