import { useEffect, useEffectEvent, useMemo, useRef, useState } from 'react';
import { useWebWorkspace } from '../../plugins/workspace';
import apiService from '../../services/api';
import type { BrowserTarget, Conversation, GitDiffResponse, WorkspaceTarget } from '../../types';
import { isRunnerAvailable } from '../../utils';
import { useProjectPanels } from '../panels/useProjectPanels';
import { type ChatTarget, newChatTarget } from './conversationModel';
import type { ChatConversations } from './useChatConversations';
import { useChatLayout, type WorkspacePanelView, type WorkspaceTool } from './useChatLayout';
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
  const liveRunner = runners.find((runner) => runner.id === currentRunnerID);
  const currentRunner = liveRunner ?? workspaceConversation?.runner;
  const draftTarget = {
    ...newChatTarget(contextSettings.selected, currentRunner),
    session: session.draftSession,
  };
  // Both typed and voice turns inherit saved settings. Only a draft (or a retry
  // before the server confirms it) sends the selected workspace and model.
  const turnOptions = (id: string, target?: ChatTarget) => ({
    conversationId: id,
    clientCapabilities: { interactiveUI: true, persistentWidgets: true, persistentSurfaces: false },
    projectId: target?.projectId,
    session: target?.session,
    runnerId: target?.runnerId,
    environmentProfile: target?.runnerId ? target.environmentProfile : undefined,
    cwd: target?.cwd,
    profile: target ? selectedProfile : undefined,
    options: target && selectedModel ? { model: selectedModel } : undefined,
    reasoningEffort: target
      ? contextSettings.loaded
        ? selectedReasoningEffort
        : undefined
      : reasoningEffortChoices[id],
  });
  const currentSession = conversationId
    ? conversationMatchesRoute
      ? conversation?.session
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

  const useDraftCWD = !conversationId || (!currentRunnerID && isStartedConversationAwaitingLoad);
  const currentCWDLabel =
    (useDraftCWD ? selectedCWD : workspaceConversation?.cwd) ||
    (currentRunnerID
      ? currentRunner?.workspace.path || 'Remote runner'
      : chatSettings.defaultCWD || '');
  const runnerDirectoryAvailable =
    currentCWDLabel === currentRunner?.workspace.path || Boolean(currentRunner?.workspaceCwd);
  const canUseWorkspace =
    isRemoteConversation && runnerWorkspaceAvailable && runnerDirectoryAvailable;
  // Only the live listing carries effective browser permission and runner RPC capability.
  const tools: WorkspaceTool[] = [];
  if (canUseWorkspace) {
    if (terminalAuthorized && currentRunner?.workspaceTerminal) tools.push('terminal');
    if (currentRunner?.workspaceGitDiff) tools.push('diff');
    if (terminalAuthorized && liveRunner?.workspaceBrowser) tools.push('browser');
  }
  // A first turn can stream for minutes. Its canonical directory confirms the
  // saved target before the optimistic chat summary is replaced at turn end.
  const workspaceReady = conversationId
    ? conversationMatchesRoute &&
      (!hasOptimisticRemoteConversation || optimisticRemoteConversationRef.current?.confirmed)
    : contextSettings.loaded;
  const pluginWorkspace = useWebWorkspace(authPrincipal, {
    runnerId: liveRunner?.id,
    generation: liveRunner?.generation,
    available: canUseWorkspace && !!liveRunner,
    rpc: canUseWorkspace && terminalAuthorized && !!liveRunner?.workspaceRpc,
    id: sessionConversationId,
    kind: workspaceReady ? (conversationId ? 'saved' : 'draft') : 'pending',
    cwd: currentCWDLabel,
    profile: currentProfileLabel,
    environmentProfile: currentEnvironmentProfile,
  });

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
    turnOptions,
    currentProject,
    panels,
    pluginWorkspace,
    tools,
    isRemoteConversation,
    terminalAuthorized,
    runnerWorkspaceAvailable,
    remoteWorkspaceConversationID,
    discoveryProfile,
    currentEnvironmentProfile,
    currentCWDLabel,
    hasOptimisticRemoteConversation,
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
    tools,
    panels,
    pluginWorkspace,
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
  const views: WorkspacePanelView[] = [...tools];
  for (const panel of pluginWorkspace?.panels ?? []) views.push(panel.view);
  for (const panel of panels) views.push(`panel:${panel.id}`);
  const workspaceToolsAvailable = views.length > 0 || !!currentProject;
  const layout = useChatLayout(modalOpen, views);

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
      (workspacePanelView === 'terminal' || workspacePanelView === 'browser')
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
  ]);

  const fetchGitDiff = async () => {
    const requestID = ++gitDiffRequestRef.current;
    const isCurrent = () =>
      requestID === gitDiffRequestRef.current &&
      workspaceTargetKey === workspaceTargetKeyRef.current;
    setGitDiffLoading(true);
    setGitDiffError(null);

    try {
      const response = await apiService.getGitDiff(workspaceTarget);
      if (isCurrent()) setGitDiff(response);
    } catch (error) {
      if (!isCurrent()) return;
      setGitDiffError(error instanceof Error ? error.message : 'Failed to load git diff');
      setGitDiff(null);
    } finally {
      if (isCurrent()) setGitDiffLoading(false);
    }
  };

  const onWorkspaceTargetChange = useEffectEvent(() => {
    if (workspacePanelView === 'diff') void fetchGitDiff();
  });

  // biome-ignore lint/correctness/useExhaustiveDependencies(workspaceTargetKey): A workspace change invalidates cached diff requests; opening or refreshing the panel is handled separately.
  useEffect(() => {
    gitDiffRequestRef.current += 1;
    setGitDiff(null);
    setGitDiffError(null);
    setGitDiffLoading(false);
    onWorkspaceTargetChange();
  }, [workspaceTargetKey]);

  const handleSelectView = (view: WorkspacePanelView) => {
    if (workspaceOverlayLayout) setSidebarVisible(false);
    setWorkspacePanelView(view);
    if (view === 'diff' && workspacePanelView !== 'diff') void fetchGitDiff();
  };

  const handleSelectPanel = (id: string, item?: string) => {
    setPanelItem(item ? { panelId: id, item } : undefined);
    handleSelectView(`panel:${id}`);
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
    if (workspacePanelView !== null) return setWorkspacePanelView(null);
    if (views.length) return handleSelectView(views[0]);
    if (workspaceOverlayLayout) setSidebarVisible(false);
    handleAddPanel();
  };

  return {
    layout,
    workspaceToolsAvailable,
    workspaceResize,
    gitDiff,
    gitDiffLoading,
    gitDiffError,
    fetchGitDiff,
    panelItem,
    handleSelectPanel,
    handleAddPanel,
    handleToggleWorkspacePanel,
    handleSelectView,
  };
}
