import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import type { BrowserTarget, ContentBlock, GitDiffResponse } from '../types';
import apiService from './api';
import type { ChatEventSocket } from './chatEvents';

const mockFetch = vi.fn();

const respondJSON = (body: unknown, status = 200) => {
  mockFetch.mockResolvedValueOnce(Response.json(body, { status }));
};

const stubSocket = (protocol: string) => {
  const socket = vi.fn();
  vi.stubGlobal('WebSocket', socket);
  vi.stubGlobal('location', { protocol, host: 'portal.example:8443' });
  return socket;
};

const setTestCookie = (cookie: string) => {
  // biome-ignore lint/suspicious/noDocumentCookie: jsdom exposes cookie mutation through document.cookie.
  document.cookie = cookie;
};

describe('ApiService', () => {
  beforeEach(() => {
    vi.stubGlobal('fetch', mockFetch.mockReset());
    apiService.setChatEventSocket(null);
  });

  afterEach(() => {
    vi.unstubAllGlobals();
    setTestCookie('kodelet_csrf=; Max-Age=0; Path=/');
  });

  it.each([{}, undefined])('initializes without secure-context crypto APIs: %s', async (crypto) => {
    vi.resetModules();
    vi.stubGlobal('crypto', crypto);
    try {
      const { default: client } = await import('./api');
      respondJSON({});
      mockFetch.mockResolvedValueOnce(new Response(null, { status: 204 }));
      await client.respondToUIInput('conversation-1', 'request-1', {
        status: 'dismissed',
      });
      await client.endRealtime('call-1');
      const id = mockFetch.mock.calls[0][1].headers['X-Kodelet-Client-ID'];
      expect(id).toMatch(/^client-.+/);
      expect(mockFetch.mock.calls[1][1].headers['X-Kodelet-Client-ID']).toBe(id);
    } finally {
      vi.resetModules();
    }
  });

  it('binds the full chat request and prompt replies to the event socket identity', async () => {
    vi.resetModules();
    setTestCookie('kodelet_csrf=socket-csrf; Path=/');
    const sockets: TestWebSocket[] = [];
    class TestWebSocket {
      readyState = 0;
      sent: Record<string, unknown>[] = [];
      onmessage: ((event: { data: string }) => void) | null = null;
      onclose: (() => void) | null = null;
      onerror: (() => void) | null = null;
      constructor(readonly url: string) {
        sockets.push(this);
      }
      send(data: string) {
        this.sent.push(JSON.parse(data));
      }
      close() {
        this.readyState = 3;
        this.onclose?.();
      }
      receive(message: unknown) {
        this.onmessage?.({ data: JSON.stringify(message) });
      }
    }
    vi.stubGlobal('WebSocket', TestWebSocket);
    try {
      const { default: client } = await import('./api');
      const watching = client.streamConversation('conversation-1', { onEvent: vi.fn() });
      await vi.waitFor(() => expect(sockets).toHaveLength(1));
      const [socket] = sockets;
      socket.readyState = 1;
      socket.receive({ type: 'hello', connectionId: 'connection-1' });
      await vi.waitFor(() => expect(socket.sent).toHaveLength(1));
      expect(socket.sent[0]).toMatchObject({ type: 'subscribe', capabilities: 'interactive' });

      respondJSON({ conversation_id: 'conversation-1', turn_id: 'turn-1', accepted: true }, 202);
      const request = {
        message: 'describe this image',
        conversationId: 'conversation-1',
        turnId: 'turn-1',
        content: [
          { type: 'text' as const, text: 'describe this image' },
          { type: 'image' as const, source: { data: 'aGVsbG8=', media_type: 'image/png' } },
        ],
        profile: 'anthropic',
        reasoningEffort: 'high',
        cwd: '/workspace/project',
      };
      const onEvent = vi.fn();
      const signal = new AbortController().signal;
      const submitting = client.streamChat(request, { onEvent, signal });
      await vi.waitFor(() => expect(mockFetch).toHaveBeenCalledOnce());
      expect(mockFetch).toHaveBeenCalledWith(
        '/api/chat',
        expect.objectContaining({
          method: 'POST',
          body: JSON.stringify(request),
          signal,
          headers: expect.objectContaining({
            'X-CSRF-Token': 'socket-csrf',
            'X-Kodelet-Event-Connection': 'connection-1',
            'X-Kodelet-Event-Subscription': 's2',
          }),
        })
      );
      socket.receive({
        type: 'event',
        id: 's2',
        event: { kind: 'done', conversation_id: 'conversation-1', turn_id: 'turn-1' },
      });
      socket.receive({ type: 'closed', id: 's2', reason: 'completed' });
      await submitting;
      expect(onEvent).toHaveBeenCalledWith({
        kind: 'done',
        conversation_id: 'conversation-1',
        turn_id: 'turn-1',
      });

      respondJSON({});
      await client.respondToUIInput('conversation-1', 'request-1', { status: 'dismissed' });

      const identity = new URL(socket.url).searchParams.get('clientId');
      expect(identity).toEqual(expect.any(String));
      expect(socket.url).toMatch(/^ws:\/\/[^/]+\/api\/chat\/events\?clientId=/);
      expect(mockFetch.mock.calls.map(([url]) => url)).toEqual([
        '/api/chat',
        '/api/conversations/conversation-1/ui-input/request-1',
      ]);
      for (const [, options] of mockFetch.mock.calls) {
        expect(options.headers['X-Kodelet-Client-ID']).toBe(identity);
      }
      socket.receive({ type: 'closed', id: 's1', reason: 'ended' });
      await watching;
    } finally {
      vi.resetModules();
    }
  });

  it('uses the same authenticated client to allocate, follow and close a call', async () => {
    setTestCookie('kodelet_csrf=call-csrf; Path=/');
    const chat = { message: '', conversationId: 'saved-chat' };
    respondJSON({ id: 'call/one', conversationId: 'saved-chat', answer: 'answer' });
    await apiService.startRealtime('offer', chat, { voice: 'cedar' });
    const attachRealtime = vi.fn(async () => {});
    apiService.setChatEventSocket({
      connect: async () => 'connection-1',
      attachRealtime,
      close: vi.fn(),
    } as unknown as ChatEventSocket);
    const options = { signal: new AbortController().signal, onEvent: vi.fn() };
    await apiService.streamRealtime('call/one', options);
    expect(attachRealtime).toHaveBeenCalledWith('call/one', options);
    mockFetch.mockResolvedValueOnce(new Response(null, { status: 204 }));
    await apiService.endRealtime('call/one');
    const identity = mockFetch.mock.calls[0][1].headers['X-Kodelet-Client-ID'];
    expect(identity).toEqual(expect.any(String));
    expect(mockFetch.mock.calls.map(([url]) => url)).toEqual([
      '/api/realtime',
      '/api/realtime/call%2Fone',
    ]);
    for (const [, options] of mockFetch.mock.calls) {
      expect(options.headers['X-Kodelet-Client-ID']).toBe(identity);
      if (options.method === 'POST' || options.method === 'DELETE') {
        expect(options.headers['X-CSRF-Token']).toBe('call-csrf');
      }
    }
    expect(JSON.parse(mockFetch.mock.calls[0][1].body)).toEqual({
      offer: 'offer',
      chat,
      voice: 'cedar',
    });
  });

  describe('request method', () => {
    it('discovers dictation capabilities with a cancellable request', async () => {
      const capabilities = {
        enabled: false,
        available: false,
        maxAudioBytes: 20 * 1024 * 1024,
        maxDurationSeconds: 120,
        mimeTypes: ['audio/wav'],
      };
      respondJSON(capabilities);
      const controller = new AbortController();
      expect(await apiService.getTranscriptionCapabilities(controller.signal)).toEqual(
        capabilities
      );
      expect(mockFetch).toHaveBeenCalledWith(
        '/api/transcription',
        expect.objectContaining({ signal: controller.signal })
      );
    });

    it('uploads dictation as multipart with CSRF, filename, MIME type and cancellation', async () => {
      setTestCookie('kodelet_csrf=dictation-csrf; Path=/');
      respondJSON({ text: 'hello' });
      const file = new File(['audio'], 'recording.m4a', { type: 'audio/mp4' });
      const controller = new AbortController();
      expect(await apiService.transcribeAudio(file, controller.signal, 'en')).toEqual({
        text: 'hello',
      });
      const [url, options] = mockFetch.mock.calls[0];
      expect(url).toBe('/api/transcription');
      expect(options.method).toBe('POST');
      expect(options.signal).toBe(controller.signal);
      expect(options.headers['X-CSRF-Token']).toBe('dictation-csrf');
      expect(options.headers).not.toHaveProperty('Content-Type');
      expect(options.body).toBeInstanceOf(FormData);
      expect(options.body.get('file')).toMatchObject({
        name: 'recording.m4a',
        type: 'audio/mp4',
        size: file.size,
      });
      expect(options.body.get('language')).toBe('en');
    });

    it('surfaces transcription endpoint errors without retrying or sending a chat', async () => {
      respondJSON({ error: 'Recording is too large' }, 413);
      await expect(
        apiService.transcribeAudio(new File(['audio'], 'recording.wav', { type: 'audio/wav' }))
      ).rejects.toThrow('Recording is too large');
      expect(mockFetch).toHaveBeenCalledTimes(1);
    });

    it('adds JSON headers but sends the decoded CSRF cookie only on unsafe requests', async () => {
      setTestCookie('kodelet_csrf=csrf%2Fapi; Path=/');
      respondJSON({ conversations: [], total: 0 });
      mockFetch.mockResolvedValueOnce(new Response(null, { status: 204 }));

      await apiService.getConversations();
      await expect(apiService.deleteConversation('conv-123')).resolves.toBeUndefined();

      expect(mockFetch).toHaveBeenNthCalledWith(
        1,
        '/api/conversations',
        expect.objectContaining({
          headers: { 'Content-Type': 'application/json' },
        })
      );
      expect(mockFetch).toHaveBeenNthCalledWith(
        2,
        '/api/conversations/conv-123',
        expect.objectContaining({
          method: 'DELETE',
          headers: expect.objectContaining({ 'X-CSRF-Token': 'csrf/api' }),
        })
      );
    });

    it.each([
      [409, '{"error":"Conflict"}', 'Conflict'],
      [404, '{"message":"Not found"}', 'Not found'],
      [502, '{}', 'HTTP 502'],
      [500, 'not JSON', 'HTTP 500'],
    ] as const)('preserves the HTTP %i status and chooses a useful error message', async (status, body, message) => {
      mockFetch.mockResolvedValueOnce(new Response(body, { status }));
      await expect(apiService.getConversation('123')).rejects.toMatchObject({ status, message });
    });
  });

  it.each([
    ['getServerStatus', '/api/status', { version: '1.2.3', ready: true }],
    ['getAuthPrincipal', '/api/auth/me', { id: 'user' }],
    ['getUserLoginPrincipal', '/api/auth/v1/device/context', { id: 'user' }],
    ['getRunnerEnrollmentPrincipal', '/api/runner/v1/enrollment/context', { id: 'admin' }],
    ['getCodexProviderStatus', '/api/providers/codex', { provider: 'codex', connected: true }],
    [
      'getCopilotProviderStatus',
      '/api/providers/copilot',
      { provider: 'copilot', connected: true },
    ],
    [
      'getAnthropicProviderStatus',
      '/api/providers/anthropic',
      { provider: 'anthropic', connected: true },
    ],
    ['getRunners', '/api/runners', { runners: [{ id: 'runner-1' }] }],
    ['getSlashCommands', '/api/chat/slash-commands', { commands: [{ name: 'init' }] }],
    ['getChatSettings', '/api/chat/settings', { profiles: ['default'] }],
  ] as const)('%s returns JSON from %s', async (method, path, body) => {
    respondJSON(body);
    await expect(apiService[method]()).resolves.toEqual(body);
    expect(mockFetch).toHaveBeenCalledExactlyOnceWith(path, expect.any(Object));
    expect(mockFetch.mock.calls[0][1].method ?? 'GET').toBe('GET');
  });

  describe('authentication approvals', () => {
    it('posts user sign-in decisions with the CSRF cookie', async () => {
      setTestCookie('kodelet_csrf=csrf-user; Path=/');
      respondJSON({ status: 'pending' });

      await apiService.submitUserLoginDecision('ABCD-EFGH', 'lookup');

      expect(mockFetch).toHaveBeenCalledWith(
        '/api/auth/v1/device/decision',
        expect.objectContaining({
          method: 'POST',
          headers: expect.objectContaining({ 'X-CSRF-Token': 'csrf-user' }),
          body: JSON.stringify({
            userCode: 'ABCD-EFGH',
            decision: 'lookup',
            csrfToken: 'csrf-user',
          }),
        })
      );
    });

    it('posts runner approval replacement intent with the CSRF cookie', async () => {
      setTestCookie('kodelet_csrf=csrf-runner; Path=/');
      respondJSON({ status: 'approved' });

      await apiService.submitRunnerEnrollmentDecision('WXYZ-2345', 'approve', true);

      expect(mockFetch).toHaveBeenCalledWith(
        '/api/runner/v1/enrollment/decision',
        expect.objectContaining({
          method: 'POST',
          headers: expect.objectContaining({ 'X-CSRF-Token': 'csrf-runner' }),
          body: JSON.stringify({
            userCode: 'WXYZ-2345',
            decision: 'approve',
            csrfToken: 'csrf-runner',
            replace: true,
          }),
        })
      );
    });
  });

  describe('provider authentication', () => {
    const login = { id: 'login/123', status: 'pending' };
    const headers = expect.objectContaining({ 'X-CSRF-Token': 'csrf-provider' });

    beforeEach(() => {
      setTestCookie('kodelet_csrf=csrf-provider; Path=/');
    });

    it.each([
      ['codex', 'startCodexDeviceLogin', 'getCodexDeviceLogin'],
      ['copilot', 'startCopilotDeviceLogin', 'getCopilotDeviceLogin'],
    ] as const)('starts and polls %s device login', async (provider, start, poll) => {
      respondJSON(login);
      respondJSON({ ...login, status: 'connected' });

      await expect(apiService[start]()).resolves.toEqual(login);
      await expect(apiService[poll](login.id)).resolves.toMatchObject({ status: 'connected' });

      const path = `/api/providers/${provider}/device-login`;
      expect(mockFetch).toHaveBeenNthCalledWith(
        1,
        path,
        expect.objectContaining({ method: 'POST', headers })
      );
      expect(mockFetch).toHaveBeenNthCalledWith(2, `${path}/login%2F123`, {
        headers: { 'Content-Type': 'application/json' },
      });
    });

    it('starts and completes Anthropic OAuth with the submitted code', async () => {
      respondJSON(login);
      respondJSON({ ...login, status: 'connected' });
      await expect(apiService.startAnthropicOAuthLogin()).resolves.toEqual(login);
      await expect(
        apiService.completeAnthropicOAuthLogin(login.id, 'code#state')
      ).resolves.toMatchObject({ status: 'connected' });

      const path = '/api/providers/anthropic/oauth-login';
      expect(mockFetch).toHaveBeenNthCalledWith(
        1,
        path,
        expect.objectContaining({ method: 'POST', headers })
      );
      expect(mockFetch).toHaveBeenNthCalledWith(
        2,
        `${path}/login%2F123/complete`,
        expect.objectContaining({
          method: 'POST',
          headers,
          body: JSON.stringify({ code: 'code#state' }),
        })
      );
    });

    it.each([
      ['cancelCodexDeviceLogin', 'codex/device-login'],
      ['cancelCopilotDeviceLogin', 'copilot/device-login'],
      ['cancelAnthropicOAuthLogin', 'anthropic/oauth-login'],
    ] as const)('%s deletes the pending login', async (cancel, path) => {
      mockFetch.mockResolvedValueOnce(new Response(null, { status: 204 }));
      await apiService[cancel](login.id);
      expect(mockFetch).toHaveBeenCalledWith(
        `/api/providers/${path}/login%2F123`,
        expect.objectContaining({ method: 'DELETE', headers })
      );
    });
  });

  describe('conversations', () => {
    it('applies search filters and forwards cancellation for background refreshes', async () => {
      const signal = new AbortController().signal;
      const page = { conversations: [], total: 0, hasMore: false };
      respondJSON(page);
      const result = await apiService.getConversations(
        {
          searchTerm: 'test',
          cwd: '~/workspace/kodelet',
          sortBy: 'created',
          sortOrder: 'desc',
          limit: 10,
          offset: 20,
        },
        signal
      );
      expect(result).toEqual(page);
      expect(mockFetch).toHaveBeenCalledWith(
        '/api/conversations?search=test&cwd=%7E%2Fworkspace%2Fkodelet&sortBy=created&sortOrder=desc&limit=10&offset=20',
        expect.objectContaining({ signal })
      );
    });

    it('omits undefined filters and defaults missing conversations to an empty list', async () => {
      respondJSON({ total: 0 });
      const result = await apiService.getConversations({ searchTerm: 'test', limit: undefined });
      expect(mockFetch).toHaveBeenCalledWith('/api/conversations?search=test', expect.any(Object));
      expect(result.conversations).toEqual([]);
    });

    it('uses normalized metadata only when platform and api_mode are missing', async () => {
      const metadata = { platform: ' Fireworks ', api_mode: 'Chat_Completions' };
      respondJSON({
        conversations: [
          { id: 'metadata', metadata },
          { id: 'explicit', platform: 'openai', api_mode: 'responses', metadata },
          { id: 'invalid', metadata: { platform: 123, api_mode: ' ' } },
          { id: 'missing' },
        ],
      });
      const { conversations } = await apiService.getConversations();
      expect(conversations).toMatchObject([
        { id: 'metadata', platform: 'fireworks', api_mode: 'chat_completions' },
        { id: 'explicit', platform: 'openai', api_mode: 'responses' },
        { id: 'invalid', platform: undefined, api_mode: undefined },
        { id: 'missing', platform: undefined, api_mode: undefined },
      ]);
    });

    it('fetches a single conversation with cancellation', async () => {
      const signal = new AbortController().signal;
      const conversation = { id: '123', messages: [] };
      respondJSON(conversation);
      await expect(apiService.getConversation('123', signal)).resolves.toEqual(conversation);
      expect(mockFetch).toHaveBeenCalledWith(
        '/api/conversations/123',
        expect.objectContaining({ signal })
      );
    });

    it.each([
      ['stopConversation', 'stop', { success: true, conversation_id: 'conv-123', stopped: true }],
      ['forkConversation', 'fork', { success: true, conversation_id: 'conv-456' }],
    ] as const)('%s posts to the conversation endpoint', async (method, action, result) => {
      respondJSON(result);
      await expect(apiService[method]('conv-123')).resolves.toEqual(result);
      expect(mockFetch).toHaveBeenCalledWith(
        `/api/conversations/conv-123/${action}`,
        expect.objectContaining({ method: 'POST' })
      );
    });

    it.each([
      { message: 'Please focus on tests', content: undefined },
      {
        message: 'Use this screenshot',
        content: [
          { type: 'text', text: 'Use this screenshot' },
          { type: 'image', source: { data: 'aGVsbG8=', media_type: 'image/png' } },
        ] satisfies ContentBlock[],
      },
    ])('sends steering with optional image content: $message', async ({ message, content }) => {
      const result = { success: true, conversation_id: 'conv-123', queued: true };
      respondJSON(result);
      await expect(apiService.steerConversation('conv-123', message, content)).resolves.toEqual(
        result
      );
      expect(mockFetch).toHaveBeenCalledWith(
        '/api/conversations/conv-123/steer',
        expect.objectContaining({ method: 'POST', body: JSON.stringify({ message, content }) })
      );
    });
  });

  it.each([
    [undefined, undefined, { bootstrap: true }, 'bootstrap=true'],
    ['anthropic', undefined, undefined, 'profile=anthropic'],
    [undefined, 'runner/one', undefined, 'runnerId=runner%2Fone'],
    ['code-search', 'runner/one', undefined, 'profile=code-search&runnerId=runner%2Fone'],
    [
      undefined,
      'runner/one',
      { cwd: '/workspace/project', environmentProfile: 'review' },
      'runnerId=runner%2Fone&cwd=%2Fworkspace%2Fproject&environmentProfile=review',
    ],
  ] as const)('loads settings for profile %s, runner %s and workspace %j', async (profile, runnerId, workspace, query) => {
    respondJSON({});
    await apiService.getChatSettings(profile, runnerId, workspace);
    expect(mockFetch).toHaveBeenCalledWith(`/api/chat/settings?${query}`, expect.any(Object));
  });

  describe.each([
    ['getSlashCommands', 'slash-commands', 'cwd'],
    ['getCWDHints', 'cwd-suggestions', 'q'],
  ] as const)('%s workspace discovery', (method, endpoint, key) => {
    it.each([
      [undefined, ''],
      [{ runnerId: undefined, profile: 'work' }, '&profile=work'],
      [{ runnerId: 'runner-1', profile: 'default' }, '&runnerId=runner-1&profile=default'],
      [
        { runnerId: 'runner-1', environmentProfile: 'review' },
        '&runnerId=runner-1&environmentProfile=review',
      ],
    ] as const)('targets the selected workspace: %j', async (target, suffix) => {
      respondJSON({});
      await apiService[method]('~/project', target);
      expect(mockFetch).toHaveBeenCalledWith(
        `/api/chat/${endpoint}?${key}=%7E%2Fproject${suffix}`,
        expect.any(Object)
      );
    });

    it.each([
      undefined,
      '',
      '   ',
    ])('omits a blank profile (%s) but preserves an empty environment', async (profile) => {
      respondJSON({});
      await apiService[method]('', { runnerId: 'runner-1', environmentProfile: '', profile });
      expect(mockFetch).toHaveBeenCalledWith(
        `/api/chat/${endpoint}?runnerId=runner-1&environmentProfile=`,
        expect.any(Object)
      );
    });

    it('uses conversation affinity instead of the profile for persisted chats', async () => {
      respondJSON({});
      await apiService[method]('', {
        runnerId: 'runner-1',
        conversationId: 'conv-1',
        environmentProfile: 'review',
        profile: 'work',
      });
      expect(mockFetch).toHaveBeenCalledWith(
        `/api/chat/${endpoint}?runnerId=runner-1&conversationId=conv-1&environmentProfile=review`,
        expect.any(Object)
      );
    });
  });

  describe('getGitDiff', () => {
    it('fetches git diff for the selected cwd', async () => {
      const mockGitDiff: GitDiffResponse = {
        cwd: '/workspace/project',
        diff: 'diff --git a/file b/file',
        has_diff: true,
        git_root: '/workspace/project',
        exit_code: 0,
      };

      respondJSON(mockGitDiff);

      const result = await apiService.getGitDiff({
        kind: 'local',
        cwd: '/workspace/project',
      });

      expect(mockFetch).toHaveBeenCalledWith(
        '/api/git/diff?cwd=%2Fworkspace%2Fproject',
        expect.any(Object)
      );
      expect(result).toEqual(mockGitDiff);
    });

    it.each([
      { name: 'startup directory', cwd: undefined, conversationId: undefined, query: '' },
      {
        name: 'draft directory',
        cwd: '../project',
        conversationId: undefined,
        query: '&cwd=..%2Fproject',
      },
      {
        name: 'saved conversation',
        cwd: '/runner/project',
        conversationId: 'conv-123',
        query: '&conversationId=conv-123',
      },
    ])('fetches runner git diff for $name', async ({ cwd, conversationId, query }) => {
      respondJSON({ cwd: '/runner/project', diff: '', has_diff: false, exit_code: 0 });

      await apiService.getGitDiff({ kind: 'runner', runnerId: 'runner-1', cwd, conversationId });

      expect(mockFetch).toHaveBeenCalledWith(
        `/api/git/diff?runnerId=runner-1${query}`,
        expect.any(Object)
      );
    });
  });

  describe('browser sessions', () => {
    it.each([
      { cwd: undefined, query: '' },
      { cwd: '~/other-project', query: '&cwd=%7E%2Fother-project' },
    ])('opens a CSRF-protected scoped browser with cwd $cwd', async ({ cwd, query }) => {
      const target: BrowserTarget = {
        runnerId: 'runner/1',
        conversationId: '20260914T000000-0123456789abcdef',
        cwd,
      };
      const session = {
        id: 'handle-1',
        sessionId: 'session-1',
        cwd: '/workspace/project',
        devTools: false,
      };
      respondJSON(session);
      setTestCookie('kodelet_csrf=browser-csrf; Path=/');
      const signal = new AbortController().signal;
      expect(await apiService.openBrowserSession(target, signal)).toEqual(session);
      expect(mockFetch).toHaveBeenCalledWith(
        `/api/browser/session?runnerId=runner%2F1&conversationId=20260914T000000-0123456789abcdef${query}`,
        expect.objectContaining({
          method: 'POST',
          signal,
          headers: expect.objectContaining({ 'X-CSRF-Token': 'browser-csrf' }),
        })
      );
    });

    it('never falls back to a runner-wide or local browser when identity is missing', async () => {
      for (const target of [
        { runnerId: 'runner-1', conversationId: '' },
        { runnerId: '', conversationId: 'conv-1' },
        { kind: 'runner', runnerId: 'runner-1' },
        { kind: 'local', cwd: '/workspace/project' },
      ]) {
        await expect(apiService.openBrowserSession(target as BrowserTarget)).rejects.toThrow(
          'A runner and conversation are required'
        );
      }
      expect(mockFetch).not.toHaveBeenCalled();
    });

    it('stops the explicit session through the CSRF-protected API', async () => {
      mockFetch.mockResolvedValueOnce(new Response(null, { status: 204 }));
      setTestCookie('kodelet_csrf=browser-csrf; Path=/');
      await apiService.stopBrowserSession('handle/1');
      expect(mockFetch).toHaveBeenCalledWith(
        '/api/browser/handle%2F1',
        expect.objectContaining({
          method: 'DELETE',
          headers: expect.objectContaining({ 'X-CSRF-Token': 'browser-csrf' }),
        })
      );
    });

    it.each(['http:', 'https:'])('uses the portal origin for %s CDP and DevTools', (protocol) => {
      const socket = stubSocket(protocol);
      apiService.createBrowserWebSocket('handle/1');
      const scheme = protocol === 'https:' ? 'wss' : 'ws';
      expect(socket).toHaveBeenCalledWith(
        `${scheme}://portal.example:8443/api/browser/handle%2F1/ws`
      );
      const url = new URL(apiService.browserDevToolsURL('handle/1'), 'https://portal.example:8443');
      expect(url.pathname).toBe('/api/browser/handle%2F1/devtools/inspector.html');
      expect(url.searchParams.get(scheme)).toBe('portal.example:8443/api/browser/handle%2F1/ws');
    });
  });

  it.each([
    ['discardDraftWorkspace', 'DELETE', '', true],
    ['heartbeatDraftWorkspace', 'POST', '/heartbeat', undefined],
  ] as const)('%s uses the CSRF-protected draft endpoint', async (operation, method, suffix, keepalive) => {
    mockFetch.mockResolvedValueOnce(new Response(null, { status: 204 }));
    setTestCookie('kodelet_csrf=draft-csrf; Path=/');
    await apiService[operation]({ runnerId: 'runner/1', conversationId: 'draft-id' });
    expect(mockFetch).toHaveBeenCalledWith(
      `/api/workspace/draft${suffix}?runnerId=runner%2F1&conversationId=draft-id`,
      expect.objectContaining({
        method,
        headers: expect.objectContaining({ 'X-CSRF-Token': 'draft-csrf' }),
      })
    );
    expect(mockFetch.mock.calls[0][1].keepalive).toBe(keepalive);
  });

  describe('createTerminalWebSocket', () => {
    it('creates a websocket using the current host and query params', () => {
      const websocketSpy = stubSocket('http:');

      apiService.createTerminalWebSocket({
        target: { kind: 'local', cwd: '/workspace/project' },
        rows: 24,
        cols: 80,
      });

      expect(websocketSpy).toHaveBeenCalledWith(
        'ws://portal.example:8443/api/terminal/ws?cwd=%2Fworkspace%2Fproject&rows=24&cols=80'
      );
    });

    it.each([
      {
        name: 'startup directory',
        cwd: undefined,
        terminalId: undefined,
        conversationId: 'draft-id',
        query: '&conversationId=draft-id',
      },
      {
        name: 'draft directory',
        cwd: '../project',
        terminalId: '',
        conversationId: 'draft-id',
        query: '&conversationId=draft-id&cwd=..%2Fproject',
      },
      {
        name: 'saved conversation',
        cwd: '/runner/project',
        terminalId: 'terminal-tab_2',
        conversationId: 'conv-123',
        query: '&conversationId=conv-123&cwd=%2Frunner%2Fproject',
      },
    ])('creates a runner terminal websocket for $name', ({
      cwd,
      conversationId,
      terminalId,
      query,
    }) => {
      const websocketSpy = stubSocket('https:');

      apiService.createTerminalWebSocket({
        target: { kind: 'runner', runnerId: 'runner-1', cwd, conversationId },
        terminalId,
        rows: 30,
        cols: 120,
      });

      expect(websocketSpy).toHaveBeenCalledWith(
        `wss://portal.example:8443/api/terminal/ws?runnerId=runner-1${query}&rows=30&cols=120${terminalId ? `&terminalId=${terminalId}` : ''}`
      );
    });

    it('rejects remote terminals without runner and conversation identity', () => {
      const websocketSpy = stubSocket('https:');
      for (const target of [
        { kind: 'runner', runnerId: 'runner-1', cwd: '/runner/project' },
        { kind: 'runner', runnerId: 'runner-1', conversationId: ' ' },
        { kind: 'runner', runnerId: ' ', conversationId: 'conv-123' },
      ] as const) {
        expect(() => apiService.createTerminalWebSocket({ target })).toThrow(
          'A runner and conversation are required to open a terminal'
        );
      }
      expect(websocketSpy).not.toHaveBeenCalled();
    });
  });

  describe('closeTerminal', () => {
    it.each([
      {
        terminalId: 'terminal-tab_2',
        cwd: '/workspace/project with spaces',
        sessionId: 'terminal-session-1',
      },
      { terminalId: '', cwd: undefined, sessionId: undefined },
    ])('deletes the scoped terminal with ID $terminalId', async ({
      terminalId,
      cwd,
      sessionId,
    }) => {
      setTestCookie('kodelet_csrf=terminal-csrf');
      const json = vi.fn();
      mockFetch.mockResolvedValueOnce({ ok: true, status: 204, json });

      await expect(
        apiService.closeTerminal(
          {
            kind: 'runner',
            runnerId: 'runner/1',
            conversationId: 'conversation/1',
            cwd,
          },
          terminalId,
          sessionId
        )
      ).resolves.toBeUndefined();

      expect(mockFetch).toHaveBeenCalledTimes(1);
      const [endpoint, options] = mockFetch.mock.calls[0];
      const url = new URL(endpoint, 'https://kodelet.example');
      expect(url.pathname).toBe('/api/terminal');
      expect(Object.fromEntries(url.searchParams)).toEqual({
        runnerId: 'runner/1',
        conversationId: 'conversation/1',
        ...(cwd ? { cwd } : {}),
        ...(sessionId ? { sessionId } : {}),
        terminalId,
      });
      expect(options).toMatchObject({
        method: 'DELETE',
        headers: { 'X-CSRF-Token': 'terminal-csrf' },
      });
      expect(json).not.toHaveBeenCalled();
    });

    it('rejects local or incomplete runner targets without sending a request', async () => {
      for (const target of [
        { kind: 'local', cwd: '/workspace/project' },
        { kind: 'runner', runnerId: 'runner-1' },
        { kind: 'runner', runnerId: 'runner-1', conversationId: ' ' },
        { kind: 'runner', runnerId: ' ', conversationId: 'conversation-1' },
      ] as const) {
        await expect(apiService.closeTerminal(target, 'terminal-tab')).rejects.toThrow(
          'A runner and conversation are required to close a terminal'
        );
      }
      expect(mockFetch).not.toHaveBeenCalled();
    });

    it('propagates close failures so the tab can be retained for retry', async () => {
      respondJSON({ error: 'Runner is offline' }, 503);
      await expect(
        apiService.closeTerminal(
          { kind: 'runner', runnerId: 'runner-1', conversationId: 'conversation-1' },
          'terminal-tab'
        )
      ).rejects.toMatchObject({ message: 'Runner is offline', status: 503 });
    });
  });

  describe('respondToUIInput', () => {
    it('posts extension UI input responses', async () => {
      respondJSON({ success: true });

      const result = await apiService.respondToUIInput('conv-123', 'input-1', {
        status: 'submitted',
        value: '2',
      });

      expect(mockFetch).toHaveBeenCalledWith(
        '/api/conversations/conv-123/ui-input/input-1',
        expect.objectContaining({
          method: 'POST',
          body: JSON.stringify({ status: 'submitted', value: '2' }),
        })
      );
      expect(result).toEqual({ success: true });
    });
  });

  describe('event socket', () => {
    const fakeSocket = (connectionId: string | null) => ({
      connect: vi.fn(async () => connectionId),
      submit: vi.fn(async () => {}),
      watch: vi.fn(async () => {}),
      attachRealtime: vi.fn(async () => {}),
      close: vi.fn(),
    });
    afterEach(() => {
      apiService.setChatEventSocket(null);
    });

    it('forwards conversation options through the socket without an HTTP request', async () => {
      const socket = fakeSocket('connection-1');
      apiService.setChatEventSocket(socket as unknown as ChatEventSocket);
      const onEvent = vi.fn();
      await apiService.streamConversation('conversation-1', { onEvent, level: 'lifecycle' });
      expect(socket.watch).toHaveBeenCalledWith('conversation-1', {
        onEvent,
        level: 'lifecycle',
        capabilities: 'interactive',
      });
      expect(mockFetch).not.toHaveBeenCalled();
    });

    it('reports that live updates are unavailable when the socket cannot be opened', async () => {
      const socket = fakeSocket(null);
      apiService.setChatEventSocket(socket as unknown as ChatEventSocket);
      const unavailable = /Could not connect to live updates at \/api\/chat\/events/;
      await expect(
        apiService.streamChat(
          { message: 'hello', conversationId: 'conversation-1' },
          { onEvent: vi.fn() }
        )
      ).rejects.toThrow(unavailable);
      await expect(
        apiService.streamConversation('conversation-1', { onEvent: vi.fn() })
      ).rejects.toThrow(unavailable);
      await expect(
        apiService.streamRealtime('call-1', {
          signal: new AbortController().signal,
          onEvent: vi.fn(),
        })
      ).rejects.toThrow(unavailable);
      expect(socket.submit).not.toHaveBeenCalled();
      expect(socket.watch).not.toHaveBeenCalled();
      expect(mockFetch).not.toHaveBeenCalled();
    });
  });
});
