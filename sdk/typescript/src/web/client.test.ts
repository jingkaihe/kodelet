import assert from 'node:assert/strict';
import test from 'node:test';
import { build } from 'esbuild';
import {
  Client,
  DaemonAPI,
  defineExtension,
  type ChatRequest,
  type ChatStreamEvent,
} from '../web.js';

// Never import an ACP process, Node runtime, or filesystem API into a signed-in page.
test('the browser entry point bundles without Node polyfills', async () => {
  const bundle = await build({
    entryPoints: ['src/web.ts'],
    platform: 'browser',
    format: 'esm',
    bundle: true,
    write: false,
    metafile: true,
  });
  const inputs = Object.keys(bundle.metafile.inputs);
  assert.ok(inputs.includes('src/host-core.ts'));
  assert.ok(inputs.includes('src/web/chatEvents.ts'));
  assert.ok(!inputs.includes('src/agent.ts'));
  assert.deepEqual(Object.values(bundle.metafile.outputs)[0].imports, []);
});

test('a client sends only the question as input and carries settings only on creation', async (t) => {
  const api = new DaemonAPI();
  const sent: ChatRequest[] = [];
  const events: ChatStreamEvent[] = [];
  const socket = t.mock.method(api, 'setChatEventSocket');
  api.streamChat = async (request, { onEvent }) => {
    sent.push(JSON.parse(JSON.stringify(request)));
    onEvent({ kind: 'text-delta', delta: 'intermediate' });
    onEvent({ kind: 'result', result: 'answer' });
    onEvent({ kind: 'done' });
  };
  const client = new Client(api);
  const metadata = { name: 'Nova' };
  const session = await client.createSession({
    profile: 'balanced',
    runner: 'local',
    projectId: 'sky',
    instructions: 'Explain.',
    metadata,
    allowedTools: [],
    options: { maxTurns: 3 },
  });
  metadata.name = 'Changed';
  const response = await session.send('Why?', { onEvent: (event) => events.push(event) });
  assert.equal(response.content, 'answer');
  assert.deepEqual(
    events.map((e) => e.kind),
    ['text-delta', 'result', 'done']
  );
  assert.equal(sent[0].message, 'Why?');
  assert.deepEqual(sent[0].session, {
    instructions: 'Explain.',
    metadata: { name: 'Nova' },
    allowedTools: [],
  });
  assert.equal(sent[0].runnerId, 'local');
  assert.equal(sent[0].turnId, response.turnId);
  await session.runAndWait({ message: 'And then?' });
  assert.notEqual(sent[0].turnId, sent[1].turnId);
  assert.deepEqual(sent[1], {
    conversationId: session.id,
    turnId: sent[1].turnId,
    message: 'And then?',
    options: { maxTurns: 3 },
  });
  await client.close();
  assert.equal(socket.mock.callCount(), 0, 'must not close the host’s socket');
  await assert.rejects(session.send('late'), /closed/);
  await assert.rejects(client.createSession(), { name: 'AbortError' });
});

test('resume pins the saved runner, rejects creation overrides and recovers a missed result from its receipt', async () => {
  const api = new DaemonAPI();
  api.getConversation = async (id) => ({
    id,
    createdAt: '',
    updatedAt: '',
    messageCount: 2,
    runnerId: 'saved',
  });
  const client = new Client(api);
  for (const override of [{ instructions: 'replace' }, { noTools: false }, { projectId: 'other' }]) {
    await assert.rejects(client.createSession({ resume: 'chat', ...override }), /inherits/);
  }
  await assert.rejects(client.createSession({ resume: 'chat', runner: 'wrong' }), /Runner/);
  await assert.rejects(
    client.createSession({
      extensions: [defineExtension(() => {})],
      options: { noExtensions: true },
    }),
    /disabled/
  );
  api.streamChat = async (request, { onEvent }) => {
    assert.equal(request.session, undefined);
    assert.equal(request.runnerId, undefined);
    onEvent({ kind: 'done' });
  };
  api.getTurnReceipt = async (conversationId, turnId) => ({
    conversationId,
    turnId,
    result: 'persisted',
    status: 'succeeded',
  });
  const session = await client.createSession({ resume: 'chat' });
  assert.equal((await session.send('Continue')).content, 'persisted');
  api.streamChat = async (_, { onEvent }) => onEvent({ kind: 'error', error: 'failure' });
  await assert.rejects(session.send('fail'), /failure/);
  await client.close();
});

function untilAborted(signal?: AbortSignal) {
  assert.ok(signal);
  return new Promise<never>((_, reject) => {
    signal.addEventListener('abort', () => reject(signal.reason), { once: true });
  });
}

test('steer, abort and close target only this session’s running turn', async () => {
  const api = new DaemonAPI();
  const stopped: string[] = [];
  const started: string[] = [];
  const session = await new Client(api).createSession();
  api.streamChat = (req, { signal }) => {
    started.push(req.turnId!);
    return untilAborted(signal);
  };
  api.stopTurn = async (id, turnId) => {
    assert.equal(id, session.id);
    stopped.push(turnId);
    return { stopped: true, receipt: { conversationId: id, turnId, status: 'cancelled' } };
  };
  api.steerConversation = async (id, message) => {
    assert.equal(message, 'Adjust');
    return { success: true, conversation_id: id, queued: true };
  };
  await assert.rejects(session.steer('Adjust'), /active/);
  const ctrl = new AbortController();
  const running = session.send('Hello', { signal: ctrl.signal });
  assert.equal((await session.steer('Adjust')).conversation_id, session.id);
  await assert.rejects(session.send('Busy'), /already/);
  ctrl.abort();
  await assert.rejects(running, { name: 'AbortError' });
  const second = session.send('Again');
  await Promise.all([session.close(), assert.rejects(second, { name: 'AbortError' })]);
  assert.equal(started.length, 2);
  assert.deepEqual(stopped, started);
});

test('closing an owned client reports stop failures but still releases its socket', async (t) => {
  const client = new Client();
  const socket = t.mock.method(client.api, 'setChatEventSocket');
  const session = await client.createSession();
  client.api.streamChat = (_, { signal }) => untilAborted(signal);
  client.api.stopTurn = async () => {
    throw new Error('Stop failed');
  };
  const run = session.send('Hello');
  await Promise.all([assert.rejects(run, /Stop failed/), assert.rejects(client.close(), /Stop failed/)]);
  assert.equal(socket.mock.callCount(), 1);
  await assert.rejects(session.send('Again'), /closed/);
});
