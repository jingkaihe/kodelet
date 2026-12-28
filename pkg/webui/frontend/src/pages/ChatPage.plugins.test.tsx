import './ChatPage.testSupport';
import { fireEvent, render, screen, waitFor } from '@testing-library/react';
import { afterEach, describe, expect, it, vi } from 'vitest';
import ChatToolActivity from '../components/chat/ChatToolActivity';
import type { WebPlugin } from '../plugins/api';
import * as loader from '../plugins/loader';
import { WebPlugins } from '../plugins/WebPlugins';
import apiService from '../services/api';
import * as utils from '../utils';
import {
  ChatPage,
  flushAsyncUpdates,
  makeRunner,
  mockGetConversation,
  mockGetConversations,
  mockGetProjects,
  mockNavigate,
  mockStreamChat,
  openNewChatSettings,
  selectWorkspaceRunner,
  setRouteParams,
  setupChatPageTests,
} from './ChatPage.testSupport';

const load = loader.loadPlugins;
function install(activate: WebPlugin) {
  vi.mocked(apiService.getWebPlugins).mockResolvedValue([
    { name: 'test', apiVersion: 1, digest: '0'.repeat(64) },
  ]);
  vi.spyOn(loader, 'loadPlugins').mockImplementation((items) =>
    load(items, async () => ({ default: activate }))
  );
}

describe('web plugins on the chat page', () => {
  setupChatPageTests();
  afterEach(() => vi.restoreAllMocks());

  it('shares the authenticated SDK and keeps draft session settings out of the submitted text', async () => {
    const settings = {
      instructions: 'Explain using an analogy.',
      metadata: { 'composer.placeholder': 'Ask Nova…', 'example.name': 'Nova' },
      allowedTools: [],
    };
    mockStreamChat.mockImplementation(() => new Promise(() => undefined));
    install(({ client, defineExtension, z, replace }) => {
      expect(client.api).toBe(apiService);
      expect(defineExtension(() => {})).toBeTypeOf('function');
      expect(z.string().parse('ok')).toBe('ok');
      replace('composer.footer', ({ actions, data, BuiltIn }) => (
        <>
          <BuiltIn />
          {actions.setSession && (
            <button
              type="button"
              onClick={() => actions.setSession?.(data.session ? null : settings)}
            >
              {data.session ? 'Clear instructions' : 'Use instructions'}
            </button>
          )}
        </>
      ));
    });
    render(
      <WebPlugins>
        <ChatPage />
      </WebPlugins>
    );
    await flushAsyncUpdates();
    openNewChatSettings();
    selectWorkspaceRunner();
    await flushAsyncUpdates();
    fireEvent.click(screen.getByRole('button', { name: 'Start' }));
    await flushAsyncUpdates();
    const editor = screen.getByTestId('composer-textarea');
    fireEvent.click(await screen.findByText('Use instructions'));
    expect(editor).toHaveValue('');
    expect(screen.getByRole('button', { name: 'Send' })).toBeDisabled();
    fireEvent.change(editor, { target: { value: 'Why is the sky blue?' } });
    fireEvent.click(screen.getByText('Clear instructions'));
    expect(editor).toHaveValue('Why is the sky blue?');
    fireEvent.click(screen.getByText('Use instructions'));
    expect(editor).toHaveAttribute('placeholder', 'Ask Nova…');
    fireEvent.click(screen.getByRole('button', { name: 'Send' }));
    await waitFor(() => expect(mockStreamChat).toHaveBeenCalledOnce());
    const [request] = mockStreamChat.mock.calls[0];
    expect(request.message).toBe('Why is the sky blue?');
    expect(request.session).toEqual(settings);
    expect(JSON.stringify(request.content)).not.toContain(settings.instructions);
  });

  it('provides live data, native controls and host actions at all five slots', async () => {
    const copy = vi.spyOn(utils, 'copyToClipboard').mockResolvedValue();
    const runner = makeRunner();
    const chat = {
      id: 'chat',
      summary: 'North ridge',
      createdAt: '',
      updatedAt: '',
      messageCount: 3,
      runnerId: runner.id,
      projectId: 'notes',
      metadata: { session: { metadata: { label: 'Guide' } } },
    };
    setRouteParams({ id: chat.id });
    mockGetProjects.mockResolvedValue([{ name: 'Field notes', id: 'notes', conversationCount: 2 }]);
    mockGetConversations.mockResolvedValue({
      conversations: [chat, { ...chat, id: 'next', summary: 'South ridge' }],
      total: 2,
    });
    mockGetConversation.mockResolvedValue({
      ...chat,
      runner,
      session: { metadata: { label: 'Guide' }, instructions: 'Explain.' },
      usage: { currentContextWindow: 123, maxContextWindow: 1000 },
      messages: [
        { role: 'user', content: 'Temperatures?' },
        {
          role: 'assistant',
          content: '',
          toolCalls: [{ id: 'tool-1', function: { name: 'readings', arguments: '{"site":1}' } }],
        },
        { role: 'assistant', content: 'A warm day.' },
      ],
      toolResults: {
        'tool-1': {
          toolName: 'readings',
          success: true,
          metadataType: 'extension_tool',
          metadata: { data: { temperature: 18 }, output: '18 C', cardHtml: '<b>Opaque</b>' },
        },
      },
    });
    install(({ replace }) => {
      replace('sidebar', ({ data, actions }) => (
        <nav aria-label="Custom list">
          {data.projects.map((project) => (
            <span key={project.id}>{project.name}</span>
          ))}
          {data.conversations.map((chat) => (
            <button type="button" key={chat.id} onClick={() => actions.select(chat.id)}>
              {chat.title} {chat.sessionMetadata?.label}
            </button>
          ))}
        </nav>
      ));
      replace('conversation.tabs', ({ data, actions, BuiltIn }) => (
        <>
          <BuiltIn />
          <button type="button" onClick={actions.newChat}>
            New from {data.activeId}
          </button>
        </>
      ));
      replace('message.footer', ({ data, actions }) => (
        <button type="button" onClick={actions.copy}>
          Copy {data.role} in {data.conversationId} {data.session?.metadata?.label}
        </button>
      ));
      replace('composer.footer', ({ data, actions, BuiltIn }) => (
        <>
          <BuiltIn />
          {actions.setSession && <span>Can replace session</span>}
          <button type="button" onClick={() => actions.setDraft('next draft')}>
            {data.contextTokens} tokens · {data.draft.length} characters
          </button>
        </>
      ));
      replace('tool.card', ({ data, actions, BuiltIn }) => (
        <>
          <button type="button" onClick={() => void actions.copyResult()}>
            {data.calls[0].name} result
          </button>
          <BuiltIn />
        </>
      ));
    });
    render(
      <WebPlugins>
        <ChatPage />
      </WebPlugins>
    );
    expect(await screen.findByRole('navigation', { name: 'Custom list' })).toHaveTextContent(
      'Field notes'
    );
    expect(screen.queryByRole('button', { name: 'Choose theme' })).toBeNull();
    expect(await screen.findByRole('button', { name: 'New from chat' })).toBeVisible();
    expect(screen.getByRole('tab')).toHaveTextContent('North ridge');
    fireEvent.click(await screen.findByText('Copy user in chat Guide'));
    expect(screen.queryByText('Can replace session')).toBeNull();
    expect(copy).toHaveBeenLastCalledWith('Temperatures?');
    fireEvent.click(screen.getByText('Copy assistant in chat Guide'));
    expect(copy).toHaveBeenLastCalledWith('A warm day.');
    expect(screen.getByText('readings result')).not.toBeVisible();
    fireEvent.click(screen.getByRole('button', { name: 'Used 1 tool' }));
    fireEvent.click(await screen.findByRole('button', { name: 'readings result' }));
    const copied = JSON.parse(copy.mock.calls[copy.mock.calls.length - 1]?.[0] ?? '{}');
    expect(copied.metadata.data.temperature).toBe(18);
    expect(copied.metadata).not.toHaveProperty('cardHtml');
    fireEvent.click(screen.getByText('123 tokens · 0 characters'));
    expect(screen.getByTestId('composer-textarea')).toHaveValue('next draft');
    expect(screen.getByText('123 tokens · 10 characters')).toBeVisible();
    expect(screen.getByRole('button', { name: 'Send' })).toBeEnabled();
    fireEvent.click(screen.getByRole('button', { name: 'South ridge Guide' }));
    await waitFor(() => expect(mockNavigate).toHaveBeenCalledWith('/c/next'));
    fireEvent.click(screen.getByText('New from chat'));
    expect(mockNavigate).toHaveBeenCalledWith('/');
  });

  it('offers one replacement per native group and still distinguishes nested calls', async () => {
    const copy = vi.spyOn(utils, 'copyToClipboard').mockResolvedValue();
    const tools = ['first', 'second'].map((input) => ({
      callId: input,
      input,
      name: 'bash',
      result: { toolName: 'bash', success: true },
    }));
    install(({ replace }) =>
      replace('tool.card', ({ data, actions }) => (
        <button type="button" onClick={() => void actions.copyInput(data.calls.length - 1)}>
          {data.nested ? 'Nested' : 'Group'}: {data.calls.map((call) => call.id).join(', ')}
        </button>
      ))
    );
    render(
      <WebPlugins>
        <ChatToolActivity tools={tools} />
        <ChatToolActivity tools={tools} nested />
      </WebPlugins>
    );
    fireEvent.click(await screen.findByText('Group: first, second'));
    expect(copy).toHaveBeenLastCalledWith('second');
    expect(screen.getByText('Nested: first')).toBeVisible();
    expect(screen.getByText('Nested: second')).toBeVisible();
    expect(screen.queryByText('Ran 2 commands')).toBeNull();
  });
});
