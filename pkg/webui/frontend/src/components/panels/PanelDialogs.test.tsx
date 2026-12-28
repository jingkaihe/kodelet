import { fireEvent, render, screen, waitFor, within } from '@testing-library/react';
import { MemoryRouter } from 'react-router';
import { beforeEach, describe, expect, it, vi } from 'vitest';
import { samplePanelTemplates, sampleProjectPanels, sampleProjects } from '../../stories/fixtures';
import { AddPanelDialog, PanelSettingsDialog } from './PanelDialogs';

const api = vi.hoisted(() => ({
  addPanelFromTemplate: vi.fn(),
  approvePanelSites: vi.fn(),
  deleteProjectPanel: vi.fn(),
  getPanelTemplates: vi.fn(),
  getProjectPanelVersions: vi.fn(),
  restoreProjectPanel: vi.fn(),
  updateProjectPanel: vi.fn(),
  uploadProjectPanel: vi.fn(),
}));
vi.mock('../../services/api', () => ({ default: api }));

const [board, timeline] = sampleProjectPanels;

const openSettings = async () => {
  const onClose = vi.fn();
  render(
    <MemoryRouter>
      <PanelSettingsDialog
        onClose={onClose}
        panelId={board.id}
        panels={[{ ...board, approved_sites: ['a.example.com', 'b.example.com'] }, timeline]}
      />
    </MemoryRouter>
  );
  await screen.findByRole('button', { name: 'Restore version 2' });
  return onClose;
};

const choose = (label: string, option: string) => {
  fireEvent.click(screen.getByRole('combobox', { name: label }));
  fireEvent.click(
    within(screen.getByRole('listbox', { name: label })).getByRole('option', { name: option })
  );
};

describe('panel dialogs', () => {
  beforeEach(() => {
    vi.resetAllMocks();
    api.getProjectPanelVersions.mockResolvedValue(
      [3, 2].map((version) => ({
        version,
        sites: [],
        note: `Change ${version}`,
        created_by: 'user:Anna',
        created_at: '2026-12-26T10:00:00Z',
      }))
    );
  });

  it('changes how a panel is shown', async () => {
    const onClose = await openSettings();
    fireEvent.change(screen.getByRole('textbox', { name: 'Title' }), {
      target: { value: ' Tasks ' },
    });
    choose('Icon', 'list');
    choose('Position', '2, where Timeline is');
    fireEvent.click(screen.getByRole('button', { name: 'Save' }));
    await waitFor(() => expect(onClose).toHaveBeenCalled());
    expect(api.updateProjectPanel).toHaveBeenCalledWith(board.id, {
      title: 'Tasks',
      icon: 'list',
      position: 1,
    });
  });

  it('restores a version, stops allowing a site, and asks before deleting', async () => {
    const onClose = await openSettings();
    expect(screen.queryByRole('button', { name: 'Restore version 3' })).not.toBeInTheDocument();
    fireEvent.click(screen.getByRole('button', { name: 'Restore version 2' }));
    await waitFor(() => expect(api.restoreProjectPanel).toHaveBeenCalledWith(board.id, 2));

    const allowed = await screen.findByRole('button', { name: 'Stop allowing a.example.com' });
    await waitFor(() => expect(allowed).toBeEnabled());
    fireEvent.click(allowed);
    await waitFor(() =>
      expect(api.approvePanelSites).toHaveBeenCalledWith(board.id, ['b.example.com'])
    );

    fireEvent.click(screen.getByRole('button', { name: 'Delete panel' }));
    expect(api.deleteProjectPanel).not.toHaveBeenCalled();
    await waitFor(() =>
      expect(screen.getByRole('button', { name: 'Delete for good' })).toBeEnabled()
    );
    fireEvent.click(screen.getByRole('button', { name: 'Delete for good' }));
    await waitFor(() => expect(onClose).toHaveBeenCalled());
    expect(api.deleteProjectPanel).toHaveBeenCalledWith(board.id);
  });

  it('adds a panel from a template that the chat has', async () => {
    api.getPanelTemplates.mockResolvedValue(samplePanelTemplates);
    api.addPanelFromTemplate.mockRejectedValueOnce(new Error('runner is offline'));
    api.addPanelFromTemplate.mockResolvedValue(timeline);
    const [onClose, onAdded] = [vi.fn(), vi.fn()];
    const target = { conversationId: 'chat' };
    render(
      <AddPanelDialog
        onAdded={onAdded}
        onClose={onClose}
        project={sampleProjects[0]}
        target={target}
      />
    );
    const add = await screen.findByRole('button', { name: 'Add Diagram' });
    expect(api.getPanelTemplates).toHaveBeenCalledWith(sampleProjects[0].id, target);
    expect(screen.getByText('from mermaid')).toBeVisible();
    expect(screen.getByText('from acme@panels/work')).toBeVisible();
    expect(screen.queryByRole('button', { name: 'Add Task board' })).not.toBeInTheDocument();
    expect(screen.getByText('Added')).toBeVisible();

    fireEvent.click(add);
    expect(await screen.findByRole('alert')).toHaveTextContent('runner is offline');
    expect(onClose).not.toHaveBeenCalled();
    fireEvent.click(add);
    await waitFor(() => expect(onClose).toHaveBeenCalled());
    expect(api.addPanelFromTemplate).toHaveBeenLastCalledWith(
      sampleProjects[0].id,
      'mermaid/diagram',
      target
    );
    expect(onAdded).toHaveBeenCalledWith(timeline);
  });

  it('tells no templates from templates that did not load', async () => {
    api.getPanelTemplates.mockResolvedValueOnce([]);
    const { unmount } = render(<AddPanelDialog onClose={vi.fn()} project={sampleProjects[0]} />);
    expect(await screen.findByText(/^None\./)).toBeVisible();
    expect(screen.queryByRole('alert')).not.toBeInTheDocument();
    unmount();

    api.getPanelTemplates.mockRejectedValue(new Error('runner is offline'));
    render(<AddPanelDialog onClose={vi.fn()} project={sampleProjects[0]} />);
    expect(await screen.findByRole('alert')).toHaveTextContent(
      'Could not load the templates: runner is offline'
    );
    expect(screen.queryByText(/^None\./)).not.toBeInTheDocument();
  });

  it('adds a panel from a file, and stays open when it is refused', async () => {
    api.getPanelTemplates.mockResolvedValue([]);
    const onClose = vi.fn();
    render(<AddPanelDialog onClose={onClose} project={sampleProjects[0]} />);
    const add = screen.getByRole('button', { name: 'Add file' });
    expect(add).toBeDisabled();
    const html = new File(['<p>Board</p>'], 'board.html', { type: 'text/html' });
    fireEvent.change(screen.getByRole('textbox', { name: 'Title' }), {
      target: { value: 'Q3 Board!' },
    });
    fireEvent.change(screen.getByRole('textbox', { name: 'External sites to use' }), {
      target: { value: 'unpkg.com,  cdn.jsdelivr.net' },
    });
    fireEvent.change(screen.getByLabelText('HTML file'), { target: { files: [html] } });
    api.uploadProjectPanel.mockRejectedValueOnce(new Error('the panel is empty'));
    fireEvent.click(add);
    expect(await screen.findByRole('alert')).toHaveTextContent('the panel is empty');
    expect(onClose).not.toHaveBeenCalled();
    fireEvent.click(add);
    await waitFor(() => expect(onClose).toHaveBeenCalled());
    expect(api.uploadProjectPanel).toHaveBeenLastCalledWith(sampleProjects[0].id, {
      name: 'q3-board',
      title: 'Q3 Board!',
      sites: ['unpkg.com', 'cdn.jsdelivr.net'],
      html,
    });
  });
});
