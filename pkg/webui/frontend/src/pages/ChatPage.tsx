import { PanelLeft, RotateCw } from 'lucide-react';
import type React from 'react';
import { useEffect, useEffectEvent } from 'react';
import { useParams } from 'react-router';
import AboutKodeletDialog from '../components/chat/AboutKodeletDialog';
import ChatComposer from '../components/chat/ChatComposer';
import { ChatSidebarCollapsedRail, ConversationSearchDialog } from '../components/chat/ChatSidebar';
import ChatTranscript from '../components/chat/ChatTranscript';
import ChatWorkspacePanel from '../components/chat/ChatWorkspacePanel';
import ConversationStatistics from '../components/chat/ConversationStatistics';
import { adjacentConversationTabId } from '../components/chat/ConversationTabs';
import DictationDialog from '../components/chat/DictationDialog';
import ExtensionWidgets from '../components/chat/ExtensionWidgets';
import KeyboardShortcutsDialog from '../components/chat/KeyboardShortcutsDialog';
import NewChatContextDialog from '../components/chat/NewChatContextDialog';
import PendingSteerList from '../components/chat/PendingSteerList';
import ProjectDialogs from '../components/chat/ProjectDialogs';
import ProviderSettingsDialog from '../components/chat/ProviderSettingsDialog';
import UIInputDialog from '../components/chat/UIInputDialog';
import WebPluginsDialog from '../components/chat/WebPluginsDialog';
import { useChatComposer } from '../features/chat/useChatComposer';
import { useChatConversations } from '../features/chat/useChatConversations';
import { MAX_SIDEBAR_WIDTH, MIN_SIDEBAR_WIDTH } from '../features/chat/useChatLayout';
import { useChatNavigation } from '../features/chat/useChatNavigation';
import { useChatSettings } from '../features/chat/useChatSettings';
import { useWorkspacePanels } from '../features/chat/useChatWorkspace';
import { useComposerDraft, useComposerFocus } from '../features/chat/useComposerDraft';
import { useCurrentChat } from '../features/chat/useCurrentChat';
import { useMicrophoneUse } from '../features/chat/useDictation';
import { useWorkspaceSession } from '../features/chat/useWorkspaceSession';
import { SidebarSlot, TabsSlot } from '../plugins/NavigationSlots';
import { cancelPluginDictation } from '../plugins/voice';
import { WorkspaceContext } from '../plugins/workspace';
import { cn } from '../utils';

const conversationTabStep = (event: KeyboardEvent): number => {
  if (!event.altKey || event.shiftKey || event.ctrlKey || event.metaKey) return 0;
  // Option changes event.key on macOS; match the physical bracket keys.
  if (event.code === 'BracketRight') return 1;
  if (event.code === 'BracketLeft') return -1;
  return 0;
};

const isMacPlatform = (): boolean =>
  typeof navigator !== 'undefined' && /Mac|iPhone|iPad/.test(navigator.userAgent);

const ChatPage: React.FC = () => {
  const { id } = useParams<{ id: string }>();
  const conversationId = id || null;

  const index = useChatConversations(conversationId);
  const {
    conversations,
    projects,
    loadOlderConversations,
    loadOlderProjectConversations,
    conversationCWDOptions,
    sidebarLoading,
    refreshConversations,
    viewedConversationIdRef,
    conversationTabs,
    tabKey,
    conversationSearch,
    providerSettingsOpen,
    setProviderSettingsOpen,
    projectDialog,
    setProjectDialog,
    infoDialog,
    setInfoDialog,
  } = index;
  const sidebarSearchOpen = conversationSearch.isOpen;
  const session = useWorkspaceSession(index);
  const { runners, authPrincipal } = session;
  const composer = useComposerDraft(index);
  const { attachmentProps, draft, setDraft, composerRef } = composer;
  const contextSettings = useChatSettings({
    conversationId,
    viewedConversationIdRef,
    runners,
    projects,
  });
  const { settings: chatSettings, dialogOpen: newChatDialogOpen } = contextSettings;
  const current = useCurrentChat(index, session, composer, contextSettings);
  const {
    conversation,
    selectedConversationId,
    messages,
    conversationLoading,
    conversationError,
    currentConversationIsStreaming,
    steering,
    streamError,
    uiRequest,
    uiRequestDialog,
    extensionWidgets,
    transcriptScrollProps,
    pendingSteerMessages,
    pendingCommandMessages,
    handleStop,
  } = current;
  const higherPriorityDialogOpen =
    uiRequestDialog !== null ||
    newChatDialogOpen ||
    providerSettingsOpen ||
    projectDialog !== null ||
    infoDialog !== null ||
    sidebarSearchOpen;

  const {
    currentRunner,
    currentSession,
    isRemoteConversation,
    currentRunnerID,
    currentEnvironmentProfile,
    panels,
    pluginPanels,
    pluginWorkspace,
    currentProject,
    terminalAuthorized,
    toolInventoryTarget,
    runnerWorkspaceAvailable,
    workspaceTerminalAvailable,
    workspaceBrowserAvailable,
    workspaceGitDiffAvailable,
    workspaceToolsAvailable,
    terminalTarget,
    browserTarget,
    sessionTargetKey,
  } = current.workspace;

  const {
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
  } = useChatComposer({
    index,
    session,
    composer,
    current,
    contextSettings,
    higherPriorityDialogOpen,
  });
  // A plugin's dictation dialog covers the page like this chat's.
  const modalOpen = useMicrophoneUse() === 'dictation' || higherPriorityDialogOpen;
  useEffect(() => {
    if (higherPriorityDialogOpen) cancelPluginDictation();
  }, [higherPriorityDialogOpen]);
  const {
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
  } = useWorkspacePanels(index, session, current.workspace, modalOpen);
  const {
    mobileLayout,
    sidebarVisible,
    sidebarWidth,
    isResizingSidebar,
    sidebarShellRef,
    workspacePanelView,
    setWorkspacePanelView,
    sidebarOverlayOpen,
    workspaceOverlayOpen,
    closeMobileSidebar,
    handleSidebarToggle,
    handleSidebarResizeStart,
    handleSidebarResizeKeyDown,
  } = layout;

  const requestComposerFocus = useComposerFocus(
    composer,
    modalOpen || sidebarOverlayOpen || workspaceOverlayOpen
  );
  const {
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
  } = useChatNavigation({ index, current, composer, session, contextSettings, closeMobileSidebar });

  const handleShortcut = useEffectEvent((event: KeyboardEvent) => {
    if (event.defaultPrevented || event.isComposing || modalOpen) {
      return;
    }

    let action: (() => void) | undefined;
    const tabStep = conversationTabStep(event);
    if (tabStep !== 0) {
      const target = event.target instanceof Element ? event.target : null;
      // Shells own their keys, and on macOS Option+[ and ] type quotation marks.
      if (
        target?.closest('.workspace-terminal-host') ||
        (isMacPlatform() &&
          target?.closest('input, textarea, [contenteditable]:not([contenteditable="false"])'))
      ) {
        return;
      }
      action = () => {
        const nextTabId = adjacentConversationTabId(conversationTabItems, tabKey, tabStep);
        if (nextTabId && nextTabId !== tabKey) handleSelectTab(nextTabId);
      };
    } else if (event.altKey) {
      if (
        realtime.isBusy() ||
        !event.shiftKey ||
        event.ctrlKey ||
        event.metaKey ||
        steering ||
        !isRemoteConversation ||
        // Shells and plugins with their own voice input take these keys themselves.
        (event.target instanceof Element &&
          event.target.closest('.workspace-terminal-host, [data-voice-shortcuts]'))
      ) {
        return;
      }
      // Option changes event.key on macOS; use the physical key as well.
      if (dictation.enabled && (event.code === 'KeyV' || event.key.toLowerCase() === 'v')) {
        action = dictation.start;
      } else if (
        realtime.enabled &&
        !realtime.blockedReason &&
        (event.code === 'KeyR' || event.key.toLowerCase() === 'r')
      ) {
        action = () => void realtime.start();
      }
    } else if (
      event.ctrlKey &&
      !event.metaKey &&
      !event.shiftKey &&
      (event.key === '`' || event.code === 'Backquote')
    ) {
      if (!workspaceTerminalAvailable) return;
      action = () => {
        if (workspacePanelView === 'terminal') {
          setWorkspacePanelView(null);
          requestComposerFocus();
        } else {
          handleSelectTerminalPanel();
        }
      };
    } else {
      // Shell applications (notably tmux's Ctrl+B prefix) own all other keys.
      if (event.target instanceof Element && event.target.closest('.workspace-terminal-host')) {
        return;
      }
      if (event.ctrlKey === event.metaKey) return;
      const key = event.key.toLowerCase();
      if (!event.shiftKey && key === 'b') {
        action = handleSidebarToggle;
      } else if (!event.shiftKey && key === 'k') {
        action = handleOpenSidebarSearch;
      } else if (event.shiftKey && key === 'o') {
        action = handleNewChat;
      } else if (event.shiftKey && key === 'l') {
        action = () => {
          closeMobileSidebar();
          if (workspaceOverlayOpen) setWorkspacePanelView(null);
          requestComposerFocus();
        };
      } else if (!event.shiftKey && key === '/') {
        action = () => setInfoDialog('shortcuts');
      }
    }
    if (!action) return;
    event.preventDefault();
    event.stopPropagation();
    if (!event.repeat) action();
  });

  useEffect(() => {
    const handleKeyDown = (event: KeyboardEvent) => handleShortcut(event);
    // Capture the terminal toggle before the terminal sends it to the shell.
    window.addEventListener('keydown', handleKeyDown, true);
    return () => window.removeEventListener('keydown', handleKeyDown, true);
  }, []);

  const conversationSearchReturnFocusSelector = mobileLayout
    ? '[data-testid="sidebar-attached-toggle-mobile"]'
    : sidebarVisible
      ? '[data-testid="sidebar-search-toggle"]'
      : '[data-testid="sidebar-collapsed-search"]';
  const content = (
    <div className="relative h-full bg-transparent">
      {uiRequestDialog ? (
        <UIInputDialog
          mode={uiRequestDialog.mode}
          request={uiRequestDialog.request}
          submitting={uiRequest.submitting}
          onCancel={() => {
            void uiRequest.respond(uiRequestDialog, { status: 'dismissed' });
          }}
          onSubmit={(value) => {
            void uiRequest.respond(uiRequestDialog, {
              status: 'submitted',
              value,
            });
          }}
        />
      ) : null}

      {infoDialog === 'shortcuts' && !uiRequestDialog ? (
        <KeyboardShortcutsDialog onClose={() => setInfoDialog(null)} />
      ) : null}

      {infoDialog === 'web-plugins' && !uiRequestDialog ? (
        <WebPluginsDialog onClose={() => setInfoDialog(null)} />
      ) : null}

      {infoDialog === 'about' && !uiRequestDialog ? (
        <AboutKodeletDialog
          onClose={() => setInfoDialog(null)}
          runner={runners.find((runner) => runner.id === currentRunnerID)}
          terminalAuthorized={terminalAuthorized}
          toolInventoryTarget={runnerWorkspaceAvailable ? toolInventoryTarget : undefined}
          usage={conversation?.id === selectedConversationId ? conversation?.usage : undefined}
        />
      ) : null}

      {providerSettingsOpen &&
      !uiRequestDialog &&
      !newChatDialogOpen &&
      !sidebarSearchOpen &&
      !infoDialog ? (
        <ProviderSettingsDialog onClose={() => setProviderSettingsOpen(false)} />
      ) : null}

      {newChatDialogOpen && !uiRequestDialog && !providerSettingsOpen && !infoDialog ? (
        <NewChatContextDialog
          {...contextSettings.dialogProps}
          voice={
            realtime.enabled
              ? {
                  value: realtime.voice,
                  defaultVoice: realtime.defaultVoice,
                  options: realtime.voices,
                }
              : undefined
          }
          onCommit={handleCommitNewChatContext}
        />
      ) : null}

      {projectDialog && !uiRequestDialog ? (
        <ProjectDialogs
          defaultRunnerId={chatSettings.defaultRunnerId}
          onClose={() => setProjectDialog(null)}
          onPanelAdded={(panel) => {
            const shown = panel.project_id === currentProject?.id;
            if (shown) handleSelectPanel(panel.id);
            return shown;
          }}
          onSaved={refreshConversations}
          profiles={chatSettings.profiles || []}
          panels={panels}
          projects={projects}
          request={projectDialog}
          runners={runners}
        />
      ) : null}

      {sidebarSearchOpen &&
      !uiRequestDialog &&
      !newChatDialogOpen &&
      !providerSettingsOpen &&
      !infoDialog ? (
        <ConversationSearchDialog
          {...conversationSearch.dialogProps}
          cwdOptions={conversationCWDOptions}
          onSelectConversation={handleSelectSearchResult}
          returnFocusSelector={conversationSearchReturnFocusSelector}
        />
      ) : null}

      {dictation.busy && !higherPriorityDialogOpen ? (
        <DictationDialog {...dictation} onReturnFocus={restoreDictationFocus} />
      ) : null}

      {sidebarOverlayOpen && !modalOpen ? (
        <button
          aria-label="Hide sidebar overlay"
          className="absolute inset-0 z-40 bg-black/20 lg:hidden"
          onClick={handleSidebarToggle}
          type="button"
        />
      ) : null}

      <div
        aria-hidden={modalOpen || undefined}
        className={cn('h-full lg:flex', isResizingSidebar && 'select-none')}
        data-testid="chat-layout"
        inert={modalOpen || undefined}
      >
        {sidebarVisible ? (
          <section
            aria-hidden={workspaceOverlayOpen || undefined}
            aria-label="Conversations"
            {...(sidebarOverlayOpen ? { role: 'dialog', 'aria-modal': true } : {})}
            className="absolute inset-y-0 left-0 z-50 w-[min(85%,360px)] max-w-full shrink-0 lg:sticky lg:top-0 lg:relative lg:z-20 lg:h-full lg:w-[var(--sidebar-width)] lg:self-start"
            data-testid="chat-sidebar-shell"
            id="chat-sidebar"
            inert={workspaceOverlayOpen || undefined}
            ref={sidebarShellRef}
            tabIndex={sidebarOverlayOpen ? -1 : undefined}
            style={{ '--sidebar-width': `${sidebarWidth}px` } as React.CSSProperties}
          >
            <SidebarSlot
              activeConversationId={conversationId}
              authPrincipal={authPrincipal}
              conversations={conversations}
              loading={sidebarLoading}
              onDeleteConversation={handleDeleteConversation}
              onForkConversation={handleForkConversation}
              onNewChatFromConversation={handleStartFreshChat}
              onHide={handleSidebarToggle}
              onLoadOlderChats={loadOlderConversations}
              onLoadOlderProjectChats={(projectId) => void loadOlderProjectConversations(projectId)}
              onNewChat={handleNewChat}
              onNewChatWith={startNewChat}
              onOpenAbout={() => setInfoDialog('about')}
              onOpenShortcuts={() => setInfoDialog('shortcuts')}
              onOpenWebPlugins={() => setInfoDialog('web-plugins')}
              onOpenProviderSettings={() => setProviderSettingsOpen(true)}
              onProjectDialog={setProjectDialog}
              onSelectPanel={(id, item) => {
                if (!panels.some((panel) => panel.id === id)) return false;
                handleSelectPanel(id, item);
                return true;
              }}
              onSearch={handleOpenSidebarSearch}
              onSelectConversation={handleOpenConversation}
              projects={projects}
              runners={runners}
              searchActive={sidebarSearchOpen}
            />
            <hr
              aria-controls="chat-sidebar"
              aria-label="Resize sidebar"
              aria-orientation="vertical"
              aria-valuemax={MAX_SIDEBAR_WIDTH}
              aria-valuemin={MIN_SIDEBAR_WIDTH}
              aria-valuenow={sidebarWidth}
              aria-valuetext={`${sidebarWidth} pixels`}
              className="sidebar-resize-edge absolute bottom-0 right-0 top-0 z-10 m-0 hidden h-auto translate-x-1/2 cursor-col-resize border-0 lg:block"
              data-testid="chat-sidebar-resizer"
              onKeyDown={handleSidebarResizeKeyDown}
              onMouseDown={handleSidebarResizeStart}
              tabIndex={0}
            />
          </section>
        ) : null}

        {!sidebarVisible ? (
          <>
            <ChatSidebarCollapsedRail
              inert={workspaceOverlayOpen}
              onNewChat={handleNewChat}
              onNewProject={() => setProjectDialog({ kind: 'create' })}
              onOpen={handleSidebarToggle}
              onSearch={handleOpenSidebarSearch}
              searchActive={sidebarSearchOpen}
            />

            <button
              aria-label="Show panel"
              className="sidebar-toggle-button sidebar-toggle-button-mobile"
              data-testid="sidebar-attached-toggle-mobile"
              inert={workspaceOverlayOpen || undefined}
              onClick={handleSidebarToggle}
              type="button"
            >
              <PanelLeft aria-hidden="true" className="h-4 w-4" strokeWidth={1.9} />
            </button>
          </>
        ) : null}

        <main
          aria-hidden={workspaceOverlayOpen || sidebarOverlayOpen || undefined}
          className="chat-main-panel relative flex h-full min-w-0 flex-1 flex-col overflow-hidden"
          inert={workspaceOverlayOpen || sidebarOverlayOpen || undefined}
        >
          <TabsSlot
            activeId={tabKey}
            onClose={handleCloseTab}
            onConfigOpen={handleOpenTabConfig}
            onNew={handleNewChat}
            onNewChatFrom={handleStartFreshChat}
            onReorder={conversationTabs.reorder}
            onSelect={handleSelectTab}
            tabs={conversationTabItems}
          />
          <div
            className="chat-main-scroll min-h-0 flex-1 overflow-y-auto"
            data-testid="chat-transcript-scroll"
            {...transcriptScrollProps}
          >
            {conversationLoading ? (
              <div className="flex min-h-full items-center justify-center px-4 pb-12 pt-20 sm:px-6 lg:py-12">
                <div className="surface-panel rounded-2xl px-6 py-5 text-sm text-kodelet-dark/70">
                  Loading conversation…
                </div>
              </div>
            ) : conversationError ? (
              <div className="px-3 py-8 sm:px-4 md:px-8">
                <div className="surface-panel max-w-3xl rounded-3xl border-kodelet-orange/20 px-6 py-5 text-kodelet-dark">
                  <p className="eyebrow-label text-kodelet-orange">Load error</p>
                  <p className="mt-3 text-sm leading-7">{conversationError}</p>
                  <button
                    className="panel-action-button panel-action-button-reload mt-3"
                    onClick={() => window.location.reload()}
                    type="button"
                  >
                    <RotateCw aria-hidden="true" className="h-3.5 w-3.5" strokeWidth={1.9} />
                    Reload
                  </button>
                </div>
              </div>
            ) : (
              <>
                <ChatTranscript
                  conversationId={conversationId}
                  session={currentSession}
                  isStreaming={currentConversationIsStreaming}
                  messages={messages}
                />
                <ConversationStatistics
                  conversation={conversation}
                  conversationId={conversationId}
                  runner={currentRunner}
                  runnerId={currentRunnerID}
                  environmentProfile={currentEnvironmentProfile}
                />
                <PendingSteerList messages={pendingSteerMessages} />
                <PendingSteerList kind="commands" messages={pendingCommandMessages} />
              </>
            )}
          </div>

          <ExtensionWidgets placement="aboveComposer" widgets={extensionWidgets} />
          <ChatComposer
            {...attachmentProps}
            {...slashCommands.composerProps}
            addImageDisabled={!isRemoteConversation || steering}
            canStop={currentConversationIsStreaming}
            contextDisabled={currentConversationIsStreaming || steering}
            contextIsStatic={contextIsStatic}
            contextText={composerContextText}
            conversationId={conversationId}
            session={currentSession}
            onSessionChange={conversationId ? undefined : session.setDraftSession}
            usage={conversation?.usage}
            dictation={dictation}
            realtime={realtime}
            draft={draft}
            editorRef={composerRef}
            placeholder={composerPlaceholder}
            quickPick={composerQuickPick}
            savedReasoningEffort={composerSavedReasoningEffort}
            showStop={currentConversationIsStreaming}
            stopActionLabel="Stop"
            streamError={streamError?.message ?? null}
            workspaceNotice={workspaceExecutionMessage}
            submitActionLabel={submitActionLabel}
            submitDisabled={dictation.busy || steering || !canSubmit}
            textareaDisabled={steering || !isRemoteConversation}
            onContextOpen={openChatContext}
            onDraftChange={setDraft}
            onRunCommand={(name) => void handleSubmit(name)}
            onReload={
              streamError && streamError.errorCode !== 'persistent_deadline'
                ? () => window.location.reload()
                : undefined
            }
            onStop={handleStop}
            onSubmit={handleSubmit}
          />
          <ExtensionWidgets placement="belowComposer" widgets={extensionWidgets} />
        </main>

        {workspaceToolsAvailable ? (
          <ChatWorkspacePanel
            layout={layout}
            resize={workspaceResize}
            terminalAvailable={workspaceTerminalAvailable}
            gitDiffAvailable={workspaceGitDiffAvailable}
            browserAvailable={workspaceBrowserAvailable}
            workspaceTarget={terminalTarget}
            workspaceTargetKey={sessionTargetKey}
            browserTarget={browserTarget}
            browserTargetKey={sessionTargetKey}
            gitDiff={gitDiff}
            gitDiffError={gitDiffError}
            gitDiffLoading={gitDiffLoading}
            onToggle={handleToggleWorkspacePanel}
            onSelectTerminal={handleSelectTerminalPanel}
            onSelectGitDiff={handleSelectGitDiffPanel}
            onSelectBrowser={() => setWorkspacePanelView('browser')}
            pluginPanels={pluginPanels}
            pluginKey={pluginWorkspace?.key}
            onSelectPlugin={setWorkspacePanelView}
            onInsertText={(text) => {
              const editor = composerRef.current;
              if (
                !editor ||
                editor.disabled ||
                editor.readOnly ||
                modalOpen ||
                typeof text !== 'string'
              )
                return false;
              editor.setRangeText(text, editor.selectionStart, editor.selectionEnd, 'end');
              setDraft(editor.value);
              if (workspaceOverlayOpen) setWorkspacePanelView(null);
              requestComposerFocus();
              return true;
            }}
            panels={panels}
            project={currentProject}
            panelItem={panelItem}
            onSelectPanel={handleSelectPanel}
            onAddPanel={handleAddPanel}
            onPanelSettings={(panelId) => setProjectDialog({ kind: 'panel', panelId })}
            onRefreshGitDiff={() => {
              void fetchGitDiff();
            }}
          />
        ) : null}
      </div>
    </div>
  );
  return <WorkspaceContext.Provider value={pluginWorkspace}>{content}</WorkspaceContext.Provider>;
};

export default ChatPage;
