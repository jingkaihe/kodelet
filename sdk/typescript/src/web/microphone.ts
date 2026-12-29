/** What the page uses its microphone for. */
export type MicrophoneUse = 'dictation' | 'call';

let current: MicrophoneUse | null = null;
const listeners = new Set<() => void>();

function set(use: MicrophoneUse | null): void {
  current = use;
  for (const listener of listeners) listener();
}

export const microphoneUse = (): MicrophoneUse | null => current;

/** Calls the listener when microphoneUse() changes, until the returned function is called. */
export function watchMicrophone(listener: () => void): () => void {
  listeners.add(listener);
  return () => void listeners.delete(listener);
}

/** Reserves the page's one microphone until the returned function is called. Throws if in use. */
export function claimMicrophone(use: MicrophoneUse): () => void {
  if (current)
    throw new Error(current === 'call' ? 'End the call first.' : 'Finish dictation first.');
  set(use);
  return () => set(null);
}
