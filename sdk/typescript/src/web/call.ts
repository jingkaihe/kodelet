import { claimMicrophone } from './microphone.js';
import type { DaemonAPI } from './transport.js';
import type { ChatRequest, RealtimeCapabilities, RealtimeEvent } from './types.js';

/** Why this page cannot make calls, or null. */
export const callSupportProblem = (): string | null =>
  globalThis.isSecureContext &&
  typeof navigator.mediaDevices?.getUserMedia === 'function' &&
  typeof RTCPeerConnection === 'function'
    ? null
    : 'Calls require HTTPS or localhost and a browser with microphone and WebRTC support.';

export interface StartCallOptions {
  api: DaemonAPI;
  /** The conversation to talk in. The server creates it from these settings if it is new. */
  chat: ChatRequest;
  voice?: string;
  persona?: string;
  onCapabilities?: (capabilities: RealtimeCapabilities) => void;
  /** Runs once the conversation is saved. The call waits for it before connecting. */
  onStarted?: (conversationId: string, signal: AbortSignal) => Promise<void> | void;
  onConnected?: () => void;
  onEvent?: (event: RealtimeEvent) => void;
  /** Runs once, after the microphone is off. An error has a message for the user. */
  onEnded: (error?: Error) => void;
}

export interface StartedCall {
  /** Resolves to whether the call got as far as following its events. */
  readonly started: Promise<boolean>;
  mute: (on: boolean) => void;
  end: () => void;
}

function waitForICE(peer: RTCPeerConnection, signal: AbortSignal): Promise<void> {
  if (signal.aborted) return Promise.reject(signal.reason);
  if (peer.iceGatheringState === 'complete') return Promise.resolve();
  return new Promise((resolve, reject) => {
    const cleanup = () => {
      peer.removeEventListener('icegatheringstatechange', check);
      signal.removeEventListener('abort', abort);
    };
    const check = () => {
      if (peer.iceGatheringState !== 'complete') return;
      cleanup();
      resolve();
    };
    const abort = () => {
      cleanup();
      reject(signal.reason);
    };
    peer.addEventListener('icegatheringstatechange', check);
    signal.addEventListener('abort', abort, { once: true });
  });
}

/**
 * Connects the page's microphone and speakers to a conversation's live voice. Session.call suits
 * most uses. This is for a host that shows the conversation itself.
 */
export function startCall({ api, chat, voice, persona, ...host }: StartCallOptions): StartedCall {
  const abort = new AbortController();
  const { signal } = abort;
  let releaseMicrophone: (() => void) | undefined;
  let peer: RTCPeerConnection | undefined;
  let stream: MediaStream | undefined;
  let audio: HTMLAudioElement | undefined;
  let id: string | undefined;

  const stopTracks = (media?: MediaStream) => {
    for (const track of media?.getTracks() ?? []) track.stop();
  };
  const hangUp = (callId: string) => void api.endRealtime(callId).catch(() => {});
  const finish = (error?: Error) => {
    if (signal.aborted) return;
    clearTimeout(timer);
    abort.abort();
    stopTracks(stream);
    peer?.close();
    if (audio) {
      audio.pause();
      audio.srcObject = null;
      audio.remove();
    }
    releaseMicrophone?.();
    if (id) hangUp(id);
    host.onEnded(error);
  };
  const fail = (message: string) => finish(new Error(message));
  let timer = setTimeout(() => fail('The call could not connect. Try again.'), 40_000);

  const connect = async (): Promise<boolean> => {
    const problem = callSupportProblem();
    if (problem) throw new Error(problem);
    releaseMicrophone = claimMicrophone('call');
    // Use a media element for WebRTC playout: a WebAudio-only receiver can
    // remain silent in Chromium. Create it in the initiating user gesture.
    const player = document.createElement('audio');
    audio = player;
    player.autoplay = true;
    player.setAttribute('playsinline', '');
    player.hidden = true;
    document.body.append(player);
    const available = await api.getRealtimeCapabilities(signal);
    if (signal.aborted) return false;
    host.onCapabilities?.(available);
    if (!available.enabled || !available.available) {
      throw new Error(available.reason || 'Calls are not available.');
    }
    const media = await navigator.mediaDevices.getUserMedia({
      audio: { echoCancellation: true, noiseSuppression: true },
    });
    if (signal.aborted) {
      stopTracks(media);
      return false;
    }
    stream = media;
    const connection = new RTCPeerConnection();
    peer = connection;
    for (const track of media.getAudioTracks()) {
      track.addEventListener('ended', () => fail('The microphone disconnected.'), { once: true });
      connection.addTrack(track, media);
    }
    connection.ontrack = async (event) => {
      if (signal.aborted) return;
      try {
        player.srcObject = event.streams[0] || new MediaStream([event.track]);
        await player.play();
      } catch {
        fail('Could not play the call audio. Check browser audio permissions and try again.');
      }
    };
    connection.onconnectionstatechange = () => {
      if (signal.aborted) return;
      const { connectionState } = connection;
      if (connectionState === 'connected') {
        clearTimeout(timer);
        host.onConnected?.();
      } else if (connectionState === 'disconnected') {
        clearTimeout(timer);
        timer = setTimeout(() => fail('The call disconnected. Try again.'), 10_000);
      } else if (connectionState === 'failed' || connectionState === 'closed') {
        fail('The call disconnected. Try again.');
      }
    };
    // Negotiate the provider's data channel, but consume only the authenticated
    // server stream. Delegation and provider credentials stay on the server.
    connection.createDataChannel('oai-events');
    await connection.setLocalDescription(await connection.createOffer());
    await waitForICE(connection, signal);
    if (signal.aborted) return false;
    const offer = connection.localDescription?.sdp;
    if (!offer) throw new Error('Could not prepare the call.');
    // Do not abort an allocation on local cancellation: its late response must
    // be closed explicitly, rather than losing the allocated provider call ID.
    const session = await api.startRealtime(offer, chat, {
      signal: AbortSignal.timeout(45_000),
      voice,
      persona,
    });
    if (signal.aborted) {
      hangUp(session.id);
      return false;
    }
    id = session.id;
    if (session.conversationId !== chat.conversationId)
      throw new Error('The call changed conversations unexpectedly.');
    await host.onStarted?.(session.conversationId, signal);
    if (signal.aborted) return false;
    await connection.setRemoteDescription({ type: 'answer', sdp: session.answer });
    if (signal.aborted) return false;
    void api
      .streamRealtime(session.id, {
        signal,
        onEvent: (event) => {
          if (signal.aborted) return;
          if (event.kind === 'closed') finish();
          else if (event.kind === 'error') fail(event.text || 'The call failed. Try again.');
          else host.onEvent?.(event);
        },
      })
      .then(
        () => fail('The call disconnected. Try again.'),
        (cause: unknown) => fail(cause instanceof Error ? cause.message : 'The call disconnected.')
      );
    return true;
  };

  const started = connect().catch((cause: unknown) => {
    fail(
      cause instanceof DOMException && cause.name === 'NotAllowedError'
        ? 'Microphone access was denied. Allow microphone access and try again.'
        : cause instanceof Error
          ? cause.message
          : 'Could not start the call.'
    );
    return false;
  });
  return {
    started,
    mute(muted) {
      for (const track of stream?.getAudioTracks() ?? []) track.enabled = !muted;
    },
    end: () => finish(),
  };
}
