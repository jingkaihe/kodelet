import {
  GitCompareArrows,
  Globe,
  type LucideIcon,
  PanelRight,
  Plus,
  SquareTerminal,
} from 'lucide-react';
import { type CSSProperties, lazy, Suspense } from 'react';
import type { WorkspacePanelView } from '../../features/chat/useChatLayout';
import type { ChatWorkspace, useWorkspacePanels } from '../../features/chat/useChatWorkspace';
import { PluginPanelDock } from '../../plugins/PluginPanelDock';
import { workspaceIcons } from '../../plugins/workspace';
import { cn } from '../../utils';
import { panelIcon } from '../panels/panelIcons';

const GitDiffModal = lazy(() => import('../workspace/GitDiffModal'));
const TerminalModal = lazy(() => import('../workspace/TerminalModal'));
const BrowserPanel = lazy(() => import('../workspace/BrowserPanel'));
const ProjectPanelView = lazy(() => import('../panels/ProjectPanelView'));

const toolViews = {
  terminal: { name: 'terminal', title: 'Terminal', Icon: SquareTerminal },
  diff: { name: 'changes', title: 'Changes', Icon: GitCompareArrows },
  browser: { name: 'browser', title: 'Browser', Icon: Globe },
};

interface ChatWorkspacePanelProps {
  workspace: ChatWorkspace;
  state: ReturnType<typeof useWorkspacePanels>;
  onInsertText: (text: string) => boolean;
  onPanelSettings: (id: string) => void;
}

const ChatWorkspacePanel = ({
  workspace,
  state,
  onInsertText,
  onPanelSettings,
}: ChatWorkspacePanelProps) => {
  const {
    tools,
    terminalTarget,
    browserTarget,
    sessionTargetKey,
    pluginWorkspace,
    panels,
    currentProject: project,
  } = workspace;
  const {
    gitDiff,
    gitDiffError,
    gitDiffLoading,
    fetchGitDiff,
    panelItem,
    handleSelectView,
    handleSelectPanel,
    handleAddPanel,
    handleToggleWorkspacePanel,
  } = state;
  const {
    workspaceOverlayOpen,
    workspacePanelOpen,
    workspacePanelView,
    workspaceOverlayLayout,
    workspaceToolsRef,
    sidebarVisible,
    sidebarOverlayOpen,
  } = state.layout;
  const {
    workspaceSize,
    isResizingWorkspace,
    workspaceResizerRef,
    handleWorkspaceResizeStart,
    handleWorkspaceResizeKeyDown,
  } = state.workspaceResize;
  const panel = panels.find(({ id }) => workspacePanelView === `panel:${id}`);
  const viewButton = (
    view: WorkspacePanelView,
    { title, Icon, name = title }: { title: string; Icon: LucideIcon; name?: string },
    onClick = () => handleSelectView(view)
  ) => (
    <button
      aria-controls="workspace-tools"
      aria-label={`Show ${name}`}
      aria-pressed={workspacePanelView === view}
      className={cn('sidebar-toggle-button', workspacePanelView === view && 'is-active')}
      data-testid={`workspace-tools-${view}-tab`}
      key={view}
      onClick={onClick}
      title={title}
      type="button"
    >
      <Icon aria-hidden="true" className="h-4 w-4" strokeWidth={1.9} />
    </button>
  );

  return (
    <aside
      aria-label="Workspace tools"
      {...(workspaceOverlayOpen ? { role: 'dialog', 'aria-modal': true } : {})}
      className={cn(
        'workspace-tools-shell',
        workspacePanelOpen && 'is-open',
        sidebarVisible && 'is-obscured'
      )}
      data-testid="workspace-tools-shell"
      id="workspace-tools"
      inert={sidebarOverlayOpen || undefined}
      ref={workspaceToolsRef}
      style={
        workspacePanelOpen && !workspaceOverlayLayout && workspaceSize.width > 0
          ? ({ '--workspace-width': `${workspaceSize.width}px` } as CSSProperties)
          : undefined
      }
      tabIndex={workspaceOverlayOpen ? -1 : undefined}
    >
      {workspacePanelOpen && !workspaceOverlayLayout ? (
        <hr
          aria-controls="workspace-tools"
          aria-label="Resize workspace panel"
          aria-orientation="vertical"
          aria-valuemax={workspaceSize.max}
          aria-valuemin={workspaceSize.min}
          aria-valuenow={workspaceSize.width}
          aria-valuetext={`${workspaceSize.width} pixels`}
          className="workspace-tools-resizer"
          data-testid="workspace-tools-resizer"
          onKeyDown={handleWorkspaceResizeKeyDown}
          onPointerDown={handleWorkspaceResizeStart}
          ref={workspaceResizerRef}
          tabIndex={0}
        />
      ) : null}
      {isResizingWorkspace && !workspaceOverlayLayout ? (
        <div aria-hidden="true" className="workspace-resize-shield" />
      ) : null}
      {pluginWorkspace?.panels.map((plugin) => (
        <PluginPanelDock
          key={`${pluginWorkspace.key}:${plugin.view}`}
          panel={plugin}
          visible={workspacePanelView === plugin.view}
          insertText={onInsertText}
        />
      ))}
      {workspacePanelOpen && !workspacePanelView?.startsWith('plugin:') ? (
        <div
          className={cn(
            'workspace-tools-dock',
            workspacePanelView === 'terminal' && 'is-terminal',
            panel && 'is-project-panel'
          )}
          data-testid="workspace-tools-dock"
        >
          <div className="workspace-tools-content">
            <Suspense
              fallback={
                <output className="workspace-modal-placeholder">Loading workspace tool…</output>
              }
            >
              {panel && project ? (
                <ProjectPanelView
                  item={panelItem?.panelId === panel.id ? panelItem.item : undefined}
                  key={panel.id}
                  onSettings={() => onPanelSettings(panel.id)}
                  panel={panel}
                  project={project}
                />
              ) : workspacePanelView === 'terminal' ? (
                <TerminalModal key={sessionTargetKey} open target={terminalTarget} />
              ) : workspacePanelView === 'browser' ? (
                <BrowserPanel key={sessionTargetKey} target={browserTarget} />
              ) : (
                <GitDiffModal
                  error={gitDiffError}
                  gitDiff={gitDiff}
                  loading={gitDiffLoading}
                  open
                  onRefresh={fetchGitDiff}
                />
              )}
            </Suspense>
          </div>
        </div>
      ) : null}

      <div className="workspace-tools-rail" data-testid="workspace-tools-rail">
        <button
          aria-label={workspacePanelOpen ? 'Hide workspace panel' : 'Show workspace panel'}
          aria-pressed={workspacePanelOpen}
          className="sidebar-toggle-button workspace-tools-toggle"
          data-testid="workspace-tools-toggle"
          onClick={handleToggleWorkspacePanel}
          type="button"
        >
          <PanelRight aria-hidden="true" className="h-4 w-4" strokeWidth={1.9} />
        </button>
        {workspacePanelOpen || !workspaceOverlayLayout ? (
          <>
            {tools.map((view) => viewButton(view, toolViews[view]))}
            {pluginWorkspace?.panels.map(({ view, title, icon }) =>
              viewButton(view, { title, Icon: workspaceIcons[icon] })
            )}
            {project ? (
              <>
                <hr className="my-1 w-5 shrink-0 border-0 border-t border-[var(--sidebar-stroke-strong)]" />
                {panels.map(({ id, title, icon }) =>
                  viewButton(`panel:${id}`, { title, Icon: panelIcon(icon) }, () =>
                    handleSelectPanel(id)
                  )
                )}
                <button
                  aria-label="Add a panel"
                  className="sidebar-toggle-button"
                  onClick={handleAddPanel}
                  title="Add a panel"
                  type="button"
                >
                  <Plus aria-hidden="true" className="h-4 w-4" strokeWidth={1.9} />
                </button>
              </>
            ) : null}
          </>
        ) : null}
      </div>
    </aside>
  );
};

export default ChatWorkspacePanel;
