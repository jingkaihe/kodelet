import type {
  ChatProfileOption,
  ChatRenderMessage,
  Conversation,
  CWDHint,
  GitDiffResponse,
  PanelTemplate,
  PendingImageAttachment,
  Project,
  ProjectChange,
  ProjectCollection,
  ProjectItem,
  ProjectPanel,
  Runner,
  SlashCommandOption,
  ToolResult,
} from '../types';

export const sampleConversations: Conversation[] = [
  {
    id: 'conv-active',
    createdAt: '2026-05-19T17:20:00Z',
    updatedAt: '2026-05-20T10:35:00Z',
    messageCount: 18,
    summary: 'Extract chat UI into stories',
    cwd: '/home/jingkaihe/workspace/kodelet',
    profile: 'flair',
  },
  {
    id: 'conv-review',
    createdAt: '2026-05-18T14:10:00Z',
    updatedAt: '2026-05-19T21:02:00Z',
    messageCount: 9,
    preview: 'Review terminal session handling',
    cwd: '/home/jingkaihe/workspace/kodelet',
    profile: 'code-review',
  },
  {
    id: 'conv-docs',
    createdAt: '2026-05-17T09:00:00Z',
    updatedAt: '2026-05-18T09:30:00Z',
    messageCount: 5,
    firstMessage: 'Document the plugin install flow',
    cwd: '/home/jingkaihe/workspace/plugins',
    profile: 'docs',
  },
  {
    id: 'conv-empty-cwd',
    createdAt: '2026-05-16T11:00:00Z',
    updatedAt: '2026-05-16T12:30:00Z',
    messageCount: 2,
    summary: 'Untitled quick check',
  },
];

const sampleRunner = (id: string, name: string, hostname: string): Runner => ({
  id,
  displayName: name,
  host: { instanceId: id, hostname, os: 'linux', arch: 'amd64' },
  workspace: { path: '/home/jingkaihe', name },
  manifestChanged: false,
  status: 'idle',
  connected: true,
  workspaceDiscovery: true,
  generation: 1,
});

export const sampleRunners: Runner[] = [
  sampleRunner('runner-laptop', 'laptop', 'laptop.lan'),
  sampleRunner('runner-gpu', 'gpu-box', 'gpu-box.lan'),
];

export const sampleProjects: Project[] = [
  {
    id: 'project-webshop',
    name: 'Webshop',
    runnerId: 'runner-laptop',
    cwd: '/home/jingkaihe/workspace/webshop',
    profile: 'code-review',
    environmentProfile: 'node',
    conversationCount: 4,
  },
  {
    id: 'project-kodelet',
    name: 'Kodelet',
    runnerId: 'runner-laptop',
    cwd: '/home/jingkaihe/workspace/kodelet',
    conversationCount: 2,
  },
  {
    id: 'project-pipeline',
    name: 'Data pipeline',
    runnerId: 'runner-gpu',
    cwd: '/srv/pipeline',
    conversationCount: 0,
  },
];

const sampleProjectChats: (Pick<Conversation, 'id' | 'summary'> & Partial<Conversation>)[] = [
  { id: 'apple-pay', summary: 'Add Apple Pay to checkout', projectId: 'project-webshop' },
  {
    id: 'apple-pay-tests',
    summary: 'Write payment tests',
    projectId: 'project-webshop',
    parentConversationId: 'apple-pay',
    isRunning: true,
  },
  { id: 'basket', summary: 'Fix basket totals with discounts', projectId: 'project-webshop' },
  { id: 'panels', summary: 'Design extension panels', projectId: 'project-kodelet' },
  { id: 'release', summary: 'Prepare release notes', projectId: 'project-kodelet' },
  {
    id: 'backup',
    summary: 'Clean up old backups',
    cwd: '/home/me/scripts',
    runnerId: 'runner-laptop',
  },
  {
    id: 'drivers',
    summary: 'Check GPU driver versions',
    cwd: '/home/me/scripts',
    runnerId: 'runner-gpu',
  },
];

/** Chats in projects, and in a folder that has the same path on two runners. */
export const sampleProjectConversations: Conversation[] = sampleProjectChats.map((chat, index) => ({
  createdAt: '2026-05-20T10:00:00Z',
  updatedAt: `2026-05-20T10:${59 - index}:00Z`,
  messageCount: 4,
  ...chat,
}));

export const sampleSlashCommands: SlashCommandOption[] = [
  {
    name: 'review',
    description: 'Review the current changes',
    hint: '[focus area]',
    placeholder: '/review frontend extraction',
  },
  {
    name: 'test',
    description: 'Run the relevant tests',
    hint: '[package]',
  },
  {
    name: 'docs',
    description: 'Update documentation for this change',
  },
];

export const sampleProfiles: ChatProfileOption[] = [
  { name: 'flair', scope: 'global', active: true },
  { name: 'code-review', scope: 'repo' },
  { name: 'docs', scope: 'repo' },
];

export const sampleCwdHints: CWDHint[] = [
  { path: '/home/jingkaihe/workspace/kodelet' },
  { path: '/home/jingkaihe/workspace/kodelet/pkg/webui/frontend' },
  { path: '/home/jingkaihe/workspace/plugins' },
];

export const sampleAttachment: PendingImageAttachment = {
  id: 'attachment-1',
  name: 'sidebar-state.png',
  mediaType: 'image/png',
  data: '',
  previewUrl:
    'data:image/png;base64,iVBORw0KGgoAAAANSUhEUgAAAEAAAABACAYAAACqaXHeAAAAIElEQVR4nO3BMQEAAADCoPVPbQ0PoAAAAAAAAAAA4G0YQAABH9H9kQAAAABJRU5ErkJggg==',
  size: 48210,
};

export const sampleBashToolResult: ToolResult = {
  toolName: 'bash',
  success: true,
  metadata: {
    command: 'npm run test:run -- ChatComposer',
    output:
      '✓ src/components/chat/ChatComposer.test.tsx (3 tests)\n\nTest Files  1 passed\nTests       3 passed',
    exitCode: 0,
    executionTime: 1.42,
    workingDir: '/home/jingkaihe/workspace/kodelet/pkg/webui/frontend',
  },
};

export const sampleFileReadToolResult: ToolResult = {
  toolName: 'file_read',
  success: true,
  metadata: {
    filePath: 'pkg/webui/frontend/src/components/chat/ChatComposer.tsx',
    language: 'tsx',
    lines: [
      'interface ChatComposerProps {',
      '  draft: string;',
      '  onDraftChange: (value: string) => void;',
      '}',
    ],
    offset: 1,
    lineLimit: 80,
    remainingLines: 42,
  },
};

export const sampleChatMessages: ChatRenderMessage[] = [
  {
    role: 'user',
    content: [
      {
        type: 'text',
        text: 'Please extract the composer so we can render it in Storybook.',
      },
      {
        type: 'image',
        image_url: { url: sampleAttachment.previewUrl },
      },
    ],
  },
  {
    role: 'assistant',
    blocks: [
      {
        type: 'thinking',
        content: 'The page should keep state and the composer should take props.',
      },
      {
        type: 'tools',
        tools: [
          {
            callId: 'tool-1',
            name: 'bash',
            input: JSON.stringify({
              command: 'npm run test:run -- ChatComposer',
              description: 'Run focused component tests',
            }),
            result: sampleBashToolResult,
          },
        ],
      },
      {
        type: 'message',
        content:
          'Done. The composer is now isolated and has a focused story with attachments, slash commands, and streaming controls.',
      },
    ],
  },
];

export const sampleGitDiff: GitDiffResponse = {
  cwd: '/home/jingkaihe/workspace/kodelet',
  diff: [
    'diff --git a/pkg/webui/frontend/src/pages/ChatPage.tsx b/pkg/webui/frontend/src/pages/ChatPage.tsx',
    'index 4a4d0a1..7f0959b 100644',
    '--- a/pkg/webui/frontend/src/pages/ChatPage.tsx',
    '+++ b/pkg/webui/frontend/src/pages/ChatPage.tsx',
    '@@ -20,6 +20,7 @@',
    '+import ChatComposer from "../components/chat/ChatComposer";',
  ].join('\n'),
  has_diff: true,
  git_root: '/home/jingkaihe/workspace/kodelet',
  exit_code: 0,
};

export const sampleProjectCollections: ProjectCollection[] = [
  { name: 'decisions', version: 2, description: 'What was decided, and why.', count: 3 },
  {
    name: 'ideas',
    version: 3,
    description: 'Ideas.',
    count: 1,
    deleted_at: '2026-12-20T09:00:00Z',
  },
  { name: 'tasks', version: 1, description: 'One item is one piece of work.', count: 2 },
];

export const sampleProjectItems: ProjectItem[] = [
  {
    id: 'pay',
    version: 5,
    data: { title: 'Add the Apple Pay button', status: 'doing' },
    updated_by: 'user:Anna',
    updated_at: '2026-12-26T09:00:00Z',
  },
  {
    id: 'tests',
    version: 7,
    data: { title: 'Write payment tests', status: 'done' },
    updated_by: 'conversation:apple-pay',
    updated_at: '2026-12-26T10:00:00Z',
  },
];

export const sampleProjectChanges: ProjectChange[] = [
  {
    revision: 7,
    at: '2026-12-26T10:00:00Z',
    by: 'conversation:apple-pay',
    items: [{ collection: 'tasks', id: 'tests', action: 'updated', title: 'Write payment tests' }],
  },
  {
    revision: 5,
    at: '2026-12-26T09:00:00Z',
    by: 'user:Anna',
    items: ['A', 'B', 'C', 'D', 'E'].map((title, index) => ({
      collection: index < 3 ? 'decisions' : 'tasks',
      id: title,
      action: 'created',
      title,
    })),
  },
];

export const samplePanelTemplates: PanelTemplate[] = [
  {
    id: 'acme@panels/work/board',
    title: 'Task board',
    description: 'Tasks in columns by status. Drag them, or let an agent move them.',
    added: true,
  },
  {
    id: 'mermaid/diagram',
    title: 'Diagram',
    description: 'Draws a Mermaid diagram that agents keep up to date.',
    sites: ['cdn.jsdelivr.net'],
    added: false,
  },
];

export const sampleProjectPanels: ProjectPanel[] = [
  { id: 'board-id', name: 'board', title: 'Task board', icon: 'board', version: 3, sites: [] },
  {
    id: 'timeline-id',
    name: 'timeline',
    title: 'Timeline',
    icon: 'timeline',
    version: 1,
    sites: ['cdn.jsdelivr.net'],
  },
].map((panel) => ({
  ...panel,
  project_id: sampleProjects[0].id,
  approved_sites: [],
  created_by: 'conversation:apple-pay',
  updated_at: '2026-12-26T10:00:00Z',
  document: `/api/project-panels/${panel.id}/document/${panel.version}`,
}));
