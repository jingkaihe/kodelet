import { useEffect, useEffectEvent, useState } from 'react';

/**
 * Loads a value, and loads it again when the key changes. Until then, and when
 * loading fails, the previous value stays. Without a key nothing is loaded.
 */
export const useLoaded = <Value>(
  key: string | null,
  initial: Value,
  load: () => Promise<Value>
): Value => {
  const [value, setValue] = useState(initial);
  const run = useEffectEvent(load);
  useEffect(() => {
    if (key === null) return;
    let current = true;
    run()
      .then((loaded) => current && setValue(loaded))
      .catch((error) => console.error(`Failed to load ${key}`, error));
    return () => {
      current = false;
    };
  }, [key]);
  return value;
};
