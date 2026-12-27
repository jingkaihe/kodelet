import { act, fireEvent, render, screen, waitFor } from '@testing-library/react';
import { MemoryRouter } from 'react-router';
import { beforeEach, describe, expect, it, vi } from 'vitest';
import type { PanelHostOptions } from '../../features/panels/panelHost';
import type { ProjectWatchOptions } from '../../services/chatEvents';
import { sampleProjectPanels, sampleProjects } from '../../stories/fixtures';
import type { ProjectPanel } from '../../types';
import ProjectPanelView from './ProjectPanelView';

const api = vi.hoisted(() => ({
  approvePanelSites: vi.fn(),
  applyProjectItems: vi.fn(),
  watchProject: vi.fn(),
}));
vi.mock('../../services/api', () => ({ default: api }));

const hosts = vi.hoisted(
  () => [] as { options: PanelHostOptions; refresh: unknown; close: unknown; setTheme: unknown }[]
);
vi.mock('../../features/panels/panelHost', () => ({
  PanelHost: class {
    refresh = vi.fn();
    close = vi.fn();
    setTheme = vi.fn();
    constructor(readonly options: PanelHostOptions) {
      hosts.push(this);
    }
  },
}));

const [board, timeline] = sampleProjectPanels;
let watch: ProjectWatchOptions;

const view = (panel: ProjectPanel) => (
  <MemoryRouter>
    <ProjectPanelView onSettings={vi.fn()} panel={panel} project={sampleProjects[0]} />
  </MemoryRouter>
);
const frame = () => screen.queryByTitle(/Task board|Timeline/);

describe('ProjectPanelView', () => {
  beforeEach(() => {
    vi.resetAllMocks();
    hosts.length = 0;
    api.watchProject.mockImplementation((_id, options) => {
      watch = options;
      return new Promise(() => {});
    });
  });

  it('shows the panel in a sandbox without access to Kodelet', () => {
    render(view(board));
    expect(frame()).toHaveAttribute('sandbox', 'allow-scripts allow-forms');
    expect(frame()).toHaveAttribute('src', board.document);
    expect(screen.getByText(/made by/)).toHaveTextContent('Webshop · made by an agent');
    expect(screen.getByRole('link', { name: /on its own page/ })).toHaveAttribute(
      'href',
      `/projects/${sampleProjects[0].id}/panels/board`
    );
  });

  it('asks before a panel first uses its sites', async () => {
    const approved = {
      ...timeline,
      approved_sites: timeline.sites,
      document: '/api/project-panels/timeline-id/document/approved',
    };
    api.approvePanelSites.mockRejectedValueOnce(new Error('offline')).mockResolvedValue(approved);
    render(view(timeline));
    expect(screen.getByText('cdn.jsdelivr.net')).toBeVisible();
    expect(frame()).not.toBeInTheDocument();

    fireEvent.click(screen.getByRole('button', { name: 'Allow' }));
    expect(await screen.findByRole('alert')).toHaveTextContent('offline');
    expect(frame()).not.toBeInTheDocument();
    fireEvent.click(screen.getByRole('button', { name: 'Allow' }));
    await waitFor(() => expect(frame()).toHaveAttribute('src', approved.document));
    expect(api.approvePanelSites).toHaveBeenLastCalledWith('timeline-id', ['cdn.jsdelivr.net']);
  });

  it('opens without the sites, and asks again when a new version still wants them', () => {
    const { rerender } = render(view(timeline));
    fireEvent.click(screen.getByRole('button', { name: 'Open without it' }));
    expect(frame()).toHaveAttribute('src', timeline.document);
    expect(api.approvePanelSites).not.toHaveBeenCalled();

    rerender(view({ ...timeline, version: 2, document: '/next' }));
    fireEvent.click(screen.getByRole('button', { name: 'Reload' }));
    expect(screen.getByRole('button', { name: 'Allow' })).toBeVisible();
  });

  it('keeps an open panel until the user reloads it', () => {
    const { rerender } = render(view(board));
    rerender(view({ ...board, version: 4, document: '/next', title: 'Tasks' }));
    expect(screen.getByRole('heading', { name: 'Tasks' })).toBeVisible();
    expect(frame()).toHaveAttribute('src', board.document);

    fireEvent.click(screen.getByRole('button', { name: 'Reload' }));
    expect(screen.getByTitle('Tasks')).toHaveAttribute('src', '/next');
    expect(screen.queryByRole('button', { name: 'Reload' })).not.toBeInTheDocument();
    expect(hosts).toHaveLength(2);
    expect(hosts[0].close).toHaveBeenCalled();
  });

  it('puts questions to the user outside the panel', async () => {
    render(view(board));
    const { ask } = hosts[0].options;
    let answer: Promise<boolean> = Promise.resolve(false);
    act(() => {
      answer = ask({ kind: 'link', url: 'https://example.com/docs' });
    });
    expect(screen.getByRole('alert')).toHaveTextContent('Open https://example.com/docs?');
    fireEvent.click(screen.getByRole('button', { name: 'Open' }));
    expect(await answer).toBe(true);
    expect(screen.queryByRole('alert')).not.toBeInTheDocument();
    act(() => {
      answer = ask({ kind: 'changes' });
    });
    fireEvent.click(screen.getByRole('button', { name: 'Stop' }));
    expect(await answer).toBe(false);
  });

  it('undoes everything the panel just deleted', async () => {
    render(view(board));
    const { onDeleted } = hosts[0].options;
    act(() => onDeleted({ collection: 'tasks', id: 'a', version: 3 }));
    act(() => onDeleted({ collection: 'tasks', id: 'b', version: 4 }));
    expect(screen.getByRole('status')).toHaveTextContent('Deleted 2 items from tasks.');
    fireEvent.click(screen.getByRole('button', { name: 'Undo' }));
    await waitFor(() =>
      expect(api.applyProjectItems).toHaveBeenCalledExactlyOnceWith(sampleProjects[0].id, 'tasks', [
        { id: 'a', restore: 3 },
        { id: 'b', restore: 4 },
      ])
    );
    expect(screen.queryByRole('status')).not.toBeInTheDocument();
  });

  it('passes on changes, and says when it is disconnected or replaced', async () => {
    render(view(board));
    const [host] = hosts;
    await act(async () => watch.onChange({ collections: ['tasks'] }));
    expect(host.refresh).toHaveBeenLastCalledWith(['tasks']);
    act(() => watch.onDisconnect?.());
    expect(screen.getByRole('alert')).toHaveTextContent('Disconnected from Kodelet');
    await act(async () => watch.onChange());
    expect(screen.queryByRole('alert')).not.toBeInTheDocument();
    expect(host.refresh).toHaveBeenLastCalledWith(undefined);

    act(() => host.options.onReplaced());
    expect(frame()).not.toBeInTheDocument();
    fireEvent.click(screen.getByRole('button', { name: 'Reload the panel' }));
    expect(frame()).toBeInTheDocument();
  });
});
