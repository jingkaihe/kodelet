import { fireEvent, render, screen, waitFor, within } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import type { ComponentProps } from 'react';
import { describe, expect, it, vi } from 'vitest';
import { sampleProjectConversations, sampleProjects, sampleRunners } from '../../stories/fixtures';
import type { Conversation } from '../../types';
import ChatSidebar, { ConversationSearchDialog, groupConversations } from './ChatSidebar';

const sidebarProps = () => ({
  activeConversationId: null,
  conversations: [],
  loading: false,
  projects: [],
  runners: [],
  onDeleteConversation: vi.fn(),
  onForkConversation: vi.fn(),
  onLoadOlderProjectChats: vi.fn(),
  onNewChat: vi.fn(),
  onNewChatWith: vi.fn(),
  onProjectDialog: vi.fn(),
  onSearch: vi.fn(),
  onSelectConversation: vi.fn(),
});

const renderSidebar = (overrides: Partial<ComponentProps<typeof ChatSidebar>> = {}) =>
  render(<ChatSidebar {...sidebarProps()} {...overrides} />);

describe('ChatSidebar hierarchy', () => {
  const conversation = (id: string, parent?: string, day = 1): Conversation => ({
    id,
    summary: id,
    cwd: '/workspace/main',
    createdAt: '2026-09-01T00:00:00Z',
    updatedAt: `2026-09-${String(day).padStart(2, '0')}T00:00:00Z`,
    messageCount: 1,
    metadata: parent ? { parent_conversation_id: parent } : undefined,
  });

  it('orders trees by descendant activity and groups children under the root workspace', () => {
    const input = [
      { ...conversation('grandchild', 'child', 9), cwd: '/workspace/other' },
      conversation('other-root', undefined, 8),
      conversation('sibling', 'parent', 7),
      conversation('child', 'parent', 2),
      conversation('parent'),
    ];
    const groups = groupConversations(input);
    expect(groups).toHaveLength(1);
    expect(groups[0].folder?.cwd).toBe('/workspace/main');
    expect(groups[0].conversations.map(({ id, depth }) => [id, depth])).toEqual([
      ['parent', 0],
      ['child', 1],
      ['grandchild', 2],
      ['sibling', 1],
      ['other-root', 0],
    ]);
    expect(input[0].id).toBe('grandchild');
    expect(input[0]).not.toHaveProperty('depth');
  });

  it('keeps missing parents and malformed cycles visible exactly once without using fork lineage', () => {
    const groups = groupConversations([
      conversation('orphan', 'missing'),
      conversation('self', 'self'),
      conversation('a', 'b'),
      conversation('b', 'a'),
      conversation('nested', 'b'),
      { ...conversation('copy'), metadata: { conversation_fork: { source_conversation_id: 'a' } } },
      conversation('orphan', 'missing'),
    ]);
    const rows = groups.flatMap((group) => group.conversations);
    expect(rows).toHaveLength(6);
    expect(new Set(rows.map(({ id }) => id)).size).toBe(6);
    for (const id of ['orphan', 'self', 'copy']) {
      expect(rows.find((row) => row.id === id)?.depth).toBe(0);
    }
    expect(rows.find((row) => row.id === 'nested')?.depth).toBeGreaterThan(0);
  });

  it('supports projected parent IDs and deep chains without recursive rendering', () => {
    const input = Array.from({ length: 2000 }, (_, index) => ({
      ...conversation(`node-${index}`),
      parentConversationId: index ? `node-${index - 1}` : undefined,
    }));
    const rows = groupConversations(input.reverse())[0].conversations;
    expect(rows).toHaveLength(2000);
    expect(rows[0].id).toBe('node-0');
    expect(rows[1999].depth).toBe(1999);
  });

  it('lists projects first, then separates the same folder on different runners', () => {
    const groups = groupConversations(sampleProjectConversations, sampleProjects, sampleRunners);

    expect(
      groups.map(({ title, path, conversations }) => [
        title,
        path,
        conversations.map(({ id }) => id),
      ])
    ).toEqual([
      [
        'Webshop',
        'laptop · /home/jingkaihe/workspace/webshop',
        ['apple-pay', 'apple-pay-tests', 'basket'],
      ],
      ['Kodelet', 'laptop · /home/jingkaihe/workspace/kodelet', ['panels', 'release']],
      ['Data pipeline', 'gpu-box · /srv/pipeline', []],
      ['scripts', 'laptop · /home/me/scripts', ['backup']],
      ['scripts', 'gpu-box · /home/me/scripts', ['drivers']],
    ]);
  });

  it('uses the runner saved by the server, and names it only when there are several', () => {
    const saved = (id: string, runner?: string): Conversation => ({
      ...conversation(id),
      metadata: runner ? { runner_id: runner } : undefined,
    });
    const groups = groupConversations(
      [saved('one', 'runner-laptop'), saved('two', 'runner-gpu'), saved('unassigned')],
      [],
      sampleRunners.slice(0, 1)
    );

    expect(groups.map(({ folder, path }) => [folder?.runnerId, path])).toEqual([
      ['runner-laptop', '/workspace/main'],
      ['runner-gpu', '/workspace/main'],
      [undefined, '/workspace/main'],
    ]);
  });

  it('groups a chat by folder when its project is gone', () => {
    const groups = groupConversations([{ ...conversation('chat'), projectId: 'deleted' }]);
    expect(groups[0].folder?.cwd).toBe('/workspace/main');
  });

  it('offers Start fresh chat only when the page supports it', () => {
    const props = sidebarProps();
    const onNewChatFromConversation = vi.fn();
    const conversations = [conversation('saved')];
    const { rerender } = render(<ChatSidebar {...props} conversations={conversations} />);
    fireEvent.click(screen.getByRole('button', { name: 'More actions for saved' }));
    expect(screen.getAllByRole('menuitem').map((item) => item.textContent)).toEqual([
      'Copy',
      'Delete',
    ]);

    rerender(
      <ChatSidebar
        {...props}
        conversations={conversations}
        onNewChatFromConversation={onNewChatFromConversation}
      />
    );
    expect(screen.getAllByRole('menuitem').map((item) => item.textContent)).toEqual([
      'Start fresh chat',
      'Copy',
      'Delete',
    ]);
    fireEvent.click(screen.getByRole('menuitem', { name: 'Start fresh chat' }));
    expect(onNewChatFromConversation).toHaveBeenCalledExactlyOnceWith('saved');
    expect(screen.queryByRole('menu')).not.toBeInTheDocument();
  });

  it('preserves child selection, running indicators and per-conversation actions', () => {
    const props = sidebarProps();
    render(
      <ChatSidebar
        {...props}
        activeConversationId="child"
        conversations={[
          { ...conversation('child', 'parent', 3), isRunning: true },
          { ...conversation('parent'), cwd: undefined },
          { ...conversation('orphan', 'missing', 2), cwd: undefined },
        ]}
      />
    );
    const rows = screen.getAllByTestId(/^conversation-row-/);
    expect(rows.map((row) => row.dataset.testid)).toEqual([
      'conversation-row-parent',
      'conversation-row-child',
      'conversation-row-orphan',
    ]);
    const child = screen.getByTestId('conversation-row-child');
    expect(child).toHaveAttribute('data-depth', '1');
    expect(child).toHaveClass('active', 'is-child');
    expect(screen.getByTestId('conversation-row-parent')).not.toHaveClass('is-child');
    expect(child.querySelector('.conversation-child-arrow')).toHaveAttribute('aria-hidden', 'true');
    const indicator = within(child).getByTestId('conversation-running-indicator-child');
    expect(indicator.querySelector('.spinner-glyph')).toHaveTextContent('⣾');
    const select = within(child).getByRole('button', { name: /^child ?Running$/ });
    expect(select).toHaveAttribute('aria-current', 'page');
    expect(select).toHaveAccessibleDescription('Child of parent');
    fireEvent.click(select);
    expect(props.onSelectConversation).toHaveBeenCalledWith('child');
    fireEvent.click(within(child).getByRole('button', { name: 'More actions for child' }));
    expect(screen.getByRole('menuitem', { name: 'Delete' })).toBeDisabled();
    fireEvent.click(screen.getByRole('menuitem', { name: 'Copy' }));
    expect(props.onForkConversation).toHaveBeenCalledWith('child');
    expect(
      within(screen.getByTestId('conversation-row-orphan')).getByText('Child')
    ).toBeInTheDocument();
  });

  it('keeps deep chats readable without changing their depth or truncating their accessible title', () => {
    const conversations = Array.from({ length: 7 }, (_, i) =>
      conversation(`chat-${i}`, i ? `chat-${i - 1}` : undefined)
    );
    const summary = 'A long conversation title '.repeat(6).trim();
    conversations[6].summary = summary;
    renderSidebar({ conversations });
    const deep = screen.getByRole('button', { name: summary });
    expect(deep).toHaveAttribute('title', summary);
    expect(deep.style.getPropertyValue('--chat-depth')).toBe('4');
    expect(screen.getByTestId('conversation-row-chat-6')).toHaveAttribute('data-depth', '6');
  });

  it('opens the same actions on right click without selecting the chat and skips disabled actions', async () => {
    const user = userEvent.setup();
    const props = sidebarProps();
    render(
      <ChatSidebar {...props} conversations={[{ ...conversation('work'), isRunning: true }]} />
    );
    fireEvent.contextMenu(screen.getByText('work'));
    const copy = screen.getByRole('menuitem', { name: 'Copy' });
    expect(copy).toHaveFocus();
    await user.keyboard('{ArrowDown}');
    expect(copy).toHaveFocus();
    await user.keyboard('{Escape}');
    expect(screen.queryByRole('menu')).not.toBeInTheDocument();
    expect(screen.getByRole('button', { name: 'More actions for work' })).toHaveFocus();
    expect(props.onSelectConversation).not.toHaveBeenCalled();
  });

  it('keeps whole trees together at Show more boundaries and reveals active descendants', () => {
    const props = sidebarProps();
    const conversations = [
      ...Array.from({ length: 9 }, (_, index) => conversation(`recent-${index}`, undefined, 9)),
      conversation('parent', undefined, 8),
      ...Array.from({ length: 3 }, (_, index) => conversation(`child-${index}`, 'parent', 7)),
      ...Array.from({ length: 10 }, (_, index) => conversation(`older-${index}`, undefined, 6)),
      conversation('last-parent', undefined, 2),
      conversation('last-child', 'last-parent'),
    ];
    const { rerender } = render(<ChatSidebar {...props} conversations={conversations} />);
    expect(screen.getAllByTestId(/^conversation-row-/)).toHaveLength(13);
    expect(screen.getByTestId('conversation-row-child-2')).toBeInTheDocument();
    fireEvent.click(screen.getByRole('button', { name: 'Show 10 more' }));
    expect(screen.getAllByTestId(/^conversation-row-/)).toHaveLength(23);
    fireEvent.click(screen.getByRole('button', { name: 'Show less' }));
    expect(screen.getAllByTestId(/^conversation-row-/)).toHaveLength(13);
    rerender(
      <ChatSidebar {...props} activeConversationId="last-child" conversations={conversations} />
    );
    expect(screen.getByTestId('conversation-row-last-child')).toHaveClass('active');
    expect(screen.getByTestId('conversation-row-last-parent')).toBeInTheDocument();
  });
});

describe('ChatSidebar projects', () => {
  const renderProjects = () => {
    const props = {
      ...sidebarProps(),
      activeConversationId: 'apple-pay',
      conversations: sampleProjectConversations,
      projects: sampleProjects,
      runners: sampleRunners,
    };
    render(<ChatSidebar {...props} />);
    return props;
  };
  const menuItem = (menu: HTMLElement, name: string) => {
    fireEvent.click(menu);
    fireEvent.click(screen.getByRole('menuitem', { name }));
  };

  it('keeps paths and counts accessible and distinguishes identical folder names across runners', () => {
    renderProjects();
    const project = screen.getByRole('button', { name: /^Webshop/ });
    expect(project).toHaveAttribute(
      'title',
      'laptop · /home/jingkaihe/workspace/webshop · 4 chats'
    );
    expect(within(project).getByText('laptop · /home/jingkaihe/workspace/webshop')).toHaveClass(
      'sr-only'
    );
    expect(within(project).getByText('4 chats')).toHaveClass('sr-only');
    expect(project.querySelector('svg.lucide-layers')).toBeInTheDocument();
    for (const runner of ['laptop', 'gpu-box']) {
      const folder = screen.getByRole('button', { name: new RegExp(`^scripts.*${runner}`) });
      expect(folder.querySelector('svg.lucide-folder')).toBeInTheDocument();
      expect(within(folder).getByText(new RegExp(runner))).not.toHaveClass('sr-only');
    }
  });

  it('navigates a project menu without toggling the project', async () => {
    const user = userEvent.setup();
    renderProjects();
    const project = screen.getByRole('button', { name: /^Webshop/ });
    fireEvent.contextMenu(project);
    expect(screen.getByRole('menuitem', { name: 'New chat' })).toHaveFocus();
    await user.keyboard('{ArrowUp}');
    expect(screen.getByRole('menuitem', { name: 'Delete project' })).toHaveFocus();
    await user.keyboard('{Home}{ArrowDown}');
    expect(screen.getByRole('menuitem', { name: 'Project data' })).toHaveFocus();
    await user.keyboard('{Escape}');
    expect(project).toHaveAttribute('aria-expanded', 'true');
    expect(screen.getByRole('button', { name: 'More actions for Webshop' })).toHaveFocus();
  });

  it('offers project actions, and turns a folder into a project', () => {
    const props = renderProjects();
    const [webshop] = sampleProjects;

    expect(screen.getByRole('heading', { name: 'Projects' })).toBeVisible();
    expect(screen.getByRole('heading', { name: 'Other chats' })).toBeVisible();
    const projectMenu = screen.getByRole('button', { name: 'More actions for Webshop' });
    menuItem(projectMenu, 'New chat');
    expect(props.onNewChatWith).toHaveBeenLastCalledWith(
      expect.objectContaining({
        projectId: webshop.id,
        runnerId: webshop.runnerId,
        cwd: webshop.cwd,
        profile: webshop.profile,
        environmentProfile: webshop.environmentProfile,
      })
    );
    menuItem(projectMenu, 'Project settings');
    menuItem(projectMenu, 'Delete project');

    const gpuFolder = screen.getAllByRole('button', { name: 'More actions for scripts' })[1];
    const folder = { runnerId: 'runner-gpu', cwd: '/home/me/scripts' };
    menuItem(gpuFolder, 'New chat');
    expect(props.onNewChatWith).toHaveBeenLastCalledWith(folder);
    menuItem(gpuFolder, 'Create project from folder');
    fireEvent.click(screen.getByRole('button', { name: 'New project' }));
    expect(props.onProjectDialog.mock.calls).toEqual([
      [{ kind: 'settings', project: webshop }],
      [{ kind: 'delete', project: webshop }],
      [{ kind: 'create', settings: { ...folder, name: 'scripts' } }],
      [{ kind: 'create' }],
    ]);
  });

  it('moves a chat with its children, so a child has no project action', () => {
    const props = renderProjects();

    fireEvent.click(screen.getByRole('button', { name: 'More actions for Write payment tests' }));
    expect(screen.queryByRole('menuitem', { name: 'Change project' })).not.toBeInTheDocument();
    menuItem(
      screen.getByRole('button', { name: 'More actions for Add Apple Pay to checkout' }),
      'Change project'
    );
    expect(props.onProjectDialog).toHaveBeenCalledExactlyOnceWith({
      kind: 'assign',
      conversation: expect.objectContaining({ id: 'apple-pay' }),
    });
  });

  it('counts chats that are too old for the list and loads them on request', () => {
    const props = renderProjects();
    const webshop = screen.getByRole('button', { name: /^Webshop/ });
    expect(webshop).toHaveTextContent('4');

    fireEvent.click(screen.getByRole('button', { name: 'Show older chats' }));
    expect(props.onLoadOlderProjectChats).toHaveBeenCalledWith('project-webshop');

    fireEvent.click(screen.getByRole('button', { name: /^Data pipeline/ }));
    expect(screen.getByText('No chats yet.')).toBeVisible();
  });
});

describe('ChatSidebar account menu', () => {
  it.each([
    null,
    { id: 'token', roles: ['admin'] },
  ])('renders only two labelled icon controls without an OIDC identity: %j', (authPrincipal) => {
    const onOpenShortcuts = vi.fn();
    const onOpenAbout = vi.fn();
    const { container } = renderSidebar({
      authPrincipal,
      onOpenShortcuts,
      onOpenAbout,
      onOpenProviderSettings: vi.fn(),
    });
    const footer = container.querySelector<HTMLElement>('.sidebar-account');
    expect(footer?.textContent).toBe('');
    const controls = within(footer as HTMLElement).getAllByRole('button');
    expect(controls).toHaveLength(2);
    expect(controls[0]).toHaveAccessibleName('Keyboard shortcuts');
    expect(controls[1]).toHaveAccessibleName('About Kodelet');
    for (const button of controls) fireEvent.click(button);
    expect(onOpenShortcuts).toHaveBeenCalledOnce();
    expect(onOpenAbout).toHaveBeenCalledOnce();
    expect(screen.queryByRole('menu')).not.toBeInTheDocument();
  });

  it('offers web plugins only to administrators', () => {
    const onOpenWebPlugins = vi.fn();
    const { rerender } = renderSidebar({
      authPrincipal: { id: 'token', roles: ['user'] },
      onOpenWebPlugins,
    });
    expect(screen.queryByRole('button', { name: 'Web plugins' })).not.toBeInTheDocument();

    rerender(
      <ChatSidebar
        {...sidebarProps()}
        authPrincipal={{ id: 'token', roles: ['admin'] }}
        onOpenWebPlugins={onOpenWebPlugins}
      />
    );
    fireEvent.click(screen.getByRole('button', { name: 'Web plugins' }));
    expect(onOpenWebPlugins).toHaveBeenCalledOnce();
  });

  it('only renders the account control for an OIDC principal', () => {
    const { rerender } = renderSidebar();

    expect(screen.queryByRole('button', { name: /account menu/i })).not.toBeInTheDocument();

    rerender(<ChatSidebar {...sidebarProps()} authPrincipal={{ id: 'token', roles: ['admin'] }} />);

    expect(screen.queryByRole('button', { name: /account menu/i })).not.toBeInTheDocument();
  });

  it('shows the abbreviated user name and a Lucide sign-out action', async () => {
    const user = userEvent.setup();
    renderSidebar({
      authPrincipal: {
        id: 'https://issuer.example.com|jingkai-he',
        issuer: 'https://issuer.example.com',
        subject: 'jingkai-he',
        name: 'Jingkai He',
        email: 'jingkai@example.com',
        roles: ['user'],
      },
    });

    const accountButton = screen.getByRole('button', {
      name: 'Jingkai He account menu',
    });
    expect(within(accountButton).getByText('JH')).toBeInTheDocument();
    expect(within(accountButton).getByText('J He')).toBeInTheDocument();
    expect(accountButton.querySelector('svg.lucide-settings')).toBeInTheDocument();

    await user.click(accountButton);

    expect(accountButton).toHaveAttribute('aria-expanded', 'true');
    const signOut = screen.getByRole('menuitem', { name: 'Sign out' });
    expect(signOut).toHaveAttribute('href', '/auth/logout');
    expect(signOut.querySelector('svg')).toHaveClass('lucide-log-out');

    fireEvent.keyDown(document, { key: 'Escape' });
    expect(screen.queryByRole('menuitem', { name: 'Sign out' })).not.toBeInTheDocument();
    expect(accountButton).toHaveAttribute('aria-expanded', 'false');
  });
});

describe('ChatSidebar provider settings', () => {
  it('shows provider settings inside the administrator account menu', async () => {
    const user = userEvent.setup();
    const onOpenProviderSettings = vi.fn();
    renderSidebar({
      authPrincipal: {
        id: 'https://issuer.example.com|admin',
        issuer: 'https://issuer.example.com',
        subject: 'admin',
        name: 'Admin User',
        roles: ['admin'],
      },
      onOpenProviderSettings,
    });

    expect(screen.queryByRole('menuitem', { name: 'Provider settings' })).not.toBeInTheDocument();
    await user.click(screen.getByRole('button', { name: 'Admin User account menu' }));
    const providerSettings = screen.getByRole('menuitem', { name: 'Provider settings' });
    expect(providerSettings.querySelector('svg')).toHaveClass('lucide-settings-2');
    await user.click(providerSettings);
    expect(onOpenProviderSettings).toHaveBeenCalledOnce();
    expect(screen.queryByRole('menuitem', { name: 'Provider settings' })).not.toBeInTheDocument();
  });

  it('does not expose server provider credentials to non-admin users', async () => {
    const user = userEvent.setup();
    renderSidebar({
      authPrincipal: {
        id: 'https://issuer.example.com|user',
        issuer: 'https://issuer.example.com',
        subject: 'user',
        name: 'Regular User',
        roles: ['user'],
      },
      onOpenProviderSettings: vi.fn(),
    });

    await user.click(screen.getByRole('button', { name: 'Regular User account menu' }));
    expect(screen.queryByRole('menuitem', { name: 'Provider settings' })).not.toBeInTheDocument();
  });
});

describe('ChatSidebar conversation actions', () => {
  it('shows only the lowercase wordmark with an accessible sidebar label', () => {
    renderSidebar();

    const brand = screen.getByRole('img', { name: 'Kodelet conversations' });
    expect(brand).toHaveTextContent('kodelet.');
    expect(brand.querySelector('img')).not.toBeInTheDocument();
  });

  it('delegates search to a dialog trigger in the header', () => {
    const onSearch = vi.fn();
    renderSidebar({ onSearch });

    expect(
      screen.queryByRole('searchbox', { name: 'Search conversations' })
    ).not.toBeInTheDocument();
    const searchButton = screen.getByRole('button', { name: 'Open conversation search' });
    expect(searchButton).toHaveAttribute('aria-haspopup', 'dialog');
    expect(searchButton.querySelector('svg')).toHaveClass('lucide-search');

    fireEvent.click(searchButton);
    expect(onSearch).toHaveBeenCalledOnce();
  });

  it('keeps the composer icon and workspace filtering out of the sidebar', () => {
    renderSidebar();

    expect(screen.getByTestId('sidebar-new-chat-button').querySelector('svg')).toHaveClass(
      'lucide-square-pen'
    );
    expect(screen.queryByLabelText('Filter conversations by workspace')).not.toBeInTheDocument();
  });
});

describe('ConversationSearchDialog', () => {
  it('focuses search and exposes search, workspace, and result actions', async () => {
    const onClose = vi.fn();
    const onCwdFilterChange = vi.fn();
    const onLoadMore = vi.fn();
    const onSearchTermChange = vi.fn();
    const onSelectConversation = vi.fn();

    render(
      <>
        <button data-testid="outside-dialog" type="button">
          Outside dialog
        </button>
        <ConversationSearchDialog
          conversations={[
            {
              id: 'conv-a',
              createdAt: '2024-01-01T00:00:00Z',
              updatedAt: '2024-01-01T00:00:00Z',
              messageCount: 1,
              summary: 'Alpha conversation',
              cwd: '/workspace/a',
            },
          ]}
          cwdFilter=""
          cwdOptions={['/workspace/a', '/workspace/b']}
          hasMore
          loading={false}
          onClose={onClose}
          onCwdFilterChange={onCwdFilterChange}
          onLoadMore={onLoadMore}
          onSearchTermChange={onSearchTermChange}
          onSelectConversation={onSelectConversation}
          searchTerm="needle"
          total={3}
        />
      </>
    );

    const searchInput = screen.getByRole('searchbox', { name: 'Search conversations' });
    await waitFor(() => expect(searchInput).toHaveFocus());
    screen.getByTestId('outside-dialog').focus();
    fireEvent.keyDown(window, { key: 'Tab' });
    expect(screen.getByRole('button', { name: 'Close conversation search' })).toHaveFocus();
    searchInput.focus();
    fireEvent.change(searchInput, {
      target: { value: 'updated search' },
    });
    fireEvent.click(screen.getByRole('button', { name: 'Clear conversation search' }));
    expect(searchInput).toHaveFocus();
    fireEvent.change(screen.getByLabelText('Search workspace'), {
      target: { value: '/workspace/b' },
    });
    fireEvent.click(screen.getByRole('button', { name: /Alpha conversation/i }));
    fireEvent.click(screen.getByRole('button', { name: 'Load more' }));

    expect(onSearchTermChange).toHaveBeenNthCalledWith(1, 'updated search');
    expect(onSearchTermChange).toHaveBeenNthCalledWith(2, '');
    expect(onCwdFilterChange).toHaveBeenCalledWith('/workspace/b');
    expect(onSelectConversation).toHaveBeenCalledWith('conv-a');
    expect(onLoadMore).toHaveBeenCalledOnce();
    expect(screen.getByRole('button', { name: /Alpha conversation/i })).toHaveTextContent('conv-a');
    expect(screen.getByText('1 of 3')).toBeInTheDocument();

    fireEvent.keyDown(window, { key: 'Escape' });
    expect(onClose).toHaveBeenCalledOnce();
  });

  it('expands the group containing a newly active conversation', async () => {
    const conversations = [
      {
        id: 'conv-a',
        createdAt: '2024-01-01T00:00:00Z',
        updatedAt: '2024-01-03T00:00:00Z',
        messageCount: 1,
        summary: 'Alpha conversation',
        cwd: '/workspace/a',
      },
      {
        id: 'conv-b',
        createdAt: '2024-01-01T00:00:00Z',
        updatedAt: '2024-01-02T00:00:00Z',
        messageCount: 1,
        summary: 'Beta conversation',
        cwd: '/workspace/b',
      },
    ];
    const props = { ...sidebarProps(), conversations };
    const { rerender } = render(<ChatSidebar {...props} />);

    expect(screen.queryByText('Beta conversation')).not.toBeInTheDocument();

    rerender(<ChatSidebar {...props} activeConversationId="conv-b" />);

    await waitFor(() => expect(screen.getByText('Beta conversation')).toBeInTheDocument());
  });

  it('reports an empty workspace filter without claiming there are no conversations', () => {
    render(
      <ConversationSearchDialog
        conversations={[]}
        cwdFilter="/workspace/missing"
        cwdOptions={['/workspace/missing']}
        loading={false}
        onClose={vi.fn()}
        onCwdFilterChange={vi.fn()}
        onSearchTermChange={vi.fn()}
        onSelectConversation={vi.fn()}
        searchTerm=""
      />
    );

    expect(screen.getByText('No conversations in this workspace.')).toBeInTheDocument();
    expect(screen.queryByText('No saved conversations yet.')).not.toBeInTheDocument();
  });

  it('notes when search results may be incomplete while indexing catches up', () => {
    const props = {
      conversations: [],
      cwdFilter: '',
      cwdOptions: [],
      loading: false,
      onClose: vi.fn(),
      onCwdFilterChange: vi.fn(),
      onSearchTermChange: vi.fn(),
      onSelectConversation: vi.fn(),
    };
    const { rerender } = render(
      <ConversationSearchDialog {...props} searchPending={3} searchTerm="needle" />
    );

    expect(screen.getByRole('status')).toHaveTextContent(
      'Still indexing 3 saved conversations, so some matches may be missing.'
    );

    rerender(<ConversationSearchDialog {...props} searchPending={1} searchTerm="needle" />);
    expect(screen.getByRole('status')).toHaveTextContent('Still indexing 1 saved conversation,');

    rerender(<ConversationSearchDialog {...props} searchPending={0} searchTerm="needle" />);
    expect(screen.queryByRole('status')).not.toBeInTheDocument();

    rerender(<ConversationSearchDialog {...props} searchPending={2} searchTerm="" />);
    expect(screen.queryByRole('status')).not.toBeInTheDocument();
  });

  it('reports search failures instead of leaving stale results visible', () => {
    render(
      <ConversationSearchDialog
        conversations={[]}
        cwdFilter=""
        cwdOptions={[]}
        error="Search is temporarily unavailable"
        loading={false}
        onClose={vi.fn()}
        onCwdFilterChange={vi.fn()}
        onSearchTermChange={vi.fn()}
        onSelectConversation={vi.fn()}
        searchTerm="needle"
      />
    );

    expect(screen.getByRole('alert')).toHaveTextContent('Search is temporarily unavailable');
    expect(screen.queryByText('No conversations match your search.')).not.toBeInTheDocument();
  });
});
