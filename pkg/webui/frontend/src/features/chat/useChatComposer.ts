import { useMemo } from 'react';
import apiService from '../../services/api';
import type { Conversation } from '../../types';
import { showToast } from '../../utils';
import { newChatTarget } from './conversationModel';

import { buildUserContent } from './useChatAttachments';
import type { ChatConversations } from './useChatConversations';
import type { useChatSettings } from './useChatSettings';

import { type ComposerDraft, useComposerDictation } from './useComposerDraft';
import type { CurrentChat } from './useCurrentChat';
import { isVoiceCommand } from './useDictation';
import { useRealtime } from './useRealtime';
import { useSlashCommands } from './useSlashCommands';
import type { WorkspaceSession } from './useWorkspaceSession';

const slashCommandName = (message: string): string | undefined =>
  message.trim().match(/^\/(\S+)/)?.[1];

/** Turns, steering, queued commands and voice all use the same current draft and model selection. */
export function useChatComposer({
  index,
  session,
  composer,
  current,
  contextSettings,
  higherPriorityDialogOpen,
}: {
  index: ChatConversations;
  session: WorkspaceSession;
  composer: ComposerDraft;
  current: CurrentChat;
  contextSettings: ReturnType<typeof useChatSettings>;
  higherPriorityDialogOpen: boolean;
}) {
  const {
    conversationId,
    runStreams,
    setInfoDialog,
    optimisticRemoteConversationRef,
    setConversations,
  } = index;
  const { sessionConversationId, runners } = session;
  const { draft, setDraft, attachments, setAttachments, composerTabKeyRef, clearTabComposer } =
    composer;
  const {
    conversation,
    conversationLoading,
    reasoningEffortChoices,
    setReasoningEffortChoices,
    steering,
    setSteering,
    setConversation,
    setStreamError,
    activeRunningConversationId,
    currentConversationIsStreaming,
    replaceQueuedCommands,
    queuedCommandsRef,
    resourceVersions,
    sendMessage,
    workspace,
  } = current;
  const {
    isRemoteConversation,
    runnerWorkspaceAvailable,
    currentRunner,
    currentRunnerID,
    currentProfileLabel,
    currentModelLabel,
    currentReasoningEffortLabel,
    dictationTargetKey,
    draftTarget,
    hasOptimisticRemoteConversation,
    workspaceConversation,
    remoteWorkspaceConversationID,
    currentCWDLabel,
    currentEnvironmentProfile,
    discoveryProfile,
    optimisticConversationContextEditable,
  } = workspace;
  const {
    loaded: chatSettingsLoaded,
    selected: {
      profile: selectedProfile,
      model: selectedModel,
      reasoningEffort: selectedReasoningEffort,
    },
  } = contextSettings;
  const { dictation, restoreDictationFocus } = useComposerDictation(
    composer,
    dictationTargetKey,
    higherPriorityDialogOpen
  );
  const realtime = useRealtime({
    targetKey: `${dictationTargetKey}:profile:${currentProfileLabel}:model:${currentModelLabel}:effort:${currentReasoningEffortLabel}`,
    isDraft: !conversationId,
    // Saved affinity supplies the coding profile/model independently of the
    // server's realtime profile, just like a normal turn in this conversation.
    chat: {
      message: '',
      conversationId: sessionConversationId,
      // Voice turns honour a saved conversation's unsent effort pick, like typed turns.
      reasoningEffort: conversationId ? reasoningEffortChoices[conversationId] : undefined,
      ...(!conversationId && {
        ...draftTarget,
        profile: selectedProfile,
        options: selectedModel ? { model: selectedModel } : undefined,
        reasoningEffort: chatSettingsLoaded ? selectedReasoningEffort : undefined,
      }),
      clientCapabilities: {
        interactiveUI: true,
        persistentWidgets: true,
        persistentSurfaces: false,
      },
    },
    blockedReason:
      conversationId && (conversationLoading || !conversation || hasOptimisticRemoteConversation)
        ? 'Wait for the conversation to load.'
        : !isRemoteConversation || (!conversationId && !runnerWorkspaceAvailable)
          ? 'Select an available workspace runner to start a call.'
          : !conversationId && !chatSettingsLoaded
            ? 'Wait for the chat settings to load.'
            : undefined,
    isCaptureBusy: dictation.isBusy,
    ...current.realtimeHandlers,
  });

  const handleSubmit = async (command?: string) => {
    const prompt = command ? `/${command}` : draft.trim();
    if (slashCommandName(prompt) === 'about') {
      setDraft('');
      setInfoDialog('about');
      return;
    }
    if (realtime.enabled && /^\/talk(?:\s|$)/.test(prompt)) {
      // Local call control is never submitted as a coding turn or queued recipe.
      if (!realtime.isBusy()) {
        const started = realtime.start();
        if (!realtime.blockedReason && !dictation.isBusy()) setDraft('');
        await started;
      }
      return;
    }
    if (steering || !isRemoteConversation) return;
    if (dictation.enabled && isVoiceCommand(prompt) && realtime.isBusy()) {
      showToast('End the call before dictating.', 'info');
      return;
    }
    // Dictation is a client-local input action, never a queued command or turn.
    if (dictation.handleCommand(prompt) || dictation.isBusy()) return;
    // A runner button sends only its slash command, never the user's draft.
    const attachmentsForSend = command ? [] : attachments;
    const clearSentDraft = () => {
      if (command) return;
      setDraft('');
      setAttachments([]);
    };
    if (!prompt && attachments.length === 0) {
      return;
    }
    if (currentConversationIsStreaming && !prompt) {
      showToast('Steering requires a text message', 'error');
      return;
    }

    if (currentConversationIsStreaming) {
      const targetConversationId = activeRunningConversationId;
      if (!targetConversationId) {
        return;
      }

      if (isQueueableCommand(prompt)) {
        if (
          !runStreams.sends[targetConversationId] &&
          !runStreams.commandObservers[targetConversationId]
        ) {
          const observer = runStreams.observers[targetConversationId];
          if (!observer || observer.signal.aborted) {
            showToast(
              'Wait for the active conversation stream to connect before queueing commands',
              'info'
            );
            return;
          }
          runStreams.commandObservers[targetConversationId] = observer;
        }
        replaceQueuedCommands(targetConversationId, [
          ...(queuedCommandsRef.current[targetConversationId] || []),
          { prompt, attachments: attachmentsForSend },
        ]);
        dictation.dismissError();
        clearSentDraft();
        setStreamError(null);
        showToast('Command queued until the current run finishes successfully', 'success');
        return;
      }

      setSteering(true);
      setStreamError(null);
      const steeringTabKey = composerTabKeyRef.current;
      const steeringDraft = { draft, attachments: attachmentsForSend };

      try {
        const queuedContent = buildUserContent(prompt, attachmentsForSend);
        await apiService.steerConversation(targetConversationId, prompt, queuedContent);
        dictation.dismissError();
        setConversation((currentConversation) =>
          currentConversation?.id === targetConversationId
            ? {
                ...currentConversation,
                pendingSteer: [
                  ...(currentConversation.pendingSteer || []),
                  { role: 'user', content: queuedContent },
                ],
              }
            : currentConversation
        );
        clearTabComposer(steeringTabKey, steeringDraft);
        showToast('Steering queued for the active conversation', 'success');
      } catch (error) {
        const message = error instanceof Error ? error.message : 'Failed to steer conversation';
        setStreamError({ message });
        showToast(message, 'error');
      } finally {
        setSteering(false);
      }

      return;
    }

    dictation.dismissError();
    clearSentDraft();
    await sendMessage(prompt, attachmentsForSend);
  };

  const slashCommands = useSlashCommands({
    draft,
    setDraft,
    // Discovered commands can queue during a run; keep their suggestions visible.
    disabled: steering,
    dictationEnabled: dictation.enabled,
    realtimeEnabled: realtime.enabled,
    discoveryAvailable: Boolean(
      isRemoteConversation && runnerWorkspaceAvailable && currentRunner?.workspaceDiscovery
    ),
    runnerId: currentRunnerID,
    generation: currentRunner?.generation,
    refreshVersion: resourceVersions[remoteWorkspaceConversationID || ''] || 0,
    conversationId: remoteWorkspaceConversationID,
    cwd: currentCWDLabel,
    environmentProfile: currentEnvironmentProfile,
    profile: discoveryProfile,
    onSubmit: handleSubmit,
  });
  const slashCommandNames = useMemo(
    () => new Set(slashCommands.commands.map((command) => command.name)),
    [slashCommands.commands]
  );
  // Only discovered commands wait for the run to finish. Other slash-prefixed
  // text, such as a file path, is ordinary steering.
  const isQueueableCommand = (message: string): boolean => {
    const name = slashCommandName(message);
    return (
      name !== undefined &&
      name !== 'about' &&
      !(dictation.enabled && name === 'voice') &&
      !(realtime.enabled && name === 'talk') &&
      slashCommandNames.has(name)
    );
  };

  const composerModelLabel = currentModelLabel
    ? [currentProfileLabel, currentModelLabel].filter(Boolean).join('/')
    : '';
  const composerContextText =
    [composerModelLabel, currentReasoningEffortLabel].filter(Boolean).join(' · ') ||
    (conversationId ? 'Saved settings' : 'Model settings');
  const contextIsStatic = Boolean(conversationId) && !optimisticConversationContextEditable;
  const openChatContext = () => contextSettings.openDialog(currentProfileLabel);
  const patchOptimisticConversationContext = (update: Partial<Conversation>) => {
    const optimisticConversation = optimisticRemoteConversationRef.current;
    if (
      !conversationId ||
      optimisticConversation?.conversationId !== conversationId ||
      optimisticConversation.confirmed
    ) {
      return;
    }
    setConversation((currentConversation) =>
      currentConversation?.id === conversationId
        ? { ...currentConversation, ...update }
        : currentConversation
    );
    setConversations((currentConversations) =>
      currentConversations.map((currentConversation) =>
        currentConversation.id === conversationId
          ? { ...currentConversation, ...update }
          : currentConversation
      )
    );
  };

  const handleQuickModelChange = (value: string) => {
    const update = contextSettings.selectModel(value);
    if (update) patchOptimisticConversationContext(update);
  };

  const handleQuickReasoningEffortChange = (effort: string) => {
    patchOptimisticConversationContext(contextSettings.selectReasoningEffort(effort));
  };

  const savedReasoningEffortOptions = workspaceConversation?.reasoningEffortOptions || [];
  const composerSavedReasoningEffort =
    conversationId && isRemoteConversation && savedReasoningEffortOptions.length > 1
      ? {
          modelLabel: composerModelLabel,
          value: currentReasoningEffortLabel,
          options: savedReasoningEffortOptions,
          onChange: (effort: string) =>
            setReasoningEffortChoices((choices) => ({ ...choices, [conversationId]: effort })),
        }
      : undefined;

  const composerQuickPick =
    !contextIsStatic && contextSettings.quickPick
      ? {
          ...contextSettings.quickPick,
          onModelChange: handleQuickModelChange,
          onReasoningEffortChange: handleQuickReasoningEffortChange,
        }
      : undefined;

  const canSubmit =
    isRemoteConversation &&
    (currentConversationIsStreaming
      ? draft.trim().length > 0
      : draft.trim().length > 0 || attachments.length > 0);
  const idlePlaceholder =
    workspace.currentSession?.metadata?.['composer.placeholder'] || 'Ask kodelet...';
  const composerPlaceholder = !isRemoteConversation
    ? conversationId
      ? 'This local conversation is read-only'
      : 'Select a workspace runner to start'
    : currentConversationIsStreaming
      ? idlePlaceholder
      : slashCommands.placeholder || idlePlaceholder;
  const workspaceExecutionMessage = !isRemoteConversation
    ? conversationId
      ? 'This conversation uses the disabled control-plane workspace and is read-only.'
      : 'The control-plane workspace is disabled. Select a workspace runner to start a chat.'
    : null;
  const submitActionLabel =
    slashCommandName(draft) === 'about'
      ? 'Open About Kodelet'
      : steering
        ? 'Queueing…'
        : currentConversationIsStreaming
          ? isQueueableCommand(draft)
            ? 'Queue command'
            : 'Steer'
          : 'Send';
  const handleCommitNewChatContext = (voice?: string) => {
    contextSettings.commitDialog((context) => {
      if (voice !== undefined) realtime.setVoice(voice);
      const optimisticConversation = optimisticRemoteConversationRef.current;
      if (
        conversationId &&
        optimisticConversation?.conversationId === conversationId &&
        !optimisticConversation.confirmed
      ) {
        const nextRunner = runners.find((runner) => runner.id === context.runnerId);
        const effectiveCWD = context.cwd || nextRunner?.workspace.path || '';
        const contextUpdate = {
          projectId: context.projectId || undefined,
          profile: context.profile,
          model: context.model || undefined,
          reasoningEffort: context.reasoningEffort || undefined,
          cwd: effectiveCWD,
          runnerId: context.runnerId || undefined,
          environmentProfile: context.environmentProfile || undefined,
          runner: nextRunner,
        };
        optimisticRemoteConversationRef.current = {
          ...optimisticConversation,
          ...newChatTarget(context, nextRunner),
          runnerId: context.runnerId,
        };
        patchOptimisticConversationContext(contextUpdate);
      }
    });
  };

  return {
    dictation,
    realtime,
    restoreDictationFocus,
    handleCommitNewChatContext,
    slashCommands,
    composerContextText,
    contextIsStatic,
    composerQuickPick,
    composerSavedReasoningEffort,
    openChatContext,
    canSubmit,
    composerPlaceholder,
    workspaceExecutionMessage,
    submitActionLabel,
    handleSubmit,
  };
}
