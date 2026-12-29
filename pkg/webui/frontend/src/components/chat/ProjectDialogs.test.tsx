import { act, fireEvent, render, screen, waitFor, within } from '@testing-library/react';
import type { ComponentProps } from 'react';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { sampleProfiles, sampleProjects, sampleRunners } from '../../stories/fixtures';
import ProjectDialogs from './ProjectDialogs';

const api = vi.hoisted(() => ({
  getConversations: vi.fn(),
  getCWDHints: vi.fn(),
  createProject: vi.fn(),
  updateProject: vi.fn(),
  deleteProject: vi.fn(),
  setConversationProject: vi.fn(),
}));

vi.mock('../../services/api', () => ({ default: api }));

const [webshop] = sampleProjects;

const renderDialog = (request: ComponentProps<typeof ProjectDialogs>['request']) => {
  const props = { onClose: vi.fn(), onSaved: vi.fn().mockResolvedValue(true) };
  render(
    <ProjectDialogs
      defaultRunnerId="runner-laptop"
      panels={[]}
      profiles={sampleProfiles}
      projects={sampleProjects}
      request={request}
      runners={sampleRunners}
      {...props}
    />
  );
  return props;
};

const choose = (label: string, option: string) => {
  fireEvent.click(screen.getByRole('combobox', { name: label }));
  fireEvent.click(
    within(screen.getByRole('listbox', { name: label })).getByRole('option', { name: option })
  );
};

describe('ProjectDialogs', () => {
  beforeEach(() => {
    vi.resetAllMocks();
    api.getConversations.mockResolvedValue({ conversations: [], total: 0 });
    api.getCWDHints.mockResolvedValue({ hints: [] });
  });

  afterEach(() => vi.useRealTimers());

  it.each([
    { total: 3, label: 'Add the 3 existing chats from this folder', include: true },
    { total: 1, label: 'Add the existing chat from this folder', include: false },
  ])('creates a project from a folder (existing chats: $include)', async ({
    total,
    label,
    include,
  }) => {
    api.getConversations.mockResolvedValue({ conversations: [], total });
    const props = renderDialog({
      kind: 'create',
      settings: { name: 'scripts', runnerId: 'runner-laptop', cwd: '/home/me/scripts' },
    });

    const box = await screen.findByRole('checkbox', { name: label });
    expect(box).toBeChecked();
    if (!include) fireEvent.click(box);
    expect(api.getConversations).toHaveBeenCalledWith(
      { cwd: '/home/me/scripts', runnerId: 'runner-laptop', projectId: 'none', limit: 1 },
      expect.any(AbortSignal)
    );
    expect(screen.getByTestId('cwd-input')).toHaveValue('/home/me/scripts');
    fireEvent.change(screen.getByRole('textbox', { name: 'Name' }), {
      target: { value: ' Scripts ' },
    });
    choose('Profile', 'code-review');
    fireEvent.click(screen.getByRole('button', { name: 'Create project' }));

    await waitFor(() => expect(props.onSaved).toHaveBeenCalled());
    expect(props.onClose).toHaveBeenCalled();
    expect(api.createProject).toHaveBeenCalledWith({
      name: 'Scripts',
      runnerId: 'runner-laptop',
      cwd: '/home/me/scripts',
      profile: 'code-review',
      environmentProfile: '',
      includeFolderConversations: include,
    });
  });

  it('needs a name, and offers no chats without a folder', async () => {
    renderDialog({ kind: 'create' });

    expect(screen.getByRole('button', { name: 'Create project' })).toBeDisabled();
    expect(screen.getByRole('combobox', { name: 'Environment' })).toHaveTextContent('laptop');
    expect(screen.queryByRole('checkbox')).not.toBeInTheDocument();
    expect(api.getConversations).not.toHaveBeenCalled();
    await waitFor(() => expect(screen.getByRole('textbox', { name: 'Name' })).toHaveFocus());
  });

  it('drops the folder and runner profile with their runner', async () => {
    const props = renderDialog({ kind: 'settings', project: webshop });

    expect(screen.queryByRole('checkbox')).not.toBeInTheDocument();
    expect(screen.getByTestId('cwd-input')).toHaveValue(webshop.cwd);
    choose('Environment', 'gpu-box — gpu-box.lan — idle');
    expect(screen.getByTestId('cwd-input')).toHaveValue('');
    expect(screen.getByRole('textbox', { name: 'Runner profile' })).toHaveValue('');
    fireEvent.click(screen.getByRole('button', { name: 'Save' }));

    await waitFor(() => expect(props.onSaved).toHaveBeenCalled());
    expect(api.updateProject).toHaveBeenCalledWith(webshop.id, {
      name: 'Webshop',
      runnerId: 'runner-gpu',
      cwd: '',
      profile: 'code-review',
      environmentProfile: '',
    });
  });

  it('suggests folders only once the folder is edited', () => {
    vi.useFakeTimers();
    renderDialog({ kind: 'settings', project: webshop });

    act(() => vi.advanceTimersByTime(1000));
    expect(api.getCWDHints).not.toHaveBeenCalled();
    fireEvent.change(screen.getByTestId('cwd-input'), { target: { value: '/home/me/s' } });
    act(() => vi.advanceTimersByTime(1000));
    expect(api.getCWDHints).toHaveBeenCalledOnce();
  });

  it('keeps the dialog open with the reason when a change fails', async () => {
    api.deleteProject.mockRejectedValue(new Error('a conversation in this project is running'));
    const props = renderDialog({ kind: 'delete', project: webshop });

    expect(screen.getByRole('dialog', { name: 'Delete Webshop?' })).toHaveTextContent(
      'Its chats are kept, outside any project. Its settings, data and panels are deleted for good.'
    );
    fireEvent.click(screen.getByRole('button', { name: 'Delete project' }));

    expect(await screen.findByRole('alert')).toHaveTextContent(
      'a conversation in this project is running'
    );
    expect(props.onClose).not.toHaveBeenCalled();
    expect(screen.getByRole('button', { name: 'Delete project' })).toBeEnabled();
  });

  it('floats the project list above a short dialog until its field scrolls away', () => {
    renderDialog({
      kind: 'assign',
      conversation: { id: 'chat', createdAt: '', updatedAt: '', messageCount: 1 },
    });
    const trigger = screen.getByRole('combobox', { name: 'Project' });
    const panel = screen.getByTestId('new-chat-context-panel');
    vi.spyOn(panel, 'getBoundingClientRect').mockReturnValue(new DOMRect(20, 100, 540, 120));
    const bounds = vi
      .spyOn(trigger, 'getBoundingClientRect')
      .mockReturnValue(new DOMRect(40, 140, 500, 44));

    fireEvent.click(trigger);
    expect(screen.getByRole('listbox', { name: 'Project' })).toHaveStyle({
      position: 'fixed',
      top: '188px',
      left: '40px',
      width: '500px',
      maxHeight: '240px',
    });

    bounds.mockReturnValue(new DOMRect(40, 40, 500, 44));
    fireEvent.scroll(panel);
    expect(screen.queryByRole('listbox')).not.toBeInTheDocument();
  });

  it.each([
    { from: undefined, choice: 'Webshop', action: 'Add to project', sent: webshop.id },
    { from: webshop.id, choice: 'No project', action: 'Save', sent: null },
  ])('moves a chat to $choice', async ({ from, choice, action, sent }) => {
    const props = renderDialog({
      kind: 'assign',
      conversation: { id: 'chat', createdAt: '', updatedAt: '', messageCount: 1, projectId: from },
    });

    expect(screen.getByRole('button', { name: action })).toBeDisabled();
    choose('Project', choice);
    fireEvent.click(screen.getByRole('button', { name: action }));

    await waitFor(() => expect(props.onSaved).toHaveBeenCalled());
    expect(api.setConversationProject).toHaveBeenCalledWith('chat', sent);
  });
});
