import { pluginNamePattern } from '../plugin-names.js';
import type {
  Project,
  ContentBlock,
  Conversation,
  ConversationListResponse,
  SearchFilters,
  ApiError,
  ChatRequest,
  RunnerListResponse,
  SteerConversationResponse,
  StopConversationResponse,
  UIInputResponseResult,
  ForkConversationResponse,
  ChatSettings,
  ChatStreamEvent,
  RealtimeCapabilities,
  RealtimeEvent,
  RealtimeSession,
  TurnReceipt,
} from './types.js';
import {
  type ChatEventLevel,
  type ChatEventResubscription,
  ChatEventSocket,
  EVENT_SOCKET_UNAVAILABLE,
} from './chatEvents.js';

export interface WebPluginManifest {
  name: string;
  apiVersion: number;
  digest: string;
  service?: boolean;
  runnerRpc?: boolean;
}

export type PluginRunnerTarget = { runnerId: string; generation: number } & (
  | { kind: 'saved'; conversationId: string }
  | { kind: 'draft'; draftId: string; cwd?: string; profile?: string; environmentProfile?: string }
);

export interface PluginRunner {
  /** Calls an approved method on this snapshot only. No automatic retries. */
  call(method: string, input: unknown, options?: { signal?: AbortSignal }): Promise<unknown>;
}

export type RunnerRPCCode =
  | 'invalid_input' | 'forbidden' | 'stale_target' | 'unavailable' | 'incompatible'
  | 'busy' | 'too_large' | 'timeout' | 'cancelled' | 'failed';

export class RunnerRPCError extends Error {
  constructor(readonly code: RunnerRPCCode, message: string) {
    super(message);
    this.name = 'RunnerRPCError';
  }
}

export interface PluginCallOptions {
  projectId?: string;
  signal?: AbortSignal;
}

/** Calls a single installed service version, never a URL supplied by a plugin. */
export interface PluginService {
  call<T = unknown>(method: string, params?: unknown, options?: PluginCallOptions): Promise<T>;
}

const randomHex = (byteCount: number): string => {
  const bytes = new Uint8Array(byteCount);
  if (typeof crypto !== 'undefined' && crypto.getRandomValues) {
    crypto.getRandomValues(bytes);
  } else {
    for (let index = 0; index < bytes.length; index += 1) {
      bytes[index] = Math.floor(Math.random() * 256);
    }
  }

  return Array.from(bytes, (byte) => byte.toString(16).padStart(2, '0')).join('');
};

export const generateConversationId = (): string => {
  const timestamp = new Date()
    .toISOString()
    .replace(/[-:]/g, '')
    .replace(/\.\d{3}Z$/, '');
  return `${timestamp}-${randomHex(8)}`;
};

/** Same-origin HTTP and event socket for a signed-in browser. */
export class DaemonAPI {
  private csrfCookieName = 'kodelet_csrf';
  private csrfHeaderName = 'X-CSRF-Token';
  readonly clientId =
    typeof globalThis.crypto?.randomUUID === 'function'
      ? globalThis.crypto.randomUUID()
      : `client-${Date.now()}-${Math.random().toString(36).slice(2)}`;
  // One WebSocket for every conversation this page follows; see ChatEventSocket.
  private chatEvents: ChatEventSocket | null = this.createChatEventSocket();

  protected async request<T>(endpoint: string, options: RequestInit = {}): Promise<T> {
    const { headers, ...requestOptions } = options;
    const response = await fetch(endpoint, {
      ...requestOptions,
      headers: {
        ...(requestOptions.body instanceof FormData ? {} : { 'Content-Type': 'application/json' }),
        ...headers,
        ...this.getCSRFHeaders(requestOptions.method),
      },
    });

    if (!response.ok) {
      let error: ApiError;
      try {
        error = await response.json();
      } catch {
        error = { error: `HTTP ${response.status}` };
      }
      const requestError = new Error(error.error || error.message || `HTTP ${response.status}`);
      Object.assign(requestError, { status: response.status, code: error.code });
      throw requestError;
    }

    if (response.status === 204) {
      return undefined as T;
    }

    return response.json();
  }

  private extractStringMetadataValue(metadata: unknown, key: string): string | undefined {
    if (!metadata || typeof metadata !== 'object' || Array.isArray(metadata)) {
      return undefined;
    }

    const rawValue = (metadata as Record<string, unknown>)[key];
    if (typeof rawValue !== 'string') {
      return undefined;
    }

    const normalized = rawValue.trim().toLowerCase();
    return normalized || undefined;
  }

  protected getCSRFCookie(): string {
    if (typeof document === 'undefined') {
      return '';
    }
    const prefix = `${this.csrfCookieName}=`;
    const cookie = document.cookie
      .split(';')
      .map((value) => value.trim())
      .find((value) => value.startsWith(prefix));
    if (!cookie) {
      return '';
    }
    const value = cookie.slice(prefix.length);
    try {
      return decodeURIComponent(value);
    } catch {
      return value;
    }
  }

  private getCSRFHeaders(method = 'GET'): Record<string, string> {
    switch (method.toUpperCase()) {
      case 'GET':
      case 'HEAD':
      case 'OPTIONS':
      case 'TRACE':
        return {};
    }
    const token = this.getCSRFCookie();
    return token ? { [this.csrfHeaderName]: token } : {};
  }

  async getWebPlugins(): Promise<WebPluginManifest[]> {
    return (await this.request<{ plugins: WebPluginManifest[] }>('/api/web-plugins')).plugins;
  }

  private pluginRPC(plugin: WebPluginManifest, binding: 'service' | 'runnerRpc') {
    const { name, digest } = plugin;
    if (!plugin[binding] || !pluginNamePattern.test(name) || !/^[a-f0-9]{64}$/.test(digest)) {
      throw new Error(binding === 'service'
        ? 'Expected a versioned plugin service'
        : 'Expected a versioned plugin with a runner RPC binding');
    }
    const endpoint = `/api/web-plugins/${name}/${digest}/${binding === 'service' ? 'rpc' : 'runner-rpc'}`;
    return async <T>(body: string, signal?: AbortSignal): Promise<T> => {
      const { result } = await this.request<{ result: T }>(endpoint, { method: 'POST', body, signal });
      return result;
    };
  }

  pluginService(plugin: WebPluginManifest): PluginService {
    const post = this.pluginRPC(plugin, 'service');
    return {
      call: async <T>(method: string, params: unknown = {}, { projectId, signal }: PluginCallOptions = {}) =>
        post<T>(JSON.stringify({ method, params, projectId }), signal),
    };
  }

  /** The host, not the plugin component, supplies the target and its lifetime. */
  private workspaceRPC(
    plugin: WebPluginManifest,
    binding: 'service' | 'runnerRpc',
    selection: PluginRunnerTarget,
    lifetime: AbortSignal,
  ) {
    const post = this.pluginRPC(plugin, binding);
    const target = { ...selection };
    const check = (signal?: AbortSignal) => {
      if (lifetime.aborted) throw new RunnerRPCError('stale_target', 'Workspace changed');
      if (signal?.aborted) throw new RunnerRPCError('cancelled', 'Runner call cancelled');
    };
    return async <T>(
      request: { method: string; input: unknown } | { method: string; params: unknown; projectId?: string },
      signal?: AbortSignal,
    ): Promise<T> => {
      check(signal);
      let body: string;
      try {
        body = JSON.stringify({ target, ...request });
      } catch {
        throw new RunnerRPCError('invalid_input', 'Expected JSON input');
      }
      // Serializing plugin-supplied input can run getters or toJSON.
      check(signal);
      try {
        return await post<T>(body, signal ? AbortSignal.any([lifetime, signal]) : lifetime);
      } catch (cause) {
        if (binding === 'service') throw cause;
        const error = cause as { code?: RunnerRPCCode; status?: number; message?: string };
        if (error.status === 401 || error.status === 403) {
          throw new RunnerRPCError('forbidden', error.message || 'Runner call not permitted');
        }
        if (error.status && error.code) throw new RunnerRPCError(error.code, error.message || 'Runner call failed');
        throw new RunnerRPCError('failed', 'Could not complete the runner call');
      } finally {
        check(signal);
      }
    };
  }

  pluginWorkspaceService(
    plugin: WebPluginManifest,
    selection: PluginRunnerTarget,
    lifetime: AbortSignal,
  ): PluginService {
    if (!plugin.runnerRpc) throw new Error('A workspace service requires a runner RPC binding');
    const post = this.workspaceRPC(plugin, 'service', selection, lifetime);
    return Object.freeze({
      call: <T>(method: string, params: unknown = {}, { projectId, signal }: PluginCallOptions = {}) =>
        post<T>({ method, params, projectId }, signal),
    });
  }

  pluginRunner(
    plugin: WebPluginManifest,
    selection: PluginRunnerTarget,
    lifetime: AbortSignal,
  ): PluginRunner {
    const post = this.workspaceRPC(plugin, 'runnerRpc', selection, lifetime);
    return Object.freeze({
      call: (method: string, input: unknown, { signal }: { signal?: AbortSignal } = {}) =>
        post({ method, input }, signal),
    });
  }

  async getConversations(
    filters: Partial<SearchFilters> = {},
    signal?: AbortSignal
  ): Promise<ConversationListResponse> {
    const params = new URLSearchParams();

    if (filters.searchTerm) params.append('search', filters.searchTerm);
    if (filters.cwd) params.append('cwd', filters.cwd);
    if (filters.runnerId) params.append('runnerId', filters.runnerId);
    if (filters.projectId) params.append('projectId', filters.projectId);
    if (filters.sortBy) params.append('sortBy', filters.sortBy);
    if (filters.sortOrder) params.append('sortOrder', filters.sortOrder);
    if (filters.limit) params.append('limit', filters.limit.toString());
    if (filters.offset) params.append('offset', filters.offset.toString());

    const queryString = params.toString();
    const endpoint = queryString ? `/api/conversations?${queryString}` : '/api/conversations';

    const response = await this.request<ConversationListResponse>(endpoint, { signal });

    if (!response.conversations || !Array.isArray(response.conversations)) {
      response.conversations = [];
    }

    response.conversations = response.conversations.map((conversation) => ({
      ...conversation,
      platform:
        conversation.platform ?? this.extractStringMetadataValue(conversation.metadata, 'platform'),
      api_mode:
        conversation.api_mode ?? this.extractStringMetadataValue(conversation.metadata, 'api_mode'),
    }));

    return response;
  }

  async getConversation(id: string, signal?: AbortSignal): Promise<Conversation> {
    return this.request<Conversation>(`/api/conversations/${encodeURIComponent(id)}`, { signal });
  }

  async getProjects(signal?: AbortSignal): Promise<Project[]> {
    const response = await this.request<{ projects: Project[] }>('/api/projects', { signal });
    return response.projects;
  }

  async getProject(id: string): Promise<Project> {
    return this.request<Project>(`/api/projects/${encodeURIComponent(id)}`);
  }

  async getRunners(): Promise<RunnerListResponse> {
    return this.request<RunnerListResponse>('/api/runners');
  }

  async getChatSettings(
    profile?: string,
    runnerId?: string,
    workspace?: { cwd?: string; environmentProfile?: string; bootstrap?: boolean }
  ): Promise<ChatSettings> {
    const params = new URLSearchParams();
    if (profile) {
      params.append('profile', profile);
    }
    if (runnerId) {
      params.append('runnerId', runnerId);
    }
    if (workspace?.cwd) params.append('cwd', workspace.cwd);
    if (workspace?.environmentProfile)
      params.append('environmentProfile', workspace.environmentProfile);
    if (workspace?.bootstrap) params.append('bootstrap', 'true');
    const suffix = params.toString();
    return this.request<ChatSettings>(`/api/chat/settings${suffix ? `?${suffix}` : ''}`);
  }

  async deleteConversation(id: string): Promise<void> {
    await this.request(`/api/conversations/${encodeURIComponent(id)}`, {
      method: 'DELETE',
    });
  }

  async forkConversation(id: string): Promise<ForkConversationResponse> {
    return this.request<ForkConversationResponse>(
      `/api/conversations/${encodeURIComponent(id)}/fork`,
      {
        method: 'POST',
      }
    );
  }

  async steerConversation(
    id: string,
    message: string,
    content?: ContentBlock[]
  ): Promise<SteerConversationResponse> {
    const body = content && content.length > 0 ? { message, content } : { message };
    return this.request<SteerConversationResponse>(
      `/api/conversations/${encodeURIComponent(id)}/steer`,
      {
        method: 'POST',
        body: JSON.stringify(body),
      }
    );
  }

  /** Targets a single turn even if a different tab has started another one. */
  async stopTurn(id: string, turnId: string): Promise<{ stopped: boolean; receipt: TurnReceipt }> {
    return this.request(
      `/api/conversations/${encodeURIComponent(id)}/stop?turnId=${encodeURIComponent(turnId)}`,
      {
        method: 'POST',
      }
    );
  }

  async stopConversation(id: string): Promise<StopConversationResponse> {
    return this.request<StopConversationResponse>(
      `/api/conversations/${encodeURIComponent(id)}/stop`,
      {
        method: 'POST',
      }
    );
  }

  async respondToUIInput(
    conversationId: string,
    requestId: string,
    response: { status: 'submitted' | 'dismissed'; value?: string }
  ): Promise<UIInputResponseResult> {
    return this.request<UIInputResponseResult>(
      `/api/conversations/${encodeURIComponent(conversationId)}/ui-input/${encodeURIComponent(requestId)}`,
      {
        method: 'POST',
        headers: { 'X-Kodelet-Client-ID': this.clientId },
        body: JSON.stringify(response),
      }
    );
  }

  async getTurnReceipt(conversationId: string, turnId: string): Promise<TurnReceipt> {
    return this.request<TurnReceipt>(
      `/api/conversations/${encodeURIComponent(conversationId)}/turns/${encodeURIComponent(turnId)}`
    );
  }

  async getRealtimeCapabilities(signal?: AbortSignal): Promise<RealtimeCapabilities> {
    return this.request('/api/realtime', { signal });
  }

  /** Allocates a live voice call from a WebRTC offer. Session.call does all of this. */
  async startRealtime(
    offer: string,
    chat: ChatRequest,
    options: { signal?: AbortSignal; voice?: string; persona?: string } = {}
  ): Promise<RealtimeSession> {
    const { signal, voice, persona } = options;
    return this.request('/api/realtime', {
      method: 'POST',
      headers: { 'X-Kodelet-Client-ID': this.clientId },
      body: JSON.stringify({ offer, chat, voice, persona }),
      signal,
    });
  }

  async endRealtime(id: string): Promise<void> {
    await this.request(`/api/realtime/${encodeURIComponent(id)}`, {
      method: 'DELETE',
      headers: { 'X-Kodelet-Client-ID': this.clientId },
      keepalive: true,
    });
  }

  /** Delivers a live voice call's events until the call ends. */
  async streamRealtime(
    id: string,
    options: { signal: AbortSignal; onEvent: (event: RealtimeEvent) => void }
  ): Promise<void> {
    const socket = await this.eventSocket();
    return socket.attachRealtime(id, options);
  }

  /** Replaces the page's event socket, for example with a test double. */
  setChatEventSocket(socket: ChatEventSocket | null): void {
    if (this.chatEvents !== socket) this.chatEvents?.close();
    this.chatEvents = socket;
  }

  private createChatEventSocket(): ChatEventSocket | null {
    if (typeof window === 'undefined' || typeof WebSocket !== 'function') return null;
    return new ChatEventSocket({
      url: () => {
        const protocol = window.location.protocol === 'https:' ? 'wss:' : 'ws:';
        const clientId = encodeURIComponent(this.clientId);
        return `${protocol}//${window.location.host}/api/chat/events?clientId=${clientId}`;
      },
      getTurnReceipt: (conversationId, turnId) => this.getTurnReceipt(conversationId, turnId),
    });
  }

  /** The page's connected event socket, which carries every chat event it follows. */
  protected async eventSocket(): Promise<ChatEventSocket> {
    const socket = this.chatEvents;
    if (!socket || !(await socket.connect())) throw new Error(EVENT_SOCKET_UNAVAILABLE);
    return socket;
  }

  /** Submits a turn and delivers its events from the page's event socket until it ends. */
  async streamChat(
    request: ChatRequest & { conversationId: string },
    options: {
      signal?: AbortSignal;
      onEvent: (event: ChatStreamEvent) => void;
    }
  ): Promise<void> {
    const socket = await this.eventSocket();
    return socket.submit(request, {
      ...options,
      post: (turnRequest, headers, signal) =>
        fetch('/api/chat', {
          method: 'POST',
          headers: {
            'Content-Type': 'application/json',
            'X-Kodelet-Client-ID': this.clientId,
            ...this.getCSRFHeaders('POST'),
            ...headers,
          },
          body: JSON.stringify(turnRequest),
          signal,
        }),
    });
  }

  /**
   * Follows a conversation until aborted or ended by the server. The lifecycle
   * level omits transcript detail. Events may be missed before onResubscribed.
   */
  async streamConversation(
    conversationId: string,
    options: {
      signal?: AbortSignal;
      level?: ChatEventLevel;
      onEvent: (event: ChatStreamEvent) => void;
      onResubscribed?: (state: ChatEventResubscription) => void;
    }
  ): Promise<void> {
    const socket = await this.eventSocket();
    return socket.watch(conversationId, { ...options, capabilities: 'interactive' });
  }
}
