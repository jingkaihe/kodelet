// API service layer for Kodelet Web UI

import { DaemonAPI, type ProjectWatchOptions } from 'kodelet/web';
import type { WebPluginManifest } from '../plugins/loader';
import type { WebTheme } from '../theme';
import type {
  AnthropicOAuthLogin,
  AnthropicProviderStatus,
  AuthPrincipal,
  BrowserSession,
  BrowserTarget,
  ChatRequest,
  CodexProviderStatus,
  CopilotProviderStatus,
  CreateProjectRequest,
  CWDHintsResponse,
  DeviceLogin,
  GitDiffResponse,
  PanelTemplate,
  Project,
  ProjectChange,
  ProjectCollection,
  ProjectItem,
  ProjectItemChange,
  ProjectItemValue,
  ProjectPanel,
  ProjectPanelVersion,
  ProjectSettings,
  ProjectSidebarSection,
  ProjectUndoResult,
  RealtimeCapabilities,
  RealtimeEvent,
  RealtimeSession,
  RunnerDiscoveryTarget,
  RunnerEnrollmentDecisionResponse,
  ServerStatus,
  SlashCommandsResponse,
  ToolInventory,
  ToolInventoryTarget,
  TranscriptionCapabilities,
  TranscriptionResult,
  UserLoginDecisionResponse,
  WorkspaceTarget,
} from '../types';

class ApiService extends DaemonAPI {
  async getAuthPrincipal(): Promise<AuthPrincipal> {
    return this.request<AuthPrincipal>('/api/auth/me');
  }

  async getServerStatus(): Promise<ServerStatus> {
    return this.request<ServerStatus>('/api/status');
  }

  async getWebThemes(): Promise<WebTheme[]> {
    return (await this.request<{ themes: WebTheme[] }>('/api/web-themes')).themes;
  }

  async getWebPlugins(): Promise<WebPluginManifest[]> {
    return (await this.request<{ plugins: WebPluginManifest[] }>('/api/web-plugins')).plugins;
  }

  async getCodexProviderStatus(): Promise<CodexProviderStatus> {
    return this.request<CodexProviderStatus>('/api/providers/codex');
  }

  async startCodexDeviceLogin(): Promise<DeviceLogin> {
    return this.request<DeviceLogin>('/api/providers/codex/device-login', {
      method: 'POST',
    });
  }

  async getCodexDeviceLogin(id: string): Promise<DeviceLogin> {
    return this.request<DeviceLogin>(`/api/providers/codex/device-login/${encodeURIComponent(id)}`);
  }

  async cancelCodexDeviceLogin(id: string): Promise<void> {
    await this.request(`/api/providers/codex/device-login/${encodeURIComponent(id)}`, {
      method: 'DELETE',
    });
  }

  async getCopilotProviderStatus(): Promise<CopilotProviderStatus> {
    return this.request<CopilotProviderStatus>('/api/providers/copilot');
  }

  async startCopilotDeviceLogin(): Promise<DeviceLogin> {
    return this.request<DeviceLogin>('/api/providers/copilot/device-login', {
      method: 'POST',
    });
  }

  async getCopilotDeviceLogin(id: string): Promise<DeviceLogin> {
    return this.request<DeviceLogin>(
      `/api/providers/copilot/device-login/${encodeURIComponent(id)}`
    );
  }

  async cancelCopilotDeviceLogin(id: string): Promise<void> {
    await this.request(`/api/providers/copilot/device-login/${encodeURIComponent(id)}`, {
      method: 'DELETE',
    });
  }

  async getAnthropicProviderStatus(): Promise<AnthropicProviderStatus> {
    return this.request<AnthropicProviderStatus>('/api/providers/anthropic');
  }

  async startAnthropicOAuthLogin(): Promise<AnthropicOAuthLogin> {
    return this.request<AnthropicOAuthLogin>('/api/providers/anthropic/oauth-login', {
      method: 'POST',
    });
  }

  async completeAnthropicOAuthLogin(id: string, code: string): Promise<AnthropicOAuthLogin> {
    return this.request<AnthropicOAuthLogin>(
      `/api/providers/anthropic/oauth-login/${encodeURIComponent(id)}/complete`,
      {
        method: 'POST',
        body: JSON.stringify({ code }),
      }
    );
  }

  async cancelAnthropicOAuthLogin(id: string): Promise<void> {
    await this.request(`/api/providers/anthropic/oauth-login/${encodeURIComponent(id)}`, {
      method: 'DELETE',
    });
  }

  async getUserLoginPrincipal(): Promise<AuthPrincipal> {
    return this.request<AuthPrincipal>('/api/auth/v1/device/context');
  }

  async getRunnerEnrollmentPrincipal(): Promise<AuthPrincipal> {
    return this.request<AuthPrincipal>('/api/runner/v1/enrollment/context');
  }

  async submitUserLoginDecision(
    userCode: string,
    decision: 'lookup' | 'approve' | 'deny'
  ): Promise<UserLoginDecisionResponse> {
    return this.request<UserLoginDecisionResponse>('/api/auth/v1/device/decision', {
      method: 'POST',
      body: JSON.stringify({
        userCode,
        decision,
        csrfToken: this.getCSRFCookie(),
      }),
    });
  }

  async submitRunnerEnrollmentDecision(
    userCode: string,
    decision: 'lookup' | 'approve' | 'deny',
    replace = false
  ): Promise<RunnerEnrollmentDecisionResponse> {
    return this.request<RunnerEnrollmentDecisionResponse>('/api/runner/v1/enrollment/decision', {
      method: 'POST',
      body: JSON.stringify({
        userCode,
        decision,
        csrfToken: this.getCSRFCookie(),
        replace,
      }),
    });
  }

  /** Escapes each part of an address below /api. */
  private url(...path: (string | number)[]): string {
    return `/api/${path.map(encodeURIComponent).join('/')}`;
  }

  async createProject(request: CreateProjectRequest): Promise<Project> {
    return this.request<Project>('/api/projects', {
      method: 'POST',
      body: JSON.stringify(request),
    });
  }

  async updateProject(id: string, settings: ProjectSettings): Promise<Project> {
    return this.request<Project>(this.url('projects', id), {
      method: 'PATCH',
      body: JSON.stringify(settings),
    });
  }

  async deleteProject(id: string): Promise<void> {
    await this.request(this.url('projects', id), { method: 'DELETE' });
  }

  /** Lists collections, including those a user can still bring back. */
  async getProjectCollections(id: string): Promise<ProjectCollection[]> {
    const response = await this.request<{ collections: ProjectCollection[] }>(
      this.url('projects', id, 'data')
    );
    return response.collections;
  }

  async getProjectItems(id: string, collection: string): Promise<ProjectItem[]> {
    const response = await this.request<{ items: ProjectItem[] }>(
      this.url('projects', id, 'data', collection)
    );
    return response.items;
  }

  async getProjectItemHistory(
    id: string,
    collection: string,
    itemId: string
  ): Promise<ProjectItemValue[]> {
    const response = await this.request<{ items: ProjectItem[] }>(
      `${this.url('projects', id, 'data', collection)}?${new URLSearchParams({ id: itemId, history: 'true' })}`
    );
    return response.items[0]?.history ?? [];
  }

  async applyProjectItems(
    id: string,
    collection: string,
    items: ProjectItemChange[]
  ): Promise<void> {
    await this.request(this.url('projects', id, 'data', 'apply'), {
      method: 'POST',
      body: JSON.stringify({ collection, items }),
    });
  }

  async deleteProjectCollection(id: string, collection: string): Promise<void> {
    await this.request(this.url('projects', id, 'data', collection), { method: 'DELETE' });
  }

  async restoreProjectCollection(id: string, collection: string): Promise<void> {
    await this.request(this.url('projects', id, 'data', collection, 'restore'), { method: 'POST' });
  }

  async getProjectChanges(id: string): Promise<ProjectChange[]> {
    const response = await this.request<{ changes: ProjectChange[] }>(
      this.url('projects', id, 'changes')
    );
    return response.changes;
  }

  async undoProjectChange(id: string, revision: number): Promise<ProjectUndoResult> {
    return this.request<ProjectUndoResult>(this.url('projects', id, 'changes', revision, 'undo'), {
      method: 'POST',
    });
  }

  async getProjectPanels(projectId: string): Promise<ProjectPanel[]> {
    const response = await this.request<{ panels: ProjectPanel[] }>(
      this.url('projects', projectId, 'panels')
    );
    return response.panels;
  }

  async getProjectSidebar(projectId: string): Promise<ProjectSidebarSection[]> {
    const response = await this.request<{ sections: ProjectSidebarSection[] }>(
      this.url('projects', projectId, 'sidebar')
    );
    return response.sections;
  }

  /** Publishes an HTML file as a new panel. */
  async uploadProjectPanel(
    projectId: string,
    panel: { name: string; title: string; sites: string[]; html: Blob }
  ): Promise<ProjectPanel> {
    const query = new URLSearchParams({ title: panel.title });
    for (const site of panel.sites) query.append('site', site);
    return this.request<ProjectPanel>(
      `${this.url('projects', projectId, 'panels', panel.name)}?${query}`,
      { method: 'PUT', headers: { 'Content-Type': 'text/html' }, body: panel.html }
    );
  }

  async getPanelTemplates(
    projectId: string,
    target?: ToolInventoryTarget
  ): Promise<PanelTemplate[]> {
    const response = await this.request<{ templates: PanelTemplate[] }>(
      this.url('projects', projectId, 'panel-templates') + this.inventoryQuery(target)
    );
    return response.templates;
  }

  async addPanelFromTemplate(
    projectId: string,
    id: string,
    target?: ToolInventoryTarget
  ): Promise<ProjectPanel> {
    return this.request<ProjectPanel>(
      this.url('projects', projectId, 'panel-templates') + this.inventoryQuery(target),
      { method: 'POST', body: JSON.stringify({ id }) }
    );
  }

  async updateProjectPanel(
    id: string,
    settings: { title?: string; icon?: string; position?: number }
  ): Promise<ProjectPanel> {
    return this.request<ProjectPanel>(this.url('project-panels', id), {
      method: 'PATCH',
      body: JSON.stringify(settings),
    });
  }

  async deleteProjectPanel(id: string): Promise<void> {
    await this.request(this.url('project-panels', id), { method: 'DELETE' });
  }

  async getProjectPanelVersions(id: string): Promise<ProjectPanelVersion[]> {
    const response = await this.request<{ versions: ProjectPanelVersion[] }>(
      this.url('project-panels', id, 'versions')
    );
    return response.versions;
  }

  async restoreProjectPanel(id: string, version: number): Promise<ProjectPanel> {
    return this.request<ProjectPanel>(this.url('project-panels', id, 'restore'), {
      method: 'POST',
      body: JSON.stringify({ version }),
    });
  }

  /** Lets a panel reach exactly these hosts. */
  async approvePanelSites(id: string, sites: string[]): Promise<ProjectPanel> {
    return this.request<ProjectPanel>(this.url('project-panels', id, 'sites'), {
      method: 'PUT',
      body: JSON.stringify({ sites }),
    });
  }

  async reportPanelError(id: string, version: number, message: string): Promise<void> {
    await this.request(this.url('project-panels', id, 'errors'), {
      method: 'POST',
      body: JSON.stringify({ version, message }),
    });
  }

  /** Panels use these routes, which take the project from the panel. */
  async getPanelItems(id: string, collection: string): Promise<ProjectItem[]> {
    const response = await this.request<{ items: ProjectItem[] }>(
      `${this.url('project-panels', id, 'items')}?${new URLSearchParams({ collection })}`
    );
    return response.items;
  }

  async applyPanelItem(id: string, collection: string, item: ProjectItemChange): Promise<number> {
    const response = await this.request<{ items: { version: number }[] }>(
      this.url('project-panels', id, 'items', 'apply'),
      { method: 'POST', body: JSON.stringify({ collection, items: [item] }) }
    );
    return response.items[0].version;
  }

  async deletePanelItem(
    id: string,
    { collection, ...item }: { collection: string; id: string; version: number }
  ): Promise<void> {
    await this.request(this.url('project-panels', id, 'items', 'delete'), {
      method: 'POST',
      body: JSON.stringify({ collection, items: [item] }),
    });
  }

  /**
   * Reports changes to a project until aborted. onChange is also called without
   * a notice each time watching starts, because changes may have been missed.
   */
  async watchProject(id: string, options: ProjectWatchOptions): Promise<void> {
    const socket = await this.eventSocket();
    return socket.watchProject(id, options);
  }

  /** Moves a conversation, and those started below it, to a project or out of one. */
  async setConversationProject(conversationId: string, projectId: string | null): Promise<void> {
    await this.request(
      this.url('conversations', conversationId, 'project'),
      projectId ? { method: 'PUT', body: JSON.stringify({ projectId }) } : { method: 'DELETE' }
    );
  }

  async discardDraftWorkspace(target: { runnerId: string; conversationId: string }): Promise<void> {
    const params = new URLSearchParams(target);
    return this.request<void>(`/api/workspace/draft?${params}`, {
      method: 'DELETE',
      keepalive: true,
    });
  }

  async heartbeatDraftWorkspace(target: {
    runnerId: string;
    conversationId: string;
  }): Promise<void> {
    const params = new URLSearchParams(target);
    return this.request<void>(`/api/workspace/draft/heartbeat?${params}`, { method: 'POST' });
  }

  async getTranscriptionCapabilities(signal?: AbortSignal): Promise<TranscriptionCapabilities> {
    return this.request('/api/transcription', { signal });
  }

  async transcribeAudio(
    file: File,
    signal?: AbortSignal,
    language?: string
  ): Promise<TranscriptionResult> {
    const body = new FormData();
    body.append('file', file, file.name);
    if (language) body.append('language', language);
    return this.request('/api/transcription', { method: 'POST', body, signal });
  }

  async getSlashCommands(
    cwd?: string,
    target?: RunnerDiscoveryTarget
  ): Promise<SlashCommandsResponse> {
    const params = new URLSearchParams();
    if (cwd) {
      params.append('cwd', cwd);
    }
    for (const [key, value] of Object.entries(target || {})) {
      if (key === 'profile' && (!value?.trim() || target?.conversationId)) continue;
      if (value !== undefined) params.append(key, value);
    }
    const suffix = params.toString();
    return this.request<SlashCommandsResponse>(
      `/api/chat/slash-commands${suffix ? `?${suffix}` : ''}`
    );
  }

  private inventoryQuery(target: ToolInventoryTarget = {}): string {
    const params = new URLSearchParams();
    for (const [key, value] of Object.entries(target)) {
      if (key === 'profile' && (!value?.trim() || target.conversationId)) continue;
      if (key === 'cwd' && (!value || target.conversationId)) continue;
      if (value !== undefined) params.append(key, value);
    }
    const query = params.toString();
    return query ? `?${query}` : '';
  }

  async getToolInventory(target: ToolInventoryTarget): Promise<ToolInventory> {
    return this.request<ToolInventory>(`/api/chat/tool-inventory${this.inventoryQuery(target)}`);
  }

  async getCWDHints(query: string, target?: RunnerDiscoveryTarget): Promise<CWDHintsResponse> {
    const params = new URLSearchParams();
    if (query) {
      params.append('q', query);
    }
    for (const [key, value] of Object.entries(target || {})) {
      if (key === 'profile' && (!value?.trim() || target?.conversationId)) continue;
      if (value !== undefined) params.append(key, value);
    }
    const suffix = params.toString();
    return this.request<CWDHintsResponse>(`/api/chat/cwd-suggestions${suffix ? `?${suffix}` : ''}`);
  }

  async getGitDiff(target: WorkspaceTarget = { kind: 'local' }): Promise<GitDiffResponse> {
    const params = new URLSearchParams();
    if (target.kind === 'local') {
      if (target.cwd) {
        params.append('cwd', target.cwd);
      }
    } else {
      params.append('runnerId', target.runnerId);
      if (target.conversationId) {
        params.append('conversationId', target.conversationId);
      } else if (target.cwd) {
        params.append('cwd', target.cwd);
      }
    }

    const suffix = params.toString();
    return this.request<GitDiffResponse>(`/api/git/diff${suffix ? `?${suffix}` : ''}`);
  }

  createTerminalWebSocket(options: {
    target: WorkspaceTarget;
    terminalId?: string;
    rows?: number;
    cols?: number;
  }): WebSocket {
    const params = new URLSearchParams();
    if (options.target.kind === 'runner') {
      if (!options.target.runnerId.trim() || !options.target.conversationId?.trim()) {
        throw new Error('A runner and conversation are required to open a terminal');
      }
      params.append('runnerId', options.target.runnerId);
      params.append('conversationId', options.target.conversationId);
    }
    if (options.target.cwd) {
      params.append('cwd', options.target.cwd);
    }
    if (options.rows) {
      params.append('rows', String(options.rows));
    }
    if (options.cols) {
      params.append('cols', String(options.cols));
    }
    if (options.terminalId) {
      params.append('terminalId', options.terminalId);
    }

    const protocol = window.location.protocol === 'https:' ? 'wss:' : 'ws:';
    const suffix = params.toString();
    return new WebSocket(
      `${protocol}//${window.location.host}/api/terminal/ws${suffix ? `?${suffix}` : ''}`
    );
  }

  async closeTerminal(
    target: WorkspaceTarget,
    terminalId: string,
    sessionId?: string
  ): Promise<void> {
    if (target.kind !== 'runner' || !target.runnerId.trim() || !target.conversationId?.trim()) {
      throw new Error('A runner and conversation are required to close a terminal');
    }
    const params = new URLSearchParams({
      runnerId: target.runnerId,
      conversationId: target.conversationId,
      terminalId,
    });
    if (target.cwd) params.set('cwd', target.cwd);
    if (sessionId) params.set('sessionId', sessionId);
    await this.request<void>(`/api/terminal?${params}`, { method: 'DELETE' });
  }

  async openBrowserSession(target: BrowserTarget, signal?: AbortSignal): Promise<BrowserSession> {
    if (!target.runnerId || !target.conversationId) {
      throw new Error('A runner and conversation are required to open a browser');
    }
    const params = new URLSearchParams({
      runnerId: target.runnerId,
      conversationId: target.conversationId,
    });
    if (target.cwd) {
      params.append('cwd', target.cwd);
    }
    return this.request<BrowserSession>(`/api/browser/session?${params}`, {
      method: 'POST',
      signal,
    });
  }

  createBrowserWebSocket(id: string): WebSocket {
    const protocol = window.location.protocol === 'https:' ? 'wss:' : 'ws:';
    return new WebSocket(
      `${protocol}//${window.location.host}/api/browser/${encodeURIComponent(id)}/ws`
    );
  }

  browserDevToolsURL(id: string): string {
    const path = `/api/browser/${encodeURIComponent(id)}`;
    const params = new URLSearchParams({
      [window.location.protocol === 'https:' ? 'wss' : 'ws']: `${window.location.host}${path}/ws`,
    });
    return `${path}/devtools/inspector.html?${params}`;
  }

  async stopBrowserSession(id: string): Promise<void> {
    await this.request(`/api/browser/${encodeURIComponent(id)}`, { method: 'DELETE' });
  }

  async getRealtimeCapabilities(signal?: AbortSignal): Promise<RealtimeCapabilities> {
    return this.request('/api/realtime', { signal });
  }

  async startRealtime(
    offer: string,
    chat: ChatRequest,
    options: { signal?: AbortSignal; voice?: string } = {}
  ): Promise<RealtimeSession> {
    return this.request('/api/realtime', {
      method: 'POST',
      headers: { 'X-Kodelet-Client-ID': this.clientId },
      body: JSON.stringify({ offer, chat, voice: options.voice }),
      signal: options.signal,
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
}

export const apiService = new ApiService();
export default apiService;
