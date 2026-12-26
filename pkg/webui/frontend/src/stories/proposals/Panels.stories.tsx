import type { Meta, StoryObj } from '@storybook/react-vite';
import { GitCompareArrows, Globe, ListChecks, PanelRight, SquareTerminal } from 'lucide-react';
import { useEffect, useEffectEvent, useRef, useState } from 'react';
import { fn } from 'storybook/test';
import ChatComposer from '../../components/chat/ChatComposer';
import ChatTranscript from '../../components/chat/ChatTranscript';
import ConversationTabs from '../../components/chat/ConversationTabs';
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
 * Mock-ups for the panels in docs/projects-and-panels-design.md, which are not built yet. Nothing
 * here is wired to the daemon. They reuse the real chat components and styles.
 */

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
  /** The workspace panel shown when the story opens. */
  panel?: PanelView | null;
  /** Marks the agent's current task as done, as if its tool had just run. */
  agentFinished?: boolean;
  /** Shows the chat with its runner disconnected. */
  runnerOffline?: boolean;
}

const MockPage = ({
  panel = null,
  agentFinished = false,
  runnerOffline = false,
}: MockPageProps) => {
  const [view, setView] = useState(panel);
  const [tasks, setTasks] = useState(initialTasks);
  const [draft, setDraft] = useState('');
  const shownTasks = agentFinished
    ? tasks.map((task) => (task.id === '1' ? { ...task, status: 'done' as const } : task))
    : tasks;

  return (
    <div className="relative h-dvh overflow-hidden">
      <div className="h-full lg:flex">
        <main className="chat-main-panel relative flex h-full min-w-0 flex-1 flex-col overflow-hidden">
          <ConversationTabs
            activeId="apple-pay"
            onClose={fn()}
            onNew={fn()}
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
    </div>
  );
};

const meta = {
  title: 'Proposals/Panels',
  component: MockPage,
  parameters: {
    layout: 'fullscreen',
    controls: { include: ['agentFinished', 'runnerOffline'] },
  },
} satisfies Meta<typeof MockPage>;

export default meta;

type Story = StoryObj<typeof meta>;

/**
 * A project panel beside the chat, in a real sandboxed frame. Tick, add and untick tasks, or
 * turn on agentFinished in Controls to see the agent change the same list.
 */
export const Task_Panel: Story = {
  name: '1. Task panel',
  args: { panel: 'tasks', agentFinished: false },
};

/** The runner is gone, so the chat waits, but the saved tasks can still be edited. */
export const Task_Panel_Offline: Story = {
  name: '2. Task panel with the runner offline',
  args: { panel: 'tasks', runnerOffline: true },
};
