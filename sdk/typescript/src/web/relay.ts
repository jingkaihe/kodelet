import { createExtensionHost, ExtensionRuntime, type ExtensionEntrypoint, type ExtensionRPCMessage } from '../portable.js';

const protocol = 'kodelet.session.extensions.v1.jsonrpc';
const attachId = 'web:attach';
const frameMethod = 'session.extension.frame';

interface Attachment {
  id: string;
  close(): Promise<void>;
  readonly closed: boolean;
}

interface Route {
  attachmentId: string;
  runId: string;
  extensionId: string;
}

interface Channel {
  ready?: Promise<ExtensionRuntime>;
  runtime?: ExtensionRuntime;
  closing?: Promise<void>;
}

function record(value: unknown): value is Record<string, unknown> {
  return typeof value === 'object' && value !== null && !Array.isArray(value);
}

function identity(value: unknown): value is string {
  return typeof value === 'string' && value !== '' && value.trim() === value && !/[\0\r\n\t]/.test(value);
}

function rpcMessage(value: unknown): value is ExtensionRPCMessage {
  if (!record(value) || value.jsonrpc !== '2.0') return false;
  if (value.id != null && !identity(value.id) && !Number.isSafeInteger(value.id)) return false;
  if (value.method !== undefined) return identity(value.method) && !('error' in value || 'result' in value);
  if (value.id == null || ('result' in value) === ('error' in value)) return false;
  return !('error' in value) || (record(value.error) && Number.isInteger(value.error.code) && typeof value.error.message === 'string');
}

function asError(error: unknown): Error {
  return error instanceof Error ? error : new Error(String(error));
}

function closeChannel(channel: Channel, error?: Error): Promise<void> {
  // Keep a tombstone, not a reference to the host for every past run. Don't
  // block detachment on a user entrypoint that may never finish registering.
  const runtime = channel.runtime;
  channel.closing ??= Promise.resolve().then(() => runtime?.close(error));
  channel.ready = undefined;
  channel.runtime = undefined;
  return channel.closing;
}

/** The runner supplies only data. Only the outer logical ID selects local code. */
class Channels {
  private readonly channels = new Map<string, Channel>();

  constructor(
    private readonly extensions: Map<string, ExtensionEntrypoint>,
    private readonly send: (route: Route, message: ExtensionRPCMessage) => Promise<void>,
  ) {}

  async close(error: Error): Promise<void> {
    this.extensions.clear();
    await Promise.all(Array.from(this.channels.values(), channel => closeChannel(channel, error)));
    this.channels.clear();
  }

  // ACK delivery before invoking user code. The runner waits for that ACK
  // before forwarding more messages, including cancellation.
  accept(attachmentId: string, frame: unknown): () => Promise<void> {
    if (!record(frame) || frame.attachmentId !== attachmentId || !identity(frame.runId) ||
        !identity(frame.extensionId) || (frame.close !== undefined && typeof frame.close !== 'boolean')) {
      throw new Error('Invalid session extension frame');
    }
    const { runId, extensionId, message } = frame;
    const entrypoint = this.extensions.get(extensionId);
    if (!entrypoint) throw new Error('Unknown session extension');
    const key = JSON.stringify([runId, extensionId]);
    const existing = this.channels.get(key);
    if (frame.close) {
      if (!existing || message !== undefined) throw new Error('Invalid session extension close');
      return () => closeChannel(existing);
    }
    if (!rpcMessage(message)) throw new Error('Invalid extension RPC message');
    const initialize = 'method' in message && message.method === 'extension.initialize';
    if (existing?.closing || (existing && initialize)) throw new Error('Cannot reopen a session extension channel');
    if (!existing && (!initialize || message.id == null || !record(message.params) ||
        !record(message.params.extension) || !identity(message.params.extension.id))) {
      throw new Error('A session extension channel must start with extension.initialize');
    }

    const route = { attachmentId, runId, extensionId };
    const channel: Channel = existing ?? {};
    if (!existing) this.channels.set(key, channel);
    return async () => {
      if (channel.closing) return;
      channel.ready ??= createExtensionHost(entrypoint).then(host => {
        const runtime = new ExtensionRuntime(host, {
          send: async reply => {
            if (channel.closing) throw new Error('Session extension channel is closed');
            await this.send(route, reply);
          },
        });
        if (channel.closing) void runtime.close();
        else channel.runtime = runtime;
        return runtime;
      });
      try {
        const runtime = await channel.ready;
        if (!channel.closing) runtime.receive(message);
      } catch (error) {
        if (channel.closing) return;
        const failure = asError(error);
        void closeChannel(channel, failure);
        if (message.id != null) {
          await this.send(route, { jsonrpc: '2.0', id: message.id, error: { code: -32000, message: failure.message } });
        }
      }
    };
  }
}

// Wait for the close handshake before an immediate resume can try to take
// ownership again, without hanging on a dead peer.
function detach(socket: WebSocket): Promise<void> {
  socket.onopen = socket.onmessage = socket.onerror = socket.onclose = null;
  if (socket.readyState === WebSocket.CLOSED) return Promise.resolve();
  return new Promise(resolve => {
    const done = () => {
      clearTimeout(timer);
      socket.onclose = null;
      resolve();
    };
    const timer = setTimeout(done, 1000);
    socket.onclose = done;
    socket.close();
  });
}

/** One authenticated, non-reconnecting relay per conversation attachment. */
export async function attachExtensions(options: {
  clientId: string;
  conversationId: string;
  runnerId: string;
  extensions: ExtensionEntrypoint[];
  signal?: AbortSignal;
}): Promise<Attachment> {
  const { clientId, conversationId, runnerId, signal } = options;
  signal?.throwIfAborted();
  if (typeof window === 'undefined' || window.origin === 'null' || typeof WebSocket !== 'function' ||
      !['https:', 'http:'].includes(window.location.protocol)) {
    throw new Error('Session extensions require a same-origin browser window');
  }
  if (!identity(clientId) || !/^[a-zA-Z0-9_-]{1,128}$/.test(clientId) ||
      !identity(conversationId) || !identity(runnerId) || !options.extensions.length) {
    throw new Error('Session extensions require a client, conversation, runner and callbacks');
  }
  const extensions = new Map<string, ExtensionEntrypoint>();
  for (const entrypoint of options.extensions) {
    if (typeof entrypoint !== 'function') throw new Error('Expected a session extension callback');
    extensions.set('inline-' + (extensions.size + 1), entrypoint);
  }
  const extensionIds = [...extensions.keys()];
  const url = new URL('/api/session/extensions', window.location.origin);
  url.protocol = window.location.protocol === 'https:' ? 'wss:' : 'ws:';
  url.searchParams.set('clientId', clientId);
  const socket = new WebSocket(url.href, protocol);

  return new Promise<Attachment>((resolve, reject) => {
    let attachmentId: string | undefined;
    let closing: Promise<void> | undefined;
    let nextId = 0;
    const pending = new Map<string, { resolve(): void; reject(error: Error): void }>();
    const channels = new Channels(extensions, sendFrame);
    const timeout = setTimeout(() => close(new Error('Session extension attachment timed out')), 15_000);
    const abort = () => close(asError(signal?.reason));

    function close(error = new Error('Session extension relay closed')): Promise<void> {
      if (closing) return closing;
      clearTimeout(timeout);
      signal?.removeEventListener('abort', abort);
      if (!attachmentId) reject(error);
      for (const delivery of pending.values()) delivery.reject(error);
      pending.clear();
      closing = Promise.all([detach(socket), channels.close(error)]).then(() => undefined);
      return closing;
    }

    function send(payload: object): void {
      if (closing || socket.readyState !== WebSocket.OPEN) throw new Error('Session extension relay is not open');
      socket.send(JSON.stringify({ jsonrpc: '2.0', ...payload }));
    }

    async function sendFrame(route: Route, message: ExtensionRPCMessage): Promise<void> {
      const id = 'web:' + ++nextId;
      const timer = setTimeout(() => close(new Error('Session extension delivery timed out')), 10_000);
      try {
        await new Promise<void>((resolve, reject) => {
          pending.set(id, { resolve, reject });
          send({ id, method: frameMethod, params: { ...route, message } });
        });
      } catch (error) {
        // An unconfirmed invocation may have side effects. Never retry it.
        void close(asError(error));
        throw error;
      } finally {
        clearTimeout(timer);
        pending.delete(id);
      }
    }

    signal?.addEventListener('abort', abort, { once: true });
    socket.onerror = () => close(new Error('Session extension WebSocket failed'));
    socket.onclose = () => close(new Error('Session extension WebSocket disconnected'));
    socket.onopen = () => {
      if (socket.protocol !== protocol) return close(new Error('Session extension protocol not negotiated'));
      try {
        send({ id: attachId, method: 'session.extensions.attach', params: { conversationId, runnerId, extensionIds } });
      } catch (error) {
        void close(asError(error));
      }
    };
    socket.onmessage = event => {
      try {
        const rpc: unknown = typeof event.data === 'string' && JSON.parse(event.data);
        if (!rpcMessage(rpc) || !identity(rpc.id)) throw new Error('Invalid session extension RPC envelope');
        if ('method' in rpc) {
          if (!attachmentId || rpc.method !== frameMethod) {
            send({ id: rpc.id, error: { code: -32601, message: 'Unsupported session extension method' } });
            return;
          }
          let dispatch: () => Promise<void>;
          try {
            dispatch = channels.accept(attachmentId, rpc.params);
          } catch (error) {
            send({ id: rpc.id, error: { code: -32602, message: asError(error).message } });
            return;
          }
          send({ id: rpc.id, result: {} });
          void dispatch().catch(error => close(asError(error)));
          return;
        }
        if (rpc.error) throw new Error(rpc.error.message);
        if (!record(rpc.result)) throw new Error('Invalid session extension RPC result');
        if (!attachmentId) {
          const { id, extensionIds: ids } = rpc.result;
          if (rpc.id !== attachId || !identity(id) || !Array.isArray(ids) || ids.length !== extensionIds.length ||
              !extensionIds.every((extensionId, index) => ids[index] === extensionId)) {
            throw new Error('Invalid session extension attachment');
          }
          clearTimeout(timeout);
          attachmentId = id;
          resolve({ id, close: () => close(), get closed() { return !!closing; } });
        } else {
          pending.get(rpc.id)?.resolve();
        }
      } catch (error) {
        void close(asError(error));
      }
    };
  });
}
