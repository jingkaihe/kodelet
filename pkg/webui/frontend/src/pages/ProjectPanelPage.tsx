import { useEffect, useState } from 'react';
import { Link, useParams, useSearchParams } from 'react-router';
import { PanelSettingsDialog } from '../components/panels/PanelDialogs';
import ProjectPanelView from '../components/panels/ProjectPanelView';
import { useProjectPanels } from '../features/panels/useProjectPanels';
import apiService from '../services/api';
import type { Project } from '../types';

/** A panel with the page to itself, which agents can link to. */
const ProjectPanelPage = () => {
  const { id = '', name = '' } = useParams();
  const [params] = useSearchParams();
  const [project, setProject] = useState<Project>();
  const [settingsOpen, setSettingsOpen] = useState(false);
  const { panels, loading, error } = useProjectPanels(id);
  const panel = panels.find((candidate) => candidate.name === name);
  const title = panel?.title;

  useEffect(() => {
    apiService
      .getProject(id)
      .then(setProject)
      .catch((failure) => console.error('Failed to load the project', failure));
  }, [id]);
  useEffect(() => {
    if (!title) return;
    const previous = document.title;
    document.title = title;
    return () => {
      document.title = previous;
    };
  }, [title]);

  return (
    <main className="flex h-full flex-col">
      {panel ? (
        <ProjectPanelView
          item={params.get('item') ?? undefined}
          key={panel.id}
          onSettings={() => setSettingsOpen(true)}
          panel={panel}
          project={{ id, name: project?.name ?? '' }}
          standalone
        />
      ) : (
        <div className="m-auto flex flex-col items-center gap-3 p-6 text-center font-mono text-[0.8rem]">
          <p className="m-0" role={error ? 'alert' : 'status'}>
            {error || (loading ? 'Loading the panel…' : 'This panel does not exist any more.')}
          </p>
          <Link className="underline underline-offset-2" to="/">
            Go to your chats
          </Link>
        </div>
      )}
      {panel && settingsOpen ? (
        <PanelSettingsDialog
          onClose={() => setSettingsOpen(false)}
          panelId={panel.id}
          panels={panels}
        />
      ) : null}
    </main>
  );
};

export default ProjectPanelPage;
