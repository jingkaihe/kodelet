import type { Meta, StoryObj } from '@storybook/react-vite';
import {
  ArrowRight,
  ChevronRight,
  FolderOpen,
  GitCompareArrows,
  Globe,
  ListChecks,
  PanelLeft,
  PanelRight,
  Plus,
  Search,
  SquarePen,
  SquareTerminal,
  X,
} from 'lucide-react';
import { type ReactNode, useEffect, useEffectEvent, useId, useRef, useState } from 'react';
import { fn } from 'storybook/test';
import ChatComposer from '../../components/chat/ChatComposer';
import ChatTranscript from '../../components/chat/ChatTranscript';
import ConversationTabs from '../../components/chat/ConversationTabs';
import KodeletBrand from '../../components/KodeletBrand';
import ListboxSelect from '../../components/ListboxSelect';
import Spinner from '../../components/Spinner';
import ThemePicker from '../../components/ThemePicker';
import { subscribeTheme } from '../../theme';
import type { ChatRenderMessage } from '../../types';
import { cn } from '../../utils';
import {
  type MockTask,
  type PanelRequest,
  type PanelTheme,
  taskPanelDocument,
} from './taskPanelDocument';

/*
 * Mock-ups for docs/projects-and-panels-design.md. Nothing here is wired to the daemon. They reuse
 * the real chat components and styles so the layout can be judged before it is built.
 */

interface MockGroup {
  id: string;
  name: string;
  detail: string;
  project: boolean;
  chats: { id: string; title: string; running?: boolean; child?: boolean }[];
}

const groups: MockGroup[] = [
  {
    id: 'webshop',
    name: 'Webshop',
    detail: 'macbook · ~/src/webshop',
    project: true,
    chats: [
      { id: 'apple-pay', title: 'Add Apple Pay to checkout' },
      { id: 'apple-pay-tests', title: 'Write payment tests', child: true, running: true },
      { id: 'basket', title: 'Fix basket totals with discounts' },
      { id: 'worktree', title: 'Try the new address form' },
    ],
  },
  {
    id: 'kodelet',
    name: 'Kodelet',
    detail: 'macbook · ~/src/kodelet',
    project: true,
    chats: [
      { id: 'panels', title: 'Design extension panels' },
      { id: 'release', title: 'Prepare release notes' },
    ],
  },
  {
    id: 'pipeline',
    name: 'Data pipeline',
    detail: 'gpu-box · /srv/pipeline',
    project: true,
    chats: [],
  },
  {
    id: 'scripts-macbook',
    name: 'scripts',
    detail: 'macbook · /home/anna/scripts',
    project: false,
    chats: [
      { id: 'backup', title: 'Clean up old backups' },
      { id: 'photos', title: 'Rename holiday photos' },
    ],
  },
  {
    id: 'scripts-gpu',
    name: 'scripts',
    detail: 'gpu-box · /home/anna/scripts',
    project: false,
    chats: [{ id: 'drivers', title: 'Check GPU driver versions' }],
  },
];

type OpenMenu = { group: string } | { chat: string } | null;

const Menu = ({
  items,
}: {
  items: { label: string; danger?: boolean; onSelect?: () => void }[];
}) => (
  <div className="conversation-action-menu" role="menu">
    {items.map(({ label, danger, onSelect }) => (
      <button
        className={cn('conversation-action-menu-item', danger && 'danger')}
        key={label}
        onClick={onSelect}
        role="menuitem"
        type="button"
      >
        {label}
      </button>
    ))}
  </div>
);

interface SidebarProps {
  menu: OpenMenu;
  onMenu: (menu: OpenMenu) => void;
  onDialog: (dialog: Dialog) => void;
}

const SidebarGroup = ({ group, menu, onMenu, onDialog }: SidebarProps & { group: MockGroup }) => {
  const [expanded, setExpanded] = useState(group.id !== 'kodelet');
  const groupMenuOpen = menu !== null && 'group' in menu && menu.group === group.id;

  return (
    <section className="conversation-group">
      <div className={cn('conversation-link-row', groupMenuOpen && 'menu-open')}>
        <button
          aria-expanded={expanded}
          className="conversation-group-header min-w-0 flex-1"
          onClick={() => setExpanded(!expanded)}
          type="button"
        >
          <span aria-hidden="true" className="conversation-group-chevron">
            <ChevronRight
              className={cn('h-3.5 w-3.5', expanded && 'rotate-90')}
              strokeWidth={1.9}
            />
          </span>
          <span className="conversation-group-labels" title={group.detail}>
            <span className="conversation-group-title">{group.name}</span>
            <span className="conversation-group-path">{group.detail}</span>
          </span>
          <span className="conversation-group-count">{group.chats.length}</span>
        </button>
        <div className="conversation-actions">
          <button
            aria-expanded={groupMenuOpen}
            aria-haspopup="menu"
            aria-label={`More actions for ${group.name}`}
            className="conversation-link-more-button"
            onClick={() => onMenu(groupMenuOpen ? null : { group: group.id })}
            type="button"
          >
            <span className="conversation-link-more">•••</span>
          </button>
          {groupMenuOpen ? (
            <Menu
              items={
                group.project
                  ? [
                      { label: 'New chat', onSelect: () => onDialog('new-chat') },
                      { label: 'Project settings', onSelect: () => onDialog('settings') },
                      { label: 'Delete project', danger: true, onSelect: () => onDialog('delete') },
                    ]
                  : [
                      { label: 'New chat', onSelect: () => onDialog('new-chat') },
                      { label: 'Create project from folder', onSelect: () => onDialog('create') },
                    ]
              }
            />
          ) : null}
        </div>
      </div>

      {expanded ? (
        <div className="conversation-group-list">
          {group.chats.length === 0 ? (
            <p className="m-0 px-2 py-1.5 text-xs text-[var(--kodelet-muted)]">No chats yet.</p>
          ) : null}
          {group.chats.map((chat) => {
            const chatMenuOpen = menu !== null && 'chat' in menu && menu.chat === chat.id;
            return (
              <div
                className={cn(
                  'conversation-link-row',
                  chat.child && 'is-child',
                  chat.id === 'apple-pay' && 'active',
                  chatMenuOpen && 'menu-open'
                )}
                key={chat.id}
              >
                {chat.child ? (
                  <span aria-hidden="true" className="conversation-tree-guide">
                    <span className="conversation-branch last-child" />
                  </span>
                ) : null}
                <button className="conversation-link" type="button">
                  <span className="conversation-link-title">{chat.title}</span>
                  {chat.running ? (
                    <span
                      className="conversation-running-indicator"
                      title="Conversation is running"
                    >
                      <Spinner className="conversation-running-spinner" />
                      <span className="sr-only">Running</span>
                    </span>
                  ) : null}
                </button>
                <div className="conversation-actions">
                  <button
                    aria-expanded={chatMenuOpen}
                    aria-haspopup="menu"
                    aria-label={`More actions for ${chat.title}`}
                    className="conversation-link-more-button"
                    onClick={() => onMenu(chatMenuOpen ? null : { chat: chat.id })}
                    type="button"
                  >
                    <span className="conversation-link-more">•••</span>
                  </button>
                  {chatMenuOpen ? (
                    <Menu
                      items={[
                        { label: 'Start fresh chat' },
                        { label: 'Copy' },
                        { label: group.project ? 'Change project' : 'Add to project' },
                        { label: 'Delete', danger: true },
                      ]}
                    />
                  ) : null}
                </div>
              </div>
            );
          })}
        </div>
      ) : null}
    </section>
  );
};

const Sidebar = (props: SidebarProps) => (
  <aside className="chat-sidebar-surface relative flex h-full flex-col overflow-visible border-r border-[var(--sidebar-stroke-strong)] px-4 py-4">
    <div className="sidebar-header">
      <KodeletBrand label="Kodelet conversations" />
      <div className="sidebar-header-actions">
        <ThemePicker />
        <button
          aria-label="Open conversation search"
          className="sidebar-toggle-button"
          type="button"
        >
          <Search aria-hidden="true" className="h-4 w-4" strokeWidth={1.9} />
        </button>
        <button aria-label="Hide panel" className="sidebar-toggle-button" type="button">
          <PanelLeft aria-hidden="true" className="h-4 w-4" strokeWidth={1.9} />
        </button>
      </div>
    </div>
    <button
      className="sidebar-action-link"
      onClick={() => props.onDialog('new-chat')}
      type="button"
    >
      <SquarePen aria-hidden="true" className="sidebar-action-icon" strokeWidth={1.9} />
      <span className="sidebar-action-label">New chat</span>
    </button>
    <div className="conversation-list min-h-0 flex-1 overflow-y-auto pr-1">
      <div className="flex items-center justify-between">
        <h2 className="sidebar-section-title">Projects</h2>
        <button
          aria-label="New project"
          className="sidebar-toggle-button"
          onClick={() => props.onDialog('create')}
          title="New project"
          type="button"
        >
          <Plus aria-hidden="true" className="h-4 w-4" strokeWidth={1.9} />
        </button>
      </div>
      {groups
        .filter((group) => group.project)
        .map((group) => (
          <SidebarGroup {...props} group={group} key={group.id} />
        ))}
      <h2 className="sidebar-section-title">Other chats</h2>
      {groups
        .filter((group) => !group.project)
        .map((group) => (
          <SidebarGroup {...props} group={group} key={group.id} />
        ))}
    </div>
  </aside>
);

type Dialog = 'create' | 'settings' | 'new-chat' | 'delete' | null;

const environments = [
  { value: 'macbook', label: 'macbook — annas-macbook.local — idle' },
  { value: 'gpu-box', label: 'gpu-box — gpu-box.lan — 1 active' },
];
const profiles = ['flair', 'deep', 'code-review'].map((name) => ({ value: name, label: name }));
const NO_PROJECT = '';

const defaults: Record<string, { environment: string; folder: string; profile: string }> = {
  webshop: { environment: 'macbook', folder: '/home/anna/src/webshop', profile: 'deep' },
  kodelet: { environment: 'macbook', folder: '/home/anna/src/kodelet', profile: 'flair' },
  pipeline: { environment: 'gpu-box', folder: '/srv/pipeline', profile: 'flair' },
  [NO_PROJECT]: { environment: 'macbook', folder: '', profile: 'flair' },
};

interface DialogFrameProps {
  title: string;
  action: ReactNode;
  children: ReactNode;
  onClose: () => void;
}

const DialogFrame = ({ title, action, children, onClose }: DialogFrameProps) => {
  const titleId = useId();
  return (
    <div className="new-chat-dialog-backdrop new-chat-context-backdrop">
      <div
        aria-labelledby={titleId}
        aria-modal="true"
        className="new-chat-context-dialog"
        role="dialog"
      >
        <header className="new-chat-context-header">
          <h2 className="new-chat-context-title" id={titleId}>
            {title}
          </h2>
          <button
            aria-label="Close dialog"
            className="new-chat-context-close"
            onClick={onClose}
            type="button"
          >
            <X aria-hidden="true" className="h-4 w-4" strokeWidth={1.8} />
          </button>
        </header>
        <div className="new-chat-context-panel">{children}</div>
        <div className="new-chat-context-actions">
          <div className="new-chat-context-action-buttons">
            <button className="new-chat-secondary-button" onClick={onClose} type="button">
              Cancel
            </button>
            {action}
          </div>
        </div>
      </div>
    </div>
  );
};

interface SelectFieldProps {
  label: string;
  value: string;
  options: { value: string; label: string }[];
  note?: string;
  wide?: boolean;
  onChange: (value: string) => void;
}

const SelectField = ({ label, value, options, note, wide, onChange }: SelectFieldProps) => {
  const id = useId();
  return (
    <div className={cn('new-chat-field', wide && 'new-chat-field-wide')}>
      <label className="new-chat-field-label" htmlFor={id}>
        {label}
      </label>
      <ListboxSelect
        boundarySelector=".new-chat-context-panel"
        id={id}
        label={label}
        onChange={onChange}
        options={options}
        value={value}
      />
      {note ? <span className="new-chat-recent-workspace-parent">{note}</span> : null}
    </div>
  );
};

interface FolderFieldProps {
  label: string;
  value: string;
  note?: string;
  onChange: (value: string) => void;
}

const FolderField = ({ label, value, note, onChange }: FolderFieldProps) => {
  const id = useId();
  return (
    <div className="new-chat-field new-chat-field-wide">
      <label className="new-chat-field-label" htmlFor={id}>
        {label}
      </label>
      <div className="new-chat-directory-shell">
        <FolderOpen aria-hidden="true" className="new-chat-directory-icon" strokeWidth={1.6} />
        <input
          className="new-chat-field-control new-chat-directory-control"
          id={id}
          onChange={(event) => onChange(event.target.value)}
          placeholder="/home/anna"
          spellCheck={false}
          type="text"
          value={value}
        />
      </div>
      {note ? <span className="new-chat-recent-workspace-parent">{note}</span> : null}
    </div>
  );
};

const ProjectDialog = ({ create, onClose }: { create: boolean; onClose: () => void }) => {
  const nameId = useId();
  const initial = create
    ? { environment: 'macbook', folder: '/home/anna/scripts', profile: 'flair' }
    : defaults.webshop;
  const [name, setName] = useState(create ? 'Scripts' : 'Webshop');
  const [environment, setEnvironment] = useState(initial.environment);
  const [folder, setFolder] = useState(initial.folder);
  const [profile, setProfile] = useState(initial.profile);
  const [addChats, setAddChats] = useState(true);

  return (
    <DialogFrame
      action={
        <button
          className="new-chat-primary-button"
          disabled={!name.trim()}
          onClick={onClose}
          type="button"
        >
          {create ? 'Create project' : 'Save'}
        </button>
      }
      onClose={onClose}
      title={create ? 'New project' : 'Project settings'}
    >
      <div className="new-chat-dialog-grid">
        <div className="new-chat-field new-chat-field-wide">
          <label className="new-chat-field-label" htmlFor={nameId}>
            Name
          </label>
          <input
            className="new-chat-field-control"
            id={nameId}
            onChange={(event) => setName(event.target.value)}
            type="text"
            value={name}
          />
        </div>
        <div className="new-chat-field new-chat-field-wide new-chat-workspace-card">
          <h3 className="m-0 font-mono text-[0.82rem] font-semibold">Defaults for new chats</h3>
          <span className="new-chat-recent-workspace-parent">
            {create
              ? 'You can choose something else when you start a chat.'
              : 'Existing chats keep the settings they started with.'}
          </span>
        </div>
        <SelectField
          label="Environment"
          onChange={setEnvironment}
          options={environments}
          value={environment}
          wide
        />
        <FolderField label="Working directory" onChange={setFolder} value={folder} />
        <SelectField
          label="Profile"
          onChange={setProfile}
          options={profiles}
          value={profile}
          wide
        />
        {create ? (
          <label className="new-chat-field-wide flex min-h-11 cursor-pointer items-center gap-3 text-[0.76rem]">
            <input
              checked={addChats}
              className="h-4 w-4 accent-[var(--kodelet-link)]"
              onChange={(event) => setAddChats(event.target.checked)}
              type="checkbox"
            />
            Add the 2 existing chats from this folder
          </label>
        ) : null}
      </div>
    </DialogFrame>
  );
};

const NewChatDialog = ({ onClose }: { onClose: () => void }) => {
  const [project, setProject] = useState('webshop');
  const [draft, setDraft] = useState(defaults.webshop);
  const [effort, setEffort] = useState('medium');
  const noteFor = (field: keyof typeof draft) => {
    if (project === NO_PROJECT || draft[field] === defaults[project][field]) return undefined;
    return 'Changed from the project default';
  };

  return (
    <DialogFrame
      action={
        <button className="new-chat-primary-button" onClick={onClose} type="button">
          <span>Start</span>
          <ArrowRight aria-hidden="true" className="h-3.5 w-3.5" strokeWidth={1.9} />
        </button>
      }
      onClose={onClose}
      title="New chat"
    >
      <div className="new-chat-dialog-grid">
        <SelectField
          label="Project"
          note={
            project === NO_PROJECT
              ? 'This chat will not see any project data.'
              : 'Fills in the settings below. Changes apply only to this chat.'
          }
          onChange={(value) => {
            setProject(value);
            setDraft(defaults[value]);
          }}
          options={[
            { value: NO_PROJECT, label: 'No project' },
            ...groups
              .filter((group) => group.project)
              .map((group) => ({ value: group.id, label: group.name })),
          ]}
          value={project}
          wide
        />
        <SelectField
          label="Profile"
          note={noteFor('profile')}
          onChange={(profile) => setDraft({ ...draft, profile })}
          options={profiles}
          value={draft.profile}
        />
        <SelectField
          label="Reasoning effort"
          onChange={setEffort}
          options={['low', 'medium', 'high'].map((value) => ({ value, label: value }))}
          value={effort}
        />
        <SelectField
          label="Environment"
          note={noteFor('environment')}
          onChange={(environment) => setDraft({ ...draft, environment })}
          options={environments}
          value={draft.environment}
          wide
        />
        <FolderField
          label="Working directory"
          note={noteFor('folder')}
          onChange={(folder) => setDraft({ ...draft, folder })}
          value={draft.folder}
        />
      </div>
    </DialogFrame>
  );
};

const DeleteDialog = ({ onClose }: { onClose: () => void }) => (
  <DialogFrame
    action={
      <button
        className="new-chat-primary-button"
        onClick={onClose}
        style={{ background: 'var(--kodelet-error)', borderColor: 'var(--kodelet-error)' }}
        type="button"
      >
        Delete project
      </button>
    }
    onClose={onClose}
    title="Delete Webshop?"
  >
    <p className="m-0 text-[0.8rem] leading-6">
      This permanently deletes its panel and saved data, including 5 tasks.
    </p>
    <p className="m-0 text-[0.8rem] leading-6">
      Its 4 chats are kept. You can find them under Other chats.
    </p>
  </DialogFrame>
);

const initialTasks: MockTask[] = [
  { id: '1', title: 'Add the Apple Pay button to checkout', status: 'doing', by: 'Kodelet' },
  { id: '2', title: 'Write payment tests', status: 'doing', by: 'Kodelet' },
  { id: '3', title: 'Check the button on an older iPhone', status: 'open', by: 'Anna' },
  { id: '4', title: 'Register the merchant ID', status: 'done', by: 'Anna' },
  { id: '5', title: 'Read the current checkout code', status: 'done', by: 'Kodelet' },
];

const readPanelTheme = (): PanelTheme => {
  const style = getComputedStyle(document.documentElement);
  const read = (name: string) => style.getPropertyValue(name).trim();
  return {
    scheme: style.colorScheme,
    background: read('--kodelet-surface'),
    text: `rgb(${read('--kodelet-dark-rgb')})`,
    muted: read('--kodelet-muted'),
    accent: read('--kodelet-link'),
    line: `rgb(${read('--kodelet-dark-rgb')} / 0.14)`,
    font: read('--font-mono'),
  };
};

interface TaskFrameProps {
  tasks: MockTask[];
  onRequest: (request: PanelRequest) => void;
}

const TaskFrame = ({ tasks, onRequest }: TaskFrameProps) => {
  const frame = useRef<HTMLIFrameElement>(null);
  const [ready, setReady] = useState(false);
  const [theme, setTheme] = useState(readPanelTheme);
  const receive = useEffectEvent((event: MessageEvent<PanelRequest>) => {
    if (event.source !== frame.current?.contentWindow) return;
    if (event.data.kind === 'ready') setReady(true);
    else onRequest(event.data);
  });

  useEffect(() => subscribeTheme(() => setTheme(readPanelTheme())), []);
  useEffect(() => {
    const listener = (event: MessageEvent<PanelRequest>) => receive(event);
    window.addEventListener('message', listener);
    return () => window.removeEventListener('message', listener);
  }, []);
  useEffect(() => {
    if (ready) frame.current?.contentWindow?.postMessage({ tasks, theme }, '*');
  }, [ready, tasks, theme]);

  return (
    <iframe
      className="min-h-0 w-full flex-1 border-0"
      ref={frame}
      sandbox="allow-scripts allow-forms"
      srcDoc={taskPanelDocument}
      title="Tasks"
    />
  );
};

type PanelView = 'terminal' | 'diff' | 'browser' | 'tasks';

const builtInViews = [
  { view: 'terminal', label: 'Terminal', Icon: SquareTerminal },
  { view: 'diff', label: 'Changes', Icon: GitCompareArrows },
  { view: 'browser', label: 'Browser', Icon: Globe },
] as const;

interface WorkspacePanelProps extends TaskFrameProps {
  view: PanelView | null;
  onView: (view: PanelView | null) => void;
}

const WorkspacePanel = ({ view, onView, tasks, onRequest }: WorkspacePanelProps) => (
  <aside aria-label="Workspace tools" className={cn('workspace-tools-shell', view && 'is-open')}>
    {view ? (
      <div className="workspace-tools-dock" style={{ padding: 0 }}>
        {view === 'tasks' ? (
          <div className="workspace-side-panel">
            <header className="flex h-[var(--workspace-header-height)] shrink-0 items-center gap-2 border-b border-[var(--sidebar-stroke-strong)] px-4">
              <h2 className="m-0 font-mono text-[0.78rem] font-semibold">Tasks</h2>
              <span className="min-w-0 flex-1 truncate text-[0.7rem] text-[var(--kodelet-muted)]">
                Webshop · made by an agent
              </span>
              <button
                aria-label="More actions for Tasks"
                className="sidebar-toggle-button"
                type="button"
              >
                <span aria-hidden="true" className="text-[0.95rem] leading-none">
                  •••
                </span>
              </button>
            </header>
            <TaskFrame onRequest={onRequest} tasks={tasks} />
          </div>
        ) : (
          <p className="m-auto p-6 text-[var(--kodelet-muted)]">
            The existing {builtInViews.find((item) => item.view === view)?.label.toLowerCase()}{' '}
            view.
          </p>
        )}
      </div>
    ) : null}
    <div className="workspace-tools-rail">
      <button
        aria-label={view ? 'Hide workspace panel' : 'Show workspace panel'}
        aria-pressed={view !== null}
        className="sidebar-toggle-button workspace-tools-toggle"
        onClick={() => onView(view ? null : 'tasks')}
        type="button"
      >
        <PanelRight aria-hidden="true" className="h-4 w-4" strokeWidth={1.9} />
      </button>
      {builtInViews.map(({ view: item, label, Icon }) => (
        <button
          aria-label={`Show ${label.toLowerCase()}`}
          aria-pressed={view === item}
          className={cn('sidebar-toggle-button', view === item && 'is-active')}
          key={item}
          onClick={() => onView(item)}
          title={label}
          type="button"
        >
          <Icon aria-hidden="true" className="h-4 w-4" strokeWidth={1.9} />
        </button>
      ))}
      <hr className="my-1 w-5 border-0 border-t border-[var(--sidebar-stroke-strong)]" />
      <button
        aria-label="Show tasks"
        aria-pressed={view === 'tasks'}
        className={cn('sidebar-toggle-button', view === 'tasks' && 'is-active')}
        onClick={() => onView('tasks')}
        title="Tasks"
        type="button"
      >
        <ListChecks aria-hidden="true" className="h-4 w-4" strokeWidth={1.9} />
      </button>
    </div>
  </aside>
);

const messages: ChatRenderMessage[] = [
  {
    role: 'user',
    content: [
      { type: 'text', text: 'Add Apple Pay to checkout. Keep the project task list up to date.' },
    ],
  },
  {
    role: 'assistant',
    blocks: [
      {
        type: 'tools',
        tools: [
          {
            callId: 'task-start',
            name: 'project_data_apply',
            input: JSON.stringify({ id: '1', status: 'doing' }),
            result: {
              toolName: 'extension_tool',
              success: true,
              metadata: {
                toolName: 'project_data_apply',
                output: 'Updated task 1.',
                data: {
                  presentation: {
                    summary: 'Started “Add the Apple Pay button to checkout”',
                    body: 'The task is now in progress.',
                    format: 'markdown',
                  },
                },
              },
            },
          },
        ],
      },
      {
        type: 'message',
        content:
          'I have read the checkout code and started on the button. I also added a task for the payment tests, which a subagent is writing now.\n\n**One for you:** please check the button on an older iPhone once it is ready. I added that to the list too.',
      },
    ],
  },
];

interface MockPageProps {
  /** The dialog shown when the story opens. */
  dialog?: Dialog;
  /** The sidebar menu shown when the story opens. */
  menu?: OpenMenu;
  /** The workspace panel shown when the story opens. */
  panel?: PanelView | null;
  /** Marks the agent's current task as done, as if its tool had just run. */
  agentFinished?: boolean;
  /** Shows the chat with its runner disconnected. */
  runnerOffline?: boolean;
  /** Hides the sidebar, leaving more room for the panel. */
  sidebar?: boolean;
}

const MockPage = ({
  dialog: initialDialog = null,
  menu: initialMenu = null,
  panel = null,
  agentFinished = false,
  runnerOffline = false,
  sidebar = true,
}: MockPageProps) => {
  const [dialog, setDialog] = useState(initialDialog);
  const [menu, setMenu] = useState(initialMenu);
  const [view, setView] = useState(panel);
  const [tasks, setTasks] = useState(initialTasks);
  const [draft, setDraft] = useState('');
  const shownTasks = agentFinished
    ? tasks.map((task) => (task.id === '1' ? { ...task, status: 'done' as const } : task))
    : tasks;
  const closeDialog = () => setDialog(null);

  return (
    <div className="relative h-dvh overflow-hidden">
      <div className="h-full lg:flex" inert={dialog !== null || undefined}>
        {sidebar ? (
          <div className="hidden h-full w-[320px] shrink-0 lg:block">
            <Sidebar
              menu={menu}
              onDialog={(next) => {
                setMenu(null);
                setDialog(next);
              }}
              onMenu={setMenu}
            />
          </div>
        ) : null}
        <main className="chat-main-panel relative flex h-full min-w-0 flex-1 flex-col overflow-hidden">
          <ConversationTabs
            activeId="apple-pay"
            onClose={fn()}
            onNew={() => setDialog('new-chat')}
            onSelect={fn()}
            tabs={[
              { id: 'apple-pay', title: 'Add Apple Pay to checkout', cwd: '~/src/webshop' },
              { id: 'panels', title: 'Design extension panels', cwd: '~/src/kodelet' },
            ]}
          />
          <div className="chat-main-scroll min-h-0 flex-1 overflow-y-auto">
            <ChatTranscript isStreaming={false} messages={messages} />
          </div>
          <ChatComposer
            addImageDisabled={runnerOffline}
            attachments={[]}
            canStop={false}
            contextDisabled={false}
            contextIsStatic
            contextText="deep/gpt-6-astra · medium"
            draft={draft}
            dragActive={false}
            onAttachImages={fn()}
            onContextOpen={fn()}
            onDraftChange={setDraft}
            onDraftKeyDown={fn()}
            onDragLeave={fn()}
            onDragOver={fn()}
            onDrop={fn()}
            onPaste={fn()}
            onRemoveAttachment={fn()}
            onSelectSlashCommand={fn()}
            onStop={fn()}
            onSubmit={fn()}
            placeholder="Ask kodelet..."
            showStop={false}
            slashCommandIndex={-1}
            slashCommandSuggestions={[]}
            slashCommandSuggestionsOpen={false}
            slashUsageHint=""
            stopActionLabel="Stop"
            streamError={null}
            submitActionLabel="Send"
            submitDisabled={runnerOffline || !draft.trim()}
            textareaDisabled={runnerOffline}
            workspaceNotice={
              runnerOffline
                ? 'macbook is offline. Reconnect it to continue this chat. Tasks still work.'
                : null
            }
          />
        </main>
        <WorkspacePanel
          onRequest={(request) => {
            if (request.kind === 'create') {
              const task = { id: crypto.randomUUID(), title: request.title, by: 'Anna' };
              setTasks((current) => [...current, { ...task, status: 'open' }]);
            } else if (request.kind === 'toggle') {
              setTasks((current) =>
                current.map((task) =>
                  task.id === request.id
                    ? { ...task, status: task.status === 'done' ? 'open' : 'done' }
                    : task
                )
              );
            }
          }}
          onView={setView}
          tasks={shownTasks}
          view={view}
        />
      </div>
      {dialog === 'create' || dialog === 'settings' ? (
        <ProjectDialog create={dialog === 'create'} onClose={closeDialog} />
      ) : null}
      {dialog === 'new-chat' ? <NewChatDialog onClose={closeDialog} /> : null}
      {dialog === 'delete' ? <DeleteDialog onClose={closeDialog} /> : null}
    </div>
  );
};

const meta = {
  title: 'Proposals/Projects and panels',
  component: MockPage,
  parameters: {
    layout: 'fullscreen',
    controls: { include: ['agentFinished', 'runnerOffline', 'sidebar'] },
  },
} satisfies Meta<typeof MockPage>;

export default meta;

type Story = StoryObj<typeof meta>;

/** Projects come first. Chats without one are grouped by runner and folder. */
export const Sidebar_Projects: Story = { name: '1. Projects in the sidebar' };

/** What you can do with a project. A folder's menu offers to turn it into a project. */
export const Project_Menu: Story = {
  name: '2. Project menu',
  args: { menu: { group: 'webshop' } },
};

/** Creating a project from a folder, with the chats already there. */
export const New_Project: Story = { name: '3. New project', args: { dialog: 'create' } };

/** The project fills in the rest. Try another project, or change a field. */
export const New_Chat: Story = { name: '4. New chat in a project', args: { dialog: 'new-chat' } };

/**
 * A project panel beside the chat, in a real sandboxed frame. Tick, add and untick tasks, or
 * turn on agentFinished in Controls to see the agent change the same list.
 */
export const Task_Panel: Story = {
  name: '5. Task panel',
  args: { panel: 'tasks', sidebar: false, agentFinished: false },
};

/** The runner is gone, so the chat waits, but the saved tasks can still be edited. */
export const Task_Panel_Offline: Story = {
  name: '6. Task panel with the runner offline',
  args: { panel: 'tasks', sidebar: false, runnerOffline: true },
};

/** Deleting a project says exactly what is lost and what is kept. */
export const Delete_Project: Story = { name: '7. Delete a project', args: { dialog: 'delete' } };
