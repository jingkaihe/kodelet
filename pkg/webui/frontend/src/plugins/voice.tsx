import { callSupportProblem } from 'kodelet/web';
import { useEffect, useRef, useSyncExternalStore } from 'react';
import DictationDialog from '../components/chat/DictationDialog';
import { mediaSupportReason, useDictation } from '../features/chat/useDictation';
import apiService from '../services/api';
import type { PluginVoice, VoiceStatus } from './api';

interface Request {
  resolve: (text: string | null) => void;
  reject: (error: Error) => void;
  signal?: AbortSignal;
}

// Plugins load outside React, so this connects them to the dialog that the page mounts.
let request: Request | null = null;
const listeners = new Set<() => void>();

function setRequest(next: Request | null) {
  request = next;
  for (const listener of listeners) listener();
}

function subscribe(listener: () => void) {
  listeners.add(listener);
  return () => void listeners.delete(listener);
}

function toStatus({ enabled, available, reason }: VoiceStatus, problem: string | null) {
  const why = available ? problem : reason || 'Not available on this server.';
  return why ? { enabled, available: false, reason: why } : { enabled, available };
}

export const pluginVoice: PluginVoice = {
  async status() {
    const [dictation, calls] = await Promise.all([
      apiService.getTranscriptionCapabilities(),
      apiService.getRealtimeCapabilities(),
    ]);
    return {
      dictation: toStatus(dictation, mediaSupportReason()),
      calls: toStatus(calls, callSupportProblem()),
    };
  },
  dictate: ({ signal } = {}) =>
    new Promise((resolve, reject) => {
      if (signal?.aborted) resolve(null);
      else if (request) reject(new Error('Finish dictation first.'));
      else setRequest({ resolve, reject, signal });
    }),
};

/** Ends a plugin's dictation: for a dialog that matters more, or because the page is closing. */
export function cancelPluginDictation() {
  request?.resolve(null);
  setRequest(null);
}

export function PluginDictation() {
  const current = useSyncExternalStore(subscribe, () => request);
  useEffect(() => cancelPluginDictation, []);
  return current && <Dictation request={current} />;
}

function Dictation({ request: { resolve, reject, signal } }: { request: Request }) {
  const text = useRef<string | null>(null);
  const dictation = useDictation({
    targetKey: 'plugin',
    onStart: () => (transcript) => {
      text.current = transcript;
    },
  });

  // biome-ignore lint/correctness/useExhaustiveDependencies(dictation.start): Each request mounts its own component, and starts once.
  useEffect(() => {
    dictation.start();
    signal?.addEventListener('abort', cancelPluginDictation);
    return () => signal?.removeEventListener('abort', cancelPluginDictation);
  }, [signal]);

  // Settles once the dialog has closed and returned focus, so that the plugin can use the page.
  useEffect(() => {
    if (dictation.isBusy()) return;
    const timer = setTimeout(() => {
      if (dictation.error) reject(new Error(dictation.error));
      else resolve(text.current);
      setRequest(null);
    });
    return () => clearTimeout(timer);
  });

  return dictation.busy ? <DictationDialog {...dictation} onReturnFocus="body" /> : null;
}
