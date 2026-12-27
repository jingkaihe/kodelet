import { useEffect, useState } from 'react';
import apiService from '../../services/api';
import type { ProjectPanel } from '../../types';
import { useProjectWatch } from './useProjectWatch';

const NO_PANELS: ProjectPanel[] = [];

/** A project's panels as they are now, in the order that users arranged. */
export const useProjectPanels = (projectId: string | undefined) => {
  const [loaded, setLoaded] = useState<{ projectId?: string; panels: ProjectPanel[] }>({
    panels: NO_PANELS,
  });
  const [error, setError] = useState('');
  // biome-ignore lint/correctness/useExhaustiveDependencies: Another project has its own errors.
  useEffect(() => setError(''), [projectId]);

  useProjectWatch(
    projectId,
    async (notice) => {
      if (!projectId || (notice && !notice.panels)) return;
      setLoaded({ projectId, panels: await apiService.getProjectPanels(projectId) });
      setError('');
    },
    { onError: setError }
  );

  const current = Boolean(projectId) && loaded.projectId === projectId;
  return { panels: current ? loaded.panels : NO_PANELS, loading: !current, error };
};
