import { type StartedCall, startCall } from 'kodelet/web';
import { useCallback, useEffect, useEffectEvent, useLayoutEffect, useRef, useState } from 'react';
import apiService from '../../services/api';
import type { ChatRequest, RealtimeCapabilities, RealtimeEvent } from '../../types';

export function useRealtime({
  targetKey,
  chat,
  isDraft = false,
  blockedReason,
  onStarted,
  onEvent,
}: {
  targetKey: string;
  chat: ChatRequest;
  isDraft?: boolean;
  blockedReason?: string;
  onStarted?: (conversationId: string, signal: AbortSignal) => Promise<void>;
  onEvent: (event: RealtimeEvent) => void;
}) {
  const [capabilities, setCapabilities] = useState<RealtimeCapabilities | null>(null);
  const [phase, setPhase] = useState<'idle' | 'connecting' | 'connected'>('idle');
  const [muted, setMuted] = useState(false);
  const [selectedVoice, setSelectedVoice] = useState('');
  const [error, setError] = useState<string | null>(null);
  const callRef = useRef<StartedCall | null>(null);
  const target = useRef({ key: targetKey, id: chat.conversationId, isDraft });
  const handleEvent = useEffectEvent(onEvent);
  const handleStarted = useEffectEvent(async (id: string, signal: AbortSignal) =>
    onStarted?.(id, signal)
  );

  useEffect(() => {
    const controller = new AbortController();
    void apiService
      .getRealtimeCapabilities(controller.signal)
      .then((value) => {
        if (!controller.signal.aborted) setCapabilities(value);
      })
      .catch(() => {});
    return () => controller.abort();
  }, []);

  const end = useCallback(() => callRef.current?.end(), []);

  // Runner generations deliberately do not belong in the target key: reconnects
  // must not discard a call, but changing its conversation/workspace must.
  useLayoutEffect(() => {
    const previous = target.current;
    target.current = { key: targetKey, id: chat.conversationId, isDraft };
    // Saving this draft may canonicalize its workspace path. That is adoption,
    // not navigation to another call target.
    const adopted = previous.isDraft && !isDraft && previous.id === chat.conversationId;
    if (previous.key !== targetKey && !adopted) {
      end();
      setError(null);
    }
    if (previous.id !== chat.conversationId) setSelectedVoice('');
  }, [targetKey, chat.conversationId, isDraft, end]);
  useLayoutEffect(() => end, [end]);

  const start = async (): Promise<boolean> => {
    if (callRef.current) return false;
    if (blockedReason) {
      setError(blockedReason);
      return false;
    }
    setError(null);
    setMuted(false);
    setPhase('connecting');
    callRef.current = startCall({
      api: apiService,
      chat,
      voice: selectedVoice || undefined,
      onCapabilities: setCapabilities,
      onStarted: handleStarted,
      onConnected: () => setPhase('connected'),
      onEvent: (event) => {
        // Keep the call: the voice model is explaining the problem.
        if (event.kind === 'warning') setError(event.text || 'Live voice reported a problem.');
        else handleEvent(event);
      },
      onEnded: (cause) => {
        callRef.current = null;
        setPhase('idle');
        setMuted(false);
        if (cause) setError(cause.message);
      },
    });
    return callRef.current.started;
  };

  const toggleMute = () => {
    callRef.current?.mute(!muted);
    setMuted(!muted);
  };

  return {
    enabled: capabilities?.enabled === true,
    blockedReason,
    reason: blockedReason || capabilities?.reason,
    voice: selectedVoice || capabilities?.defaultVoice || '',
    defaultVoice: capabilities?.defaultVoice,
    voices: capabilities?.voices || [],
    setVoice: setSelectedVoice,
    phase,
    busy: phase !== 'idle',
    isBusy: () => callRef.current !== null,
    muted,
    error,
    dismissError: () => setError(null),
    start,
    end,
    toggleMute,
  };
}
