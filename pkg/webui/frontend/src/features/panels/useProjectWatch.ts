import { useEffect, useEffectEvent } from 'react';
import apiService from '../../services/api';
import type { ProjectNotice } from '../../types';

/**
 * Calls load at once and after every change to a project. Notices only say what
 * changed, so load reads the current state. Without a notice anything may have.
 */
export const useProjectWatch = (
  projectId: string | undefined,
  load: (notice?: ProjectNotice) => Promise<void>,
  handlers: { onError: (message: string) => void; onDisconnect?: () => void }
) => {
  const run = useEffectEvent(load);
  const disconnected = useEffectEvent(() => handlers.onDisconnect?.());
  const fail = useEffectEvent((error: unknown) =>
    handlers.onError(error instanceof Error ? error.message : 'Could not load the project')
  );

  useEffect(() => {
    if (!projectId) return;
    const controller = new AbortController();
    const refresh = (notice?: ProjectNotice) => {
      run(notice).catch((error) => {
        if (!controller.signal.aborted) fail(error);
      });
    };
    refresh();
    apiService
      .watchProject(projectId, {
        signal: controller.signal,
        onChange: refresh,
        onDisconnect: () => disconnected(),
      })
      .catch((error) => {
        if (!controller.signal.aborted) fail(error);
      });
    return () => controller.abort();
  }, [projectId]);
};
