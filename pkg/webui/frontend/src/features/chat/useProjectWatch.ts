import { useEffect, useEffectEvent } from 'react';
import apiService from '../../services/api';
import type { ProjectNotice } from '../../types';

/**
 * Calls load at once and after every change to a project. Notices only say what
 * changed, so load reads the current state. A failed load is reported.
 */
export const useProjectWatch = (
  projectId: string,
  load: (notice?: ProjectNotice) => Promise<void>,
  onError: (message: string) => void
) => {
  const run = useEffectEvent(load);
  const fail = useEffectEvent((error: unknown) =>
    onError(error instanceof Error ? error.message : 'Could not load the project')
  );

  useEffect(() => {
    const controller = new AbortController();
    const refresh = (notice?: ProjectNotice) => {
      run(notice).catch((error) => {
        if (!controller.signal.aborted) fail(error);
      });
    };
    refresh();
    apiService
      .watchProject(projectId, { signal: controller.signal, onChange: refresh })
      .catch((error) => {
        if (!controller.signal.aborted) fail(error);
      });
    return () => controller.abort();
  }, [projectId]);
};
