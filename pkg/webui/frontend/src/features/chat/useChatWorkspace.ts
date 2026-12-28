import { useEffect, useEffectEvent, useMemo, useRef, useState } from 'react';
import apiService from '../../services/api';
import type { BrowserTarget, Conversation, GitDiffResponse, WorkspaceTarget } from '../../types';
import { isRunnerAvailable } from '../../utils';
import { useProjectPanels } from '../panels/useProjectPanels';
import { newChatTarget } from './conversationModel';
import type { ChatConversations } from './useChatConversations';
import { useChatLayout, type WorkspacePanelView } from './useChatLayout';
import type { useChatSettings } from './useChatSettings';

import { useWorkspaceResize } from './useWorkspaceResize';
import type { WorkspaceSession } from './useWorkspaceSession';

/** Resolve the current execution target separately from the long-lived terminal/browser target. */
export function useChatWorkspace(
  index: ChatConversations,
  session: WorkspaceSession,
  contextSettings: ReturnType<typeof useChatSettings>,
  conversation: Conversation | null,
  reasoningEffortChoices: Record<string, string>
) {
  const {
    conversationId,
    conversationPathOverrideRef,
    optimisticRemoteConversationRef,
    conversations,
    projects,
  } = index;
  const { runners, sessionConversationId, authPrincipal } = session;
  const loadedConversationId = conversation?.id ?? null;
  const {
    settings: chatSettings,
    selected: {
      profile: selectedProfile,
      model: selectedModel,
      reasoningEffort: selectedReasoningEffort,
      runnerId: selectedRunnerID,
      environmentProfile: selectedEnvironmentProfile,
      cwd: selectedCWD,
    },
  } = contextSettings;

  const isStartedConversationPending =
    Boolean(conversationId) && conversationPathOverrideRef.current === `/c/${conversationId}`;
  const isStartedConversationAwaitingLoad =
    isStartedConversationPending && loadedConversationId !== conversationId;
  const hasOptimisticRemoteConversation =
    Boolean(conversationId) &&
    optimisticRemoteConversationRef.current?.conversationId === conversationId;
  const optimisticConversationContextEditable =
    hasOptimisticRemoteConversation && optimisticRemoteConversationRef.current?.confirmed === false;
  const conversationMatchesRoute = !conversationId || conversation?.id === conversationId;
  const workspaceConversation =
    conversationMatchesRoute || isStartedConversationAwaitingLoad ? conversation : null;
  const currentProfileLabel = conversationId
    ? workspaceConversation?.profile?.trim() || ''
    : selectedProfile;
  const currentModelLabel = conversationId
    ? workspaceConversation?.model?.trim() || ''
    : selectedModel;
  const currentReasoningEffortLabel = conversationId
    ? reasoningEffortChoices[conversationId] || workspaceConversation?.reasoningEffort || ''
    : selectedReasoningEffort;
  const currentRunnerID = conversationId ? workspaceConversation?.runnerId || '' : selectedRunnerID;
  const currentRunner = useMemo(
    () => runners.find((runner) => runner.id === currentRunnerID) || workspaceConversation?.runner,
    [currentRunnerID, runners, workspaceConversation?.runner]
  );
  const draftTarget = {
    ...newChatTarget(contextSettings.selected, currentRunner),
    session: session.draftSession,
  };
  const currentSession = conversationId
    ? conversation?.id === conversationId
      ? conversation.session
      : undefined
    : session.draftSession;
  // The list is newer than an open conversation, whose project may have changed since.
  const listedConversation = conversations.find((item) => item.id === conversationId);
  const currentProjectId = conversationId
    ? (listedConversation ?? workspaceConversation)?.projectId
    : draftTarget.projectId;
  const currentProject = projects.find((project) => project.id === currentProjectId);
  const { panels } = useProjectPanels(currentProject?.id);
  const isRemoteConversation = Boolean(currentRunnerID);
  const terminalAuthorized = Boolean(
    authPrincipal?.roles.includes('terminal') || authPrincipal?.roles.includes('admin')
  );
  const runnerWorkspaceAvailable = isRunnerAvailable(currentRunner);
  const discoveryConversationID =
    conversationId && !hasOptimisticRemoteConversation ? conversationId : undefined;
  const remoteWorkspaceConversationID = isRemoteConversation ? discoveryConversationID : undefined;
  const discoveryProfile = discoveryConversationID ? undefined : selectedProfile;
  const currentEnvironmentProfile = conversationId
    ? conversation?.environmentProfile || ''
    : selectedEnvironmentProfile;

  const currentCWDLabel = useMemo(() => {
    if (currentRunnerID) {
      if (conversationId) {
        return workspaceConversation?.cwd || currentRunner?.workspace.path || 'Remote runner';
      }
      return selectedCWD || currentRunner?.workspace.path || 'Remote runner';
    }
    if (isStartedConversationAwaitingLoad) {
      return selectedCWD || chatSettings.defaultCWD || '';
    }

    if (conversationId) {
      return workspaceConversation?.cwd || chatSettings.defaultCWD || '';
    }
    return selectedCWD || chatSettings.defaultCWD || '';
  }, [
    chatSettings.defaultCWD,
    conversationId,
    currentRunner?.workspace.path,
    currentRunnerID,
    isStartedConversationAwaitingLoad,
    selectedCWD,
    workspaceConversation?.cwd,
  ]);
  const runnerDirectoryAvailable =
    currentCWDLabel === currentRunner?.workspace.path || Boolean(currentRunner?.workspaceCwd);
  const workspaceTerminalAvailable = Boolean(
    isRemoteConversation &&
      terminalAuthorized &&
      runnerWorkspaceAvailable &&
      runnerDirectoryAvailable &&
      currentRunner?.workspaceTerminal
  );
  const workspaceGitDiffAvailable = Boolean(
    isRemoteConversation &&
      runnerWorkspaceAvailable &&
      runnerDirectoryAvailable &&
      currentRunner?.workspaceGitDiff
  );
  const workspaceBrowserAvailable = Boolean(
    isRemoteConversation &&
      terminalAuthorized &&
      runnerWorkspaceAvailable &&
      runnerDirectoryAvailable &&
      // Only the live runner listing carries the server's effective browser permission.
      runners.some((runner) => runner.id === currentRunnerID && runner.workspaceBrowser)
  );
  const workspaceToolsAvailable =
    workspaceTerminalAvailable ||
    workspaceGitDiffAvailable ||
    workspaceBrowserAvailable ||
    Boolean(currentProject);

  const toolInventoryTarget = isRemoteConversation
    ? {
        runnerId: currentRunnerID,
        conversationId: remoteWorkspaceConversationID,
        cwd: remoteWorkspaceConversationID ? undefined : currentCWDLabel || undefined,
        environmentProfile: currentEnvironmentProfile,
        profile: discoveryProfile,
      }
    : undefined;

  // Drafts address their selected directory directly until saved affinity is available.
  const draftWorkspaceCWD =
    !remoteWorkspaceConversationID && currentCWDLabel !== currentRunner?.workspace.path
      ? currentCWDLabel
      : undefined;
  const workspaceTarget = useMemo<WorkspaceTarget>(
    () => ({
      kind: 'runner',
      runnerId: currentRunnerID,
      conversationId: remoteWorkspaceConversationID,
      cwd: currentCWDLabel,
    }),
    [currentRunnerID, remoteWorkspaceConversationID, currentCWDLabel]
  );
  const workspaceTargetKey = `runner:${currentRunnerID}:conversation:${remoteWorkspaceConversationID || ''}:cwd:${currentCWDLabel}:generation:${currentRunner?.generation || 0}`;

  const terminalTarget = useMemo<WorkspaceTarget>(
    () => ({
      kind: 'runner',
      runnerId: currentRunnerID,
      conversationId: sessionConversationId,
      cwd: currentCWDLabel,
    }),
    [currentRunnerID, sessionConversationId, currentCWDLabel]
  );
  const browserTarget = useMemo<BrowserTarget>(
    () => ({
      runnerId: currentRunnerID,
      conversationId: sessionConversationId,
      cwd: draftWorkspaceCWD,
    }),
    [currentRunnerID, sessionConversationId, draftWorkspaceCWD]
  );
  const sessionTargetKey = `runner:${currentRunnerID}:conversation:${sessionConversationId}:cwd:${currentCWDLabel}:generation:${currentRunner?.generation || 0}`;

  const dictationTargetKey = `runner:${currentRunnerID}:conversation:${sessionConversationId}:cwd:${currentCWDLabel}:environment:${currentEnvironmentProfile}`;

  return {
    workspaceConversation,
    currentSession,
    currentProfileLabel,
    currentModelLabel,
    currentReasoningEffortLabel,
    currentRunnerID,
    currentRunner,
    draftTarget,
    currentProject,
    panels,
    isRemoteConversation,
    terminalAuthorized,
    runnerWorkspaceAvailable,
    remoteWorkspaceConversationID,
    discoveryProfile,
    currentEnvironmentProfile,
    currentCWDLabel,
    hasOptimisticRemoteConversation,
    optimisticConversationContextEditable,
    workspaceTerminalAvailable,
    workspaceGitDiffAvailable,
    workspaceBrowserAvailable,
    workspaceToolsAvailable,
    toolInventoryTarget,
    workspaceTarget,
    workspaceTargetKey,
    terminalTarget,
    browserTarget,
    sessionTargetKey,
    dictationTargetKey,
  };
}
export type ChatWorkspace = ReturnType<typeof useChatWorkspace>;

/** Keep workspace requests, selection and resize state out of the chat transcript. */
export function useWorkspacePanels(
  index: ChatConversations,
  session: WorkspaceSession,
  workspace: ChatWorkspace,
  modalOpen: boolean
) {
  const { conversationId, setProjectDialog } = index;
  const { draftConversationId, draftWorkspaceRef } = session;
  const {
    workspaceTerminalAvailable,
    workspaceGitDiffAvailable,
    workspaceBrowserAvailable,
    panels,
    workspaceToolsAvailable,
    currentRunnerID,
    currentRunner,
    workspaceTarget,
    workspaceTargetKey,
    currentProject,
    toolInventoryTarget,
  } = workspace;
  const [gitDiffLoading, setGitDiffLoading] = useState(false);
  const [gitDiffError, setGitDiffError] = useState<string | null>(null);
  const [gitDiff, setGitDiff] = useState<GitDiffResponse | null>(null);
  const [panelItem, setPanelItem] = useState<{ panelId: string; item: string }>();
  const gitDiffRequestRef = useRef(0);
  const workspaceTargetKeyRef = useRef('');
  workspaceTargetKeyRef.current = workspaceTargetKey;
  const builtInViews: WorkspacePanelView[] = [];
  if (workspaceTerminalAvailable) builtInViews.push('terminal');
  if (workspaceGitDiffAvailable) builtInViews.push('diff');
  if (workspaceBrowserAvailable) builtInViews.push('browser');
  const layout = useChatLayout(modalOpen, [
    ...builtInViews,
    ...panels.map(({ id }) => `panel:${id}` as const),
  ]);

  const { workspacePanelView, setWorkspacePanelView, workspaceOverlayLayout, setSidebarVisible } =
    layout;
  const workspaceResize = useWorkspaceResize(layout, workspaceToolsAvailable, modalOpen);

  useEffect(() => {
    if (conversationId) return;
    if (draftWorkspaceRef.current?.conversationId !== draftConversationId) {
      draftWorkspaceRef.current = {
        conversationId: draftConversationId,
        runnerIds: new Set(),
        submitted: false,
      };
    }
    if (
      !draftWorkspaceRef.current.submitted &&
      currentRunner?.workspaceSessionCleanup &&
      ((workspacePanelView === 'terminal' && workspaceTerminalAvailable) ||
        (workspacePanelView === 'browser' && workspaceBrowserAvailable))
    ) {
      draftWorkspaceRef.current.runnerIds.add(currentRunnerID);
    }
  }, [
    draftWorkspaceRef,
    conversationId,
    draftConversationId,
    currentRunnerID,
    currentRunner?.workspaceSessionCleanup,
    workspacePanelView,
    workspaceTerminalAvailable,
    workspaceBrowserAvailable,
  ]);

  const fetchGitDiff = async () => {
    const requestID = ++gitDiffRequestRef.current;
    const requestTargetKey = workspaceTargetKey;
    setGitDiffLoading(true);
    setGitDiffError(null);

    try {
      const response = await apiService.getGitDiff(workspaceTarget);
      if (
        requestID === gitDiffRequestRef.current &&
        requestTargetKey === workspaceTargetKeyRef.current
      ) {
        setGitDiff(response);
      }
    } catch (error) {
      const message = error instanceof Error ? error.message : 'Failed to load git diff';
      if (
        requestID === gitDiffRequestRef.current &&
        requestTargetKey === workspaceTargetKeyRef.current
      ) {
        setGitDiffError(message);
        setGitDiff(null);
      }
    } finally {
      if (
        requestID === gitDiffRequestRef.current &&
        requestTargetKey === workspaceTargetKeyRef.current
      ) {
        setGitDiffLoading(false);
      }
    }
  };

  const onWorkspaceTargetChange = useEffectEvent(() => {
    if (workspacePanelView === 'diff' && workspaceGitDiffAvailable) {
      void fetchGitDiff();
    }
  });

  // biome-ignore lint/correctness/useExhaustiveDependencies(workspaceTargetKey): A workspace change invalidates cached diff requests; opening or refreshing the panel is handled separately.
  useEffect(() => {
    gitDiffRequestRef.current += 1;
    setGitDiff(null);
    setGitDiffError(null);
    setGitDiffLoading(false);
    onWorkspaceTargetChange();
  }, [workspaceTargetKey]);

  const handleSelectPanel = (id: string, item?: string) => {
    if (workspaceOverlayLayout) setSidebarVisible(false);
    setPanelItem(item ? { panelId: id, item } : undefined);
    setWorkspacePanelView(`panel:${id}`);
  };

  const handleAddPanel = () => {
    if (!currentProject) return;
    setProjectDialog({
      kind: 'add-panel',
      project: currentProject,
      target: toolInventoryTarget,
    });
  };

  const handleToggleWorkspacePanel = () => {
    if (workspacePanelView === null) {
      if (workspaceOverlayLayout) {
        setSidebarVisible(false);
      }
      if (workspaceTerminalAvailable) {
        setWorkspacePanelView('terminal');
      } else if (workspaceGitDiffAvailable) {
        setWorkspacePanelView('diff');
        void fetchGitDiff();
      } else if (workspaceBrowserAvailable) {
        setWorkspacePanelView('browser');
      } else if (panels.length > 0) {
        setWorkspacePanelView(`panel:${panels[0].id}`);
      } else {
        handleAddPanel();
      }
      return;
    }

    setWorkspacePanelView(null);
  };

  const handleSelectGitDiffPanel = () => {
    if (!workspaceGitDiffAvailable || workspacePanelView === 'diff') {
      return;
    }

    setWorkspacePanelView('diff');
    void fetchGitDiff();
  };

  const handleSelectTerminalPanel = () => {
    if (workspaceTerminalAvailable) {
      if (workspaceOverlayLayout) setSidebarVisible(false);
      setWorkspacePanelView('terminal');
    }
  };

  return {
    layout,
    workspaceResize,
    gitDiff,
    gitDiffLoading,
    gitDiffError,
    fetchGitDiff,
    panelItem,
    handleSelectPanel,
    handleAddPanel,
    handleToggleWorkspacePanel,
    handleSelectGitDiffPanel,
    handleSelectTerminalPanel,
  };
}
