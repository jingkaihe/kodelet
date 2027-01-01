import {
  GitCompareArrows,
  Globe,
  type LucideIcon,
  PanelRight,
  Plus,
  SquareTerminal,
} from 'lucide-react';
import { type CSSProperties, lazy, Suspense } from 'react';
import type { useChatLayout, WorkspacePanelView } from '../../features/chat/useChatLayout';
import type { useWorkspaceResize } from '../../features/chat/useWorkspaceResize';
import { PluginPanelDock } from '../../plugins/PluginPanelDock';
import { type PluginView, type RegisteredPanel, workspaceIcons } from '../../plugins/workspace';
import type {
  BrowserTarget,
  GitDiffResponse,
  Project,
  ProjectPanel,
  WorkspaceTarget,
} from '../../types';
import { cn } from '../../utils';
import { panelIcon } from '../panels/panelIcons';

const GitDiffModal = lazy(() => import('../workspace/GitDiffModal'));
const TerminalModal = lazy(() => import('../workspace/TerminalModal'));
const BrowserPanel = lazy(() => import('../workspace/BrowserPanel'));
const ProjectPanelView = lazy(() => import('../panels/ProjectPanelView'));

/** Something the workspace panel can show, with a button in its rail. */
interface WorkspaceView {
  view: WorkspacePanelView;
  name: string;
  title: string;
  Icon: LucideIcon;
  onClick: () => void;
}

interface ChatWorkspacePanelProps {
  layout: Pick<
    ReturnType<typeof useChatLayout>,
    | 'workspaceOverlayOpen'
    | 'workspacePanelOpen'
    | 'workspacePanelView'
    | 'workspaceOverlayLayout'
    | 'workspaceToolsRef'
    | 'sidebarVisible'
    | 'sidebarOverlayOpen'
  >;
  resize: ReturnType<typeof useWorkspaceResize>;
  terminalAvailable: boolean;
  gitDiffAvailable: boolean;
  browserAvailable: boolean;
  workspaceTarget: WorkspaceTarget;
  workspaceTargetKey: string;
  browserTarget: BrowserTarget;
  browserTargetKey: string;
  gitDiff: GitDiffResponse | null;
  gitDiffError: string | null;
  gitDiffLoading: boolean;
  pluginPanels: RegisteredPanel[];
  pluginKey?: string;
  onSelectPlugin: (view: PluginView) => void;
  onInsertText: (text: string) => boolean;
  /** The panels of the chat's project, which work without its runner. */
  panels: ProjectPanel[];
  panelItem?: { panelId: string; item: string };
  project?: Project;
  onToggle: () => void;
  onSelectPanel: (id: string) => void;
  onPanelSettings: (id: string) => void;
  onAddPanel: () => void;
  onSelectTerminal: () => void;
  onSelectGitDiff: () => void;
  onSelectBrowser: () => void;
  onRefreshGitDiff: () => void;
}

const ChatWorkspacePanel = ({
  layout: {
    workspaceOverlayOpen,
    workspacePanelOpen,
    workspacePanelView,
    workspaceOverlayLayout,
    workspaceToolsRef,
    sidebarVisible,
    sidebarOverlayOpen,
  },
  resize: {
    workspaceSize,
    isResizingWorkspace,
    workspaceResizerRef,
    handleWorkspaceResizeStart,
    handleWorkspaceResizeKeyDown,
  },
  terminalAvailable,
  gitDiffAvailable,
  browserAvailable,
  workspaceTarget,
  workspaceTargetKey,
  browserTarget,
  browserTargetKey,
  gitDiff,
  gitDiffError,
  gitDiffLoading,
  pluginPanels,
  pluginKey,
  onSelectPlugin,
  onInsertText,
  panels,
  panelItem,
  project,
  onToggle,
  onSelectPanel,
  onPanelSettings,
  onAddPanel,
  onSelectTerminal,
  onSelectGitDiff,
  onSelectBrowser,
  onRefreshGitDiff,
}: ChatWorkspacePanelProps) => {
  const panel = panels.find(({ id }) => workspacePanelView === `panel:${id}`);
  const viewButton = ({ view, name, title, Icon, onClick }: WorkspaceView) => (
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
  const toolViews: (WorkspaceView & { available: boolean })[] = [
    {
      view: 'terminal',
      name: 'terminal',
      title: 'Terminal',
      Icon: SquareTerminal,
      available: terminalAvailable,
      onClick: onSelectTerminal,
    },
    {
      view: 'diff',
      name: 'changes',
      title: 'Changes',
      Icon: GitCompareArrows,
      available: gitDiffAvailable,
      onClick: onSelectGitDiff,
    },
    {
      view: 'browser',
      name: 'browser',
      title: 'Browser',
      Icon: Globe,
      available: browserAvailable,
      onClick: onSelectBrowser,
    },
  ];
  const panelViews = panels.map(
    ({ id, title, icon }): WorkspaceView => ({
      view: `panel:${id}`,
      name: title,
      title,
      Icon: panelIcon(icon),
      onClick: () => onSelectPanel(id),
    })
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
      {pluginPanels.map((plugin) => (
        <PluginPanelDock
          key={`${pluginKey}:${plugin.view}`}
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
                <TerminalModal key={workspaceTargetKey} open target={workspaceTarget} />
              ) : workspacePanelView === 'browser' ? (
                <BrowserPanel key={browserTargetKey} target={browserTarget} />
              ) : (
                <GitDiffModal
                  error={gitDiffError}
                  gitDiff={gitDiff}
                  loading={gitDiffLoading}
                  open
                  onRefresh={onRefreshGitDiff}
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
          onClick={onToggle}
          type="button"
        >
          <PanelRight aria-hidden="true" className="h-4 w-4" strokeWidth={1.9} />
        </button>
        {workspacePanelOpen || !workspaceOverlayLayout ? (
          <>
            {toolViews.filter(({ available }) => available).map(viewButton)}
            {pluginPanels.map(({ view, title, icon }) =>
              viewButton({
                view,
                name: title,
                title,
                Icon: workspaceIcons[icon],
                onClick: () => onSelectPlugin(view),
              })
            )}
            {project ? (
              <>
                <hr className="my-1 w-5 shrink-0 border-0 border-t border-[var(--sidebar-stroke-strong)]" />
                {panelViews.map(viewButton)}
                <button
                  aria-label="Add a panel"
                  className="sidebar-toggle-button"
                  onClick={onAddPanel}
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
