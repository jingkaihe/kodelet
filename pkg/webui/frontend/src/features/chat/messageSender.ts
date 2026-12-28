import type { Dispatch, RefObject, SetStateAction } from 'react';
import apiService from '../../services/api';
import type {
  ChatRenderMessage,
  ChatStreamEvent,
  Conversation,
  PendingImageAttachment,
} from '../../types';
import { showToast } from '../../utils';
import {
  buildConversationPreview,
  mergeConversationUsage,
  normalizeConversation,
  reconcileStreamCWDForDisplay,
} from './conversationModel';
import {
  isBlockingUIRequestEvent,
  type QueuedCommand,
  type StreamError,
  streamErrorFromEvent,
} from './runStreams';
import { applyChatStreamEvent } from './state';
import { buildUserContent } from './useChatAttachments';
import type { ChatConversations } from './useChatConversations';
import type { ChatWorkspace } from './useChatWorkspace';
import { upsertConversationSummary } from './useConversationList';
import type { WorkspaceSession } from './useWorkspaceSession';

interface MessageSenderOptions {
  index: ChatConversations;
  session: WorkspaceSession;
  workspace: ChatWorkspace;
  queuedCommandsRef: RefObject<Record<string, QueuedCommand[]>>;
  conversationRunVersion: RefObject<number>;
  realtimeCaptionSeq: RefObject<number>;

  markConversationRunning: (id: string) => void;
  clearRunningConversation: (id: string) => void;
  replaceQueuedCommands: (id: string, commands: QueuedCommand[]) => void;
  discardQueuedCommands: (id: string, reason: string) => void;
  handleResourcesReloaded: (event: ChatStreamEvent, id: string) => void;

  handleUIInputRequest: (event: ChatStreamEvent) => boolean;
  handleExtensionWidgetEvent: (event: ChatStreamEvent) => boolean;
  projectConversation: (saved: Conversation, captionSeq: number) => ChatRenderMessage[];
  setActiveConversationId: Dispatch<SetStateAction<string | null>>;
  setConversation: Dispatch<SetStateAction<Conversation | null>>;
  setMessages: Dispatch<SetStateAction<ChatRenderMessage[]>>;
  setStreamError: Dispatch<SetStateAction<StreamError | null>>;
  setAttachments: Dispatch<SetStateAction<PendingImageAttachment[]>>;
  setConversationStreamVersion: Dispatch<SetStateAction<number>>;
  updatePathForStartedConversation: (id: string) => void;
}

export const createMessageSender = ({
  index,
  session,
  workspace,
  queuedCommandsRef,
  conversationRunVersion,
  realtimeCaptionSeq,
  markConversationRunning,
  clearRunningConversation,
  replaceQueuedCommands,
  discardQueuedCommands,
  handleResourcesReloaded,
  handleUIInputRequest,
  handleExtensionWidgetEvent,
  projectConversation,
  setActiveConversationId,
  setConversation,
  setMessages,
  setStreamError,
  setAttachments,
  setConversationStreamVersion,
  updatePathForStartedConversation,
}: MessageSenderOptions) => {
  const {
    conversationId,
    runStreams,
    setConversations,
    refreshConversations,
    noteBackgroundRunFinished,
    viewedConversationIdRef,
    conversationPathOverrideRef,
    optimisticRemoteConversationRef,
  } = index;
  const { draftConversationId, draftWorkspaceRef } = session;
  const {
    draftTarget,
    currentCWDLabel,
    currentRunner,
    currentEnvironmentProfile,
    isRemoteConversation,
    turnOptions,
  } = workspace;

  const sendMessage = async (
    prompt: string,
    attachmentsForSend: PendingImageAttachment[],
    queuedConversationId?: string
  ) => {
    conversationRunVersion.current += 1;
    const targetConversationId = queuedConversationId || conversationId || draftConversationId;
    const viewConversationIdAtStart = queuedConversationId || conversationId;
    const isNewConversation = !queuedConversationId && !conversationId;
    const isTargetViewed = () =>
      viewedConversationIdRef.current === targetConversationId ||
      (isNewConversation && viewedConversationIdRef.current === null);
    const initialUserContent = buildUserContent(prompt, attachmentsForSend);
    if (isTargetViewed()) {
      setStreamError(null);
      setMessages((currentMessages) => [
        ...currentMessages,
        { role: 'user', content: initialUserContent },
      ]);
    }
    const optimistic = optimisticRemoteConversationRef.current;
    const target = isNewConversation
      ? draftTarget
      : !queuedConversationId && optimistic?.conversationId === conversationId
        ? optimistic
        : undefined;
    const request = turnOptions(targetConversationId, target);
    if (isNewConversation) {
      if (draftWorkspaceRef.current?.conversationId === targetConversationId) {
        draftWorkspaceRef.current.submitted = true;
      }
      optimisticRemoteConversationRef.current = target?.runnerId
        ? {
            ...target,
            conversationId: targetConversationId,
            runnerId: target.runnerId,
            confirmed: false,
          }
        : null;
      setActiveConversationId(targetConversationId);
      updatePathForStartedConversation(targetConversationId);
    }

    const controller = new AbortController();
    if (isTargetViewed()) runStreams.viewedSend = controller;
    runStreams.sends[targetConversationId] = controller;
    runStreams.commandObservers[targetConversationId]?.abort();
    delete runStreams.commandObservers[targetConversationId];
    delete runStreams.observers[targetConversationId];
    // Only the submitting stream may complete this run. Retire any observers
    // before starting it so stale events cannot drain a second queued command.
    runStreams.monitors[targetConversationId]?.abort();
    delete runStreams.monitors[targetConversationId];
    if (isTargetViewed()) runStreams.viewed?.abort();
    markConversationRunning(targetConversationId);
    const draftSummary = (id: string, cwd: string): Conversation => {
      const now = new Date().toISOString();
      const preview = buildConversationPreview(prompt, attachmentsForSend);
      return {
        id,
        cwd,
        createdAt: now,
        updatedAt: now,
        messageCount: 1,
        summary: preview,
        preview,
        projectId: request.projectId,
        session: request.session,
        runnerId: request.runnerId,
        environmentProfile: request.runnerId ? currentEnvironmentProfile || undefined : undefined,
        runner: request.runnerId ? currentRunner : undefined,
        profile: request.profile,
        isRunning: true,
      };
    };
    if (isNewConversation) {
      const newConversation = {
        ...draftSummary(targetConversationId, currentCWDLabel),
        model: request.options?.model,
        reasoningEffort: request.reasoningEffort,
        messages: [{ role: 'user' as const, content: initialUserContent }],
        pendingSteer: [],
        toolResults: {},
      };
      setConversation(newConversation);
      setConversations((currentConversations) =>
        upsertConversationSummary(currentConversations, newConversation)
      );
    }

    let streamedConversationId = targetConversationId;
    const isShowingTurn = () =>
      viewedConversationIdRef.current === viewConversationIdAtStart ||
      (isNewConversation && viewedConversationIdRef.current === streamedConversationId);
    let streamedError: string | null = null;
    let successful = false;
    let cancelled = false;
    const clearConfirmedOptimisticConversation = () => {
      if (
        optimisticRemoteConversationRef.current?.conversationId === streamedConversationId &&
        optimisticRemoteConversationRef.current.confirmed
      ) {
        optimisticRemoteConversationRef.current = null;
      }
    };

    try {
      await apiService.streamChat(
        {
          message: prompt,
          content: initialUserContent,
          ...request,
        },
        {
          signal: controller.signal,
          onEvent: (event: ChatStreamEvent) => {
            if (controller.signal.aborted && !isBlockingUIRequestEvent(event)) return;
            if (event.kind === 'conversation' && event.conversation_id) {
              const streamedId = event.conversation_id;
              const canonicalCWD = event.cwd?.trim();
              const effectiveCWD = reconcileStreamCWDForDisplay(
                canonicalCWD,
                isTargetViewed() ? currentCWDLabel : '',
                isRemoteConversation
              );
              const previousStreamedId = streamedConversationId;
              const shouldAdoptStreamedConversation =
                viewedConversationIdRef.current === viewConversationIdAtStart ||
                (!viewConversationIdAtStart &&
                  viewedConversationIdRef.current === previousStreamedId) ||
                (!viewConversationIdAtStart && viewedConversationIdRef.current === streamedId);
              const shouldUpdatePath =
                !viewConversationIdAtStart &&
                streamedId !== streamedConversationId &&
                shouldAdoptStreamedConversation;
              streamedConversationId = streamedId;
              if (
                previousStreamedId &&
                optimisticRemoteConversationRef.current?.conversationId === previousStreamedId
              ) {
                optimisticRemoteConversationRef.current = {
                  ...optimisticRemoteConversationRef.current,
                  conversationId: streamedId,
                  cwd: effectiveCWD || optimisticRemoteConversationRef.current.cwd,
                  confirmed:
                    optimisticRemoteConversationRef.current.confirmed || Boolean(canonicalCWD),
                };
              }
              if (shouldAdoptStreamedConversation) {
                setActiveConversationId(streamedId);
                setConversation((currentConversation) =>
                  currentConversation
                    ? { ...currentConversation, id: streamedId, cwd: effectiveCWD }
                    : currentConversation
                );
              }
              if (
                previousStreamedId &&
                previousStreamedId !== streamedId &&
                runStreams.sends[previousStreamedId] === controller
              ) {
                delete runStreams.sends[previousStreamedId];
                const pending = queuedCommandsRef.current[previousStreamedId];
                if (pending) {
                  replaceQueuedCommands(previousStreamedId, []);
                  replaceQueuedCommands(streamedId, pending);
                }
              }
              runStreams.sends[streamedId] = controller;
              if (previousStreamedId !== streamedId) {
                clearRunningConversation(previousStreamedId);
                markConversationRunning(streamedId);
              }
              if (shouldUpdatePath) {
                updatePathForStartedConversation(streamedId);
              }
              if (isNewConversation) {
                const summary = draftSummary(streamedId, effectiveCWD);
                setConversations((current) =>
                  upsertConversationSummary(
                    previousStreamedId === streamedId
                      ? current
                      : current.filter((item) => item.id !== previousStreamedId),
                    summary
                  )
                );
              }
            }

            const eventConversationId = event.conversation_id || streamedConversationId;
            const shouldUpdateCurrentView = Boolean(
              eventConversationId && viewedConversationIdRef.current === eventConversationId
            );
            const eventForConversation =
              event.conversation_id || !eventConversationId
                ? event
                : { ...event, conversation_id: eventConversationId };

            handleResourcesReloaded(event, eventConversationId);
            if (event.kind === 'done') {
              successful = !event.cancelled && !streamedError;
              cancelled = Boolean(event.cancelled);
            }

            if (isBlockingUIRequestEvent(event) && handleUIInputRequest(eventForConversation)) {
              return;
            }

            if (shouldUpdateCurrentView && handleExtensionWidgetEvent(event)) {
              return;
            }

            if (event.kind === 'usage' && event.usage) {
              if (shouldUpdateCurrentView) {
                setConversation((currentConversation) =>
                  mergeConversationUsage(currentConversation, event.usage)
                );
              }
              return;
            }

            if (event.kind === 'error') {
              successful = false;
              const error = streamErrorFromEvent(event);
              streamedError = error.message;
              if (shouldUpdateCurrentView) {
                setStreamError(error);
              }
              return;
            }

            if (event.kind === 'user-message' && !event.extensionId) {
              if (shouldUpdateCurrentView) {
                setConversation((currentConversation) =>
                  currentConversation
                    ? { ...currentConversation, pendingSteer: [] }
                    : currentConversation
                );
              }
            }

            if (shouldUpdateCurrentView && handleUIInputRequest(event)) {
              return;
            }

            if (shouldUpdateCurrentView) {
              setMessages((currentMessages) => applyChatStreamEvent(currentMessages, event));
            }
          },
        }
      );

      if (streamedError) {
        clearConfirmedOptimisticConversation();
        if (isShowingTurn()) {
          conversationPathOverrideRef.current = null;
          showToast(streamedError, 'error');
        }
        await refreshConversations();
        return;
      }

      if (optimisticRemoteConversationRef.current?.conversationId === streamedConversationId) {
        optimisticRemoteConversationRef.current = null;
      }

      if (viewedConversationIdRef.current === streamedConversationId) {
        conversationPathOverrideRef.current = null;
        try {
          const captionSeq = realtimeCaptionSeq.current;
          const latestConversation = normalizeConversation(
            await apiService.getConversation(streamedConversationId)
          );
          if (viewedConversationIdRef.current === streamedConversationId) {
            setConversation(latestConversation);
            setMessages(projectConversation(latestConversation, captionSeq));
          }
        } catch {
          // The streamed conversation is already authoritative enough to continue. A later
          // conversation load will reconcile the persisted snapshot.
        }
      }

      await refreshConversations();
    } catch (error) {
      successful = false;
      if (error instanceof DOMException && error.name === 'AbortError') {
        return;
      }

      clearConfirmedOptimisticConversation();

      const message = error instanceof Error ? error.message : 'Failed to send message';
      if (isShowingTurn()) {
        conversationPathOverrideRef.current = null;
        if (!queuedConversationId && attachmentsForSend.length) setAttachments(attachmentsForSend);
        setStreamError({ message });
        showToast(message, 'error');
      }
    } finally {
      const ownsRun = runStreams.sends[streamedConversationId] === controller;
      if (runStreams.viewedSend === controller) {
        runStreams.viewedSend = null;
      }
      setConversationStreamVersion((currentVersion) => currentVersion + 1);
      if (ownsRun) {
        delete runStreams.sends[streamedConversationId];
        clearRunningConversation(streamedConversationId);
        if (!controller.signal.aborted && !cancelled) {
          noteBackgroundRunFinished(streamedConversationId, successful ? 'unread' : 'error');
        }
        if (successful && !controller.signal.aborted) runNextQueuedCommand(streamedConversationId);
        else discardQueuedCommands(streamedConversationId, 'the run did not complete successfully');
      }
    }
  };

  const runNextQueuedCommand = (id: string) => {
    if (runStreams.sends[id]) return;
    const pending = queuedCommandsRef.current[id];
    if (!pending?.length) return;
    const [command, ...remaining] = pending;
    replaceQueuedCommands(id, remaining);
    // sendMessage acquires the per-conversation controller synchronously, before
    // any network await, and never reads or clears the current composer draft.
    void sendMessage(command.prompt, command.attachments, id);
  };

  return { sendMessage, runNextQueuedCommand };
};
