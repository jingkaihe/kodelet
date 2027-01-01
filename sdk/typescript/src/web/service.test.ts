import assert from 'node:assert/strict';
import test from 'node:test';
import { DaemonAPI, type PluginRunnerTarget } from '../web.js';

const descriptor = { name: 'notebook', apiVersion: 1, digest: 'a'.repeat(64), service: true };
const both = { ...descriptor, runnerRpc: true };
const saved: PluginRunnerTarget = { kind: 'saved', conversationId: 'chat', runnerId: 'r1', generation: 3 };

test('plugin calls pin the installed digest and send the CSRF token, not caller identity', async (t) => {
  class Authenticated extends DaemonAPI {
    protected getCSRFCookie() { return 'csrf'; }
  }
  const api = new Authenticated();
  const controller = new AbortController();
  const fetch = t.mock.method(globalThis, 'fetch', async (url: string, init: RequestInit) => {
    if (url === '/api/web-plugins') return Response.json({ plugins: [descriptor] });
    assert.equal(url, `/api/web-plugins/notebook/${descriptor.digest}/rpc`);
    assert.equal(init.method, 'POST');
    assert.equal(new Headers(init.headers).get('X-CSRF-Token'), 'csrf');
    const body = JSON.parse(String(init.body));
    if (body.method === 'notes.save') {
      assert.deepEqual(body, { method: 'notes.save', params: { title: 'Ideas' }, projectId: 'sky' });
      assert.equal(init.signal, controller.signal);
      return Response.json({ result: { version: 2 } });
    }
    assert.deepEqual(body, { method: 'notes.list', params: {} });
    return Response.json({ error: 'reload' }, { status: 404 });
  });
  const [plugin] = await api.getWebPlugins();
  const service = api.pluginService(plugin);
  plugin.digest = 'b'.repeat(64);
  const saved = await service.call<{ version: number }>('notes.save', { title: 'Ideas' }, {
    projectId: 'sky', signal: controller.signal,
  });
  assert.equal(saved.version, 2);
  await assert.rejects(service.call('notes.list'), { status: 404, message: 'reload' });
  assert.throws(() => api.pluginService({ ...descriptor, name: '..' }));
  assert.throws(() => api.pluginService({ ...descriptor, service: false }));
  assert.equal(fetch.mock.callCount(), 3);
});

test('only the workspace service adds the host target, never one from options or params', async (t) => {
  const api = new DaemonAPI();
  const lifetime = new AbortController();
  const plugin = { ...both };
  const selection = { ...saved };
  const ordinary = api.pluginService(plugin);
  const bound = api.pluginWorkspaceService(plugin, selection, lifetime.signal);
  plugin.digest = 'b'.repeat(64);
  selection.runnerId = 'other';
  const params = { target: selection };
  const options = { projectId: 'sky', target: selection, runnerId: 'other' };
  const bodies: unknown[] = [];
  t.mock.method(globalThis, 'fetch', async (url: string, init: RequestInit) => {
    assert.equal(url, `/api/web-plugins/notebook/${both.digest}/rpc`);
    assert.equal(init.method, 'POST');
    bodies.push(JSON.parse(String(init.body)));
    return Response.json({ result: 2 });
  });
  assert.equal(await ordinary.call('notes.list', params, options), 2);
  assert.equal(await bound.call<number>('notes.list', params, options), 2);
  const body = { method: 'notes.list', params, projectId: 'sky' };
  assert.deepEqual(bodies, [body, { ...body, target: saved }]);
  assert.throws(() => api.pluginWorkspaceService(descriptor, saved, lifetime.signal));
  assert.throws(() => api.pluginWorkspaceService({ ...both, service: false }, saved, lifetime.signal));
});

test('workspace service cancels on either signal and rejects stale calls and late replies', async (t) => {
  const lifetime = new AbortController();
  const caller = new AbortController();
  const service = new DaemonAPI().pluginWorkspaceService(both, saved, lifetime.signal);
  const request = t.mock.method(globalThis, 'fetch', async () => Response.json({ result: 'late' }));
  const cancelled = service.call('notes.list', {}, { signal: caller.signal });
  caller.abort();
  assert.ok(request.mock.calls[0].arguments[1]?.signal?.aborted);
  await assert.rejects(cancelled, { code: 'cancelled' });
  await assert.rejects(service.call('notes.list', {}, { signal: caller.signal }), { code: 'cancelled' });

  const pending = service.call('notes.list', {}, { signal: new AbortController().signal });
  lifetime.abort();
  assert.ok(request.mock.calls[1].arguments[1]?.signal?.aborted);
  await assert.rejects(pending, { code: 'stale_target' });
  await assert.rejects(service.call('notes.list'), { code: 'stale_target' });
  assert.equal(request.mock.callCount(), 2);
});

test('workspace service preserves service errors and rechecks expiry before sending', async (t) => {
  const lifetime = new AbortController();
  const service = new DaemonAPI().pluginWorkspaceService(both, saved, lifetime.signal);
  const request = t.mock.method(globalThis, 'fetch', async () =>
    Response.json({ error: 'reload' }, { status: 404 }));
  await assert.rejects(service.call('notes.list'), { status: 404, message: 'reload' });
  const params = { toJSON: () => lifetime.abort() };
  await assert.rejects(service.call('notes.list', params), { code: 'stale_target' });
  assert.equal(request.mock.callCount(), 1);
});
