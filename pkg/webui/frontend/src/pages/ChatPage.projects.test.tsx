import { fireEvent, render, screen, waitFor, within } from '@testing-library/react';
import { MemoryRouter } from 'react-router';
import { beforeEach, describe, expect, it } from 'vitest';
import { samplePanelTemplates, sampleProjectPanels } from '../stories/fixtures';
import type { Project } from '../types';
import {
  ChatPage,
  captureSubmittedStreams,
  conversationList,
  flushAsyncUpdates,
  makeConversation,
  makeRunner,
  mockAddPanelFromTemplate,
  mockCreateProject,
  mockGetChatSettings,
  mockGetConversation,
  mockGetConversations,
  mockGetPanelTemplates,
  mockGetProjectPanels,
  mockGetProjectSidebar,
  mockGetProjects,
  mockGetRunners,
  mockSetConversationProject,
  mockStreamChat,
  selectNewChatOption,
  sendChatMessage,
  setRouteParams,
  setupChatPageTests,
} from './ChatPage.testSupport';

const project = (overrides: Partial<Project>): Project => ({
  id: 'webshop',
  name: 'Webshop',
  runnerId: 'runner-1',
  cwd: '/runner/webshop',
  profile: 'anthropic',
  environmentProfile: 'node',
  conversationCount: 1,
  ...overrides,
});

const webshop = project({});
// Differs from Webshop only by profile.
const checkout = project({ id: 'checkout', name: 'Checkout', profile: 'restricted' });

const openMenuItem = (menu: string, item: string) => {
  fireEvent.click(screen.getByRole('button', { name: menu }));
  fireEvent.click(screen.getByRole('menuitem', { name: item }));
};

const openProjectChat = async () => {
  render(<ChatPage />);
  await flushAsyncUpdates();
  openMenuItem('More actions for Webshop', 'New chat');
  await flushAsyncUpdates();
};

const startAndSend = async () => {
  fireEvent.click(screen.getByRole('button', { name: 'Start' }));
  await flushAsyncUpdates();
  sendChatMessage('hello');
  await waitFor(() => expect(mockStreamChat).toHaveBeenCalledTimes(1));
  return mockStreamChat.mock.calls[0][0];
};

describe('ChatPage projects', () => {
  setupChatPageTests();

  beforeEach(() => {
    mockGetProjects.mockResolvedValue([webshop, checkout]);
    mockGetRunners.mockResolvedValue({
      runners: [makeRunner(), makeRunner({ id: 'runner-2', displayName: 'other-box' })],
    });
    mockStreamChat.mockResolvedValue(undefined);
  });

  /** Opens a saved chat in Webshop, whose runner is offline. */
  const openSavedChat = async () => {
    mockGetRunners.mockResolvedValue({
      runners: [makeRunner({ connected: false, status: 'offline' })],
    });
    mockGetConversations.mockResolvedValue(
      conversationList([makeConversation('inside', { projectId: 'webshop' })])
    );
    mockGetConversation.mockResolvedValue(
      makeConversation('inside', { projectId: 'webshop', runnerId: 'runner-1' })
    );
    setRouteParams({ id: 'inside' });
    render(
      <MemoryRouter>
        <ChatPage />
      </MemoryRouter>
    );
    await flushAsyncUpdates();
  };

  it("shows the project's panels beside its chats, even without the runner", async () => {
    mockGetProjectPanels.mockResolvedValue(sampleProjectPanels);
    await openSavedChat();

    expect(mockGetProjectPanels).toHaveBeenCalledWith('webshop');
    fireEvent.click(await screen.findByRole('button', { name: 'Show Task board' }));
    await waitFor(() =>
      expect(document.querySelector('iframe')).toHaveAttribute(
        'src',
        sampleProjectPanels[0].document
      )
    );
    expect(screen.queryByTestId('workspace-tools-terminal-tab')).not.toBeInTheDocument();
    fireEvent.click(screen.getByRole('button', { name: 'Settings for Task board' }));
    expect(screen.getByRole('dialog', { name: 'Panel settings' })).toBeVisible();
  });

  it('opens the selected sidebar item in the matching project even without the runner', async () => {
    const [panel] = sampleProjectPanels;
    mockGetProjectPanels.mockResolvedValue([panel]);
    mockGetProjectSidebar.mockImplementation(async (id) =>
      id === 'webshop'
        ? [
            {
              panelId: panel.id,
              panelName: panel.name,
              title: 'Open tasks',
              collection: 'tasks',
              rows: [
                { id: 'one/a&b', label: 'Review the order' },
                { id: 'two', label: 'Ship the order' },
              ],
            },
          ]
        : []
    );
    await openSavedChat();
    const link = await screen.findByRole('link', { name: 'Review the order' });
    expect(link).toHaveAttribute('href', `/projects/webshop/panels/${panel.name}?item=one%2Fa%26b`);
    fireEvent.click(link);
    const panelLink = await screen.findByRole('link', { name: 'Open Task board on its own page' });
    expect(panelLink.getAttribute('href')).toBe(link.getAttribute('href'));
    const previous = document.querySelector('iframe');
    fireEvent.click(screen.getByRole('link', { name: 'Ship the order' }));
    expect(document.querySelector('iframe')).not.toBe(previous);
    expect(panelLink).toHaveAttribute('href', `/projects/webshop/panels/${panel.name}?item=two`);
  });

  it('adds a panel from the chat and opens it', async () => {
    mockGetProjectPanels.mockResolvedValue(sampleProjectPanels);
    mockGetPanelTemplates.mockResolvedValue(samplePanelTemplates);
    const [board] = sampleProjectPanels;
    mockAddPanelFromTemplate.mockResolvedValue({ ...board, project_id: 'webshop' });
    await openSavedChat();
    fireEvent.click(screen.getByRole('button', { name: 'Add a panel' }));
    fireEvent.click(await screen.findByRole('button', { name: 'Add Diagram' }));
    await waitFor(() =>
      expect(document.querySelector('iframe')).toHaveAttribute('src', board.document)
    );
    expect(mockAddPanelFromTemplate).toHaveBeenCalledWith(
      'webshop',
      'mermaid/diagram',
      expect.objectContaining({ runnerId: 'runner-1', conversationId: 'inside' })
    );
    expect(screen.queryByRole('dialog', { name: 'Add a panel to Webshop' })).toBeNull();
  });

  it('offers the first panel where there is nothing else to show', async () => {
    mockGetProjectPanels.mockResolvedValue([]);
    mockGetPanelTemplates.mockRejectedValue(new Error('runner is offline'));
    await openSavedChat();
    fireEvent.click(screen.getByRole('button', { name: 'Show workspace panel' }));
    const dialog = screen.getByRole('dialog', { name: 'Add a panel to Webshop' });
    expect(await within(dialog).findByRole('alert')).toHaveTextContent('runner is offline');
  });

  it("asks where the project's chats start when opened from its menu", async () => {
    mockGetPanelTemplates.mockResolvedValue([]);
    render(<ChatPage />);
    await flushAsyncUpdates();
    openMenuItem('More actions for Checkout', 'Add a panel');
    await flushAsyncUpdates();
    expect(mockGetPanelTemplates).toHaveBeenCalledWith('checkout', undefined);
  });

  it('shows no panels outside a project', async () => {
    mockGetProjectPanels.mockResolvedValue(sampleProjectPanels);
    render(<ChatPage />);
    await flushAsyncUpdates();
    expect(mockGetProjectPanels).not.toHaveBeenCalled();
    expect(screen.queryByRole('button', { name: 'Show Task board' })).not.toBeInTheDocument();
    expect(screen.queryByRole('button', { name: 'Add a panel' })).not.toBeInTheDocument();
  });

  it("starts a chat with the project's defaults and lists it in the project", async () => {
    // Keep the turn running: the chat is listed before the server has saved it.
    captureSubmittedStreams();
    await openProjectChat();

    expect(screen.getByLabelText('Project')).toHaveTextContent('Webshop');
    expect(screen.getByLabelText('Profile')).toHaveTextContent('anthropic');
    expect(screen.getByLabelText('Runner profile')).toHaveValue('node');
    expect(screen.getByLabelText('Working directory')).toHaveValue('/runner/webshop');
    expect(screen.queryByText('Changed from the project default')).not.toBeInTheDocument();

    expect(await startAndSend()).toMatchObject({
      projectId: 'webshop',
      runnerId: 'runner-1',
      environmentProfile: 'node',
      cwd: '/runner/webshop',
      profile: 'anthropic',
    });
    const group = screen.getByRole('button', { name: /^Webshop/ }).closest('section');
    expect(within(group as HTMLElement).getByText('hello')).toBeInTheDocument();
  });

  it('states settings cleared for one chat, so the project cannot fill them in again', async () => {
    await openProjectChat();
    fireEvent.change(screen.getByLabelText('Runner profile'), { target: { value: '' } });
    fireEvent.change(screen.getByLabelText('Working directory'), { target: { value: '' } });
    await flushAsyncUpdates();
    expect(screen.getAllByText('Changed from the project default')).toHaveLength(2);

    expect(await startAndSend()).toMatchObject({
      projectId: 'webshop',
      environmentProfile: 'default',
      cwd: '/runner/kodelet',
    });
  });

  it("applies the project's folder and runner profile only on its runner", async () => {
    await openProjectChat();
    selectNewChatOption('Environment', 'runner-2');
    await flushAsyncUpdates();
    expect(screen.getByLabelText('Working directory')).toHaveValue('');
    expect(screen.getByLabelText('Runner profile')).toHaveValue('');
    expect(screen.getByLabelText('Profile')).toHaveTextContent('anthropic');
    expect(screen.getAllByText('Changed from the project default')).toHaveLength(1);

    selectNewChatOption('Environment', 'runner-1');
    await flushAsyncUpdates();
    expect(screen.getByLabelText('Working directory')).toHaveValue('/runner/webshop');
    expect(screen.getByLabelText('Runner profile')).toHaveValue('node');

    selectNewChatOption('Environment', 'runner-2');
    await flushAsyncUpdates();
    expect(await startAndSend()).toMatchObject({
      projectId: 'webshop',
      runnerId: 'runner-2',
      environmentProfile: 'default',
      cwd: '/runner/kodelet',
    });
  });

  it('resolves the profile again when only the project changes', async () => {
    await openProjectChat();
    selectNewChatOption('Project', 'checkout');
    await flushAsyncUpdates();

    expect(mockGetChatSettings).toHaveBeenLastCalledWith('restricted', 'runner-1', {
      cwd: '/runner/webshop',
      environmentProfile: 'node',
    });
    expect(screen.getByLabelText('Profile')).toHaveTextContent('restricted');
    expect(screen.getByLabelText('Reasoning effort')).toHaveTextContent('low');

    selectNewChatOption('Project', '');
    await flushAsyncUpdates();
    expect(screen.getByLabelText('Profile')).toHaveTextContent('work');
  });

  it('never joins a project without being asked', async () => {
    render(<ChatPage />);
    await flushAsyncUpdates();
    fireEvent.click(screen.getByTestId('sidebar-new-chat-button'));
    selectNewChatOption('Environment', 'runner-1');
    await flushAsyncUpdates();

    expect(screen.getByLabelText('Project')).toHaveTextContent('No project');
    const request = await startAndSend();
    expect(request.projectId).toBeUndefined();
    expect(request.environmentProfile).toBeUndefined();
    expect(request.cwd).toBeUndefined();
  });

  it('forgets the project of an unsent chat once it is deleted', async () => {
    await openProjectChat();
    fireEvent.click(screen.getByRole('button', { name: 'Start' }));
    await flushAsyncUpdates();
    mockGetProjects.mockResolvedValue([checkout]);
    fireEvent(document, new Event('visibilitychange'));
    await waitFor(() =>
      expect(screen.queryByRole('button', { name: /^Webshop/ })).not.toBeInTheDocument()
    );

    sendChatMessage('hello');
    await waitFor(() => expect(mockStreamChat).toHaveBeenCalledTimes(1));
    expect(mockStreamChat.mock.calls[0][0].projectId).toBeUndefined();
  });

  it("starts a fresh chat in the source's current project", async () => {
    const source = makeConversation('saved', {
      summary: 'Earlier work',
      runnerId: 'runner-1',
      cwd: '/runner/elsewhere',
      profile: 'work',
      messages: [],
    });
    setRouteParams({ id: 'saved' });
    mockGetConversation.mockResolvedValue({ ...source, projectId: 'checkout' });
    // Moved since the conversation was opened.
    mockGetConversations.mockResolvedValue(conversationList([{ ...source, projectId: 'webshop' }]));
    render(<ChatPage />);
    await flushAsyncUpdates();
    openMenuItem('More actions for Earlier work', 'Start fresh chat');
    await flushAsyncUpdates();

    expect(screen.getByLabelText('Project')).toHaveTextContent('Webshop');
    expect(screen.getByLabelText('Working directory')).toHaveValue('/runner/elsewhere');
    expect(screen.getByLabelText('Profile')).toHaveTextContent('work');
  });

  it('creates a project from a folder and moves a chat to a project', async () => {
    mockCreateProject.mockResolvedValue(webshop);
    mockGetConversations.mockResolvedValue(
      conversationList([
        makeConversation('chat', {
          summary: 'Rename photos',
          cwd: '/home/me/scripts',
          metadata: { runner_id: 'runner-2' },
        }),
      ])
    );
    render(<ChatPage />);
    await flushAsyncUpdates();
    openMenuItem('More actions for scripts', 'Create project from folder');
    await screen.findByRole('checkbox');
    expect(screen.getByRole('textbox', { name: 'Name' })).toHaveValue('scripts');
    fireEvent.click(screen.getByRole('button', { name: 'Create project' }));
    await waitFor(() =>
      expect(mockCreateProject).toHaveBeenCalledWith(
        expect.objectContaining({
          runnerId: 'runner-2',
          cwd: '/home/me/scripts',
          includeFolderConversations: true,
        })
      )
    );
    await waitFor(() => expect(screen.queryByRole('dialog')).not.toBeInTheDocument());

    openMenuItem('More actions for Rename photos', 'Add to project');
    selectNewChatOption('Project', 'checkout');
    fireEvent.click(screen.getByRole('button', { name: 'Add to project' }));
    await waitFor(() =>
      expect(mockSetConversationProject).toHaveBeenCalledWith('chat', 'checkout')
    );
  });

  it("loads a project's older chats and keeps them on later refreshes", async () => {
    mockGetProjects.mockResolvedValue([{ ...webshop, conversationCount: 2 }]);
    const recent = makeConversation('recent', { summary: 'Recent chat', projectId: 'webshop' });
    const older = makeConversation('older', { summary: 'Older chat', projectId: 'webshop' });
    // Returns the older chat only to a request for more than the one already listed.
    mockGetConversations.mockImplementation(async ({ projectId, limit }) =>
      conversationList(projectId === 'webshop' && limit > 100 ? [recent, older] : [recent])
    );
    render(<ChatPage />);
    await flushAsyncUpdates();
    expect(screen.queryByText('Older chat')).not.toBeInTheDocument();
    fireEvent.click(screen.getByRole('button', { name: 'Show older chats' }));
    expect(await screen.findByText('Older chat')).toBeInTheDocument();
    expect(screen.getAllByText('Recent chat')).toHaveLength(1);
    expect(screen.queryByRole('button', { name: 'Show older chats' })).not.toBeInTheDocument();

    fireEvent(document, new Event('visibilitychange'));
    await flushAsyncUpdates();
    expect(screen.getByText('Older chat')).toBeInTheDocument();
  });
});
