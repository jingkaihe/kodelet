import React from 'react';
import { useLoaded } from '../../features/panels/useLoaded';
import apiService from '../../services/api';
import type { Project, ProjectPanel, ProjectPanelVersion } from '../../types';
import { formatCompactRelativeTime } from '../../utils';
import { ActionDialog, useAction } from '../chat/ActionDialog';
import { Actor, Muted, Row, Section, SmallButton } from '../chat/projectParts';
import { SettingsSelect, SettingsTextField } from '../chat/SettingsDialog';
import { PANEL_ICONS } from './panelIcons';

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
  const [deleting, setDeleting] = React.useState(false);
  const action = useAction();
  const { busy, run } = action;
  const versions = useLoaded<ProjectPanelVersion[]>(
    `versions of panel ${panelId}, now at ${panel.version}`,
    [],
    () => apiService.getProjectPanelVersions(panelId)
  );

  return (
    <ActionDialog
      action={action}
      disabled={!title.trim()}
      initialFocus="#panel-title"
      onClose={onClose}
      onSubmit={() =>
        apiService.updateProjectPanel(panel.id, {
          title: title.trim(),
          icon,
          ...(place === String(position) ? {} : { position: Number(place) }),
        })
      }
      returnFocusSelector="[data-testid='panel-settings-button']"
      submitLabel="Save"
      success="Panel saved"
      title="Panel settings"
    >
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
        <Section title="Allowed sites">
          {panel.approved_sites.map((site) => (
            <Row key={site}>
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
            </Row>
          ))}
        </Section>
      ) : null}
      <Section title="Versions">
        {versions.map((version) => (
          <Row key={version.version}>
            <span className="min-w-0 leading-5">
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
          </Row>
        ))}
        <Muted>Restoring a version does not change the project's data.</Muted>
      </Section>
      <section aria-label="Delete" className="mt-4 flex flex-wrap items-center gap-2">
        {deleting ? (
          <>
            <span className="text-[0.76rem]">
              Delete the panel and its versions for good? The project's data stays.
            </span>
            <div className="flex gap-2">
              <SmallButton onClick={() => setDeleting(false)}>Keep it</SmallButton>
              <SmallButton
                danger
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
            </div>
          </>
        ) : (
          <SmallButton danger onClick={() => setDeleting(true)}>
            Delete panel
          </SmallButton>
        )}
      </section>
    </ActionDialog>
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

  const upload = async () => {
    if (!file) return;
    await apiService.uploadProjectPanel(project.id, {
      name: nameFrom(title) || 'panel',
      title: title.trim(),
      sites: sites.split(/[\s,]+/).filter(Boolean),
      html: file,
    });
  };

  return (
    <ActionDialog
      disabled={!file || !title.trim()}
      initialFocus="#panel-title"
      onClose={onClose}
      onSubmit={upload}
      submitLabel="Add panel"
      success="Panel added"
      title={`Add a panel to ${project.name}`}
    >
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
          label="External sites to use"
          note="Optional. Sites the panel loads libraries or data from, separated by commas. You are asked to allow them when you open the panel."
          onChange={setSites}
          placeholder="cdn.jsdelivr.net,unpkg.com"
          testId="panel-sites-input"
          value={sites}
        />
      </div>
    </ActionDialog>
  );
};
