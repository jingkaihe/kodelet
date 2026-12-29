import {
  act,
  configure,
  fireEvent,
  getConfig,
  render,
  screen,
  waitFor,
  within,
} from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { claimMicrophone } from 'kodelet/web';
import { describe, expect, it, vi } from 'vitest';
import type { ChatRequest, RealtimeEvent } from '../types';
import {
  ChatPage,
  captureConversationStreams,
  captureSubmittedStreams,
  flushAsyncUpdates,
  getActiveTab,
  makeRunner,
  mockEndRealtime,
  mockGetChatSettings,
  mockGetConversation,
  mockGetConversations,
  mockGetRealtimeCapabilities,
  mockGetRunners,
  mockGetSlashCommands,
  mockGetTranscriptionCapabilities,
  mockNavigate,
  mockStartRealtime,
  mockSteerConversation,
  mockStreamChat,
  mockStreamConversation,
  mockStreamRealtime,
  mockTranscribeAudio,
  openNewChatSettings,
  renderChatWithRunner,
  sendChatMessage,
  setRouteParams,
  setupChatPageTests,
  stubImageFileReader,
  waitForComposer,
} from './ChatPage.testSupport';

const { createDictationRecorder } = vi.hoisted(() => ({ createDictationRecorder: vi.fn() }));
vi.mock('../features/chat/dictationAudio', () => ({ createDictationRecorder }));

function prepareDictation(available = true) {
  mockGetTranscriptionCapabilities.mockResolvedValue({
    enabled: true,
    available,
    reason: available ? undefined : 'Sign in to Codex first.',
    maxAudioBytes: 20 * 1024 * 1024,
    maxDurationSeconds: 120,
    mimeTypes: ['audio/wav'],
  });
  const stopTrack = vi.fn();
  const getUserMedia = vi.fn().mockResolvedValue({ getTracks: () => [{ stop: stopTrack }] });
  vi.stubGlobal('isSecureContext', true);
  vi.stubGlobal('AudioContext', class {});
  vi.stubGlobal('AudioWorkletNode', class {});
  vi.stubGlobal(
    'navigator',
    Object.create(navigator, { mediaDevices: { value: { getUserMedia } } })
  );
  let snapshot: (file: File) => void;
  const finish = vi.fn().mockImplementation(async () => stopTrack());
  const cancel = vi.fn().mockImplementation(() => stopTrack());
  createDictationRecorder.mockImplementation((options: { onSnapshot: (file: File) => void }) => {
    snapshot = options.onSnapshot;
    return { start: vi.fn().mockResolvedValue(undefined), finish, cancel };
  });
  return {
    stopTrack,
    finish,
    cancel,
    emitSnapshot: () =>
      snapshot(new File(['RIFF1234WAVEdata'], 'recording.wav', { type: 'audio/wav' })),
  };
}

describe('ChatPage composer, attachments, and slash commands', () => {
  setupChatPageTests();

  it('starts live voice from a draft and adopts its conversation without losing media or captions', async () => {
    prepareDictation();
    mockGetRealtimeCapabilities.mockResolvedValue({
      enabled: true,
      available: true,
      defaultVoice: 'marin',
      voices: ['marin', 'cedar'],
    });
    const settings = await mockGetChatSettings();
    mockGetChatSettings.mockResolvedValue({
      ...settings,
      model: 'coding-model',
      modelOptions: ['coding-model'],
    });
    const track = Object.assign(new EventTarget(), { enabled: true, stop: vi.fn() });
    vi.mocked(navigator.mediaDevices.getUserMedia).mockResolvedValue({
      getTracks: () => [track],
      getAudioTracks: () => [track],
    } as unknown as MediaStream);
    const pauseAudio = vi.spyOn(HTMLMediaElement.prototype, 'pause').mockImplementation(() => {});
    vi.stubGlobal(
      'RTCPeerConnection',
      class {
        iceGatheringState = 'complete';
        localDescription = { type: 'offer', sdp: 'offer' };
        addTrack = vi.fn();
        createDataChannel = vi.fn();
        createOffer = vi.fn().mockResolvedValue(this.localDescription);
        setLocalDescription = vi.fn().mockResolvedValue(undefined);
        setRemoteDescription = vi.fn().mockResolvedValue(undefined);
        close = vi.fn();
      }
    );
    mockStartRealtime.mockImplementation(async (_offer: string, chat: ChatRequest) => ({
      id: 'call-one',
      conversationId: chat.conversationId,
      answer: 'answer',
    }));
    mockGetConversation.mockImplementation(async (id: string) => ({
      id,
      runnerId: 'runner-1',
      cwd: '/canonical/workspace',
      profile: 'work',
      model: 'coding-model',
      reasoningEffort: 'medium',
      createdAt: new Date().toISOString(),
      updatedAt: new Date().toISOString(),
      messageCount: 0,
      messages: [],
      toolResults: {},
    }));
    let emit!: (event: RealtimeEvent) => void;
    mockStreamRealtime.mockImplementation((_id, options) => {
      emit = options.onEvent;
      return new Promise(() => {});
    });
    mockStreamConversation.mockImplementation(() => new Promise(() => {}));
    const view = await renderChatWithRunner();
    openNewChatSettings();
    const voice = screen.getByRole('combobox', { name: 'Voice' });
    expect(voice).toHaveTextContent('Marin (default)');
    fireEvent.click(voice);
    fireEvent.click(screen.getByRole('option', { name: 'Cedar' }));
    fireEvent.change(screen.getByLabelText('Working directory'), {
      target: { value: '../project' },
    });
    await flushAsyncUpdates();
    fireEvent.click(screen.getByRole('button', { name: 'Start' }));
    await flushAsyncUpdates();
    expect(screen.getByRole('button', { name: 'Talk' }).textContent).toBe('');
    expect(screen.getByRole('button', { name: 'Talk' })).toHaveAttribute(
      'aria-keyshortcuts',
      'Alt+Shift+R'
    );
    fireEvent.change(screen.getByTestId('composer-textarea'), {
      target: { value: 'Keep my draft' },
    });
    fireEvent.click(screen.getByRole('button', { name: 'Talk' }));
    await waitFor(() => expect(mockStreamRealtime).toHaveBeenCalledOnce());
    const request = mockStartRealtime.mock.calls[0][1];
    expect(mockStartRealtime.mock.calls[0][2].voice).toBe('cedar');
    expect(request).toMatchObject({
      message: '',
      conversationId: expect.any(String),
      runnerId: 'runner-1',
      cwd: '../project',
      profile: 'work',
      options: { model: 'coding-model' },
      reasoningEffort: 'medium',
    });
    expect(mockNavigate).toHaveBeenCalledWith(`/c/${request.conversationId}`, { replace: true });
    act(() =>
      emit({
        kind: 'transcript',
        conversationId: request.conversationId,
        id: 'speech',
        role: 'user',
        text: 'First spoken message',
        final: true,
      })
    );
    setRouteParams({ id: request.conversationId });
    view.rerender(<ChatPage />);
    await waitFor(() => expect(mockStreamConversation).toHaveBeenCalledOnce());
    expect(screen.getByText('First spoken message')).toBeInTheDocument();
    expect(screen.getByTestId('composer-textarea')).toHaveValue('Keep my draft');
    expect(mockEndRealtime).not.toHaveBeenCalled();
    expect(track.stop).not.toHaveBeenCalled();
    expect(mockStreamChat).not.toHaveBeenCalled();
    expect(mockSteerConversation).not.toHaveBeenCalled();
    fireEvent.click(screen.getByRole('button', { name: 'End call' }));
    expect(mockEndRealtime).toHaveBeenCalledWith('call-one');
    fireEvent.change(screen.getByTestId('composer-textarea'), { target: { value: '/talk' } });
    expect(screen.getByTestId('composer-slash-usage-hint')).toHaveTextContent('Chat to Kodelet');
    fireEvent.click(screen.getByRole('button', { name: 'Send' }));
    await waitFor(() => expect(mockStartRealtime).toHaveBeenCalledTimes(2));
    expect(mockStartRealtime.mock.calls[1][1]).toEqual({
      message: '',
      conversationId: request.conversationId,
      clientCapabilities: {
        interactiveUI: true,
        persistentWidgets: true,
        persistentSurfaces: false,
      },
    });
    expect(mockStreamChat).not.toHaveBeenCalled();
    fireEvent.click(screen.getByRole('button', { name: 'End call' }));
    // macOS Option may change key; the physical R still starts the selected voice.
    fireEvent.keyDown(screen.getByTestId('composer-textarea'), {
      key: '‰',
      code: 'KeyR',
      altKey: true,
      shiftKey: true,
    });
    await waitFor(() => expect(mockStartRealtime).toHaveBeenCalledTimes(3));
    expect(mockStartRealtime.mock.calls[2][2].voice).toBe('cedar');
    view.unmount();
    pauseAudio.mockRestore();
  });

  it.each([
    false,
    true,
  ])('intercepts unavailable /voice locally with an active run=%s', async (running) => {
    prepareDictation(false);
    mockGetSlashCommands.mockResolvedValue({
      commands: [{ name: 'voice', description: 'Workspace voice recipe' }],
    });
    mockStreamChat.mockImplementation(() => new Promise(() => undefined));
    await renderChatWithRunner();
    const textarea = screen.getByTestId('composer-textarea');
    if (running) {
      fireEvent.change(textarea, { target: { value: 'Start working' } });
      fireEvent.click(screen.getByRole('button', { name: 'Send' }));
      await waitFor(() => expect(mockStreamChat).toHaveBeenCalledTimes(1));
    }
    fireEvent.change(textarea, { target: { value: '/voice' } });
    expect(screen.getByTestId('slash-command-suggestions')).toHaveTextContent('/voice');
    expect(screen.getByTestId('slash-command-suggestions')).toHaveTextContent(
      'Turn your voice into text'
    );
    expect(screen.getByTestId('composer-slash-usage-hint')).toHaveTextContent(
      'Turn your voice into text'
    );
    expect(screen.queryByText('Workspace voice recipe')).not.toBeInTheDocument();
    expect(
      fireEvent.keyDown(textarea, { key: 'V', code: 'KeyV', altKey: true, shiftKey: true })
    ).toBe(false);
    expect(await screen.findByRole('alert')).toHaveTextContent('Sign in to Codex first.');
    fireEvent.click(screen.getByRole('button', { name: running ? 'Steer' : 'Send' }));
    expect(await screen.findByRole('alert')).toHaveTextContent('Sign in to Codex first.');
    expect(navigator.mediaDevices.getUserMedia).not.toHaveBeenCalled();
    expect(mockTranscribeAudio).not.toHaveBeenCalled();
    expect(mockSteerConversation).not.toHaveBeenCalled();
    expect(mockStreamChat).toHaveBeenCalledTimes(running ? 1 : 0);
    expect(
      screen.queryByText('Command queued until the current run finishes successfully')
    ).not.toBeInTheDocument();
    fireEvent.click(screen.getByRole('button', { name: 'Dismiss dictation message' }));
    expect(screen.queryByRole('alert')).not.toBeInTheDocument();
    fireEvent.click(screen.getByRole('button', { name: running ? 'Steer' : 'Send' }));
    expect(await screen.findByRole('alert')).toHaveTextContent('Sign in to Codex first.');
    fireEvent.change(textarea, { target: { value: 'Continue without dictation' } });
    fireEvent.click(screen.getByRole('button', { name: running ? 'Steer' : 'Send' }));
    await waitFor(() => expect(screen.queryByRole('alert')).not.toBeInTheDocument());
  });

  it.each([
    false,
    true,
  ])('keeps the composer disabled without a runner when dictation enabled=%s', async (enabled) => {
    if (enabled) prepareDictation(false);
    render(<ChatPage />);
    await flushAsyncUpdates();
    const textarea = screen.getByTestId('composer-textarea');
    expect(textarea).toBeDisabled();
    expect(screen.getByRole('button', { name: 'Send' })).toBeDisabled();
    expect(
      fireEvent.keyDown(window, { key: 'V', code: 'KeyV', altKey: true, shiftKey: true })
    ).toBe(true);
    if (enabled) {
      expect(screen.getByRole('button', { name: 'Dictate text' })).toBeDisabled();
    }
    expect(createDictationRecorder).not.toHaveBeenCalled();
    expect(mockStreamChat).not.toHaveBeenCalled();
  });

  it.each([
    { command: 'voice', button: 'Dictate text' },
    { command: 'talk', button: 'Talk' },
  ])('leaves /$command queueable when voice features are disabled', async ({ command, button }) => {
    mockGetSlashCommands.mockResolvedValue({
      commands: [{ name: command, description: 'Workspace recipe', hint: 'topic' }],
    });
    mockStreamChat.mockImplementation(() => new Promise(() => undefined));
    await renderChatWithRunner();
    const textarea = screen.getByTestId('composer-textarea');
    expect(screen.queryByRole('button', { name: button })).not.toBeInTheDocument();
    expect(
      fireEvent.keyDown(textarea, { key: 'V', code: 'KeyV', altKey: true, shiftKey: true })
    ).toBe(true);
    expect(
      fireEvent.keyDown(textarea, { key: 'R', code: 'KeyR', altKey: true, shiftKey: true })
    ).toBe(true);
    expect(screen.queryByRole('alert')).not.toBeInTheDocument();
    expect(createDictationRecorder).not.toHaveBeenCalled();
    fireEvent.change(textarea, { target: { value: 'Start working' } });
    fireEvent.click(screen.getByRole('button', { name: 'Send' }));
    await waitFor(() => expect(mockStreamChat).toHaveBeenCalledTimes(1));
    fireEvent.change(textarea, { target: { value: `/${command}` } });
    expect(screen.getByTestId('slash-command-suggestions')).toHaveTextContent('Workspace recipe');
    fireEvent.change(textarea, { target: { value: `/${command} topic` } });
    fireEvent.click(screen.getByRole('button', { name: 'Queue command' }));
    expect(await screen.findByRole('region', { name: 'Queued commands' })).toHaveTextContent(
      `/${command} topic`
    );
    expect(mockSteerConversation).not.toHaveBeenCalled();
    expect(mockStreamChat).toHaveBeenCalledTimes(1);
    expect(textarea).toHaveValue('');
  });

  it.each([
    { trigger: 'icon', running: false },
    { trigger: 'command', running: true },
    { trigger: 'shortcut', running: true },
  ])('dictates through $trigger with running=$running and returns to editing without sending', async ({
    trigger,
    running,
  }) => {
    const user = userEvent.setup();
    const recorder = prepareDictation();
    mockTranscribeAudio
      .mockResolvedValueOnce({ text: 'broken preview' })
      .mockResolvedValueOnce({ text: 'spoken words' });
    stubImageFileReader('data:image/png;base64,aGVsbG8=');
    mockStreamChat.mockImplementation(() => new Promise(() => undefined));
    await renderChatWithRunner();
    const textarea = screen.getByTestId<HTMLTextAreaElement>('composer-textarea');
    if (running) {
      fireEvent.change(textarea, { target: { value: 'Start working' } });
      fireEvent.click(screen.getByRole('button', { name: 'Send' }));
      await waitFor(() => expect(mockStreamChat).toHaveBeenCalledTimes(1));
    }
    fireEvent.change(screen.getByTestId('composer-image-input'), {
      target: { files: [new File(['hello'], 'keep.png', { type: 'image/png' })] },
    });
    await screen.findByAltText('keep.png');
    const microphone = screen.getByRole('button', { name: 'Dictate text' });
    expect(microphone).toHaveAttribute('aria-haspopup', 'dialog');
    expect(microphone).toHaveAttribute('aria-keyshortcuts', 'Alt+Shift+V');
    if (trigger !== 'command') {
      fireEvent.change(textarea, { target: { value: 'before after' } });
      textarea.setSelectionRange(6, 6);
      if (trigger === 'shortcut') {
        textarea.focus();
        expect(
          fireEvent.keyDown(textarea, {
            key: '◊',
            code: 'KeyV',
            altKey: true,
            shiftKey: true,
          })
        ).toBe(false);
      } else {
        microphone.focus();
        fireEvent.click(microphone);
      }
    } else {
      fireEvent.change(textarea, { target: { value: '/voice' } });
      fireEvent.click(screen.getByRole('button', { name: running ? 'Steer' : 'Send' }));
    }
    const dialog = await screen.findByRole('dialog', { name: 'Dictation' });
    await waitFor(() => expect(within(dialog).getByRole('button', { name: /Done/ })).toBeEnabled());
    const layout = screen.getByTestId('chat-layout');
    expect(layout).toHaveAttribute('inert');
    expect(layout).not.toContainElement(dialog);
    expect(
      screen.getByRole('button', { name: running ? 'Steer' : 'Send', hidden: true })
    ).toBeDisabled();
    expect(textarea).toHaveAttribute('readonly');
    await act(async () => recorder.emitSnapshot());
    const transcript = within(dialog).getByRole('log', { name: 'Dictation transcript' });
    expect(transcript).toHaveTextContent('broken preview');
    await act(async () => recorder.emitSnapshot());
    expect(transcript.textContent).toBe('spoken words');
    expect(dialog).not.toHaveTextContent(/part \d|\d parts? pending/i);
    expect(textarea).toHaveValue(trigger === 'command' ? '/voice' : 'before after');
    if (trigger === 'icon') await user.click(within(dialog).getByRole('button', { name: /Done/ }));
    else await user.keyboard('{Enter}');
    await waitFor(() => expect(textarea).toHaveFocus());
    expect(layout).not.toHaveAttribute('inert');
    const prefix = trigger === 'command' ? 'spoken words' : 'before spoken words';
    const suffix = trigger === 'command' ? '' : ' after';
    expect(textarea).toHaveValue(prefix + suffix);
    expect(textarea.selectionStart).toBe(prefix.length);
    expect(screen.queryByRole('dialog', { name: 'Dictation' })).not.toBeInTheDocument();
    expect(screen.getByAltText('keep.png')).toBeInTheDocument();
    expect(textarea).not.toHaveAttribute('readonly');
    // keyboard(), unlike type(), does not refocus the editor for us.
    await user.keyboard(' continued');
    expect(textarea).toHaveValue(`${prefix} continued${suffix}`);
    expect(mockStreamChat).toHaveBeenCalledTimes(running ? 1 : 0);
    expect(mockSteerConversation).not.toHaveBeenCalled();
  });

  it('preserves recording and insertion when the same runner reconnects', async () => {
    vi.useFakeTimers({ toFake: ['setInterval', 'clearInterval'] });
    try {
      const recorder = prepareDictation();
      mockTranscribeAudio.mockResolvedValue({ text: 'Still recording' });
      await renderChatWithRunner();
      fireEvent.click(screen.getByRole('button', { name: 'Dictate text' }));
      const dialog = await screen.findByRole('dialog', { name: 'Dictation' });
      await waitFor(() =>
        expect(within(dialog).getByRole('button', { name: /Done/ })).toBeEnabled()
      );
      await waitFor(() => expect(dialog).toHaveFocus());
      mockGetRunners.mockResolvedValue({ runners: [makeRunner({ generation: 2 })] });
      const polls = mockGetRunners.mock.calls.length;
      await act(async () => vi.advanceTimersByTime(5000));
      expect(mockGetRunners).toHaveBeenCalledTimes(polls + 1);
      expect(dialog).toBeInTheDocument();
      expect(recorder.cancel).not.toHaveBeenCalled();
      expect(createDictationRecorder).toHaveBeenCalledOnce();
      // Focus changes do not trigger DOM mutations; let waitFor's interval run again.
      vi.useRealTimers();
      await act(async () => recorder.emitSnapshot());
      await userEvent.click(within(dialog).getByRole('button', { name: /Done/ }));
      await waitFor(() => expect(screen.getByTestId('composer-textarea')).toHaveFocus());
      expect(screen.getByTestId('composer-textarea')).toHaveValue('Still recording');
      expect(mockStreamChat).not.toHaveBeenCalled();
    } finally {
      vi.useRealTimers();
    }
  });

  it.each([
    'V',
    'R',
  ])('respects modifiers, composition, dialogs and terminals for Alt+Shift+%s', async (key) => {
    prepareDictation();
    mockGetRealtimeCapabilities.mockResolvedValue({ enabled: true, available: true });
    await renderChatWithRunner();
    createDictationRecorder.mockClear();
    const textarea = screen.getByTestId('composer-textarea');
    const shortcut = { key, code: `Key${key}`, altKey: true, shiftKey: true };
    for (const overrides of [
      { altKey: false },
      { shiftKey: false },
      { ctrlKey: true },
      { metaKey: true },
      { isComposing: true },
    ]) {
      expect(fireEvent.keyDown(textarea, { ...shortcut, ...overrides })).toBe(true);
    }
    const handled = new KeyboardEvent('keydown', {
      ...shortcut,
      bubbles: true,
      cancelable: true,
    });
    handled.preventDefault();
    fireEvent(textarea, handled);
    expect(fireEvent.keyDown(textarea, { ...shortcut, repeat: true })).toBe(false);

    fireEvent.keyDown(textarea, { key: '/', ctrlKey: true });
    const shortcuts = screen.getByRole('dialog', { name: 'Keyboard shortcuts' });
    expect(within(shortcuts).getByText(`Alt/⌥+Shift+${key}`)).toBeInTheDocument();
    expect(fireEvent.keyDown(shortcuts, shortcut)).toBe(true);
    fireEvent.keyDown(shortcuts, { key: 'Escape' });

    fireEvent.keyDown(textarea, { key: '`', ctrlKey: true });
    const terminal = await screen.findByTestId('terminal-host');
    expect(fireEvent.keyDown(terminal, shortcut)).toBe(true);
    // A plugin's own controls take the keys, so the main composer leaves them alone.
    const plugin = document.createElement('div');
    plugin.dataset.voiceShortcuts = '';
    const pluginInput = plugin.appendChild(document.createElement('textarea'));
    document.body.append(plugin);
    expect(fireEvent.keyDown(pluginInput, shortcut)).toBe(true);
    plugin.remove();
    expect(createDictationRecorder).not.toHaveBeenCalled();
    expect(mockStartRealtime).not.toHaveBeenCalled();
    expect(screen.queryByRole('dialog', { name: 'Dictation' })).not.toBeInTheDocument();
  });

  it('shares the microphone with plugins', async () => {
    prepareDictation();
    mockGetRealtimeCapabilities.mockResolvedValue({ enabled: true, available: true });
    await renderChatWithRunner();
    const talk = screen.getByRole('button', { name: 'Talk' });
    for (const use of ['call', 'dictation'] as const) {
      let release!: () => void;
      act(() => {
        release = claimMicrophone(use);
      });
      expect(screen.getByRole('button', { name: 'Dictate text', hidden: true })).toBeDisabled();
      expect(talk).toBeDisabled();
      // The dictation dialog covers the page, so nothing behind it can be used.
      expect(Boolean(talk.closest('[inert]'))).toBe(use === 'dictation');
      act(release);
      expect(talk).toBeEnabled();
    }
  });

  it('returns to the unchanged draft when Done is clicked without any speech', async () => {
    const user = userEvent.setup();
    prepareDictation();
    await renderChatWithRunner();
    const textarea = screen.getByTestId<HTMLTextAreaElement>('composer-textarea');
    fireEvent.change(textarea, { target: { value: 'Existing draft' } });
    textarea.setSelectionRange(8, 8);
    await user.click(screen.getByRole('button', { name: 'Dictate text' }));
    const dialog = await screen.findByRole('dialog', { name: 'Dictation' });
    await waitFor(() => expect(within(dialog).getByRole('button', { name: /Done/ })).toBeEnabled());
    const focus = vi.spyOn(textarea, 'focus');
    await user.click(within(dialog).getByRole('button', { name: /Done/ }));
    await waitFor(() => expect(textarea).toHaveFocus());
    expect(focus).toHaveBeenCalledOnce();
    expect(textarea).toHaveValue('Existing draft');
    expect(textarea.selectionStart).toBe(8);
    expect(screen.getByRole('alert')).toHaveTextContent('No speech detected.');
    await user.keyboard(' updated');
    expect(textarea).toHaveValue('Existing updated draft');
    await user.click(screen.getByRole('button', { name: 'Dismiss dictation message' }));
    expect(screen.queryByRole('alert')).not.toBeInTheDocument();
    expect(mockStreamChat).not.toHaveBeenCalled();
  });

  it.each([
    'Escape',
    'Cancel',
  ])('cancels with %s without changing the draft or sending', async (key) => {
    const user = userEvent.setup();
    const recorder = prepareDictation();
    mockTranscribeAudio.mockResolvedValue({ text: 'discard these words' });
    await renderChatWithRunner();
    const textarea = screen.getByTestId('composer-textarea');
    fireEvent.change(textarea, { target: { value: ' /voice ' } });
    fireEvent.click(screen.getByRole('button', { name: 'Send' }));
    const dialog = await screen.findByRole('dialog', { name: 'Dictation' });
    await act(async () => recorder.emitSnapshot());
    expect(within(dialog).getByRole('log')).toHaveTextContent('discard these words');
    mockNavigate.mockClear();
    fireEvent.keyDown(dialog, { key: 'O', ctrlKey: true, shiftKey: true });
    fireEvent.keyDown(dialog, { key: 'k', ctrlKey: true });
    expect(screen.getAllByRole('dialog')).toHaveLength(1);
    expect(mockNavigate).not.toHaveBeenCalled();
    if (key === 'Cancel') within(dialog).getByRole('button', { name: 'Cancel dictation' }).focus();
    await user.keyboard(key === 'Cancel' ? '{Enter}' : '{Escape}');
    expect(screen.queryByRole('dialog')).not.toBeInTheDocument();
    await waitFor(() => expect(textarea).toHaveFocus());
    expect(recorder.cancel).toHaveBeenCalled();
    expect(recorder.finish).not.toHaveBeenCalled();
    expect(textarea).toHaveValue(' /voice ');
    expect(screen.queryByRole('alert')).not.toBeInTheDocument();
    expect(mockStreamChat).not.toHaveBeenCalled();
    expect(mockSteerConversation).not.toHaveBeenCalled();
  });

  it('cancels pending dictation for an agent prompt without late insertion or focus stealing', async () => {
    const recorder = prepareDictation();
    let resolveUpload!: (value: { text: string }) => void;
    mockTranscribeAudio.mockImplementation(
      () =>
        new Promise((resolve) => {
          resolveUpload = resolve;
        })
    );
    mockStreamChat.mockImplementation(() => new Promise(() => undefined));
    await renderChatWithRunner();
    const textarea = screen.getByTestId('composer-textarea');
    fireEvent.change(textarea, { target: { value: 'Start working' } });
    fireEvent.click(screen.getByRole('button', { name: 'Send' }));
    await waitFor(() => expect(mockStreamChat).toHaveBeenCalledOnce());
    fireEvent.change(textarea, { target: { value: 'Keep my draft' } });
    fireEvent.click(screen.getByRole('button', { name: 'Dictate text' }));
    const dialog = await screen.findByRole('dialog', { name: 'Dictation' });
    await waitFor(() => expect(within(dialog).getByRole('button', { name: /Done/ })).toBeEnabled());
    await act(async () => recorder.emitSnapshot());
    fireEvent.click(within(dialog).getByRole('button', { name: /Done/ }));
    await act(async () =>
      mockStreamChat.mock.calls[0][1].onEvent({
        kind: 'ui-input-request',
        ui_input: { id: 'input-1', title: 'Need input', message: 'Answer for the running task' },
      })
    );
    expect(screen.queryByRole('dialog', { name: 'Dictation' })).not.toBeInTheDocument();
    expect(screen.getAllByRole('dialog')).toHaveLength(1);
    expect(recorder.cancel).toHaveBeenCalled();
    expect(mockTranscribeAudio.mock.calls[0][1].aborted).toBe(true);
    await waitFor(() => expect(screen.getByTestId('ui-input-response')).toHaveFocus());
    await act(async () => {
      resolveUpload({ text: 'Discard late words' });
      recorder.emitSnapshot();
    });
    expect(mockTranscribeAudio).toHaveBeenCalledOnce();
    expect(textarea).toHaveValue('Keep my draft');
    expect(screen.getByTestId('ui-input-response')).toHaveFocus();
  });

  it('keeps microphone and editor disabled while a steering request is pending', async () => {
    prepareDictation();
    mockStreamChat.mockImplementation(() => new Promise(() => undefined));
    mockSteerConversation.mockImplementation(() => new Promise(() => undefined));
    await renderChatWithRunner();
    const textarea = screen.getByTestId('composer-textarea');
    fireEvent.change(textarea, { target: { value: 'Start working' } });
    fireEvent.click(screen.getByRole('button', { name: 'Send' }));
    await waitFor(() => expect(mockStreamChat).toHaveBeenCalledTimes(1));
    fireEvent.change(textarea, { target: { value: 'Focus on tests' } });
    fireEvent.click(screen.getByRole('button', { name: 'Steer' }));
    await waitFor(() => expect(mockSteerConversation).toHaveBeenCalledTimes(1));
    expect(textarea).toBeDisabled();
    expect(screen.getByRole('button', { name: 'Dictate text' })).toBeDisabled();
    expect(
      fireEvent.keyDown(window, { key: 'V', code: 'KeyV', altKey: true, shiftKey: true })
    ).toBe(true);
    expect(screen.queryByRole('dialog', { name: 'Dictation' })).not.toBeInTheDocument();
    expect(mockTranscribeAudio).not.toHaveBeenCalled();
  });

  it('includes pasted image attachments in the streamed chat request', async () => {
    mockStreamChat.mockResolvedValue(undefined);
    stubImageFileReader('data:image/png;base64,aGVsbG8=');

    await renderChatWithRunner();

    await waitFor(() => expect(mockGetConversations).toHaveBeenCalled());
    await waitFor(() => expect(mockGetChatSettings).toHaveBeenCalled());

    const textarea = screen.getByPlaceholderText('Ask kodelet...');
    fireEvent.change(textarea, { target: { value: 'describe this image' } });

    const file = new File(['hello'], 'clipboard.png', { type: 'image/png' });
    fireEvent.paste(textarea, {
      clipboardData: {
        items: [
          {
            kind: 'file',
            type: 'image/png',
            getAsFile: () => file,
          },
        ],
      },
      preventDefault: vi.fn(),
    });

    await waitFor(() => expect(screen.getByAltText('clipboard.png')).toBeInTheDocument());

    fireEvent.click(screen.getByRole('button', { name: 'Send' }));

    await waitFor(() => expect(mockStreamChat).toHaveBeenCalled());
    expect(mockStreamChat).toHaveBeenCalledWith(
      expect.objectContaining({
        message: 'describe this image',
        profile: 'work',
        content: expect.arrayContaining([
          expect.objectContaining({
            type: 'text',
            text: 'describe this image',
          }),
          expect.objectContaining({
            type: 'image',
            source: expect.objectContaining({
              data: 'aGVsbG8=',
              media_type: 'image/png',
            }),
          }),
        ]),
      }),
      expect.any(Object)
    );
  });

  it.each([false, true])('preserves typed punctuation with streaming=%s', async (streaming) => {
    const text = '... ............ >= -> => != <= :: ';
    const user = userEvent.setup();
    const streams = captureSubmittedStreams();
    await renderChatWithRunner();
    const textarea = screen.getByTestId<HTMLTextAreaElement>('composer-textarea');

    if (streaming) {
      fireEvent.change(textarea, { target: { value: 'Start working' } });
      fireEvent.click(screen.getByRole('button', { name: 'Send' }));
      await waitFor(() => expect(streams).toHaveLength(1));
    }

    // Let React schedule input updates normally instead of forcing an act flush per event.
    const { eventWrapper } = getConfig();
    configure({ eventWrapper: (callback) => callback() });
    let streamUpdates = 0;
    const streamTimer = streaming
      ? window.setInterval(() => {
          streamUpdates += 1;
          streams[0].onEvent({ kind: 'text-delta', delta: 'Working ' });
        }, 1)
      : undefined;
    try {
      await user.type(textarea, text);
    } finally {
      window.clearInterval(streamTimer);
      configure({ eventWrapper });
    }

    expect(textarea).toHaveValue(text);
    expect(textarea).toHaveFocus();
    expect(textarea.selectionStart).toBe(text.length);
    expect(textarea.selectionEnd).toBe(text.length);
    if (streaming) {
      expect(streamUpdates).toBeGreaterThan(0);
      expect(screen.getByTestId('chat-transcript-scroll')).toHaveTextContent('Working');
    }

    await user.click(screen.getByRole('button', { name: streaming ? 'Steer' : 'Send' }));
    if (streaming) {
      expect(mockSteerConversation).toHaveBeenCalledWith(expect.any(String), text.trim(), [
        { type: 'text', text: text.trim() },
      ]);
    } else {
      expect(mockStreamChat).toHaveBeenCalledWith(
        expect.objectContaining({ message: text.trim() }),
        expect.any(Object)
      );
    }
  });

  it('submits with Shift+Enter and keeps plain Enter for multiline editing', async () => {
    mockStreamChat.mockResolvedValue(undefined);

    await renderChatWithRunner();

    await waitFor(() => expect(mockGetConversations).toHaveBeenCalled());
    await waitFor(() => expect(mockGetChatSettings).toHaveBeenCalled());

    const textarea = screen.getByTestId('composer-textarea');
    fireEvent.change(textarea, { target: { value: 'hello from shortcut' } });

    fireEvent.keyDown(textarea, {
      key: 'Enter',
      shiftKey: false,
    });

    expect(mockStreamChat).not.toHaveBeenCalled();

    fireEvent.keyDown(textarea, {
      key: 'Enter',
      shiftKey: true,
    });

    await waitFor(() => expect(mockStreamChat).toHaveBeenCalled());
    expect(mockStreamChat).toHaveBeenCalledWith(
      expect.objectContaining({ message: 'hello from shortcut' }),
      expect.any(Object)
    );
  });

  it.each([
    'idle',
    'running',
    'no discovery',
  ])('opens About Kodelet locally from /about when %s', async (state) => {
    const user = userEvent.setup();
    mockGetSlashCommands.mockResolvedValue({
      commands: [{ name: 'about', description: 'Workspace about recipe' }],
    });
    if (state === 'no discovery') {
      mockGetRunners.mockResolvedValue({ runners: [makeRunner({ workspaceDiscovery: false })] });
    }
    mockStreamChat.mockImplementation(() => new Promise(() => undefined));
    await renderChatWithRunner();
    const textarea = screen.getByTestId('composer-textarea');
    if (state === 'running') {
      fireEvent.change(textarea, { target: { value: 'Start working' } });
      await user.click(screen.getByRole('button', { name: 'Send' }));
      await waitFor(() => expect(mockStreamChat).toHaveBeenCalledTimes(1));
    }
    fireEvent.change(textarea, { target: { value: '/abo' } });
    const suggestions = screen.getByTestId('slash-command-suggestions');
    expect(within(suggestions).getAllByRole('button')).toHaveLength(1);
    expect(suggestions).not.toHaveTextContent('Workspace about recipe');
    await user.click(within(suggestions).getByRole('button', { name: /About Kodelet/ }));
    expect(textarea).toHaveValue('/about ');
    const openAbout = screen.getByRole('button', { name: 'Open About Kodelet' });
    expect(openAbout).toBeEnabled();
    if (state === 'running') {
      textarea.focus();
      await user.keyboard('{Shift>}{Enter}{/Shift}');
    } else {
      await user.click(openAbout);
    }
    const dialog = await screen.findByRole('dialog', { name: 'About Kodelet' });
    expect(within(dialog).getByRole('tab', { name: 'Context' })).toBeInTheDocument();
    expect(screen.getByTestId('chat-layout')).toHaveAttribute('inert');
    expect(textarea).toHaveValue('');
    expect(mockStreamChat).toHaveBeenCalledTimes(state === 'running' ? 1 : 0);
    expect(mockSteerConversation).not.toHaveBeenCalled();
    expect(
      screen.queryByText('Command queued until the current run finishes successfully')
    ).not.toBeInTheDocument();
    if (state === 'no discovery') expect(mockGetSlashCommands).not.toHaveBeenCalled();
    await user.keyboard('{Escape}');
    expect(screen.queryByRole('dialog', { name: 'About Kodelet' })).not.toBeInTheDocument();
    if (state === 'running') await waitFor(() => expect(textarea).toHaveFocus());
  });

  it('sends a discovered button as its own command, never the draft or images', async () => {
    mockGetSlashCommands.mockResolvedValue({
      commands: [
        {
          name: 'review',
          description: 'Check the diff',
          button: { title: 'Review', icon: 'check' },
        },
        { name: 'about', description: 'Local', button: { title: 'Local action' } },
        { name: 'review --all', description: 'Arguments', button: { title: 'With arguments' } },
      ],
    });
    captureSubmittedStreams();
    stubImageFileReader('data:image/png;base64,aGVsbG8=');
    await renderChatWithRunner();
    const editor = screen.getByTestId('composer-textarea');
    fireEvent.change(editor, { target: { value: 'An unsent draft' } });
    fireEvent.change(screen.getByTestId('composer-image-input'), {
      target: { files: [new File(['image'], 'diagram.png', { type: 'image/png' })] },
    });
    await screen.findByRole('button', { name: 'Remove diagram.png' });
    expect(screen.queryByText('Local action')).toBeNull();
    expect(screen.queryByText('With arguments')).toBeNull();
    fireEvent.click(await screen.findByRole('button', { name: 'Review' }));
    await waitFor(() => expect(mockStreamChat).toHaveBeenCalledTimes(1));
    const request = mockStreamChat.mock.calls[0][0];
    expect(request.message).toBe('/review');
    expect(JSON.stringify(request)).not.toContain('image');
    expect(editor).toHaveValue('An unsent draft');
    expect(screen.getByRole('button', { name: 'Remove diagram.png' })).toBeVisible();
  });

  it('suggests and inserts slash commands in the composer', async () => {
    await renderChatWithRunner();

    await waitFor(() => expect(mockGetSlashCommands).toHaveBeenCalled());

    const textarea = screen.getByTestId('composer-textarea');
    fireEvent.change(textarea, { target: { value: '/' } });

    expect(await screen.findByTestId('slash-command-suggestions')).toBeInTheDocument();
    expect(screen.getByText('/review')).toBeInTheDocument();
    expect(screen.getByText('/review').closest('button')).not.toHaveClass('is-active');

    fireEvent.keyDown(textarea, { key: 'ArrowDown' });
    fireEvent.keyDown(textarea, { key: 'Enter' });

    expect(textarea).toHaveValue('/goal ');
  });

  it('does not cap unfiltered slash command suggestions', async () => {
    mockGetSlashCommands.mockResolvedValue({
      commands: [
        {
          name: 'goal',
          description: 'Set active goal',
        },
        ...Array.from({ length: 12 }, (_, index) => ({
          name: `workflow-${index}`,
          description: `Workflow ${index}`,
        })),
        {
          name: 'review',
          description: 'Review local git changes',
        },
      ],
    });

    await renderChatWithRunner();

    await waitFor(() => expect(mockGetSlashCommands).toHaveBeenCalled());

    const textarea = screen.getByTestId('composer-textarea');
    fireEvent.change(textarea, { target: { value: '/' } });

    expect(await screen.findByTestId('slash-command-suggestions')).toBeInTheDocument();
    expect(screen.getByText('/review')).toBeInTheDocument();
  });

  it.each([
    'submitted',
    'observed',
  ] as const)('replaces obsolete command suggestions after a %s reload', async (source) => {
    setRouteParams({ id: 'conv-123' });
    mockGetConversation.mockResolvedValue({
      id: 'conv-123',
      runnerId: 'runner-1',
      cwd: '/runner/kodelet',
      messages: [],
      toolResults: {},
    });
    mockGetSlashCommands.mockResolvedValue({
      commands: [{ name: 'obsolete', description: 'Old extension command' }],
    });
    const observers = captureConversationStreams();
    const submissions = captureSubmittedStreams();

    render(<ChatPage />);
    const textarea = await screen.findByTestId('composer-textarea');
    fireEvent.change(textarea, { target: { value: '/' } });
    expect(await screen.findByText('/obsolete')).toBeInTheDocument();
    await waitFor(() => expect(observers).toHaveLength(1));
    await flushAsyncUpdates();
    const discoveryCount = mockGetSlashCommands.mock.calls.length;

    if (source === 'submitted') {
      fireEvent.change(textarea, { target: { value: '/reload' } });
      fireEvent.click(screen.getByRole('button', { name: 'Send' }));
      await waitFor(() => expect(submissions).toHaveLength(1));
      fireEvent.change(textarea, { target: { value: '/' } });
    } else {
      // Ordinary turns must not invalidate resource discovery.
      await act(async () => {
        observers[0].onEvent({ kind: 'conversation', conversation_id: 'conv-123' });
        observers[0].onEvent({ kind: 'done', conversation_id: 'conv-123' });
      });
      expect(mockGetSlashCommands).toHaveBeenCalledTimes(discoveryCount);
    }

    mockGetSlashCommands.mockResolvedValue({
      commands: [{ name: 'fresh', description: 'New extension command' }],
    });
    await act(async () => {
      const stream = source === 'submitted' ? submissions[0] : observers[0];
      if (source === 'observed') {
        stream.onEvent({ kind: 'conversation', conversation_id: 'conv-123' });
      }
      stream.onEvent({ kind: 'resources-reloaded', conversation_id: 'conv-123' });
      stream.onEvent({ kind: 'done', conversation_id: 'conv-123' });
      if (source === 'submitted') stream.resolve();
    });

    expect(await screen.findByText('/fresh')).toBeInTheDocument();
    expect(screen.queryByText('/obsolete')).not.toBeInTheDocument();
    expect(textarea).toHaveValue('/');
    expect(mockGetSlashCommands).toHaveBeenCalledTimes(discoveryCount + 1);
    expect(mockGetSlashCommands).toHaveBeenLastCalledWith(
      undefined,
      expect.objectContaining({ conversationId: 'conv-123', runnerId: 'runner-1' })
    );
  });

  it('uses the selected slash command placeholder for argument hints', async () => {
    await renderChatWithRunner();

    await waitFor(() => expect(mockGetSlashCommands).toHaveBeenCalled());

    const textarea = screen.getByTestId('composer-textarea');
    fireEvent.change(textarea, { target: { value: '/' } });
    await screen.findByTestId('slash-command-suggestions');

    expect(textarea).toHaveAttribute('placeholder', 'Ask kodelet...');

    fireEvent.keyDown(textarea, { key: 'ArrowDown' });

    expect(textarea).toHaveAttribute('placeholder', '/goal <objective>');
    expect(screen.getByTestId('composer-slash-usage-hint')).toHaveTextContent('/goal <objective>');

    fireEvent.keyDown(textarea, { key: 'ArrowDown' });

    expect(textarea).toHaveAttribute(
      'placeholder',
      '/review [focus="correctness, tests" target=HEAD] additional instructions'
    );
    expect(screen.getByTestId('composer-slash-usage-hint')).toHaveTextContent(
      '/review [focus="correctness, tests" target=HEAD] additional instructions'
    );
  });

  it('shows slash command usage while editing a typed command', async () => {
    await renderChatWithRunner();

    await waitFor(() => expect(mockGetSlashCommands).toHaveBeenCalled());

    const textarea = screen.getByTestId('composer-textarea');
    fireEvent.change(textarea, { target: { value: '/intro ' } });

    expect(await screen.findByTestId('composer-slash-usage-hint')).toHaveTextContent(
      '/intro [name=<value> occupation=<value>] additional instructions'
    );
  });

  it('switches the composer layout automatically for multiline drafts', async () => {
    await renderChatWithRunner();

    await waitFor(() => expect(mockGetConversations).toHaveBeenCalled());

    const textarea = screen.getByTestId('composer-textarea');
    expect(screen.queryByTestId('composer-expand-toggle')).not.toBeInTheDocument();
    expect(textarea.parentElement).not.toHaveClass('is-multiline');

    fireEvent.change(textarea, { target: { value: 'a\nb\nc' } });

    await waitFor(() => expect(textarea.parentElement).toHaveClass('is-multiline'));
  });

  it('includes image attachments when queueing steering', async () => {
    setRouteParams({ id: 'conv-123' });
    mockGetConversation.mockResolvedValue({
      runnerId: 'runner-1',
      id: 'conv-123',
      createdAt: '2023-01-01T00:00:00Z',
      updatedAt: '2023-01-02T00:00:00Z',
      messageCount: 1,
      messages: [{ role: 'user', content: 'hello' }],
      toolResults: {},
    });

    const streams = captureSubmittedStreams();

    stubImageFileReader('data:image/png;base64,aGVsbG8=');

    render(<ChatPage />);

    await waitFor(() => expect(mockGetConversation).toHaveBeenCalledWith('conv-123'));
    await waitForComposer();

    sendChatMessage('continue');

    await waitFor(() => expect(mockStreamChat).toHaveBeenCalled());
    await act(async () => {
      streams[0].onEvent({
        kind: 'tool-use',
        tool_call_id: 'tool-1',
        tool_name: 'search',
        input: '{}',
      });
    });

    const textarea = screen.getByPlaceholderText('Ask kodelet...');
    fireEvent.change(textarea, { target: { value: 'Use this screenshot' } });

    const file = new File(['hello'], 'steer.png', { type: 'image/png' });
    fireEvent.paste(textarea, {
      clipboardData: {
        items: [
          {
            kind: 'file',
            type: 'image/png',
            getAsFile: () => file,
          },
        ],
      },
      preventDefault: vi.fn(),
    });

    await waitFor(() => expect(screen.getByAltText('steer.png')).toBeInTheDocument());

    fireEvent.click(screen.getByRole('button', { name: 'Steer' }));

    await waitFor(() =>
      expect(mockSteerConversation).toHaveBeenCalledWith(
        'conv-123',
        'Use this screenshot',
        expect.arrayContaining([
          expect.objectContaining({
            type: 'text',
            text: 'Use this screenshot',
          }),
          expect.objectContaining({
            type: 'image',
            source: expect.objectContaining({
              data: 'aGVsbG8=',
              media_type: 'image/png',
            }),
          }),
        ])
      )
    );

    expect(await screen.findByTestId('pending-steer-list')).toBeInTheDocument();
    expect(screen.getByText('Use this screenshot · with a screenshot')).toBeInTheDocument();
    expect(screen.queryByAltText('Uploaded content')).not.toBeInTheDocument();
  });

  it('shows only effort for legacy model settings and keeps the tabs above the transcript', async () => {
    await renderChatWithRunner();

    const header = screen.getByTestId('chat-tabs-header');
    const transcript = screen.getByTestId('chat-transcript-scroll');
    expect(header).toBe(screen.getByRole('region', { name: 'Conversation tabs' }));
    expect(getActiveTab()).toHaveTextContent(/^New chat$/);
    expect(getActiveTab()).toHaveAttribute('title', 'New chat\n/runner/kodelet');
    expect(transcript).not.toContainElement(header);
    expect(header.parentElement).toBe(transcript.parentElement);
    expect(
      header.compareDocumentPosition(transcript) & Node.DOCUMENT_POSITION_FOLLOWING
    ).toBeTruthy();
    const contextButton = screen.getByRole('button', { name: 'Model settings: medium' });
    expect(contextButton).toHaveTextContent(/^medium$/);
    expect(contextButton).not.toHaveTextContent('/runner/kodelet');
    expect(screen.queryByTestId('transcript-meta-strip')).not.toBeInTheDocument();
    expect(screen.queryByText('Shift+Enter to send')).not.toBeInTheDocument();
    expect(screen.getByRole('button', { name: 'Send' })).toHaveAttribute(
      'title',
      'Send (Shift+Enter)'
    );
    fireEvent.click(contextButton);
    const cwdInput = screen.getByLabelText('Working directory');
    await waitFor(() => {
      expect(cwdInput).toHaveValue('');
      expect(cwdInput).toHaveAttribute('placeholder', '/runner/kodelet');
      expect(cwdInput).toHaveFocus();
    });
  });
});
