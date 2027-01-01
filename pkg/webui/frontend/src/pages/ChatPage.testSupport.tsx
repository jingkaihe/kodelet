import { act, fireEvent, render, screen, waitFor, within } from '@testing-library/react';
import { afterEach, assert, beforeEach, expect, vi } from 'vitest';
import type {
  BrowserTarget,
  ChatStreamEvent,
  Conversation,
  ConversationListResponse,
  Runner,
  WorkspaceTarget,
} from '../types';
import ChatPageComponent from './ChatPage';

// Import the page through this module so its dependencies are mocked before it loads.
export const ChatPage = ChatPageComponent;

// Shared integration-test fixtures. Each behavior suite registers its own lifecycle hooks.

vi.mock('../components/workspace/TerminalModal', () => ({
  default: ({
    open,
    target,
    allowPopOut = true,
  }: {
    open: boolean;
    target: WorkspaceTarget;
    allowPopOut?: boolean;
  }) =>
    open ? (
      <div
        data-conversation-id={target.kind === 'runner' ? target.conversationId : undefined}
        data-runner-id={target.kind === 'runner' ? target.runnerId : undefined}
        data-cwd={target.cwd}
        data-show-pop-out={String(
          allowPopOut && (target.kind === 'local' || Boolean(target.conversationId))
        )}
        data-testid="terminal-panel"
      >
        <textarea
          aria-label="Terminal input"
          className="workspace-terminal-host"
          data-testid="terminal-host"
          defaultValue="Terminal"
        />
      </div>
    ) : null,
}));

vi.mock('../components/workspace/BrowserPanel', () => ({
  default: ({ target }: { target: BrowserTarget }) => (
    <div
      data-testid="browser-panel"
      data-runner-id={target.runnerId}
      data-conversation-id={target.conversationId}
      data-cwd={target.cwd}
    />
  ),
}));

const apiMocks = vi.hoisted(() => ({
  getWebPlugins: vi.fn(),
  pluginRunner: vi.fn(),
  reportWebPluginError: vi.fn(),
  getAuthPrincipal: vi.fn(),
  getServerStatus: vi.fn(),
  getConversations: vi.fn(),
  getConversation: vi.fn(),
  getChatSettings: vi.fn(),
  getTranscriptionCapabilities: vi.fn(),
  getRealtimeCapabilities: vi.fn(),
  startRealtime: vi.fn(),
  streamRealtime: vi.fn(),
  endRealtime: vi.fn(),
  transcribeAudio: vi.fn(),
  getCodexProviderStatus: vi.fn(),
  startCodexDeviceLogin: vi.fn(),
  getCodexDeviceLogin: vi.fn(),
  cancelCodexDeviceLogin: vi.fn(),
  getCopilotProviderStatus: vi.fn(),
  startCopilotDeviceLogin: vi.fn(),
  getCopilotDeviceLogin: vi.fn(),
  cancelCopilotDeviceLogin: vi.fn(),
  getAnthropicProviderStatus: vi.fn(),
  startAnthropicOAuthLogin: vi.fn(),
  completeAnthropicOAuthLogin: vi.fn(),
  cancelAnthropicOAuthLogin: vi.fn(),
  getRunners: vi.fn(),
  getProjects: vi.fn(),
  addPanelFromTemplate: vi.fn(),
  getPanelTemplates: vi.fn(),
  getProjectPanels: vi.fn(),
  getProjectSidebar: vi.fn(),
  getProjectPanelVersions: vi.fn(),
  watchProject: vi.fn(),
  createProject: vi.fn(),
  updateProject: vi.fn(),
  deleteProject: vi.fn(),
  setConversationProject: vi.fn(),
  getSlashCommands: vi.fn(),
  streamChat: vi.fn(),
  streamConversation: vi.fn(),
  getCWDHints: vi.fn(),
  getGitDiff: vi.fn(),
  steerConversation: vi.fn(),
  stopConversation: vi.fn(),
  discardDraftWorkspace: vi.fn(),
  heartbeatDraftWorkspace: vi.fn(),
  deleteConversation: vi.fn(),
  forkConversation: vi.fn(),
  respondToUIInput: vi.fn(),
}));

export const {
  getWebPlugins: mockGetWebPlugins,
  pluginRunner: mockPluginRunner,
  reportWebPluginError: mockReportWebPluginError,
  getAuthPrincipal: mockGetAuthPrincipal,
  getServerStatus: mockGetServerStatus,
  getConversations: mockGetConversations,
  getConversation: mockGetConversation,
  getChatSettings: mockGetChatSettings,
  getTranscriptionCapabilities: mockGetTranscriptionCapabilities,
  getRealtimeCapabilities: mockGetRealtimeCapabilities,
  startRealtime: mockStartRealtime,
  streamRealtime: mockStreamRealtime,
  endRealtime: mockEndRealtime,
  transcribeAudio: mockTranscribeAudio,
  getCodexProviderStatus: mockGetCodexProviderStatus,
  startCodexDeviceLogin: mockStartCodexDeviceLogin,
  getCodexDeviceLogin: mockGetCodexDeviceLogin,
  cancelCodexDeviceLogin: mockCancelCodexDeviceLogin,
  getCopilotProviderStatus: mockGetCopilotProviderStatus,
  startCopilotDeviceLogin: mockStartCopilotDeviceLogin,
  getCopilotDeviceLogin: mockGetCopilotDeviceLogin,
  cancelCopilotDeviceLogin: mockCancelCopilotDeviceLogin,
  getAnthropicProviderStatus: mockGetAnthropicProviderStatus,
  startAnthropicOAuthLogin: mockStartAnthropicOAuthLogin,
  completeAnthropicOAuthLogin: mockCompleteAnthropicOAuthLogin,
  cancelAnthropicOAuthLogin: mockCancelAnthropicOAuthLogin,
  getRunners: mockGetRunners,
  getProjects: mockGetProjects,
  addPanelFromTemplate: mockAddPanelFromTemplate,
  getPanelTemplates: mockGetPanelTemplates,
  getProjectPanels: mockGetProjectPanels,
  getProjectSidebar: mockGetProjectSidebar,
  getProjectPanelVersions: mockGetProjectPanelVersions,
  watchProject: mockWatchProject,
  createProject: mockCreateProject,
  updateProject: mockUpdateProject,
  deleteProject: mockDeleteProject,
  setConversationProject: mockSetConversationProject,
  getSlashCommands: mockGetSlashCommands,
  streamChat: mockStreamChat,
  streamConversation: mockStreamConversation,
  getCWDHints: mockGetCWDHints,
  getGitDiff: mockGetGitDiff,
  steerConversation: mockSteerConversation,
  stopConversation: mockStopConversation,
  discardDraftWorkspace: mockDiscardDraftWorkspace,
  heartbeatDraftWorkspace: mockHeartbeatDraftWorkspace,
  deleteConversation: mockDeleteConversation,
  forkConversation: mockForkConversation,
  respondToUIInput: mockRespondToUIInput,
} = apiMocks;

export const mockNavigate = vi.fn();

let routeParams: { id?: string } = {};

export const setRouteParams = (params: { id?: string }) => {
  routeParams = params;
};

export const makeConversation = (
  id: string,
  overrides: Partial<Conversation> = {}
): Conversation => ({
  id,
  createdAt: '2024-01-01T00:00:00Z',
  updatedAt: '2024-01-01T00:00:00Z',
  messageCount: 1,
  ...overrides,
});

export const conversationList = (
  conversations: Conversation[],
  overrides: Partial<ConversationListResponse> = {}
): ConversationListResponse => ({
  conversations,
  total: conversations.length,
  hasMore: false,
  limit: 100,
  offset: 0,
  ...overrides,
});

export function createDeferred<T>() {
  let resolve!: (value: T) => void;
  let reject!: (error: Error) => void;
  const promise = new Promise<T>((fulfill, fail) => {
    resolve = fulfill;
    reject = fail;
  });
  return { promise, resolve, reject };
}

export interface ControlledChatStream {
  conversationId: string;
  onEvent: (event: ChatStreamEvent) => void;
  signal: AbortSignal;
  resolve: () => void;
  reject: (error: Error) => void;
}

// Keep submitted turns and observers independent: closing an observer does not finish a turn.
export const captureSubmittedStreams = () => {
  const streams: ControlledChatStream[] = [];
  mockStreamChat.mockImplementation(
    ({ conversationId }, options) =>
      new Promise<void>((resolve, reject) => {
        streams.push({ ...options, conversationId, resolve, reject });
      })
  );
  return streams;
};

export const captureConversationStreams = () => {
  const streams: ControlledChatStream[] = [];
  mockStreamConversation.mockImplementation(
    (conversationId, options) =>
      new Promise<void>((resolve, reject) => {
        streams.push({ ...options, conversationId, resolve, reject });
      })
  );
  return streams;
};

export const makeRunner = (overrides: Partial<Runner> = {}): Runner => ({
  id: 'runner-1',
  displayName: 'kodelet-gpu',
  host: {
    instanceId: 'host-1',
    hostname: 'worker',
    os: 'linux',
    arch: 'amd64',
  },
  workspace: { path: '/runner/kodelet', name: 'kodelet' },
  manifestChanged: false,
  status: 'idle',
  connected: true,
  workspaceSessionCleanup: true,
  generation: 1,
  ...overrides,
});

export const selectNewChatOption = (
  label: 'Project' | 'Profile' | 'Model' | 'Reasoning effort' | 'Environment',
  value: string
) => {
  fireEvent.click(screen.getByRole('combobox', { name: label }));
  const option = within(screen.getByRole('listbox', { name: label }))
    .getAllByRole('option')
    .find((item) => item.dataset.value === value);
  assert.isDefined(option, `Expected ${label} option ${value}`);
  fireEvent.click(option);
};

export const selectWorkspaceRunner = () => selectNewChatOption('Environment', 'runner-1');

/** Opens the new chat settings from the new chat tab's menu. */
export const openNewChatSettings = () => {
  fireEvent.click(screen.getByRole('button', { name: 'New chat actions' }));
  fireEvent.click(screen.getByRole('menuitem', { name: 'Config' }));
};

export const getActiveTab = () => screen.getByRole('tab', { selected: true });

/** Opens the active tab's menu; it holds the copy and close actions. */
export const openActiveTabMenu = () =>
  fireEvent.click(screen.getByRole('button', { name: 'Current tab actions' }));

/** Waits for a saved chat to finish loading; its composer is only shown after that. */
export const waitForComposer = () => screen.findByPlaceholderText('Ask kodelet...');

export const sendChatMessage = (message: string) => {
  fireEvent.change(screen.getByPlaceholderText('Ask kodelet...'), { target: { value: message } });
  fireEvent.click(screen.getByRole('button', { name: 'Send' }));
};

export const renderChatWithRunner = async (page = <ChatPage />) => {
  const result = render(page);
  await flushAsyncUpdates();
  openNewChatSettings();
  selectWorkspaceRunner();
  await flushAsyncUpdates();
  fireEvent.click(screen.getByRole('button', { name: 'Start' }));
  await flushAsyncUpdates();
  return result;
};

export const flushAsyncUpdates = async () => {
  await act(async () => {
    await Promise.resolve();
    await Promise.resolve();
  });
};

export const runCwdSuggestionDebounce = async () => {
  await act(async () => {
    vi.advanceTimersByTime(150);
    await Promise.resolve();
    await Promise.resolve();
  });
};

export const flushCwdBlurTimer = async () => {
  await act(async () => {
    vi.advanceTimersByTime(120);
    await Promise.resolve();
  });
};

export const stubImageFileReader = (dataUrl: string) => {
  vi.stubGlobal(
    'FileReader',
    class {
      result: string | ArrayBuffer | null = null;
      error: DOMException | null = null;
      onload: null | (() => void) = null;
      onerror: null | (() => void) = null;

      readAsDataURL() {
        this.result = dataUrl;
        this.onload?.();
      }
    }
  );
};

vi.mock('react-router', async () => {
  const actual = await vi.importActual<typeof import('react-router')>('react-router');

  return {
    ...actual,
    useNavigate: () => mockNavigate,
    useParams: () => routeParams,
  };
});

vi.mock('../services/api', () => ({ default: apiMocks }));

export const waitForTerminalAccess = async () => {
  await waitFor(() => expect(mockGetAuthPrincipal).toHaveBeenCalled());
  await act(async () => {
    await Promise.resolve();
  });
};

export const startOptimisticRemoteConversation = async ({
  runner = makeRunner(),
  message = 'first attempt',
}: {
  runner?: Runner;
  message?: string;
} = {}) => {
  mockGetRunners.mockResolvedValue({ runners: [runner] });
  const { rerender } = render(<ChatPage />);
  await waitFor(() => expect(mockGetRunners).toHaveBeenCalled());
  fireEvent.click(screen.getByTestId('sidebar-new-chat-button'));
  selectNewChatOption('Environment', runner.id);
  fireEvent.change(screen.getByLabelText('Working directory'), {
    target: { value: '../other-project' },
  });
  await flushAsyncUpdates();
  fireEvent.click(screen.getByRole('button', { name: 'Start' }));
  await flushAsyncUpdates();
  sendChatMessage(message);

  await waitFor(() => expect(mockStreamChat).toHaveBeenCalledTimes(1));
  const conversationId = mockStreamChat.mock.calls[0]?.[0]?.conversationId as string | undefined;
  if (!conversationId) {
    throw new Error('expected a preallocated conversation id');
  }
  setRouteParams({ id: conversationId });
  rerender(<ChatPage />);
  await flushAsyncUpdates();
  return conversationId;
};

export const setupChatPageTests = () => {
  afterEach(() => {
    // Notifications are mounted outside the React root and own their dismissal timers.
    for (const button of screen.queryAllByRole('button', { name: 'Dismiss notification' })) {
      button.click();
    }
    vi.unstubAllGlobals();
  });

  beforeEach(() => {
    vi.clearAllMocks();
    // Clear implementations and queued responses, not just call history, between scenarios.
    for (const mock of Object.values(apiMocks)) mock.mockReset();
    mockGetRealtimeCapabilities.mockResolvedValue({ enabled: false, available: false });
    mockEndRealtime.mockResolvedValue(undefined);
    mockGetTranscriptionCapabilities.mockResolvedValue({
      enabled: false,
      available: false,
      maxAudioBytes: 20 * 1024 * 1024,
      maxDurationSeconds: 120,
      mimeTypes: ['audio/webm', 'audio/mp4', 'audio/ogg', 'audio/wav'],
    });
    mockNavigate.mockReset();
    setRouteParams({});
    window.localStorage.clear();
    window.sessionStorage.clear();
    window.HTMLElement.prototype.scrollIntoView = vi.fn();
    vi.stubGlobal(
      'ResizeObserver',
      class {
        observe = vi.fn();
        disconnect = vi.fn();
      }
    );
    mockGetAuthPrincipal.mockResolvedValue({ id: 'anonymous', roles: ['admin'] });
    mockGetServerStatus.mockResolvedValue({
      version: '1.2.3',
      apiReady: true,
      embeddedRunner: { enabled: false, ready: false },
    });
    mockGetCodexProviderStatus.mockResolvedValue({ provider: 'codex', connected: false });
    mockCancelCodexDeviceLogin.mockResolvedValue(undefined);
    mockGetCopilotProviderStatus.mockResolvedValue({ provider: 'copilot', connected: false });
    mockCancelCopilotDeviceLogin.mockResolvedValue(undefined);
    mockGetAnthropicProviderStatus.mockResolvedValue({
      provider: 'anthropic',
      connected: false,
    });
    mockCancelAnthropicOAuthLogin.mockResolvedValue(undefined);
    mockGetProjects.mockResolvedValue([]);
    mockGetProjectPanels.mockResolvedValue([]);
    mockGetProjectSidebar.mockResolvedValue([]);
    mockGetProjectPanelVersions.mockResolvedValue([]);
    mockWatchProject.mockReturnValue(new Promise(() => {}));
    mockGetRunners.mockResolvedValue({
      runners: [
        makeRunner({
          workspaceDiscovery: true,
          workspaceTerminal: true,
          workspaceGitDiff: true,
        }),
      ],
    });
    mockGetChatSettings.mockImplementation((profile?: string) => {
      const selectedProfile = profile || 'work';
      const reasoningSettings =
        selectedProfile === 'anthropic'
          ? {
              reasoningEffort: 'max',
              reasoningEffortOptions: ['medium', 'high', 'max'],
            }
          : selectedProfile === 'restricted'
            ? {
                reasoningEffort: 'low',
                reasoningEffortOptions: ['low'],
              }
            : {
                reasoningEffort: 'medium',
                reasoningEffortOptions: ['low', 'medium', 'high'],
              };

      return Promise.resolve({
        currentProfile: selectedProfile,
        defaultCWD: '/workspace/default',
        profiles: [
          { name: 'default', scope: 'global' },
          { name: 'work', scope: 'global', active: true },
          { name: 'anthropic', scope: 'global' },
          { name: 'restricted', scope: 'global' },
        ],
        ...reasoningSettings,
      });
    });
    mockGetConversations.mockResolvedValue({
      conversations: [],
      hasMore: false,
      total: 0,
      limit: 10,
      offset: 0,
    });
    mockGetSlashCommands.mockResolvedValue({
      commands: [
        {
          name: 'goal',
          description: 'Set active goal',
          hint: 'objective',
          placeholder: '/goal <objective>',
        },
        {
          name: 'review',
          description: 'Review local git changes',
          hint: '[focus="correctness, tests" target=HEAD] additional instructions',
          placeholder: '/review [focus="correctness, tests" target=HEAD] additional instructions',
        },
        {
          name: 'init',
          description: 'Initialize repository context',
          hint: 'additional instructions (optional)',
        },
        {
          name: 'github/pr',
          description: 'Draft a pull request',
          hint: 'target=main additional instructions',
          placeholder: '/github/pr target=main additional instructions',
        },
        {
          name: 'intro',
          description: 'Write a personal introduction',
          hint: '[name=<value> occupation=<value>] additional instructions',
          placeholder: '/intro [name=<value> occupation=<value>] additional instructions',
        },
      ],
    });
    mockSteerConversation.mockResolvedValue({
      success: true,
      conversation_id: 'conv-123',
      queued: false,
    });
    mockStreamConversation.mockRejectedValue(new Error('conversation is not actively streaming'));
    mockStopConversation.mockResolvedValue({
      success: true,
      conversation_id: 'conv-123',
      stopped: true,
    });
    mockDeleteConversation.mockResolvedValue(undefined);
    mockDiscardDraftWorkspace.mockResolvedValue(undefined);
    mockHeartbeatDraftWorkspace.mockResolvedValue(undefined);
    mockForkConversation.mockResolvedValue({
      success: true,
      conversation_id: 'conv-copy-123',
    });
    mockRespondToUIInput.mockResolvedValue({ success: true });
    mockGetCWDHints.mockResolvedValue({
      hints: [{ path: '/workspace/default' }],
    });
    mockGetGitDiff.mockResolvedValue({
      cwd: '/workspace/default',
      diff: 'diff --git a/file.txt b/file.txt\n--- a/file.txt\n+++ b/file.txt\n@@ -1 +1 @@\n-old\n+new\n',
      has_diff: true,
      git_root: '/workspace/default',
      exit_code: 0,
    });
  });
};
