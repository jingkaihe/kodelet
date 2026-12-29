import {
  ChevronDown,
  ChevronRight,
  CornerDownRight,
  Ellipsis,
  Folder,
  FolderPlus,
  Info,
  Keyboard,
  Layers,
  LogOut,
  PanelLeft,
  Plus,
  Puzzle,
  Search,
  Settings,
  Settings2,
  SquarePen,
  X,
} from 'lucide-react';
import React from 'react';
import type { ChatContextSeed } from '../../features/chat/useChatSettings';
import { trapTabFocus } from '../../features/chat/useDialogFocus';
import type { AuthPrincipal, Conversation, Project, Runner } from '../../types';
import { cn, getConversationTimestamp, runnerName, truncateText } from '../../utils';
import KodeletBrand from '../KodeletBrand';
import Spinner from '../Spinner';
import ThemePicker from '../ThemePicker';
import type { ProjectDialogRequest } from './ProjectDialogs';
import { type ProjectSectionsProps, ProjectSidebarSections } from './ProjectSidebarSections';

const DEFAULT_VISIBLE_CONVERSATIONS_PER_GROUP = 10;
const VISIBLE_CONVERSATIONS_STEP = 10;
const NEW_CHAT_SHORTCUT = globalThis.navigator?.platform?.startsWith('Mac')
  ? '⇧⌘O'
  : 'Ctrl+Shift+O';

interface ChatSidebarProps {
  authPrincipal?: AuthPrincipal | null;
  conversations: Conversation[];
  projects: Project[];
  runners: Runner[];
  activeConversationId: string | null;
  loading: boolean;
  disabled?: boolean;
  onHide?: () => void;
  onNewChat: () => void;
  onOpenAbout?: () => void;
  onOpenProviderSettings?: () => void;
  onOpenShortcuts?: () => void;
  onOpenWebPlugins?: () => void;
  onSearch: () => void;
  onSelectConversation: (conversationId: string) => void;
  onForkConversation: (conversationId: string) => void;
  /** Starts a new chat with the conversation's workspace and model settings. */
  onNewChatFromConversation?: (conversationId: string) => void;
  onDeleteConversation: (conversationId: string) => void;
  onNewChatWith: (seed: ChatContextSeed) => void;
  onProjectDialog: (request: ProjectDialogRequest) => void;
  onSelectPanel?: ProjectSectionsProps['onSelectPanel'];
  /** Present while there are older chats outside the sidebar's current window. */
  onLoadOlderChats?: () => void;
  /** Lists a project's chats that are too old for the recent list. */
  onLoadOlderProjectChats: (projectId: string) => void;
  searchActive?: boolean;
}

interface ChatSidebarCollapsedRailProps {
  disabled?: boolean;
  inert?: boolean;
  searchActive?: boolean;
  onNewChat: () => void;
  onNewProject: () => void;
  onOpen: () => void;
  onSearch: () => void;
}

interface ConversationSearchDialogProps {
  conversations: Conversation[];
  cwdFilter: string;
  cwdOptions: string[];
  error?: string | null;
  hasMore?: boolean;
  loading: boolean;
  loadingMore?: boolean;
  returnFocusSelector?: string;
  searchPending?: number;
  searchTerm: string;
  total?: number;
  onClose: () => void;
  onCwdFilterChange: (cwd: string) => void;
  onLoadMore?: () => void;
  onSearchTermChange: (searchTerm: string) => void;
  onSelectConversation: (conversationId: string) => void;
}

export const ChatSidebarCollapsedRail: React.FC<ChatSidebarCollapsedRailProps> = ({
  disabled = false,
  inert = false,
  searchActive = false,
  onNewChat,
  onNewProject,
  onOpen,
  onSearch,
}) => (
  <div
    className="sidebar-collapsed-rail hidden lg:sticky lg:top-0 lg:flex lg:h-full lg:self-start"
    data-testid="sidebar-collapsed-rail"
    inert={inert || undefined}
  >
    <div className="sidebar-collapsed-actions">
      <button
        aria-label="Show panel"
        className="sidebar-toggle-button"
        data-testid="sidebar-attached-toggle"
        onClick={onOpen}
        type="button"
      >
        <PanelLeft aria-hidden="true" className="h-4 w-4" strokeWidth={1.9} />
      </button>
      <button
        aria-controls="conversation-search-dialog"
        aria-expanded={searchActive}
        aria-haspopup="dialog"
        aria-label="Open conversation search"
        className={cn(
          'sidebar-toggle-button sidebar-collapsed-action',
          searchActive && 'is-active'
        )}
        data-testid="sidebar-collapsed-search"
        onClick={onSearch}
        title="Search conversations"
        type="button"
      >
        <Search aria-hidden="true" className="h-4 w-4" strokeWidth={1.9} />
      </button>
      <button
        aria-keyshortcuts="Control+Shift+O Meta+Shift+O"
        aria-label="New chat"
        className="sidebar-toggle-button sidebar-collapsed-action"
        data-testid="sidebar-collapsed-new-chat"
        disabled={disabled}
        onClick={onNewChat}
        title="New chat"
        type="button"
      >
        <SquarePen aria-hidden="true" className="h-4 w-4" strokeWidth={1.75} />
      </button>
      <button
        aria-label="New project"
        className="sidebar-toggle-button sidebar-collapsed-action"
        disabled={disabled}
        onClick={onNewProject}
        title="New project"
        type="button"
      >
        <FolderPlus aria-hidden="true" className="h-4 w-4" strokeWidth={1.75} />
      </button>
      <ThemePicker />
    </div>
  </div>
);

const getAccountPresentation = (principal: AuthPrincipal) => {
  const emailName = principal.email?.split('@', 1)[0]?.replace(/[._-]+/g, ' ');
  const fullName = principal.name?.trim() || emailName?.trim() || 'Account';
  const nameParts = fullName.split(/\s+/).filter(Boolean);
  const firstName = nameParts[0] || 'Account';
  const lastName = nameParts.length > 1 ? nameParts[nameParts.length - 1] : '';

  return {
    fullName,
    initials: `${firstName[0] || 'A'}${lastName[0] || ''}`.toUpperCase(),
    shortName: lastName ? `${firstName[0]?.toUpperCase()} ${lastName}` : firstName,
  };
};

const isOIDCPrincipal = (principal: AuthPrincipal | null | undefined): principal is AuthPrincipal =>
  Boolean(principal?.issuer?.trim() && principal.subject?.trim());

export const previewConversation = (conversation: Conversation): string => {
  return (
    conversation.summary ||
    conversation.preview ||
    conversation.firstMessage ||
    'Untitled conversation'
  );
};

const formatCwdGroupLabel = (cwd?: string): string => cwd?.trim() || 'No directory';

export const ConversationSearchDialog: React.FC<ConversationSearchDialogProps> = ({
  conversations,
  cwdFilter,
  cwdOptions,
  error = null,
  hasMore = false,
  loading,
  loadingMore = false,
  returnFocusSelector,
  searchPending = 0,
  searchTerm,
  total,
  onClose,
  onCwdFilterChange,
  onLoadMore,
  onSearchTermChange,
  onSelectConversation,
}) => {
  const dialogRef = React.useRef<HTMLDivElement | null>(null);
  const inputRef = React.useRef<HTMLInputElement | null>(null);
  const closeOnEscape = React.useEffectEvent(onClose);
  const restoreFocus = React.useEffectEvent((previousFocus: HTMLElement | null) => {
    if (document.querySelector("[aria-modal='true']")) return;
    const target = returnFocusSelector
      ? document.querySelector<HTMLElement>(returnFocusSelector)
      : null;
    const fallback = previousFocus?.isConnected ? previousFocus : null;
    (
      target ??
      fallback ??
      document.querySelector<HTMLElement>(
        "[data-testid='sidebar-search-toggle'], [data-testid='sidebar-collapsed-search'], [data-testid='sidebar-attached-toggle-mobile']"
      )
    )?.focus();
  });

  React.useEffect(() => {
    const previousFocus =
      document.activeElement instanceof HTMLElement && document.activeElement !== document.body
        ? document.activeElement
        : null;
    const focusInput = window.setTimeout(() => inputRef.current?.focus(), 0);
    const handleKeyDown = (event: KeyboardEvent) => {
      const dialog = dialogRef.current;
      if (!dialog) return;
      if (event.key === 'Escape') {
        event.preventDefault();
        event.stopPropagation();
        closeOnEscape();
      } else if (event.key === 'Tab') {
        trapTabFocus(event, dialog, { recoverOutside: true });
      }
    };

    window.addEventListener('keydown', handleKeyDown, true);
    return () => {
      window.clearTimeout(focusInput);
      window.removeEventListener('keydown', handleKeyDown, true);
      window.setTimeout(() => restoreFocus(previousFocus), 0);
    };
  }, []);

  const trimmedSearchTerm = searchTerm.trim();
  const trimmedCwdFilter = cwdFilter.trim();
  const hasActiveFilters = Boolean(trimmedSearchTerm || trimmedCwdFilter);
  const resultsLabel = hasActiveFilters ? 'Search results' : 'Recent conversations';
  const resultTotal = Math.max(total ?? conversations.length, conversations.length);
  const initialLoading = loading && conversations.length === 0;
  const resultCountLabel = initialLoading
    ? '…'
    : error && conversations.length === 0
      ? '—'
      : resultTotal > conversations.length
        ? `${conversations.length} of ${resultTotal}`
        : String(resultTotal);
  const searchPendingText =
    trimmedSearchTerm && searchPending > 0 && !loading && !error
      ? `Still indexing ${searchPending} saved ${searchPending === 1 ? 'conversation' : 'conversations'}, so some matches may be missing.`
      : '';
  const emptyStateText = trimmedSearchTerm
    ? 'No conversations match your search.'
    : trimmedCwdFilter
      ? 'No conversations in this workspace.'
      : 'No saved conversations yet.';

  return (
    // biome-ignore lint/a11y/noStaticElementInteractions: Clicking only the backdrop dismisses the dialog; the close button and Escape provide keyboard dismissal.
    <div
      className="new-chat-dialog-backdrop conversation-search-backdrop"
      onMouseDown={(event) => {
        if (event.target === event.currentTarget) {
          onClose();
        }
      }}
    >
      <div
        aria-labelledby="conversation-search-title"
        aria-modal="true"
        className="conversation-search-dialog"
        data-testid="conversation-search-dialog"
        id="conversation-search-dialog"
        ref={dialogRef}
        role="dialog"
        tabIndex={-1}
      >
        <header className="conversation-search-header">
          <div>
            <h2 className="conversation-search-title" id="conversation-search-title">
              Search conversations
            </h2>
            <p className="conversation-search-copy">
              Find a conversation by title, message, tool input, ID, or workspace.
            </p>
          </div>
          <button
            aria-label="Close conversation search"
            className="new-chat-context-close"
            onClick={onClose}
            type="button"
          >
            <X aria-hidden="true" className="h-4 w-4" strokeWidth={1.8} />
          </button>
        </header>

        <div className="conversation-search-body">
          <div className="conversation-search-controls">
            <div className="conversation-search-input-shell">
              <Search
                aria-hidden="true"
                className="conversation-search-input-icon"
                strokeWidth={1.8}
              />
              <input
                aria-label="Search conversations"
                autoCapitalize="off"
                autoComplete="off"
                autoCorrect="off"
                className="conversation-search-input"
                onChange={(event) => onSearchTermChange(event.target.value)}
                placeholder="Search conversations"
                ref={inputRef}
                spellCheck={false}
                type="search"
                value={searchTerm}
              />
              {searchTerm ? (
                <button
                  aria-label="Clear conversation search"
                  className="conversation-search-clear"
                  onClick={() => {
                    onSearchTermChange('');
                    inputRef.current?.focus();
                  }}
                  type="button"
                >
                  <X aria-hidden="true" className="h-3.5 w-3.5" strokeWidth={2} />
                </button>
              ) : null}
            </div>

            <div className="conversation-search-workspace-shell">
              <select
                aria-label="Search workspace"
                className="conversation-search-workspace"
                onChange={(event) => onCwdFilterChange(event.target.value)}
                value={cwdFilter}
              >
                <option value="">All workspaces</option>
                {cwdOptions.map((cwd) => (
                  <option key={cwd} value={cwd}>
                    {cwd}
                  </option>
                ))}
              </select>
              <ChevronDown
                aria-hidden="true"
                className="conversation-search-workspace-chevron"
                strokeWidth={1.8}
              />
            </div>
          </div>

          <div aria-busy={loading || loadingMore} className="conversation-search-results">
            <div aria-live="polite" className="conversation-search-results-header">
              <span>{resultsLabel}</span>
              <span>{resultCountLabel}</span>
            </div>

            {searchPendingText ? (
              <output className="conversation-search-note">{searchPendingText}</output>
            ) : null}

            {initialLoading ? <div className="conversation-search-empty">Searching…</div> : null}

            {!loading && error ? (
              <div className="conversation-search-empty" role="alert">
                {error}
              </div>
            ) : null}

            {!loading && !error && conversations.length === 0 ? (
              <div className="conversation-search-empty">{emptyStateText}</div>
            ) : null}

            {!loading &&
              conversations.map((conversation) => {
                const preview = previewConversation(conversation);
                return (
                  <button
                    className="conversation-search-result"
                    key={conversation.id}
                    onClick={() => onSelectConversation(conversation.id)}
                    type="button"
                  >
                    <span className="conversation-search-result-copy">
                      <span className="conversation-search-result-title">
                        {truncateText(preview, 100)}
                      </span>
                      <span className="conversation-search-result-path">
                        {formatCwdGroupLabel(conversation.cwd)} · {conversation.id}
                      </span>
                    </span>
                    <ChevronRight
                      aria-hidden="true"
                      className="conversation-search-result-chevron"
                      strokeWidth={1.8}
                    />
                  </button>
                );
              })}

            {!loading && conversations.length > 0 && hasMore && onLoadMore ? (
              <button
                className="conversation-search-load-more"
                disabled={loadingMore}
                onClick={onLoadMore}
                type="button"
              >
                {loadingMore ? 'Loading more…' : 'Load more'}
              </button>
            ) : null}
          </div>
        </div>
      </div>
    </div>
  );
};

interface ConversationTreeNode {
  conversation: Conversation;
  parentId: string;
  parent?: ConversationTreeNode;
  children: ConversationTreeNode[];
  latestActivity: number;
  order: number;
}

type SidebarConversation = Conversation & {
  depth: number;
  parentId: string;
};

interface ConversationGroup {
  key: string;
  project?: Project;
  folder?: { runnerId?: string; cwd: string };
  title: string;
  path?: string;
  conversations: SidebarConversation[];
  latestActivity: number;
}

const conversationRunnerId = (conversation: Conversation): string => {
  const saved = conversation.metadata?.runner_id;
  return (typeof saved === 'string' ? saved : conversation.runnerId)?.trim() || '';
};

const folderName = (path: string): string =>
  path
    .split(/[\\/]+/)
    .filter(Boolean)
    .pop() || path;

const byLatestActivity = (left: ConversationGroup, right: ConversationGroup) =>
  right.latestActivity - left.latestActivity;

/** Groups conversations by project, then the others by runner and folder. */
export const groupConversations = (
  conversations: Conversation[],
  projects: Project[] = [],
  runners: Runner[] = []
): ConversationGroup[] => {
  const nodes = new Map<string, ConversationTreeNode>();
  for (const conversation of conversations) {
    if (nodes.has(conversation.id)) continue;
    const parent =
      conversation.metadata?.parent_conversation_id ?? conversation.parentConversationId;
    nodes.set(conversation.id, {
      conversation,
      parentId: typeof parent === 'string' ? parent.trim() : '',
      children: [],
      latestActivity: getConversationTimestamp(conversation),
      order: nodes.size,
    });
  }
  for (const node of nodes.values()) {
    const parent = nodes.get(node.parentId);
    if (parent !== node) node.parent = parent;
  }
  // Break one edge in each malformed cycle. Every conversation stays reachable,
  // and each parent chain is examined only once.
  const visited = new Set<ConversationTreeNode>();
  for (const node of nodes.values()) {
    const path = new Set<ConversationTreeNode>();
    let current: ConversationTreeNode | undefined = node;
    while (current && !visited.has(current)) {
      if (path.has(current)) {
        current.parent = undefined;
        break;
      }
      path.add(current);
      current = current.parent;
    }
    for (const entry of path) visited.add(entry);
  }
  const roots: ConversationTreeNode[] = [];
  for (const node of nodes.values()) {
    if (node.parent) node.parent.children.push(node);
    else roots.push(node);
  }
  // The caller supplies the recency order. A tree takes its earliest member's
  // position, preserving that order for unrelated conversations and ties.
  const byActivity = (left: ConversationTreeNode, right: ConversationTreeNode) =>
    left.order - right.order;
  const traversal = [...roots];
  for (let index = 0; index < traversal.length; index++) {
    traversal.push(...traversal[index].children);
  }
  for (let index = traversal.length - 1; index >= 0; index--) {
    const node = traversal[index];
    if (node.parent) {
      node.parent.latestActivity = Math.max(node.parent.latestActivity, node.latestActivity);
      node.parent.order = Math.min(node.parent.order, node.order);
    }
    node.children.sort(byActivity);
  }
  roots.sort(byActivity);

  const runnerNames = new Map(runners.map((runner) => [runner.id, runnerName(runner)]));
  // One runner needs no name; with several, a path alone does not say where it is.
  const pathLabel = (runnerId = '', path = ''): string | undefined => {
    const name = runners.length > 1 ? runnerNames.get(runnerId) : undefined;
    return [name, path].filter(Boolean).join(' · ') || undefined;
  };
  const projectGroups = new Map<string, ConversationGroup>(
    projects.map((project) => [
      project.id,
      {
        key: `project:${project.id}`,
        project,
        title: project.name,
        path: pathLabel(project.runnerId, project.cwd),
        conversations: [],
        latestActivity: 0,
      },
    ])
  );
  const folderGroups = new Map<string, ConversationGroup>();

  for (const root of roots) {
    let group = projectGroups.get(root.conversation.projectId ?? '');
    if (!group) {
      const cwd = root.conversation.cwd?.trim() || '';
      const runnerId = conversationRunnerId(root.conversation);
      const key = `folder:${JSON.stringify([runnerId, cwd])}`;
      group = folderGroups.get(key) ?? {
        key,
        folder: cwd ? { runnerId: runnerId || undefined, cwd } : undefined,
        title: cwd ? folderName(cwd) : formatCwdGroupLabel(),
        path: pathLabel(runnerId, cwd),
        conversations: [],
        latestActivity: 0,
      };
      folderGroups.set(key, group);
    }
    group.latestActivity = Math.max(group.latestActivity, root.latestActivity);

    const stack = [{ node: root, depth: 0 }];
    while (stack.length) {
      const { node, depth } = stack[stack.length - 1];
      stack.pop();
      group.conversations.push({
        ...node.conversation,
        depth,
        parentId: node.parentId,
      });
      for (let index = node.children.length - 1; index >= 0; index--) {
        stack.push({ node: node.children[index], depth: depth + 1 });
      }
    }
  }

  // Sorting is stable, so projects without chats keep the server's name order.
  return [
    ...Array.from(projectGroups.values()).sort(byLatestActivity),
    ...Array.from(folderGroups.values()).sort(byLatestActivity),
  ];
};

// Extend a row limit to the end of its tree so Show more never splits a family.
const visibleConversationCount = (group: ConversationGroup, requested: number): number => {
  let count = Math.min(requested, group.conversations.length);
  while (count < group.conversations.length && group.conversations[count].depth > 0) count++;
  return count;
};

const minimumConversationCount = (group: ConversationGroup, activeId: string | null): number =>
  visibleConversationCount(
    group,
    Math.max(
      DEFAULT_VISIBLE_CONVERSATIONS_PER_GROUP,
      group.conversations.findIndex((conversation) => conversation.id === activeId) + 1
    )
  );

const isGroupExpandedByDefault = (
  group: ConversationGroup,
  defaultGroupKey: string | undefined,
  activeConversationId: string | null
): boolean =>
  group.key === defaultGroupKey ||
  group.conversations.some((conversation) => conversation.id === activeConversationId);

interface SidebarMenuItem {
  label: string;
  danger?: boolean;
  disabled?: boolean;
  onSelect: () => void;
}

// A stable ref reveals selections made via tabs and search, not on every poll.
const revealSelection = (button: HTMLButtonElement | null) => {
  button?.scrollIntoView?.({ block: 'nearest' });
};

const navigateMenu = (event: React.KeyboardEvent<HTMLDivElement>) => {
  const items = Array.from(
    event.currentTarget.querySelectorAll<HTMLElement>('[role="menuitem"]:not(:disabled)')
  );
  const index = items.indexOf(document.activeElement as HTMLElement);
  let next: number;
  switch (event.key) {
    case 'ArrowDown':
      next = (index + 1) % items.length;
      break;
    case 'ArrowUp':
      next = (index + items.length - 1) % items.length;
      break;
    case 'Home':
      next = 0;
      break;
    case 'End':
      next = items.length - 1;
      break;
    default:
      return;
  }
  event.preventDefault();
  items[next]?.focus();
};

const ChatSidebar: React.FC<ChatSidebarProps> = ({
  authPrincipal,
  conversations,
  projects,
  runners,
  activeConversationId,
  loading,
  disabled = false,
  onHide,
  onNewChat,
  onOpenAbout,
  onOpenProviderSettings,
  onOpenShortcuts,
  onOpenWebPlugins,
  onSearch,
  onSelectConversation,
  onForkConversation,
  onNewChatFromConversation,
  onDeleteConversation,
  onNewChatWith,
  onProjectDialog,
  onSelectPanel,
  onLoadOlderChats,
  onLoadOlderProjectChats,
  searchActive = false,
}) => {
  // The key of the conversation or group whose menu is open.
  const [openMenu, setOpenMenu] = React.useState<string | null>(null);
  const [accountMenuOpen, setAccountMenuOpen] = React.useState(false);
  const [expandedGroups, setExpandedGroups] = React.useState<Record<string, boolean>>({});
  const [visibleGroupCounts, setVisibleGroupCounts] = React.useState<Record<string, number>>({});
  const menuRef = React.useRef<HTMLDivElement | null>(null);
  const accountMenuRef = React.useRef<HTMLDivElement | null>(null);

  React.useLayoutEffect(() => {
    if (!openMenu && !accountMenuOpen) return;
    const row = openMenu ? menuRef.current : accountMenuRef.current;
    const menu = row?.querySelector<HTMLElement>('[role="menu"]');
    if (!row || !menu) return;

    // The list clips overflow. Open towards the roomier side near its bottom edge.
    const list = row.closest('.conversation-list');
    if (list) {
      const bounds = list.getBoundingClientRect();
      const anchor = row.getBoundingClientRect();
      const above = anchor.top - bounds.top;
      const below = bounds.bottom - anchor.bottom;
      const opensAbove = below < menu.offsetHeight && above > below;
      menu.classList.toggle('opens-above', opensAbove);
      menu.style.maxHeight = `${opensAbove ? above : below}px`;
    }
    menu
      .querySelector<HTMLElement>('[role="menuitem"]:not(:disabled)')
      ?.focus({ preventScroll: true });
  }, [accountMenuOpen, openMenu]);

  React.useEffect(() => {
    if (!openMenu && !accountMenuOpen) return;

    const dismissOutside = (event: Event) => {
      if (openMenu && !menuRef.current?.contains(event.target as Node)) {
        setOpenMenu(null);
      }
      if (accountMenuOpen && !accountMenuRef.current?.contains(event.target as Node)) {
        setAccountMenuOpen(false);
      }
    };
    const handleEscape = (event: KeyboardEvent) => {
      if (event.key === 'Escape') {
        const row = openMenu ? menuRef.current : accountMenuRef.current;
        row?.querySelector<HTMLElement>('[aria-haspopup="menu"]')?.focus();
        setOpenMenu(null);
        setAccountMenuOpen(false);
      }
    };

    document.addEventListener('pointerdown', dismissOutside);
    document.addEventListener('focusin', dismissOutside);
    document.addEventListener('keydown', handleEscape);

    return () => {
      document.removeEventListener('pointerdown', dismissOutside);
      document.removeEventListener('focusin', dismissOutside);
      document.removeEventListener('keydown', handleEscape);
    };
  }, [openMenu, accountMenuOpen]);

  const groupedConversations = React.useMemo(
    () => groupConversations(conversations, projects, runners),
    [conversations, projects, runners]
  );
  const projectGroups = groupedConversations.filter((group) => group.project);
  const folderGroups = groupedConversations.filter((group) => !group.project);
  // Only repeat paths inline when the folder names alone are ambiguous.
  const folderCounts = new Map<string, number>();
  for (const group of folderGroups) {
    folderCounts.set(group.title, (folderCounts.get(group.title) ?? 0) + 1);
  }
  // The most recently used group starts open.
  const defaultGroupKey = [...groupedConversations].sort(byLatestActivity)[0]?.key;

  React.useEffect(() => {
    setExpandedGroups((currentState) => {
      const nextState: Record<string, boolean> = {};

      groupedConversations.forEach((group) => {
        const containsActiveConversation = group.conversations.some(
          (conversation) => conversation.id === activeConversationId
        );
        nextState[group.key] = containsActiveConversation
          ? true
          : (currentState[group.key] ??
            isGroupExpandedByDefault(group, defaultGroupKey, activeConversationId));
      });

      return nextState;
    });
  }, [activeConversationId, groupedConversations, defaultGroupKey]);

  React.useEffect(() => {
    setVisibleGroupCounts((currentState) => {
      const nextState: Record<string, number> = {};

      groupedConversations.forEach((group) => {
        const minimumVisibleCount = minimumConversationCount(group, activeConversationId);

        nextState[group.key] = visibleConversationCount(
          group,
          Math.max(currentState[group.key] ?? minimumVisibleCount, minimumVisibleCount)
        );
      });

      return nextState;
    });
  }, [activeConversationId, groupedConversations]);
  const showLoadingState = loading && conversations.length === 0;
  const account = isOIDCPrincipal(authPrincipal) ? getAccountPresentation(authPrincipal) : null;
  const isAdmin = Boolean(authPrincipal?.roles.includes('admin'));
  const canManageProviders = Boolean(account && onOpenProviderSettings && isAdmin);
  const infoActions = [
    {
      label: 'Web plugins',
      Icon: Puzzle,
      onOpen: isAdmin ? onOpenWebPlugins : undefined,
      id: 'web-plugins',
    },
    {
      label: 'Keyboard shortcuts',
      Icon: Keyboard,
      onOpen: onOpenShortcuts,
      id: 'keyboard-shortcuts',
    },
    { label: 'About Kodelet', Icon: Info, onOpen: onOpenAbout, id: 'about-kodelet' },
  ].map(({ label, Icon, onOpen, id }) =>
    onOpen ? (
      <button
        aria-haspopup="dialog"
        aria-label={label}
        className={account ? 'sidebar-account-menu-item' : 'sidebar-toggle-button'}
        data-testid={`sidebar-${id}`}
        key={id}
        onClick={() => {
          setAccountMenuOpen(false);
          onOpen();
        }}
        role={account ? 'menuitem' : undefined}
        title={account ? undefined : label}
        type="button"
      >
        <Icon aria-hidden="true" className="h-4 w-4" strokeWidth={1.8} />
        {account ? <span>{label}</span> : null}
      </button>
    ) : null
  );

  const openContextMenu = (event: React.MouseEvent, key: string) => {
    if (disabled) return;
    event.preventDefault();
    setAccountMenuOpen(false);
    setOpenMenu(key);
  };

  const renderActions = (key: string, name: string, items: SidebarMenuItem[]) => (
    <div className="conversation-actions">
      <button
        aria-expanded={openMenu === key}
        aria-haspopup="menu"
        aria-label={`More actions for ${name}`}
        className="conversation-link-more-button"
        disabled={disabled}
        onClick={() => {
          setAccountMenuOpen(false);
          setOpenMenu((current) => (current === key ? null : key));
        }}
        type="button"
      >
        <Ellipsis aria-hidden="true" size={16} />
      </button>

      {openMenu === key ? (
        <div
          aria-label={`More actions for ${name}`}
          className="conversation-action-menu"
          onKeyDown={navigateMenu}
          role="menu"
        >
          {items.map(({ label, danger, disabled: itemDisabled, onSelect }) => (
            <button
              className={cn('conversation-action-menu-item', danger && 'danger')}
              disabled={itemDisabled}
              key={label}
              onClick={() => {
                setOpenMenu(null);
                onSelect();
              }}
              role="menuitem"
              type="button"
            >
              {label}
            </button>
          ))}
        </div>
      ) : null}
    </div>
  );

  const groupMenuItems = ({ project, folder, title }: ConversationGroup): SidebarMenuItem[] => {
    if (project) {
      return [
        {
          label: 'New chat',
          onSelect: () => onNewChatWith({ ...project, projectId: project.id }),
        },
        {
          label: 'Project data',
          onSelect: () => onProjectDialog({ kind: 'data', project }),
        },
        {
          label: 'Add a panel',
          onSelect: () => onProjectDialog({ kind: 'add-panel', project }),
        },
        {
          label: 'Project settings',
          onSelect: () => onProjectDialog({ kind: 'settings', project }),
        },
        {
          label: 'Delete project',
          danger: true,
          onSelect: () => onProjectDialog({ kind: 'delete', project }),
        },
      ];
    }
    if (!folder) return [];
    const items = [{ label: 'New chat', onSelect: () => onNewChatWith(folder) }];
    if (folder.runnerId) {
      items.push({
        label: 'Create project from folder',
        onSelect: () => onProjectDialog({ kind: 'create', settings: { ...folder, name: title } }),
      });
    }
    return items;
  };

  const conversationMenuItems = (conversation: SidebarConversation): SidebarMenuItem[] => {
    const items: SidebarMenuItem[] = [];
    if (onNewChatFromConversation) {
      items.push({
        label: 'Start fresh chat',
        onSelect: () => onNewChatFromConversation(conversation.id),
      });
    }
    items.push({ label: 'Copy', onSelect: () => onForkConversation(conversation.id) });
    // A child is listed with its parent, and moves with it.
    if (projects.length > 0 && conversation.depth === 0) {
      items.push({
        label: conversation.projectId ? 'Change project' : 'Add to project',
        onSelect: () => onProjectDialog({ kind: 'assign', conversation }),
      });
    }
    items.push({
      label: 'Delete',
      danger: true,
      disabled: Boolean(conversation.isRunning),
      onSelect: () => onDeleteConversation(conversation.id),
    });
    return items;
  };

  const renderConversation = (conversation: SidebarConversation) => {
    const isActive = conversation.id === activeConversationId;
    const isRunning = Boolean(conversation.isRunning);
    const isMenuOpen = conversation.id === openMenu;
    const preview = previewConversation(conversation);

    return (
      <div
        data-testid={`conversation-row-${conversation.id}`}
        data-depth={conversation.depth}
        key={conversation.id}
        className={cn(
          'conversation-link-row',
          conversation.depth > 0 && 'is-child',
          isActive && 'active',
          isRunning && 'running',
          isMenuOpen && 'menu-open'
        )}
        ref={isMenuOpen ? menuRef : undefined}
      >
        <button
          aria-current={isActive ? 'page' : undefined}
          aria-description={conversation.parentId ? `Child of ${conversation.parentId}` : undefined}
          className="conversation-link"
          disabled={disabled}
          onClick={() => {
            setOpenMenu(null);
            onSelectConversation(conversation.id);
          }}
          onContextMenu={(event) => openContextMenu(event, conversation.id)}
          ref={isActive ? revealSelection : undefined}
          style={{ '--chat-depth': Math.min(conversation.depth, 4) } as React.CSSProperties}
          title={preview}
          type="button"
        >
          {conversation.depth > 0 ? (
            <CornerDownRight aria-hidden="true" className="conversation-child-arrow" size={12} />
          ) : null}
          <span className="conversation-link-title">{preview}</span>
          {conversation.parentId && conversation.depth === 0 ? (
            <span
              className="conversation-orphan-label"
              title="Parent is not available in this list"
            >
              Child
            </span>
          ) : null}
          {isRunning ? (
            <span
              className="conversation-running-indicator"
              data-testid={`conversation-running-indicator-${conversation.id}`}
              title="Conversation is running"
            >
              <Spinner className="conversation-running-spinner" />
              <span className="sr-only">Running</span>
            </span>
          ) : null}
        </button>

        {renderActions(conversation.id, preview, conversationMenuItems(conversation))}
      </div>
    );
  };

  const renderGroup = (group: ConversationGroup) => {
    const isExpanded =
      expandedGroups[group.key] ??
      isGroupExpandedByDefault(group, defaultGroupKey, activeConversationId);
    const minimumVisibleCount = minimumConversationCount(group, activeConversationId);
    const visibleCount = visibleConversationCount(
      group,
      Math.max(visibleGroupCounts[group.key] ?? minimumVisibleCount, minimumVisibleCount)
    );
    const moreVisibleCount = visibleConversationCount(
      group,
      visibleCount + VISIBLE_CONVERSATIONS_STEP
    );
    const canShowLess = visibleCount > minimumVisibleCount;
    const canShowMore = visibleCount < group.conversations.length;
    const total = Math.max(group.conversations.length, group.project?.conversationCount ?? 0);
    const canLoadOlder = !canShowMore && total > group.conversations.length;
    const menu = groupMenuItems(group);
    const isMenuOpen = openMenu === group.key;
    const GroupIcon = group.project ? Layers : Folder;
    const showPath = !group.project && (folderCounts.get(group.title) ?? 0) > 1;
    const count = `${total} ${total === 1 ? 'chat' : 'chats'}`;

    return (
      <section className="conversation-group" key={group.key}>
        <div
          className={cn('conversation-group-row', isMenuOpen && 'menu-open')}
          ref={isMenuOpen ? menuRef : undefined}
        >
          <button
            aria-expanded={isExpanded}
            className="conversation-group-header"
            onClick={() => {
              setOpenMenu(null);
              setExpandedGroups((currentState) => ({
                ...currentState,
                [group.key]: !isExpanded,
              }));
            }}
            onContextMenu={menu.length ? (event) => openContextMenu(event, group.key) : undefined}
            title={`${group.path || group.title} · ${count}`}
            type="button"
          >
            <span className="conversation-group-chevron" aria-hidden="true">
              <ChevronRight
                className={cn('h-3.5 w-3.5', isExpanded && 'rotate-90')}
                strokeWidth={1.9}
              />
            </span>
            <GroupIcon
              aria-hidden="true"
              className="conversation-group-icon"
              size={15}
              strokeWidth={1.6}
            />
            <span className="conversation-group-title">{group.title}</span>
            {group.path ? (
              <span className={showPath ? 'conversation-group-context' : 'sr-only'}>
                {' '}
                {group.path}
              </span>
            ) : null}
            <span className="sr-only"> {count}</span>
          </button>
          {menu.length > 0 ? renderActions(group.key, group.title, menu) : null}
        </div>

        {isExpanded ? (
          <div className="conversation-group-list">
            {group.project && onSelectPanel ? (
              <ProjectSidebarSections projectId={group.project.id} onSelectPanel={onSelectPanel} />
            ) : null}
            {group.project && total === 0 ? (
              <p className="conversation-group-empty">No chats yet.</p>
            ) : null}
            {group.conversations.slice(0, visibleCount).map(renderConversation)}

            {canShowLess || canShowMore || canLoadOlder ? (
              <div className="conversation-group-controls">
                {canShowLess ? (
                  <button
                    className="conversation-group-more"
                    onClick={() =>
                      setVisibleGroupCounts((currentState) => ({
                        ...currentState,
                        [group.key]: minimumVisibleCount,
                      }))
                    }
                    type="button"
                  >
                    Show less
                  </button>
                ) : null}

                {canShowMore ? (
                  <button
                    className="conversation-group-more"
                    onClick={() =>
                      setVisibleGroupCounts((currentState) => ({
                        ...currentState,
                        [group.key]: moreVisibleCount,
                      }))
                    }
                    type="button"
                  >
                    Show {moreVisibleCount - visibleCount} more
                  </button>
                ) : null}
                {canLoadOlder ? (
                  <button
                    className="conversation-group-more"
                    disabled={disabled || loading}
                    onClick={() => {
                      // Show the loaded chats without another click.
                      setVisibleGroupCounts((currentState) => ({
                        ...currentState,
                        [group.key]: total,
                      }));
                      if (group.project) onLoadOlderProjectChats(group.project.id);
                    }}
                    type="button"
                  >
                    Show older chats
                  </button>
                ) : null}
              </div>
            ) : null}
          </div>
        ) : null}
      </section>
    );
  };

  return (
    <aside className="chat-sidebar-surface relative flex h-full flex-col">
      <div className="sidebar-header">
        <KodeletBrand label="Kodelet conversations" />

        <div className="sidebar-header-actions">
          <ThemePicker />
          <button
            aria-controls="conversation-search-dialog"
            aria-expanded={searchActive}
            aria-haspopup="dialog"
            aria-label="Open conversation search"
            className="sidebar-toggle-button sidebar-search-toggle"
            data-testid="sidebar-search-toggle"
            onClick={onSearch}
            title="Search conversations"
            type="button"
          >
            <Search aria-hidden="true" className="h-4 w-4" strokeWidth={1.9} />
          </button>

          {onHide ? (
            <button
              aria-label="Hide panel"
              className="sidebar-toggle-button sidebar-toggle-button-open"
              data-testid="sidebar-hide-button"
              onClick={onHide}
              type="button"
            >
              <PanelLeft aria-hidden="true" className="h-4 w-4" strokeWidth={1.9} />
            </button>
          ) : null}
        </div>
      </div>

      <div className="flex min-h-0 flex-1 flex-col">
        <button
          aria-keyshortcuts="Control+Shift+O Meta+Shift+O"
          className="sidebar-action-link"
          data-testid="sidebar-new-chat-button"
          disabled={disabled}
          onClick={onNewChat}
          type="button"
        >
          <SquarePen aria-hidden="true" className="sidebar-action-icon" strokeWidth={1.9} />
          <span className="sidebar-action-label">New chat</span>
          <span className="sidebar-key-hint" aria-hidden="true">
            {NEW_CHAT_SHORTCUT}
          </span>
        </button>

        <div aria-busy={loading} className="conversation-list min-h-0 flex-1 overflow-y-auto">
          <div className="sidebar-section-header">
            <h2 className="sidebar-section-title">Projects</h2>
            <button
              aria-label="New project"
              className="sidebar-toggle-button"
              data-testid="sidebar-new-project"
              disabled={disabled}
              onClick={() => onProjectDialog({ kind: 'create' })}
              title="New project"
              type="button"
            >
              <Plus aria-hidden="true" className="h-4 w-4" strokeWidth={1.9} />
            </button>
          </div>
          {projectGroups.map(renderGroup)}

          {projectGroups.length === 0 || folderGroups.length > 0 ? (
            <h2 className="sidebar-section-title">
              {projectGroups.length > 0 ? 'Other chats' : 'Recents'}
            </h2>
          ) : null}
          {conversations.length === 0 && !showLoadingState ? (
            <div className="conversation-list-message">No saved conversations yet.</div>
          ) : null}

          {showLoadingState ? <div className="conversation-list-message">Loading…</div> : null}

          {folderGroups.map(renderGroup)}
          {onLoadOlderChats ? (
            <button
              className="conversation-group-more"
              disabled={disabled || loading}
              onClick={onLoadOlderChats}
              type="button"
            >
              {loading ? 'Loading…' : 'Load older chats'}
            </button>
          ) : null}
        </div>
      </div>

      {account ? (
        <div className="sidebar-account" ref={accountMenuRef}>
          {accountMenuOpen ? (
            <div
              aria-label="Account options"
              className="sidebar-account-menu"
              data-testid="sidebar-account-menu"
              onKeyDown={navigateMenu}
              role="menu"
            >
              {canManageProviders ? (
                <button
                  className="sidebar-account-menu-item"
                  data-testid="sidebar-provider-settings"
                  onClick={() => {
                    setAccountMenuOpen(false);
                    onOpenProviderSettings?.();
                  }}
                  role="menuitem"
                  type="button"
                >
                  <Settings2 aria-hidden="true" className="h-4 w-4" strokeWidth={1.8} />
                  <span>Provider settings</span>
                </button>
              ) : null}
              {infoActions}
              <a
                className="sidebar-account-menu-item"
                href="/auth/logout"
                onClick={() => setAccountMenuOpen(false)}
                role="menuitem"
              >
                <LogOut aria-hidden="true" className="h-4 w-4" strokeWidth={1.9} />
                <span>Sign out</span>
              </a>
            </div>
          ) : null}

          <button
            aria-expanded={accountMenuOpen}
            aria-haspopup="menu"
            aria-label={`${account.fullName} account menu`}
            className="sidebar-account-trigger"
            onClick={() => {
              setOpenMenu(null);
              setAccountMenuOpen((open) => !open);
            }}
            title={account.fullName}
            type="button"
          >
            <span aria-hidden="true" className="sidebar-account-avatar">
              {account.initials}
            </span>
            <span className="sidebar-account-name">{account.shortName}</span>
            <Settings
              aria-hidden="true"
              className="sidebar-account-settings"
              size={16}
              strokeWidth={1.8}
            />
          </button>
        </div>
      ) : infoActions.some(Boolean) ? (
        <div className="sidebar-account">{infoActions}</div>
      ) : null}
    </aside>
  );
};

export default ChatSidebar;
