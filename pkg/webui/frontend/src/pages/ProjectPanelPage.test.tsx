import { render, screen } from '@testing-library/react';
import { MemoryRouter, Route, Routes } from 'react-router';
import { beforeEach, expect, it, vi } from 'vitest';
import { sampleProjectPanels, sampleProjects } from '../stories/fixtures';
import ProjectPanelPage from './ProjectPanelPage';

const api = vi.hoisted(() => ({
  getProject: vi.fn(),
  getProjectPanels: vi.fn(),
  watchProject: vi.fn(),
}));
vi.mock('../services/api', () => ({ default: api }));

const open = (path: string) =>
  render(
    <MemoryRouter initialEntries={[path]}>
      <Routes>
        <Route element={<ProjectPanelPage />} path="/projects/:id/panels/:name" />
      </Routes>
    </MemoryRouter>
  );

beforeEach(() => {
  vi.resetAllMocks();
  api.getProject.mockResolvedValue(sampleProjects[0]);
  api.getProjectPanels.mockResolvedValue(sampleProjectPanels);
  api.watchProject.mockReturnValue(new Promise(() => {}));
});

it('shows a panel without a chat', async () => {
  open('/projects/webshop/panels/board?item=pay');
  expect(await screen.findByTitle('Task board')).toHaveAttribute(
    'src',
    sampleProjectPanels[0].document
  );
  expect(await screen.findByText(/Webshop/)).toBeVisible();
  expect(document.title).toBe('Task board');
  expect(screen.queryByRole('link', { name: /on its own page/ })).not.toBeInTheDocument();
});

it('explains a panel or project that is gone', async () => {
  const { unmount } = open('/projects/webshop/panels/missing');
  expect(await screen.findByText('This panel does not exist any more.')).toBeVisible();
  unmount();
  api.getProjectPanels.mockRejectedValue(new Error('project not found'));
  open('/projects/missing/panels/board');
  expect(await screen.findByRole('alert')).toHaveTextContent('project not found');
  expect(screen.getByRole('link', { name: 'Go to your chats' })).toBeVisible();
});
