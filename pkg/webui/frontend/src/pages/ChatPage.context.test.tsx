import { act, fireEvent, render, screen, waitFor, within } from '@testing-library/react';
import { beforeEach, describe, expect, it, vi } from 'vitest';
import type { ChatSettings, Runner } from '../types';
import {
  ChatPage,
  flushAsyncUpdates,
  flushCwdBlurTimer,
  getActiveTab,
  makeRunner,
  mockGetChatSettings,
  mockGetConversation,
  mockGetConversations,
  mockGetCWDHints,
  mockGetRunners,
  mockGetSlashCommands,
  mockNavigate,
  mockStreamChat,
  openActiveTabMenu,
  openNewChatSettings,
  runCwdSuggestionDebounce,
  selectNewChatOption,
  selectWorkspaceRunner,
  setRouteParams,
  setupChatPageTests,
  waitForTerminalAccess,
} from './ChatPage.testSupport';

describe('ChatPage working directories and runner selection', () => {
  setupChatPageTests();

  it('shows cwd suggestions and applies a clicked suggestion', async () => {
    vi.useFakeTimers();

    mockGetCWDHints.mockImplementation((query: string) => {
      if (query === '/workspace/ko') {
        return Promise.resolve({
          hints: [{ path: '/workspace/kodelet' }, { path: '/workspace/koala' }],
        });
      }
      return Promise.resolve({
        hints: [{ path: '/workspace/default' }],
      });
    });
    mockStreamChat.mockResolvedValue(undefined);

    try {
      render(<ChatPage />);
      await flushAsyncUpdates();

      expect(mockGetChatSettings).toHaveBeenCalled();

      fireEvent.click(screen.getByTestId('sidebar-new-chat-button'));
      selectWorkspaceRunner();
      await flushAsyncUpdates();
      const settingsRequests = mockGetChatSettings.mock.calls.length;
      const cwdInput = screen.getByLabelText('Working directory');
      fireEvent.focus(cwdInput);
      expect(screen.queryByTestId('cwd-suggestions')).not.toBeInTheDocument();
      fireEvent.change(cwdInput, { target: { value: '/workspace/ko' } });
      await runCwdSuggestionDebounce();
      expect(mockGetChatSettings).toHaveBeenCalledTimes(settingsRequests);
      expect(screen.getByRole('button', { name: 'Start' })).toBeEnabled();

      expect(mockGetCWDHints).toHaveBeenLastCalledWith('/workspace/ko', {
        runnerId: 'runner-1',
        environmentProfile: '',
        profile: 'work',
      });
      expect(screen.getByTestId('cwd-suggestions')).toBeInTheDocument();

      fireEvent.mouseDown(screen.getByTestId('cwd-suggestion-0'));
      fireEvent.click(screen.getByTestId('cwd-suggestion-0'));
      expect(screen.getByTestId('new-chat-dialog')).toBeInTheDocument();
      expect(screen.queryByTestId('cwd-suggestions')).not.toBeInTheDocument();
      expect(mockGetCWDHints).not.toHaveBeenLastCalledWith('/workspace/kodelet', expect.anything());
      fireEvent.click(screen.getByRole('button', { name: 'Start' }));
      await flushAsyncUpdates();
      expect(screen.queryByTestId('new-chat-dialog')).not.toBeInTheDocument();
      expect(getActiveTab()).toHaveAttribute('title', 'New chat\n/workspace/kodelet');
      await flushCwdBlurTimer();
    } finally {
      vi.useRealTimers();
    }
  });

  it('supports keyboard selection for cwd suggestions', async () => {
    vi.useFakeTimers();

    mockGetCWDHints.mockImplementation((query: string) => {
      if (query === '/workspace/ko') {
        return Promise.resolve({
          hints: [{ path: '/workspace/kodelet' }, { path: '/workspace/koala' }],
        });
      }
      return Promise.resolve({
        hints: [{ path: '/workspace/default' }],
      });
    });

    try {
      render(<ChatPage />);
      await flushAsyncUpdates();

      expect(mockGetChatSettings).toHaveBeenCalled();

      fireEvent.click(screen.getByTestId('sidebar-new-chat-button'));
      selectWorkspaceRunner();
      const cwdInput = screen.getByLabelText('Working directory');
      fireEvent.focus(cwdInput);
      expect(screen.queryByTestId('cwd-suggestions')).not.toBeInTheDocument();
      fireEvent.change(cwdInput, { target: { value: '/workspace/ko' } });
      await runCwdSuggestionDebounce();

      expect(screen.getByTestId('cwd-suggestions')).toBeInTheDocument();

      fireEvent.keyDown(cwdInput, { key: 'ArrowDown' });
      fireEvent.keyDown(cwdInput, { key: 'Enter' });
      await flushAsyncUpdates();
      fireEvent.click(screen.getByRole('button', { name: 'Start' }));

      expect(getActiveTab()).toHaveAttribute('title', 'New chat\n/workspace/kodelet');
      await flushCwdBlurTimer();
    } finally {
      vi.useRealTimers();
    }
  });

  it('supports tab completion for cwd suggestions', async () => {
    vi.useFakeTimers();

    mockGetCWDHints.mockImplementation((query: string) => {
      if (query === '/workspace/ko') {
        return Promise.resolve({
          hints: [{ path: '/workspace/kodelet' }, { path: '/workspace/koala' }],
        });
      }
      return Promise.resolve({
        hints: [{ path: '/workspace/default' }],
      });
    });

    try {
      render(<ChatPage />);
      await flushAsyncUpdates();

      expect(mockGetChatSettings).toHaveBeenCalled();

      fireEvent.click(screen.getByTestId('sidebar-new-chat-button'));
      selectWorkspaceRunner();
      const cwdInput = screen.getByLabelText('Working directory');
      fireEvent.focus(cwdInput);
      fireEvent.change(cwdInput, { target: { value: '/workspace/ko' } });
      await runCwdSuggestionDebounce();

      expect(screen.getByTestId('cwd-suggestions')).toBeInTheDocument();

      fireEvent.keyDown(cwdInput, { key: 'Tab' });
      expect(screen.queryByTestId('cwd-suggestions')).not.toBeInTheDocument();
      expect(cwdInput).toHaveValue('/workspace/kodelet');
      await flushAsyncUpdates();
      fireEvent.click(screen.getByRole('button', { name: 'Start' }));

      expect(getActiveTab()).toHaveAttribute('title', 'New chat\n/workspace/kodelet');
      await flushCwdBlurTimer();
    } finally {
      vi.useRealTimers();
    }
  });

  it('narrows open cwd suggestions while typing and tabs to the visible top match', async () => {
    vi.useFakeTimers();
    mockGetCWDHints.mockImplementation((query: string) =>
      Promise.resolve({
        hints:
          query === 'ko'
            ? [{ path: '/workspace/koala' }, { path: '/workspace/kodelet' }, { path: '/.kodelet' }]
            : [],
      })
    );

    try {
      render(<ChatPage />);
      await flushAsyncUpdates();
      fireEvent.click(screen.getByTestId('sidebar-new-chat-button'));
      selectWorkspaceRunner();
      const cwdInput = screen.getByLabelText('Working directory');
      fireEvent.focus(cwdInput);
      fireEvent.change(cwdInput, { target: { value: 'ko' } });
      await runCwdSuggestionDebounce();
      expect(screen.getAllByRole('option')).toHaveLength(3);

      // The list stays open and narrows before the debounced request for 'kode' runs.
      fireEvent.change(cwdInput, { target: { value: 'kode' } });
      expect(screen.getAllByRole('option').map((option) => option.textContent)).toEqual([
        '/workspace/kodelet',
        '/.kodelet',
      ]);
      fireEvent.keyDown(cwdInput, { key: 'Tab' });
      expect(cwdInput).toHaveValue('/workspace/kodelet');
      expect(screen.queryByTestId('cwd-suggestions')).not.toBeInTheDocument();
      await runCwdSuggestionDebounce();
      expect(mockGetCWDHints).not.toHaveBeenCalledWith('kode', expect.anything());
      await flushCwdBlurTimer();
    } finally {
      vi.useRealTimers();
    }
  });

  it('keeps open cwd suggestions and their highlight across runner refreshes', async () => {
    vi.useFakeTimers();
    mockGetRunners.mockImplementation(() =>
      Promise.resolve({ runners: [makeRunner({ workspaceDiscovery: true })] })
    );
    mockGetCWDHints.mockResolvedValue({
      hints: [{ path: '/workspace/kodelet' }, { path: '/workspace/koala' }],
    });

    try {
      render(<ChatPage />);
      await flushAsyncUpdates();
      fireEvent.click(screen.getByTestId('sidebar-new-chat-button'));
      selectWorkspaceRunner();
      const cwdInput = screen.getByLabelText('Working directory');
      fireEvent.focus(cwdInput);
      fireEvent.change(cwdInput, { target: { value: '/workspace/ko' } });
      await runCwdSuggestionDebounce();
      fireEvent.keyDown(cwdInput, { key: 'ArrowDown' });
      fireEvent.keyDown(cwdInput, { key: 'ArrowDown' });
      const runnerRequests = mockGetRunners.mock.calls.length;
      const hintRequests = mockGetCWDHints.mock.calls.length;

      await act(async () => {
        vi.advanceTimersByTime(5000);
        await Promise.resolve();
        await Promise.resolve();
      });
      await runCwdSuggestionDebounce();

      expect(mockGetRunners.mock.calls.length).toBeGreaterThan(runnerRequests);
      expect(mockGetCWDHints).toHaveBeenCalledTimes(hintRequests);
      expect(screen.getByTestId('cwd-suggestion-1')).toHaveAttribute('aria-selected', 'true');

      // Escape closes the list first and leaves the dialog open.
      fireEvent.keyDown(cwdInput, { key: 'Escape' });
      expect(screen.queryByTestId('cwd-suggestions')).not.toBeInTheDocument();
      expect(screen.getByTestId('new-chat-dialog')).toBeInTheDocument();
      fireEvent.keyDown(cwdInput, { key: 'Escape' });
      expect(screen.queryByTestId('new-chat-dialog')).not.toBeInTheDocument();
    } finally {
      vi.useRealTimers();
    }
  });

  it('keeps the latest cwd suggestions when earlier requests resolve later', async () => {
    vi.useFakeTimers();

    const createDeferred = <T,>() => {
      let resolve!: (value: T) => void;
      const promise = new Promise<T>((resolvePromise) => {
        resolve = resolvePromise;
      });
      return { promise, resolve };
    };

    const initialRequest = createDeferred<{ hints: Array<{ path: string }> }>();
    const typedRequest = createDeferred<{ hints: Array<{ path: string }> }>();

    mockGetCWDHints.mockImplementation((query: string) => {
      if (query === '/workspace/default') {
        return initialRequest.promise;
      }
      if (query === '/workspace/ko') {
        return typedRequest.promise;
      }
      return Promise.resolve({ hints: [] });
    });

    try {
      render(<ChatPage />);

      await act(async () => {
        await Promise.resolve();
        await Promise.resolve();
      });
      expect(mockGetChatSettings).toHaveBeenCalled();
      expect(mockGetCWDHints).not.toHaveBeenCalled();

      fireEvent.click(screen.getByTestId('sidebar-new-chat-button'));
      selectWorkspaceRunner();
      const cwdInput = screen.getByLabelText('Working directory');
      fireEvent.focus(cwdInput);
      fireEvent.change(cwdInput, { target: { value: '/workspace/default' } });
      await runCwdSuggestionDebounce();
      fireEvent.change(cwdInput, { target: { value: '/workspace/ko' } });

      await act(async () => {
        vi.runOnlyPendingTimers();
      });

      expect(mockGetCWDHints).toHaveBeenLastCalledWith('/workspace/ko', {
        runnerId: 'runner-1',
        environmentProfile: '',
        profile: 'work',
      });

      await act(async () => {
        typedRequest.resolve({ hints: [{ path: '/workspace/kodelet' }] });
        await Promise.resolve();
        await Promise.resolve();
      });

      expect(screen.getByText('/workspace/kodelet')).toBeInTheDocument();

      await act(async () => {
        initialRequest.resolve({ hints: [{ path: '/workspace/default' }] });
        await Promise.resolve();
        await Promise.resolve();
      });

      expect(screen.queryByTestId('cwd-suggestion-1')).not.toBeInTheDocument();
      expect(screen.getByTestId('cwd-suggestion-0')).toHaveTextContent('/workspace/kodelet');
    } finally {
      vi.useRealTimers();
    }
  });

  it.each([false, true])('waits for committed directory discovery (cancel: %s)', async (cancel) => {
    const defaults = await mockGetChatSettings();
    let resolveSettings!: (settings: ChatSettings) => void;
    const pendingSettings = new Promise<ChatSettings>((resolve) => {
      resolveSettings = resolve;
    });
    mockGetChatSettings.mockImplementation(
      (_profile?: string, _runnerId?: string, workspace?: { cwd?: string }) =>
        workspace?.cwd === '/workspace/next' ? pendingSettings : Promise.resolve(defaults)
    );
    render(<ChatPage />);
    await flushAsyncUpdates();
    fireEvent.click(screen.getByTestId('sidebar-new-chat-button'));
    selectWorkspaceRunner();
    await flushAsyncUpdates();
    const before = mockGetChatSettings.mock.calls.length;
    const directory = screen.getByLabelText('Working directory');
    fireEvent.change(directory, { target: { value: '/workspace/next' } });
    expect(mockGetChatSettings).toHaveBeenCalledTimes(before);
    fireEvent.blur(directory);
    fireEvent.click(screen.getByRole('button', { name: 'Start' }));
    expect(mockGetChatSettings).toHaveBeenCalledTimes(before + 1);
    expect(screen.getByTestId('new-chat-dialog')).toBeInTheDocument();
    if (cancel) fireEvent.click(screen.getByRole('button', { name: 'Cancel' }));
    await act(async () => resolveSettings(defaults));
    expect(screen.queryByTestId('new-chat-dialog')).not.toBeInTheDocument();
    if (cancel) {
      expect(getActiveTab().getAttribute('title')).not.toContain('/workspace/next');
    } else {
      expect(getActiveTab()).toHaveAttribute('title', 'New chat\n/workspace/next');
    }
  });

  it('submits a relative directory typed naturally', async () => {
    mockStreamChat.mockResolvedValue(undefined);

    render(<ChatPage />);

    await waitFor(() => expect(mockGetChatSettings).toHaveBeenCalled());

    fireEvent.click(screen.getByTestId('sidebar-new-chat-button'));
    selectWorkspaceRunner();
    fireEvent.change(screen.getByLabelText('Working directory'), {
      target: { value: 'kodelet-website' },
    });
    await flushAsyncUpdates();
    fireEvent.click(screen.getByRole('button', { name: 'Start' }));
    await flushAsyncUpdates();
    fireEvent.change(screen.getByPlaceholderText('Ask kodelet...'), {
      target: { value: 'hello' },
    });
    fireEvent.click(screen.getByRole('button', { name: 'Send' }));

    await waitFor(() => expect(mockStreamChat).toHaveBeenCalled());
    expect(mockStreamChat).toHaveBeenCalledWith(
      expect.objectContaining({ cwd: 'kodelet-website' }),
      expect.any(Object)
    );
  });

  it('selects a remote runner and sends an explicit runner-host cwd', async () => {
    mockGetRunners.mockResolvedValue({
      runners: [makeRunner()],
    });
    mockStreamChat.mockResolvedValue(undefined);

    render(<ChatPage />);
    await waitFor(() => expect(mockGetRunners).toHaveBeenCalled());
    await waitForTerminalAccess();
    fireEvent.click(screen.getByTestId('sidebar-new-chat-button'));
    selectWorkspaceRunner();
    fireEvent.change(screen.getByLabelText('Runner profile'), {
      target: { value: 'gpu' },
    });
    const cwdInput = screen.getByLabelText('Working directory');
    expect(cwdInput).toHaveAttribute('placeholder', '/runner/kodelet');
    fireEvent.change(cwdInput, { target: { value: '/runner/other-project' } });
    await flushAsyncUpdates();
    fireEvent.click(screen.getByRole('button', { name: 'Start' }));
    await flushAsyncUpdates();
    expect(screen.queryByTestId('workspace-tools-shell')).not.toBeInTheDocument();

    fireEvent.change(screen.getByPlaceholderText('Ask kodelet...'), {
      target: { value: 'hello remotely' },
    });
    fireEvent.click(screen.getByRole('button', { name: 'Send' }));

    await waitFor(() => expect(mockStreamChat).toHaveBeenCalled());
    expect(mockStreamChat).toHaveBeenCalledWith(
      expect.objectContaining({
        runnerId: 'runner-1',
        environmentProfile: 'gpu',
        cwd: '/runner/other-project',
        clientCapabilities: {
          interactiveUI: true,
          persistentWidgets: true,
          persistentSurfaces: false,
        },
      }),
      expect.any(Object)
    );
  });

  it('refreshes slash discovery when only the model profile changes', async () => {
    const runnerId = 'runner-1';
    vi.useFakeTimers();
    mockGetRunners.mockResolvedValue({ runners: [makeRunner({ workspaceDiscovery: true })] });
    mockGetSlashCommands.mockImplementation((_cwd: string, target?: { profile?: string }) =>
      Promise.resolve({
        commands: [{ name: `${target?.profile}-command`, description: 'Profile command' }],
      })
    );
    try {
      render(<ChatPage />);
      await flushAsyncUpdates();
      fireEvent.click(screen.getByTestId('sidebar-new-chat-button'));
      selectNewChatOption('Environment', runnerId);
      await flushAsyncUpdates();
      fireEvent.click(screen.getByRole('button', { name: 'Start' }));
      await flushAsyncUpdates();
      fireEvent.change(screen.getByTestId('composer-textarea'), { target: { value: '/' } });
      expect(screen.getByText('/work-command')).toBeInTheDocument();

      const cwd = '/runner/kodelet';
      for (const profile of ['anthropic', 'default']) {
        fireEvent.click(screen.getByTestId('composer-context-button'));
        mockGetSlashCommands.mockClear();
        selectNewChatOption('Profile', profile);
        await flushAsyncUpdates();
        expect(mockGetSlashCommands).not.toHaveBeenCalled();
        fireEvent.click(screen.getByRole('button', { name: 'Start' }));
        await flushAsyncUpdates();

        expect(mockGetSlashCommands).toHaveBeenCalledTimes(1);
        expect(mockGetSlashCommands).toHaveBeenLastCalledWith(cwd, {
          runnerId,
          conversationId: undefined,
          environmentProfile: '',
          profile,
        });
        expect(screen.getByText(`/${profile}-command`)).toBeInTheDocument();
        expect(screen.queryByText('/work-command')).not.toBeInTheDocument();
      }
    } finally {
      vi.useRealTimers();
    }
  });

  it.each([
    'anthropic',
    'default',
  ])('discovers runner commands and directory hints with model profile %s', async (profile) => {
    vi.useFakeTimers();
    mockGetRunners.mockResolvedValue({ runners: [makeRunner({ workspaceDiscovery: true })] });
    mockGetCWDHints.mockResolvedValue({ hints: [{ path: '/runner/selected-project' }] });
    try {
      render(<ChatPage />);
      await flushAsyncUpdates();
      fireEvent.click(screen.getByTestId('sidebar-new-chat-button'));
      selectWorkspaceRunner();
      fireEvent.change(screen.getByLabelText('Runner profile'), { target: { value: 'review' } });
      selectNewChatOption('Profile', profile);
      const cwdInput = screen.getByLabelText('Working directory');
      fireEvent.focus(cwdInput);
      fireEvent.change(cwdInput, { target: { value: '~/proj' } });
      await runCwdSuggestionDebounce();
      expect(mockGetCWDHints).toHaveBeenLastCalledWith('~/proj', {
        runnerId: 'runner-1',
        environmentProfile: 'review',
        profile,
      });
      expect(screen.getByTestId('cwd-suggestions')).toHaveTextContent('/runner/selected-project');
      fireEvent.click(screen.getByText('/runner/selected-project'));
      await flushAsyncUpdates();
      fireEvent.click(screen.getByRole('button', { name: 'Start' }));
      await flushAsyncUpdates();
      expect(mockGetSlashCommands).toHaveBeenLastCalledWith('/runner/selected-project', {
        runnerId: 'runner-1',
        conversationId: undefined,
        environmentProfile: 'review',
        profile,
      });
    } finally {
      vi.useRealTimers();
    }
  });

  it.each([
    {
      runnerId: 'runner-1',
      label: 'Runner profile',
      value: 'new',
      profile: 'work',
      environmentProfile: 'new',
    },
    {
      runnerId: 'runner-1',
      label: 'Profile',
      value: 'default',
      profile: 'default',
      environmentProfile: '',
    },
  ])('discards pending directory hints after $label changes ($runnerId)', async ({
    runnerId,
    label,
    value,
    profile,
    environmentProfile,
  }) => {
    vi.useFakeTimers();
    mockGetRunners.mockResolvedValue({ runners: [makeRunner({ workspaceDiscovery: true })] });
    let resolveOldHints: ((result: { hints: { path: string }[] }) => void) | undefined;
    mockGetCWDHints
      .mockImplementationOnce(
        () =>
          new Promise((resolve) => {
            resolveOldHints = resolve;
          })
      )
      .mockResolvedValue({ hints: [{ path: '/runner/new-profile' }] });
    try {
      render(<ChatPage />);
      await flushAsyncUpdates();
      fireEvent.click(screen.getByTestId('sidebar-new-chat-button'));
      selectNewChatOption('Environment', runnerId);
      const cwdInput = screen.getByLabelText('Working directory');
      fireEvent.focus(cwdInput);
      fireEvent.change(cwdInput, { target: { value: 'project' } });
      await runCwdSuggestionDebounce();
      expect(resolveOldHints).toBeDefined();
      if (label === 'Profile') {
        selectNewChatOption('Profile', value);
      } else {
        fireEvent.change(screen.getByLabelText(label), { target: { value } });
      }
      await act(async () => {
        resolveOldHints?.({ hints: [{ path: '/runner/old-profile' }] });
      });
      expect(screen.queryByText('/runner/old-profile')).not.toBeInTheDocument();
      fireEvent.focus(cwdInput);
      await runCwdSuggestionDebounce();
      expect(mockGetCWDHints).toHaveBeenLastCalledWith('project', {
        runnerId,
        environmentProfile,
        profile,
      });
      expect(screen.getByTestId('cwd-suggestions')).toHaveTextContent('/runner/new-profile');
    } finally {
      vi.useRealTimers();
    }
  });

  describe('embedded runner defaults', () => {
    const embeddedRunner = makeRunner({ id: 'runner-embedded', displayName: 'embedded-runner' });
    const settings: ChatSettings = {
      currentProfile: 'work',
      profiles: [{ name: 'work', scope: 'global' }],
      reasoningEffort: 'medium',
      reasoningEffortOptions: ['medium'],
      defaultRunnerId: embeddedRunner.id,
      defaultRunnerReady: true,
    };

    beforeEach(() => {
      mockGetChatSettings.mockResolvedValue(settings);
      mockGetRunners.mockResolvedValue({ runners: [makeRunner(), embeddedRunner] });
      mockStreamChat.mockResolvedValue(undefined);
    });

    it('allows prompting without setup once the embedded runner loads', async () => {
      let resolveRunners!: (value: { runners: Runner[] }) => void;
      mockGetRunners.mockReturnValueOnce(
        new Promise((resolve) => {
          resolveRunners = resolve;
        })
      );
      render(<ChatPage />);
      await flushAsyncUpdates();
      expect(screen.getByTestId('composer-textarea')).toBeDisabled();
      expect(screen.getByRole('button', { name: 'Send' })).toBeDisabled();

      await act(async () => resolveRunners({ runners: [makeRunner(), embeddedRunner] }));
      expect(screen.getByTestId('composer-textarea')).toBeEnabled();
      expect(screen.queryByTestId('new-chat-dialog')).not.toBeInTheDocument();
      fireEvent.change(screen.getByPlaceholderText('Ask kodelet...'), {
        target: { value: 'hello immediately' },
      });
      fireEvent.click(screen.getByRole('button', { name: 'Send' }));

      await waitFor(() =>
        expect(mockStreamChat).toHaveBeenCalledWith(
          expect.objectContaining({ message: 'hello immediately', runnerId: embeddedRunner.id }),
          expect.any(Object)
        )
      );
    });

    it('does not preselect an embedded runner that is not ready', async () => {
      mockGetChatSettings.mockResolvedValue({ ...settings, defaultRunnerReady: false });
      render(<ChatPage />);
      await flushAsyncUpdates();

      expect(screen.getByTestId('composer-textarea')).toBeDisabled();
      expect(screen.getByRole('button', { name: 'Send' })).toBeDisabled();
      fireEvent.click(screen.getByTestId('sidebar-new-chat-button'));
      expect(screen.getByLabelText('Environment')).toHaveTextContent('Select a workspace runner');
      expect(screen.getByRole('button', { name: 'Start' })).toBeDisabled();
    });

    it('preserves a manual runner choice until starting a new chat', async () => {
      vi.useFakeTimers();
      try {
        mockGetRunners.mockResolvedValueOnce({ runners: [makeRunner()] });
        render(<ChatPage />);
        await flushAsyncUpdates();

        fireEvent.click(screen.getByTestId('sidebar-new-chat-button'));
        selectWorkspaceRunner();
        await flushAsyncUpdates();
        await act(async () => vi.advanceTimersByTimeAsync(5000));
        expect(screen.getByLabelText('Environment')).toHaveTextContent(
          'kodelet-gpu — worker — idle'
        );

        fireEvent.click(screen.getByRole('button', { name: 'Start' }));
        await act(async () => vi.advanceTimersByTimeAsync(5000));
        openNewChatSettings();
        expect(screen.getByLabelText('Environment')).toHaveTextContent(
          'kodelet-gpu — worker — idle'
        );
        fireEvent.click(screen.getByRole('button', { name: 'Cancel' }));

        fireEvent.click(screen.getByTestId('sidebar-new-chat-button'));
        await flushAsyncUpdates();
        expect(screen.getByLabelText('Environment')).toHaveTextContent(
          'embedded-runner — worker — idle'
        );
        expect(screen.getByRole('button', { name: 'Start' })).toBeEnabled();
        fireEvent.click(screen.getByRole('button', { name: 'Cancel' }));
        expect(screen.getByTestId('composer-textarea')).toBeEnabled();
      } finally {
        vi.useRealTimers();
      }
    });
  });

  it('requires a workspace runner without a workspace-enabled setting', async () => {
    mockGetRunners.mockResolvedValue({
      runners: [
        makeRunner({
          id: 'runner-required',
          displayName: 'required-runner',
          host: {
            instanceId: 'host-required',
            hostname: 'worker',
            os: 'linux',
            arch: 'amd64',
          },
          workspace: { path: '/runner/required', name: 'required' },
        }),
      ],
    });

    render(<ChatPage />);

    await waitFor(() => expect(mockGetChatSettings).toHaveBeenCalled());
    expect(
      screen.getByText(
        'The control-plane workspace is disabled. Select a workspace runner to start a chat.'
      )
    ).toBeVisible();
    expect(screen.getByTestId('composer-textarea')).toBeDisabled();
    expect(screen.getByRole('button', { name: 'Send' })).toBeDisabled();
    expect(screen.queryByTestId('workspace-tools-shell')).not.toBeInTheDocument();
    expect(mockGetSlashCommands).not.toHaveBeenCalled();
    expect(mockGetCWDHints).not.toHaveBeenCalled();

    fireEvent.click(screen.getByTestId('sidebar-new-chat-button'));
    fireEvent.click(screen.getByRole('combobox', { name: 'Environment' }));
    expect(
      within(screen.getByRole('listbox', { name: 'Environment' })).getByRole('option', {
        name: 'Select a workspace runner',
      })
    ).toBeDisabled();
    fireEvent.click(screen.getByRole('combobox', { name: 'Environment' }));
    expect(screen.queryByLabelText('Working directory')).not.toBeInTheDocument();
    expect(screen.getByRole('button', { name: 'Start' })).toBeDisabled();

    selectNewChatOption('Environment', 'runner-required');
    expect(screen.getByLabelText('Working directory')).toHaveValue('');
    expect(screen.getByLabelText('Working directory')).toHaveAttribute(
      'placeholder',
      '/runner/required'
    );
    await flushAsyncUpdates();
    expect(screen.getByRole('button', { name: 'Start' })).toBeEnabled();
    fireEvent.click(screen.getByRole('button', { name: 'Start' }));

    expect(screen.getByTestId('composer-textarea')).toBeEnabled();
    expect(
      screen.queryByText(
        'The control-plane workspace is disabled. Select a workspace runner to start a chat.'
      )
    ).not.toBeInTheDocument();
    expect(screen.queryByTestId('workspace-tools-shell')).not.toBeInTheDocument();
    expect(mockGetSlashCommands).not.toHaveBeenCalled();
    fireEvent.click(screen.getByTestId('sidebar-new-chat-button'));
    expect(screen.getByTestId('composer-textarea')).toBeDisabled();
    expect(screen.getByLabelText('Environment')).toHaveTextContent('Select a workspace runner');
    expect(screen.queryByLabelText('Working directory')).not.toBeInTheDocument();
  });

  it('does not offer recent local workspaces in the new chat dialog', async () => {
    mockGetConversations.mockResolvedValue({
      conversations: [
        {
          id: 'conv-1',
          createdAt: '2023-01-01T00:00:00Z',
          updatedAt: '2023-01-06T00:00:00Z',
          messageCount: 1,
          cwd: '/workspace/a',
        },
      ],
      hasMore: false,
      total: 1,
      limit: 10,
      offset: 0,
    });

    render(<ChatPage />);

    await waitFor(() => {
      expect(mockGetConversations).toHaveBeenCalled();
      expect(mockGetChatSettings).toHaveBeenCalled();
    });
    fireEvent.click(screen.getByTestId('sidebar-new-chat-button'));

    expect(screen.queryByTestId('recent-workspaces')).not.toBeInTheDocument();
    expect(screen.queryByLabelText('Working directory')).not.toBeInTheDocument();
    selectWorkspaceRunner();
    await flushAsyncUpdates();
    expect(screen.getByLabelText('Working directory')).toHaveValue('');
    expect(screen.queryByTestId('recent-workspaces')).not.toBeInTheDocument();
    expect(mockGetCWDHints).not.toHaveBeenCalled();
  });

  describe('Start fresh chat', () => {
    const source = {
      id: 'conv-source',
      createdAt: '2026-05-01T00:00:00Z',
      updatedAt: '2026-05-02T00:00:00Z',
      messageCount: 1,
      summary: 'Earlier work',
      runnerId: 'runner-1',
      environmentProfile: 'review',
      cwd: '/runner/project',
      profile: 'anthropic',
      model: 'claude-pinned',
      reasoningEffort: 'high',
      messages: [{ role: 'user', content: 'hello' }],
      toolResults: {},
    };
    const listSource = () =>
      mockGetConversations.mockResolvedValue({
        conversations: [{ ...source, messages: undefined, toolResults: undefined }],
        hasMore: false,
        total: 1,
        limit: 10,
        offset: 0,
      });
    const withSettings = (extra: Partial<ChatSettings>) => {
      const settings = mockGetChatSettings.getMockImplementation();
      mockGetChatSettings.mockImplementation(async (...args: unknown[]) => ({
        ...(await settings?.(...args)),
        ...extra,
      }));
    };

    beforeEach(() => {
      withSettings({ model: 'claude-default', modelOptions: ['claude-default', 'claude-pinned'] });
    });

    it("starts an empty chat with the open conversation's runner, directory and model", async () => {
      setRouteParams({ id: 'conv-source' });
      mockGetConversation.mockResolvedValue(source);
      mockStreamChat.mockResolvedValue(undefined);
      const { rerender } = render(<ChatPage />);
      await waitFor(() => expect(mockGetConversation).toHaveBeenCalledWith('conv-source'));
      await flushAsyncUpdates();
      const conversationRequests = mockGetConversation.mock.calls.length;

      openActiveTabMenu();
      fireEvent.click(screen.getByRole('menuitem', { name: 'Start fresh chat' }));
      await flushAsyncUpdates();

      // The open conversation is reused rather than fetched again.
      expect(mockGetConversation).toHaveBeenCalledTimes(conversationRequests);
      expect(mockNavigate).toHaveBeenLastCalledWith('/');
      expect(screen.getByTestId('new-chat-dialog')).toBeInTheDocument();
      expect(screen.getByLabelText('Working directory')).toHaveValue('/runner/project');
      expect(screen.getByLabelText('Runner profile')).toHaveValue('review');
      expect(screen.queryByTestId('cwd-suggestions')).not.toBeInTheDocument();
      expect(mockGetChatSettings).toHaveBeenLastCalledWith('anthropic', 'runner-1', {
        cwd: '/runner/project',
        environmentProfile: 'review',
      });
      expect(screen.getByLabelText('Profile')).toHaveTextContent('anthropic');
      expect(screen.getByLabelText('Model')).toHaveTextContent('claude-pinned');
      expect(screen.getByLabelText('Reasoning effort')).toHaveTextContent('high');
      fireEvent.click(screen.getByRole('button', { name: 'Start' }));
      await flushAsyncUpdates();
      expect(screen.queryByTestId('new-chat-dialog')).not.toBeInTheDocument();

      setRouteParams({});
      rerender(<ChatPage />);
      await flushAsyncUpdates();
      fireEvent.change(screen.getByPlaceholderText('Ask kodelet...'), {
        target: { value: 'next task' },
      });
      fireEvent.click(screen.getByRole('button', { name: 'Send' }));
      await waitFor(() => expect(mockStreamChat).toHaveBeenCalledTimes(1));
      const request = mockStreamChat.mock.calls[0][0];
      expect(request).toMatchObject({
        message: 'next task',
        runnerId: 'runner-1',
        environmentProfile: 'review',
        cwd: '/runner/project',
        profile: 'anthropic',
        options: { model: 'claude-pinned' },
        reasoningEffort: 'high',
      });
      expect(request.conversationId).not.toBe('conv-source');
    });

    it('loads a conversation that is not open before starting from it', async () => {
      listSource();
      mockGetConversation.mockResolvedValue(source);
      render(<ChatPage />);
      await flushAsyncUpdates();
      expect(mockGetConversation).not.toHaveBeenCalled();

      fireEvent.click(screen.getByRole('button', { name: 'More actions for Earlier work' }));
      fireEvent.click(screen.getByRole('menuitem', { name: 'Start fresh chat' }));
      await flushAsyncUpdates();

      expect(mockGetConversation).toHaveBeenCalledExactlyOnceWith('conv-source');
      expect(screen.getByLabelText('Working directory')).toHaveValue('/runner/project');
      expect(mockGetChatSettings).toHaveBeenLastCalledWith('anthropic', 'runner-1', {
        cwd: '/runner/project',
        environmentProfile: 'review',
      });
    });

    it('falls back to the default runner without the directory when the runner is gone', async () => {
      withSettings({ defaultRunnerId: 'runner-1', defaultRunnerReady: true });
      setRouteParams({ id: 'conv-source' });
      mockGetConversation.mockResolvedValue({ ...source, runnerId: 'runner-gone' });
      render(<ChatPage />);
      await waitFor(() => expect(mockGetConversation).toHaveBeenCalledWith('conv-source'));
      await flushAsyncUpdates();

      openActiveTabMenu();
      fireEvent.click(screen.getByRole('menuitem', { name: 'Start fresh chat' }));
      await flushAsyncUpdates();

      expect(screen.getByLabelText('Working directory')).toHaveValue('');
      expect(screen.getByLabelText('Runner profile')).toHaveValue('');
      expect(mockGetChatSettings).toHaveBeenLastCalledWith('anthropic', 'runner-1', {
        cwd: '',
        environmentProfile: '',
      });
    });

    it('reports a conversation that cannot be loaded', async () => {
      listSource();
      mockGetConversation.mockRejectedValue(new Error('conversation not found'));
      render(<ChatPage />);
      await flushAsyncUpdates();

      fireEvent.click(screen.getByRole('button', { name: 'More actions for Earlier work' }));
      fireEvent.click(screen.getByRole('menuitem', { name: 'Start fresh chat' }));
      await flushAsyncUpdates();

      expect(screen.getByText('conversation not found')).toBeInTheDocument();
      expect(screen.queryByTestId('new-chat-dialog')).not.toBeInTheDocument();
    });
  });
});
