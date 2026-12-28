import assert from 'node:assert/strict';
import test, { type TestContext } from 'node:test';
import { setImmediate as tick } from 'node:timers/promises';

import type { ExtensionEntrypoint } from '../portable.js';
import { attachExtensions } from './relay.js';

const options = { clientId: 'page_1', conversationId: 'conversation', runnerId: 'runner' };
const route = { attachmentId: 'attachment', runId: 'run', extensionId: 'inline-1' };
const protocol = 'kodelet.session.extensions.v1.jsonrpc';
const frameMethod = 'session.extension.frame';
const initialize = {
  jsonrpc: '2.0', id: 1, method: 'extension.initialize',
  params: { protocolVersion: '2026-05-30', extension: { id: 'session:inline-1', runnerId: 'runner' } },
};
const execute = (id: number) => ({
  jsonrpc: '2.0', id, method: 'extension.tool.execute',
  params: { name: 'count', input: {}, context: { conversationId: options.conversationId } },
});

// Only the wire is simulated: registrations, dispatch, cancellation and cleanup
// all run through the actual browser host and runtime.
class Socket {
  static readonly OPEN = 1;
  static readonly CLOSED = 3;
  static current: Socket;
  readyState = 0;
  onopen?: () => void;
  onmessage?: (event: { data: string }) => void;
  onclose?: () => void;
  onerror?: () => void;
  readonly sent: string[] = [];
  private nextId = 0;

  constructor(readonly url: string, public protocol: string) {
    Socket.current = this;
  }

  open() {
    this.readyState = Socket.OPEN;
    this.onopen?.();
  }

  close() {
    this.readyState = Socket.CLOSED;
    this.onclose?.();
  }

  send(text: string) {
    this.sent.push(text);
  }

  take() {
    const text = this.sent.shift();
    assert.ok(text, 'expected an outgoing WebSocket message');
    return JSON.parse(text);
  }

  receive(rpc: object) {
    this.onmessage?.({ data: JSON.stringify({ jsonrpc: '2.0', ...rpc }) });
  }

  frame(params: object, errorCode?: number) {
    const id = 'session-server:' + ++this.nextId;
    this.receive({ id, method: frameMethod, params: { ...route, ...params } });
    const ack = this.take();
    assert.equal(ack.id, id);
    if (errorCode) assert.equal(ack.error.code, errorCode);
    else assert.deepEqual(ack, { jsonrpc: '2.0', id, result: {} });
  }

  async reply(message: { id: number; [key: string]: unknown }, channel: Partial<typeof route> = {}) {
    this.frame({ ...channel, message });
    await tick();
    const delivery = this.take();
    assert.equal(delivery.jsonrpc, '2.0');
    assert.equal(delivery.method, frameMethod);
    assert.equal(typeof delivery.id, 'string');
    const { message: response, ...target } = delivery.params;
    assert.deepEqual(target, { ...route, ...channel });
    assert.equal(response.jsonrpc, '2.0');
    assert.equal(response.id, message.id);
    this.receive({ id: delivery.id, result: {} });
    return response;
  }
}

function browser(t: TestContext, origin = 'https://app.example:8443') {
  for (const [name, value] of Object.entries({ window: { location: new URL(origin) }, WebSocket: Socket })) {
    const original = Object.getOwnPropertyDescriptor(globalThis, name);
    Object.defineProperty(globalThis, name, { configurable: true, value });
    t.after(() => {
      if (original) Object.defineProperty(globalThis, name, original);
      else Reflect.deleteProperty(globalThis, name);
    });
  }
  t.after(() => Socket.current?.close());
}

async function attach(extensions: ExtensionEntrypoint[], signal?: AbortSignal) {
  const attached = attachExtensions({ ...options, extensions, signal });
  const socket = Socket.current;
  assert.equal(socket.protocol, protocol);
  socket.open();
  const request = socket.take();
  const extensionIds = extensions.map((_, i) => 'inline-' + (i + 1));
  assert.equal(typeof request.id, 'string');
  assert.deepEqual(request, {
    jsonrpc: '2.0', id: request.id, method: 'session.extensions.attach',
    params: { conversationId: options.conversationId, runnerId: options.runnerId, extensionIds },
  });
  socket.receive({ id: request.id, result: { id: route.attachmentId, extensionIds } });
  return { socket, relay: await attached };
}

test('same-origin relay ACKs first and dispatches only local callbacks per run and extension', async t => {
  browser(t);
  let registrations = 0, ended = 0;
  const extension: ExtensionEntrypoint = api => {
    assert.equal(Socket.current.sent.length, 1, 'initialize must already be ACKed');
    registrations++;
    let count = 0;
    api.on('agent.init', () => ({ systemPrompt: { replace: 'Local prompt' } }));
    api.on('session.end', () => { ended++; });
    api.registerTool({
      name: 'count', description: 'Local counter', inputSchema: {},
      execute: (_, ctx) => ctx.runnerId + ':' + ctx.conversationId + ':' + ++count,
    });
  };
  const callbacks = [extension, extension];
  const { socket, relay } = await attach(callbacks);
  callbacks.length = 0;
  assert.equal(socket.url, 'wss://app.example:8443/api/session/extensions?clientId=page_1');
  assert.equal(relay.id, route.attachmentId);
  assert.equal(relay.closed, false);
  assert.equal(registrations, 0);
  const init = await socket.reply(initialize);
  assert.equal(init.result.name, 'session:inline-1');
  assert.equal(init.result.tools[0].name, 'count');
  assert.deepEqual((await socket.reply(execute(2))).result, { content: 'runner:conversation:1' });
  assert.deepEqual((await socket.reply(execute(3))).result, { content: 'runner:conversation:2' });
  const event = await socket.reply({
    jsonrpc: '2.0', id: 4, method: 'extension.event.handle',
    params: { id: 'init', event: 'agent.init', payload: { systemPrompt: 'base' } },
  });
  assert.deepEqual(event.result, { systemPrompt: { replace: 'Local prompt' } });
  const second = { extensionId: 'inline-2' };
  await socket.reply({ ...initialize, params: { extension: { id: 'session:inline-2', runnerId: 'runner' } } }, second);
  assert.equal((await socket.reply(execute(2), second)).result.content, 'runner:conversation:1');
  socket.frame({ close: true });
  socket.frame({ message: initialize }, -32602);
  const next = { runId: 'next' };
  await socket.reply(initialize, next);
  assert.equal((await socket.reply(execute(2), next)).result.content, 'runner:conversation:1');
  assert.equal(registrations, 3);
  const finishClose = socket.close.bind(socket);
  socket.close = () => { socket.readyState = 2; };
  const closing = relay.close();
  assert.equal(relay.close(), closing);
  assert.equal(relay.closed, true);
  assert.equal(socket.readyState, 2);
  socket.close = finishClose;
  socket.close();
  await closing;
  assert.equal(ended, 3);
  assert.equal(socket.readyState, Socket.CLOSED);
});

test('rejects unowned or malformed frames and never replays a failed entrypoint', async t => {
  browser(t, 'http://localhost:8080');
  let registrations = 0;
  const { socket, relay } = await attach([() => { registrations++; throw new Error('registration failed'); }]);
  assert.equal(socket.url, 'ws://localhost:8080/api/session/extensions?clientId=page_1');
  for (const frame of [
    { attachmentId: 'other' }, { runId: '' }, { extensionId: 'https://other.example/code.js' },
    { message: execute(1) }, { message: { ...initialize, params: {} } }, { close: true },
    { message: { ...initialize, result: {} } }, { message: { ...initialize, id: Number.MAX_SAFE_INTEGER + 1 } },
  ]) socket.frame({ message: initialize, ...frame }, -32602);
  assert.equal(registrations, 0);
  assert.deepEqual((await socket.reply(initialize)).error, { code: -32000, message: 'registration failed' });
  socket.frame({ message: initialize }, -32602);
  assert.equal(registrations, 1);
  await relay.close();
});

test('concurrent calls, errors, cancellation and disconnect do not leak late results', async t => {
  browser(t);
  const signals: AbortSignal[] = [];
  let release!: () => void;
  const gate = new Promise<void>(resolve => { release = resolve; });
  const { socket, relay } = await attach([api => api.registerTool({
    name: 'count', description: 'Concurrent tool', inputSchema: {},
    async execute(_, ctx) {
      signals.push(ctx.signal);
      if (signals.length === 2) throw new Error('callback failed');
      await gate;
      return 'late';
    },
  })]);
  await socket.reply(initialize);
  socket.frame({ message: initialize }, -32602);
  socket.frame({ message: execute(2) });
  assert.equal((await socket.reply(execute(3))).error.message, 'callback failed');
  assert.equal(signals[0].aborted, false);
  socket.frame({ message: { jsonrpc: '2.0', method: '$/cancelRequest', params: { id: 2 } } });
  socket.frame({ message: execute(4) });
  await tick();
  assert.equal(signals[0].aborted, true);
  assert.equal(signals[2].aborted, false);
  socket.close();
  assert.equal(relay.closed, true);
  await relay.close();
  assert.equal(signals[2].aborted, true);
  release();
  await tick();
  assert.deepEqual(socket.sent, []);
});

test('abort detaches even while an async entrypoint is still registering', { timeout: 2000 }, async t => {
  browser(t);
  const controller = new AbortController();
  let release!: () => void, ended = 0;
  const gate = new Promise<void>(resolve => { release = resolve; });
  const { socket, relay } = await attach([async api => {
    await gate;
    api.on('session.end', () => { ended++; });
  }], controller.signal);
  socket.frame({ message: initialize });
  controller.abort();
  assert.equal(relay.closed, true);
  await relay.close();
  release();
  await tick();
  assert.equal(ended, 1);
  assert.deepEqual(socket.sent, []);
});

test('delivery errors are terminal and never replay an invocation', async t => {
  browser(t);
  const { socket, relay } = await attach([() => {}]);
  socket.frame({ message: initialize });
  await tick();
  socket.receive({ id: socket.take().id, error: { code: -32000, message: 'runner disconnected' } });
  assert.equal(relay.closed, true);
  await relay.close();
  assert.deepEqual(socket.sent, []);
});

test('denied or interrupted handshakes close the socket and reject the attachment', async t => {
  browser(t);
  const args = { ...options, extensions: [() => {}] };
  const denied = attachExtensions(args);
  Socket.current.open();
  Socket.current.receive({ id: Socket.current.take().id, error: { code: -32000, message: 'runner offline' } });
  await assert.rejects(denied, /runner offline/);
  assert.equal(Socket.current.readyState, Socket.CLOSED);
  const broken = attachExtensions(args);
  Socket.current.onerror?.();
  await assert.rejects(broken, /WebSocket failed/);
  assert.equal(Socket.current.readyState, Socket.CLOSED);
  const malformed = attachExtensions(args);
  Socket.current.open();
  Socket.current.onmessage?.({ data: 'not JSON' });
  await assert.rejects(malformed, SyntaxError);
  assert.equal(Socket.current.readyState, Socket.CLOSED);
});

test('requires a browser window, HTTP(S), a negotiated subprotocol and a matching descriptor', async t => {
  const args = { ...options, extensions: [() => {}] };
  await assert.rejects(attachExtensions(args), /browser window/);
  browser(t, 'file:///tmp/test');
  await assert.rejects(attachExtensions(args), /browser window/);
  window.location.href = 'https://app.example';
  await assert.rejects(attachExtensions({ ...args, clientId: 'page&token=foo' }), /client/);
  const wrongProtocol = attachExtensions(args);
  Socket.current.protocol = '';
  Socket.current.open();
  await assert.rejects(wrongProtocol, /protocol/);
  assert.deepEqual(Socket.current.sent, []);
  const mismatch = attachExtensions(args);
  Socket.current.open();
  Socket.current.receive({ id: Socket.current.take().id, result: { id: 'attachment', extensionIds: ['wrong'] } });
  await assert.rejects(mismatch, /attachment/);
  assert.equal(Socket.current.readyState, Socket.CLOSED);
  const controller = new AbortController();
  const pending = attachExtensions({ ...args, signal: controller.signal });
  controller.abort();
  await assert.rejects(pending, { name: 'AbortError' });
  assert.equal(Socket.current.readyState, Socket.CLOSED);
});
