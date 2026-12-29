import { act, fireEvent, render, screen, waitFor } from '@testing-library/react';
import { claimMicrophone, microphoneUse } from 'kodelet/web';
import { StrictMode } from 'react';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import apiService from '../services/api';
import { PluginDictation, pluginVoice } from './voice';

const { createDictationRecorder } = vi.hoisted(() => ({ createDictationRecorder: vi.fn() }));
vi.mock('../features/chat/dictationAudio', () => ({ createDictationRecorder }));

const ready = { enabled: true, available: true };
const transcription = {
  ...ready,
  maxAudioBytes: 1024,
  maxDurationSeconds: 60,
  mimeTypes: ['audio/wav'],
};
const getUserMedia = vi.fn();
let speak: () => Promise<void>;

function setup() {
  const view = render(
    <StrictMode>
      <textarea aria-label="Note" />
      <PluginDictation />
    </StrictMode>
  );
  screen.getByLabelText('Note').focus();
  return view;
}

/** Dictates as a click would, and says how it ended. */
function dictate(options?: { signal: AbortSignal }) {
  const outcome = vi.fn();
  act(() => {
    pluginVoice.dictate(options).then(outcome, (error: Error) => outcome(error.message));
  });
  return (expected: string | null) =>
    waitFor(() => expect(outcome).toHaveBeenCalledExactlyOnceWith(expected));
}

async function click(name: string) {
  const button = await screen.findByRole('button', { name });
  await act(async () => fireEvent.click(button));
}

beforeEach(() => {
  vi.stubGlobal('isSecureContext', true);
  for (const name of ['AudioContext', 'AudioWorkletNode', 'RTCPeerConnection'])
    vi.stubGlobal(name, class {});
  vi.stubGlobal(
    'navigator',
    Object.create(navigator, { mediaDevices: { value: { getUserMedia } } })
  );
  getUserMedia.mockReset().mockResolvedValue({ getTracks: () => [] });
  createDictationRecorder.mockImplementation(({ onSnapshot }) => {
    speak = () => act(async () => onSnapshot(new File(['audio'], 'a.wav', { type: 'audio/wav' })));
    return { start: async () => {}, finish: async () => {}, cancel: () => {} };
  });
  vi.spyOn(apiService, 'getTranscriptionCapabilities').mockResolvedValue(transcription);
  vi.spyOn(apiService, 'getRealtimeCapabilities').mockResolvedValue(ready);
  vi.spyOn(apiService, 'transcribeAudio').mockResolvedValue({ text: 'spoken words' });
});

afterEach(() => {
  vi.restoreAllMocks();
  vi.unstubAllGlobals();
});

describe('plugin voice', () => {
  it('returns the text once the dialog has closed and returned focus', async () => {
    setup();
    const focus = vi.fn();
    const ended = dictate();
    await screen.findByText('Listening…');
    expect(microphoneUse()).toBe('dictation');
    await speak();
    screen.getByLabelText('Note').addEventListener('focus', focus);
    await click('Done dictating');
    await ended('spoken words');
    expect(screen.queryByRole('dialog')).toBeNull();
    expect(focus).toHaveBeenCalled();
    expect(microphoneUse()).toBeNull();
  });

  it('returns null when the user, the plugin or the page ends it', async () => {
    const { unmount } = setup();
    let ended = dictate();
    await click('Cancel dictation');
    await ended(null);
    const abort = new AbortController();
    ended = dictate({ signal: abort.signal });
    await screen.findByText('Listening…');
    act(() => abort.abort());
    await ended(null);
    await dictate({ signal: abort.signal })(null);
    ended = dictate();
    await screen.findByText('Listening…');
    unmount();
    await ended(null);
    expect(microphoneUse()).toBeNull();
  });

  it('rejects with a message for the user', async () => {
    setup();
    let ended = dictate();
    await screen.findByText('Listening…');
    await dictate()('Finish dictation first.');
    await click('Done dictating');
    await ended('No speech detected.');
    const endCall = claimMicrophone('call');
    await dictate()('End the call first.');
    endCall();
    getUserMedia.mockRejectedValue(new DOMException('no', 'NotAllowedError'));
    ended = dictate();
    await ended(expect.stringContaining('Microphone access was denied'));
  });

  it('tells a missing feature from one that this page cannot use', async () => {
    await expect(pluginVoice.status()).resolves.toEqual({ dictation: ready, calls: ready });
    vi.stubGlobal('isSecureContext', false);
    const insecure = { ...ready, available: false, reason: expect.stringContaining('HTTPS') };
    await expect(pluginVoice.status()).resolves.toEqual({ dictation: insecure, calls: insecure });
    const off = { enabled: false, available: false, reason: 'Turned off.' };
    vi.mocked(apiService.getTranscriptionCapabilities).mockResolvedValue({
      ...transcription,
      ...off,
    });
    vi.mocked(apiService.getRealtimeCapabilities).mockResolvedValue(off);
    await expect(pluginVoice.status()).resolves.toEqual({ dictation: off, calls: off });
  });
});
