import { ExternalLink, SlidersHorizontal } from 'lucide-react';
import React from 'react';
import {
  type DeletedPanelItem,
  PanelHost,
  type PanelQuestion,
  type PanelTheme,
} from '../../features/panels/panelHost';
import { useProjectWatch } from '../../features/panels/useProjectWatch';
import apiService from '../../services/api';
import { subscribeTheme } from '../../theme';
import type { Project, ProjectPanel } from '../../types';
import { showToast } from '../../utils';
import { Actor, plural, SmallButton } from '../chat/projectParts';

const UNDO_MS = 10_000;

const readPanelTheme = (): PanelTheme => {
  const style = getComputedStyle(document.documentElement);
  const read = (name: string) => style.getPropertyValue(name).trim();
  const ink = read('--kodelet-dark-rgb');
  return {
    scheme: style.colorScheme,
    background: read('--kodelet-light') || read('--kodelet-surface'),
    surface: read('--kodelet-surface'),
    text: `rgb(${ink})`,
    muted: read('--kodelet-muted'),
    accent: read('--kodelet-link'),
    line: `rgb(${ink} / 0.14)`,
    // A panel cannot load Kodelet's own font, so name ones that systems have.
    font: `${read('--font-mono').split(',')[0]}, ui-monospace, Menlo, Consolas, monospace`,
  };
};

const describeQuestion = (question: PanelQuestion) => {
  switch (question.kind) {
    case 'link':
      return { text: `Open ${question.url}?`, allow: 'Open' };
    case 'deletes':
      return {
        text: 'This panel wants to delete more than 10 items. Let it go on?',
        allow: 'Allow',
      };
    case 'changes':
      return {
        text: 'This panel made 120 changes within a minute, so it is paused.',
        allow: 'Let it go on',
      };
  }
};

/** A message from Kodelet, outside the frame where a panel cannot imitate it. */
const Bar = ({ children, role }: { children: React.ReactNode; role?: 'alert' | 'status' }) => (
  <div
    className="flex shrink-0 flex-wrap items-center gap-2 border-b border-[var(--sidebar-stroke-strong)] bg-[color-mix(in_srgb,var(--kodelet-link)_8%,transparent)] px-4 py-2 [overflow-wrap:anywhere]"
    role={role}
  >
    {children}
  </div>
);

interface PanelFrameProps {
  projectId: string;
  panel: ProjectPanel;
  item?: string;
  onReload: () => void;
}

const PanelFrame = ({ projectId, panel, item, onReload }: PanelFrameProps) => {
  const frameRef = React.useRef<HTMLIFrameElement>(null);
  const hostRef = React.useRef<PanelHost | null>(null);
  const [ready, setReady] = React.useState(false);
  const [replaced, setReplaced] = React.useState(false);
  const [problem, setProblem] = React.useState('');
  const [question, setQuestion] = React.useState<{
    asked: PanelQuestion;
    answer: (allowed: boolean) => void;
  } | null>(null);
  const [deleted, setDeleted] = React.useState<DeletedPanelItem[]>([]);

  // The panel's document names this frame, so one host serves it for its whole life.
  const createHost = React.useEffectEvent((frame: HTMLIFrameElement) => {
    hostRef.current = new PanelHost({
      panel,
      frame,
      item,
      api: apiService,
      theme: readPanelTheme(),
      ask: (asked) =>
        new Promise((resolve) => {
          setQuestion({
            asked,
            answer: (allowed) => {
              setQuestion(null);
              resolve(allowed);
            },
          });
        }),
      onReady: () => setReady(true),
      onReplaced: () => setReplaced(true),
      onDeleted: (gone) => setDeleted((current) => [...current, gone]),
    });
  });
  React.useLayoutEffect(() => {
    if (!frameRef.current) return;
    createHost(frameRef.current);
    const unsubscribe = subscribeTheme(() => hostRef.current?.setTheme(readPanelTheme()));
    return () => {
      unsubscribe();
      hostRef.current?.close();
    };
  }, []);

  useProjectWatch(
    projectId,
    async (notice) => {
      setProblem('');
      if (!notice || notice.collections) hostRef.current?.refresh(notice?.collections);
    },
    {
      onError: setProblem,
      onDisconnect: () =>
        setProblem('Disconnected from Kodelet. Changes are not saved until it is back.'),
    }
  );

  React.useEffect(() => {
    if (deleted.length === 0) return;
    const timer = window.setTimeout(() => setDeleted([]), UNDO_MS);
    return () => window.clearTimeout(timer);
  }, [deleted]);

  const undoDelete = async () => {
    setDeleted([]);
    try {
      for (const collection of new Set(deleted.map((gone) => gone.collection))) {
        await apiService.applyProjectItems(
          projectId,
          collection,
          deleted
            .filter((gone) => gone.collection === collection)
            .map(({ id, version }) => ({ id, restore: version }))
        );
      }
    } catch (error) {
      showToast(error instanceof Error ? error.message : 'Could not undo', 'error');
    }
  };

  if (replaced) {
    return (
      <div className="flex flex-1 flex-col items-start gap-3 p-4" role="alert">
        <p className="m-0">
          This panel tried to load another page, so it was disconnected from the project.
        </p>
        <SmallButton onClick={onReload}>Reload the panel</SmallButton>
      </div>
    );
  }
  const asked = question ? describeQuestion(question.asked) : null;
  return (
    <>
      {problem ? <Bar role="alert">{problem}</Bar> : null}
      {question && asked ? (
        <Bar role="alert">
          <span className="min-w-0 flex-1">{asked.text}</span>
          <SmallButton onClick={() => question.answer(false)}>Stop</SmallButton>
          <SmallButton onClick={() => question.answer(true)} primary>
            {asked.allow}
          </SmallButton>
        </Bar>
      ) : null}
      {deleted.length > 0 ? (
        <Bar role="status">
          <span className="min-w-0 flex-1">
            Deleted {plural(deleted.length, 'item')} from{' '}
            {[...new Set(deleted.map((gone) => gone.collection))].join(', ')}.
          </span>
          <SmallButton onClick={() => void undoDelete()}>Undo</SmallButton>
        </Bar>
      ) : null}
      {/* Never add allow-same-origin: the panel could then act as the signed-in user. */}
      <iframe
        className="min-h-0 w-full flex-1 border-0 transition-opacity"
        ref={frameRef}
        referrerPolicy="no-referrer"
        sandbox="allow-scripts allow-forms"
        src={panel.document}
        style={{ opacity: ready ? 1 : 0 }}
        title={panel.title}
      />
    </>
  );
};

interface ProjectPanelViewProps {
  project: Pick<Project, 'id' | 'name'>;
  /** The panel as it is now. One that is open keeps its version until it is reloaded. */
  panel: ProjectPanel;
  /** The item that the page's address names. */
  item?: string;
  /** The panel has the page to itself. */
  standalone?: boolean;
  onSettings: () => void;
}

/** Shows a panel in its sandbox, under a header that the panel cannot change. */
const ProjectPanelView = ({
  project,
  panel,
  item,
  standalone,
  onSettings,
}: ProjectPanelViewProps) => {
  const [shown, setShown] = React.useState(panel);
  const [reloads, setReloads] = React.useState(0);
  const [approving, setApproving] = React.useState(false);
  const [error, setError] = React.useState('');
  /** The version that the user chose to open without some of its sites. */
  const [openedWithout, setOpenedWithout] = React.useState(0);
  const waiting = shown.sites.filter((site) => !shown.approved_sites.includes(site));
  const askForSites = waiting.length > 0 && openedWithout !== shown.version;
  // Nothing is lost by replacing a page that has not been opened.
  const current = askForSites ? panel : shown;

  const reload = (next: ProjectPanel) => {
    setShown(next);
    setReloads((count) => count + 1);
  };
  const approve = async () => {
    setApproving(true);
    setError('');
    try {
      reload(
        await apiService.approvePanelSites(current.id, [...current.approved_sites, ...waiting])
      );
    } catch (failure) {
      setError(failure instanceof Error ? failure.message : 'Could not save your answer');
    }
    setApproving(false);
  };

  return (
    <section aria-label={`${panel.title} panel`} className="workspace-side-panel">
      <header className="flex h-[var(--workspace-header-height)] shrink-0 items-center gap-2 border-b border-[var(--sidebar-stroke-strong)] px-4">
        <h2 className="m-0 shrink-0 font-mono text-[0.78rem] font-semibold">{panel.title}</h2>
        <span className="min-w-0 flex-1 truncate text-[0.7rem] text-[var(--kodelet-muted)]">
          {project.name} · made by <Actor by={panel.created_by} />
        </span>
        {standalone ? null : (
          <a
            aria-label={`Open ${panel.title} on its own page`}
            className="sidebar-toggle-button"
            href={`/projects/${encodeURIComponent(project.id)}/panels/${panel.name}`}
            rel="noopener"
            target="_blank"
            title="Open on its own page"
          >
            <ExternalLink aria-hidden="true" className="h-4 w-4" strokeWidth={1.8} />
          </a>
        )}
        <button
          aria-label={`Settings for ${panel.title}`}
          className="sidebar-toggle-button"
          data-testid="panel-settings-button"
          onClick={onSettings}
          title="Panel settings"
          type="button"
        >
          <SlidersHorizontal aria-hidden="true" className="h-4 w-4" strokeWidth={1.8} />
        </button>
      </header>
      {askForSites ? (
        <div className="flex flex-1 flex-col items-start gap-3 overflow-auto p-4">
          <p className="m-0 font-semibold">
            {current.title} wants to use {waiting.length === 1 ? 'this site' : 'these sites'}:
          </p>
          <ul className="m-0 pl-4">
            {waiting.map((site) => (
              <li key={site}>{site}</li>
            ))}
          </ul>
          <p className="m-0 text-[var(--kodelet-muted)]">
            It can load code from {waiting.length === 1 ? 'it' : 'them'}, and send this project's
            data there. Later versions of the panel can use {waiting.length === 1 ? 'it' : 'them'}{' '}
            too, until you change this in its settings.
          </p>
          {error ? (
            <p className="composer-error" role="alert">
              {error}
            </p>
          ) : null}
          <div className="flex flex-wrap gap-2">
            <SmallButton onClick={() => setOpenedWithout(shown.version)}>
              Open without {waiting.length === 1 ? 'it' : 'them'}
            </SmallButton>
            <SmallButton disabled={approving} onClick={() => void approve()} primary>
              Allow
            </SmallButton>
          </div>
        </div>
      ) : (
        <>
          {panel.document !== shown.document ? (
            <Bar role="status">
              <span className="min-w-0 flex-1">
                {panel.version === shown.version
                  ? 'The panel changed.'
                  : 'There is another version of this panel.'}
              </span>
              <SmallButton onClick={() => reload(panel)}>Reload</SmallButton>
            </Bar>
          ) : null}
          <PanelFrame
            item={item}
            key={`${shown.document}:${reloads}`}
            onReload={() => reload(panel)}
            panel={shown}
            projectId={project.id}
          />
        </>
      )}
    </section>
  );
};

export default ProjectPanelView;
