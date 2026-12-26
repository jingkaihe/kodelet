import { act, fireEvent, render, screen, waitFor, within } from '@testing-library/react';
import { MemoryRouter } from 'react-router';
import { beforeEach, describe, expect, it, vi } from 'vitest';
import {
  sampleProjectChanges,
  sampleProjectCollections,
  sampleProjectItems,
  sampleProjects,
} from '../../stories/fixtures';
import type { ProjectNotice } from '../../types';
import ProjectDataDialog from './ProjectDataDialog';

const api = vi.hoisted(() => ({
  getProjectCollections: vi.fn(),
  getProjectChanges: vi.fn(),
  getProjectItems: vi.fn(),
  getProjectItemHistory: vi.fn(),
  applyProjectItems: vi.fn(),
  deleteProjectCollection: vi.fn(),
  restoreProjectCollection: vi.fn(),
  undoProjectChange: vi.fn(),
  watchProject: vi.fn(),
}));

vi.mock('../../services/api', () => ({ default: api }));

const [webshop] = sampleProjects;
let notify: (notice?: ProjectNotice) => void;

const renderDialog = async () => {
  const onClose = vi.fn();
  render(
    <MemoryRouter>
      <ProjectDataDialog onClose={onClose} project={webshop} />
    </MemoryRouter>
  );
  await screen.findByRole('region', { name: 'Collections' });
  return onClose;
};

const collections = () => within(screen.getByRole('region', { name: 'Collections' }));

describe('ProjectDataDialog', () => {
  beforeEach(() => {
    vi.resetAllMocks();
    api.getProjectCollections.mockResolvedValue(sampleProjectCollections);
    api.getProjectChanges.mockResolvedValue(sampleProjectChanges);
    api.getProjectItems.mockResolvedValue(sampleProjectItems);
    api.getProjectItemHistory.mockResolvedValue([
      {
        version: 3,
        data: { title: 'Tests' },
        updated_by: 'user',
        replaced_at: '2026-07-01T00:00:00Z',
      },
    ]);
    api.undoProjectChange.mockResolvedValue({ restored: [], deleted: [], skipped: [] });
    api.watchProject.mockImplementation((_id, { onChange }) => {
      notify = onChange;
      return new Promise(() => {});
    });
  });

  it('describes recent changes and undoes a whole request', async () => {
    const onClose = await renderDialog();
    const changes = within(screen.getByRole('region', { name: 'Recent changes' }));

    expect(changes.getAllByRole('listitem').map((row) => row.textContent)).toEqual([
      expect.stringContaining('An agent changed “Write payment tests” in tasks'),
      expect.stringContaining('Anna added “A”, “B”, “C” and 2 more items in decisions, tasks'),
    ]);
    fireEvent.click(changes.getByRole('button', { name: /Undo: changed “Write payment tests”/ }));
    await waitFor(() => expect(api.undoProjectChange).toHaveBeenCalledWith(webshop.id, 7));
    expect(screen.queryByRole('alert')).not.toBeInTheDocument();

    // What could not be undone is said, not hidden.
    api.undoProjectChange.mockResolvedValue({ skipped: sampleProjectChanges[0].items });
    fireEvent.click(changes.getByRole('button', { name: /Undo: changed “Write payment tests”/ }));
    expect(await screen.findByRole('alert')).toHaveTextContent(
      'Left “Write payment tests” alone, because it changed since.'
    );
    fireEvent.click(changes.getByRole('link', { name: 'An agent' }));
    expect(onClose).toHaveBeenCalled();
  });

  it('restores an earlier value of one item at the version shown', async () => {
    await renderDialog();
    fireEvent.click(collections().getByRole('button', { name: /^tasks/ }));
    fireEvent.click(await collections().findByRole('button', { name: /^Write payment tests/ }));
    fireEvent.click(await collections().findByRole('button', { name: /^Restore Tests from/ }));

    await waitFor(() =>
      expect(api.applyProjectItems).toHaveBeenCalledWith(webshop.id, 'tasks', [
        { id: 'tests', version: 7, restore: 3 },
      ])
    );
  });

  it('deletes a collection and brings it back', async () => {
    await renderDialog();
    fireEvent.click(collections().getByRole('button', { name: /^tasks/ }));
    fireEvent.click(collections().getByRole('button', { name: 'Delete collection' }));
    await waitFor(() =>
      expect(api.deleteProjectCollection).toHaveBeenCalledWith(webshop.id, 'tasks')
    );
    fireEvent.click(screen.getByRole('button', { name: 'Bring back ideas' }));
    await waitFor(() =>
      expect(api.restoreProjectCollection).toHaveBeenCalledWith(webshop.id, 'ideas')
    );
  });

  it('loads again when an agent changes something', async () => {
    await renderDialog();
    fireEvent.click(collections().getByRole('button', { name: /^tasks/ }));
    await collections().findByRole('button', { name: /^Write payment tests/ });
    api.getProjectItems.mockResolvedValue([
      { id: 'new', version: 9, data: { name: 'From an agent' } },
    ]);
    await act(async () => notify({ collections: ['tasks'] }));

    expect(await collections().findByRole('button', { name: /^From an agent/ })).toBeVisible();
  });

  it('explains an empty project and a failure to load', async () => {
    api.getProjectCollections.mockResolvedValue([]);
    api.getProjectChanges.mockResolvedValue([]);
    api.watchProject.mockRejectedValue(new Error('no live updates'));
    render(<ProjectDataDialog onClose={vi.fn()} project={webshop} />);

    expect(await screen.findByText(/There is no data yet/)).toBeVisible();
    expect(await screen.findByRole('alert')).toHaveTextContent('no live updates');
  });
});
