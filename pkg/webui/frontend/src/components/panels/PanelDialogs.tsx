import React from 'react';
import apiService from '../../services/api';
import type { Project, ProjectPanel, ProjectPanelVersion } from '../../types';
import { formatCompactRelativeTime, showToast } from '../../utils';
import { Actor, Muted, SectionTitle, SmallButton } from '../chat/projectParts';
import { SettingsDialog, SettingsSelect, SettingsTextField } from '../chat/SettingsDialog';
import { PANEL_ICONS } from './panelIcons';

/** Runs one change at a time and reports how it went. */
const useAction = () => {
  const [busy, setBusy] = React.useState(false);
  const [error, setError] = React.useState('');
  const run = async (action: () => Promise<unknown>, success: string): Promise<boolean> => {
    setBusy(true);
    setError('');
    try {
      await action();
      showToast(success, 'success');
      return true;
    } catch (failure) {
      setError(failure instanceof Error ? failure.message : 'Could not save the change');
      return false;
    } finally {
      setBusy(false);
    }
  };
  const alert = error ? (
    <p className="composer-error" role="alert">
      {error}
    </p>
  ) : null;
  return { busy, run, alert };
};

interface PanelSettingsDialogProps {
  /** The project's panels, which include the one to change. */
  panels: ProjectPanel[];
  panelId: string;
  onClose: () => void;
}

export const PanelSettingsDialog = ({ panels, panelId, onClose }: PanelSettingsDialogProps) => {
  const [opened] = React.useState(panels);
  const position = opened.findIndex((candidate) => candidate.id === panelId);
  const panel = panels.find((candidate) => candidate.id === panelId) ?? opened[position];
  const [title, setTitle] = React.useState(panel.title);
  const [icon, setIcon] = React.useState(panel.icon ?? '');
  const [place, setPlace] = React.useState(String(position));
  const [versions, setVersions] = React.useState<ProjectPanelVersion[]>([]);
  const [deleting, setDeleting] = React.useState(false);
  const { busy, run, alert } = useAction();

  // biome-ignore lint/correctness/useExhaustiveDependencies: A new version joins the list.
  React.useEffect(() => {
    let current = true;
    apiService
      .getProjectPanelVersions(panelId)
      .then((loaded) => current && setVersions(loaded))
      .catch((failure) => console.error('Failed to load panel versions', failure));
    return () => {
      current = false;
    };
  }, [panelId, panel.version]);

  const save = async () => {
    const saved = await run(
      () =>
        apiService.updateProjectPanel(panel.id, {
          title: title.trim(),
          icon,
          ...(place === String(position) ? {} : { position: Number(place) }),
        }),
      'Panel saved'
    );
    if (saved) onClose();
  };

  return (
    <SettingsDialog
      actions={
        <button
          className="new-chat-primary-button"
          disabled={busy || !title.trim()}
          onClick={() => void save()}
          type="button"
        >
          Save
        </button>
      }
      closeLabel="Close dialog"
      initialFocus="#panel-title"
      onClose={onClose}
      returnFocusSelector="[data-testid='panel-settings-button']"
      testId="panel-dialog"
      title="Panel settings"
    >
      {alert}
      <div className="new-chat-dialog-grid">
        <SettingsTextField
          id="panel-title"
          label="Title"
          onChange={setTitle}
          testId="panel-title-input"
          value={title}
        />
        <SettingsSelect
          label="Icon"
          onChange={setIcon}
          options={[
            { value: '', label: 'Default' },
            ...Object.keys(PANEL_ICONS).map((name) => ({ value: name, label: name })),
          ]}
          testId="panel-icon-select"
          value={icon}
        />
        <SettingsSelect
          label="Position"
          onChange={setPlace}
          options={opened.map((candidate, index) => ({
            value: String(index),
            label:
              index === position
                ? `${index + 1} (now)`
                : `${index + 1}, where ${candidate.title} is`,
          }))}
          testId="panel-position-select"
          value={place}
        />
      </div>
      {panel.approved_sites.length > 0 ? (
        <section aria-label="Allowed sites" className="mt-4 flex flex-col gap-2">
          <SectionTitle>Allowed sites</SectionTitle>
          {panel.approved_sites.map((site) => (
            <div className="flex items-center justify-between gap-3 text-[0.76rem]" key={site}>
              {site}
              <SmallButton
                aria-label={`Stop allowing ${site}`}
                disabled={busy}
                onClick={() =>
                  void run(
                    () =>
                      apiService.approvePanelSites(
                        panel.id,
                        panel.approved_sites.filter((other) => other !== site)
                      ),
                    `${site} is no longer allowed`
                  )
                }
              >
                Stop allowing
              </SmallButton>
            </div>
          ))}
        </section>
      ) : null}
      <section aria-label="Versions" className="mt-4 flex flex-col gap-2">
        <SectionTitle>Versions</SectionTitle>
        {versions.map((version) => (
          <div className="flex items-center justify-between gap-3" key={version.version}>
            <span className="min-w-0 text-[0.76rem] leading-5">
              {version.version}. {version.note || 'No note'}{' '}
              <Muted>
                by <Actor by={version.created_by} onOpen={onClose} />,{' '}
                {formatCompactRelativeTime(version.created_at)}
              </Muted>
            </span>
            {version.version === panel.version ? (
              <Muted>Current</Muted>
            ) : (
              <SmallButton
                aria-label={`Restore version ${version.version}`}
                disabled={busy}
                onClick={() =>
                  void run(
                    () => apiService.restoreProjectPanel(panel.id, version.version),
                    `Version ${version.version} is current again`
                  )
                }
              >
                Restore
              </SmallButton>
            )}
          </div>
        ))}
        <Muted>Restoring a version does not change the project's data.</Muted>
      </section>
      <section aria-label="Delete" className="mt-4 flex flex-wrap items-center gap-2">
        {deleting ? (
          <>
            <span className="text-[0.76rem]">
              Delete the panel and its versions for good? The project's data stays.
            </span>
            <SmallButton onClick={() => setDeleting(false)}>Keep it</SmallButton>
            <SmallButton
              disabled={busy}
              onClick={() =>
                void run(() => apiService.deleteProjectPanel(panel.id), 'Panel deleted').then(
                  (done) => done && onClose()
                )
              }
              primary
            >
              Delete for good
            </SmallButton>
          </>
        ) : (
          <SmallButton onClick={() => setDeleting(true)}>Delete panel</SmallButton>
        )}
      </section>
    </SettingsDialog>
  );
};

const nameFrom = (title: string) =>
  title
    .toLowerCase()
    .replace(/[^a-z0-9]+/g, '-')
    .replace(/^-+|-+$/g, '')
    .slice(0, 63);

interface UploadPanelDialogProps {
  project: Pick<Project, 'id' | 'name'>;
  onClose: () => void;
}

/** Saves an HTML file as a panel. An agent usually does this when asked for one. */
export const UploadPanelDialog = ({ project, onClose }: UploadPanelDialogProps) => {
  const [title, setTitle] = React.useState('');
  const [sites, setSites] = React.useState('');
  const [file, setFile] = React.useState<File | null>(null);
  const { busy, run, alert } = useAction();

  const upload = async () => {
    if (!file) return;
    const uploaded = await run(
      () =>
        apiService.uploadProjectPanel(project.id, {
          name: nameFrom(title) || 'panel',
          title: title.trim(),
          sites: sites.split(/[\s,]+/).filter(Boolean),
          html: file,
        }),
      'Panel added'
    );
    if (uploaded) onClose();
  };

  return (
    <SettingsDialog
      actions={
        <button
          className="new-chat-primary-button"
          disabled={busy || !file || !title.trim()}
          onClick={() => void upload()}
          type="button"
        >
          Add panel
        </button>
      }
      closeLabel="Close dialog"
      initialFocus="#panel-title"
      onClose={onClose}
      returnFocusSelector="[data-testid='sidebar-new-project']"
      testId="panel-dialog"
      title={`Add a panel to ${project.name}`}
    >
      {alert}
      <p className="m-0 mb-4 text-[0.8rem] leading-6">
        A panel is a web page that shows and changes this project's data. You can also ask an agent
        in the project to make one.
      </p>
      <div className="new-chat-dialog-grid">
        <SettingsTextField
          id="panel-title"
          label="Title"
          onChange={setTitle}
          testId="panel-title-input"
          value={title}
        />
        <label className="new-chat-field new-chat-field-wide">
          <span className="new-chat-field-label">HTML file</span>
          <input
            accept=".html,.htm,text/html"
            className="new-chat-field-control py-2"
            onChange={(event) => setFile(event.target.files?.[0] ?? null)}
            type="file"
          />
        </label>
        <SettingsTextField
          label="Sites it uses"
          note="Optional. HTTPS hosts such as cdn.jsdelivr.net. You are asked to allow them when you open the panel."
          onChange={setSites}
          testId="panel-sites-input"
          value={sites}
        />
      </div>
    </SettingsDialog>
  );
};
