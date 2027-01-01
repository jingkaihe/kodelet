import assert from 'node:assert/strict';
import test from 'node:test';
import { DaemonAPI, type PluginRunnerTarget } from '../web.js';

const descriptor = { name: 'files', digest: 'a'.repeat(64), apiVersion: 1, runnerRpc: true };
const saved: PluginRunnerTarget = { kind: 'saved', conversationId: 'chat', runnerId: 'r1', generation: 3 };

test('runner calls snapshot the installation and target, including draft settings', async (t) => {
  class SignedIn extends DaemonAPI {
    protected getCSRFCookie() { return 'csrf'; }
  }
  const api = new SignedIn();
  const lifetime = new AbortController();
  const draft: PluginRunnerTarget = {
    kind: 'draft', draftId: 'd1', runnerId: 'r2', generation: 1, cwd: '/work',
    profile: 'model', environmentProfile: 'env',
  };
  let expected: PluginRunnerTarget = saved;
  const request = t.mock.method(globalThis, 'fetch', async (url: string, init: RequestInit) => {
    assert.equal(url, `/api/web-plugins/files/${descriptor.digest}/runner-rpc`);
    assert.equal(new Headers(init.headers).get('X-CSRF-Token'), 'csrf');
    assert.equal(init.method, 'POST');
    assert.equal(init.signal, lifetime.signal);
    assert.deepEqual(JSON.parse(String(init.body)), {
      target: expected, method: 'files.list', input: { path: '.' },
    });
    return Response.json({ result: ['example'] });
  });
  for (expected of [saved, draft]) {
    const target = { ...expected };
    const plugin = { ...descriptor };
    const runner = api.pluginRunner(plugin, target, lifetime.signal);
    target.runnerId = 'other';
    plugin.digest = 'b'.repeat(64);
    assert.deepEqual(await runner.call('files.list', { path: '.' }), ['example']);
  }
  assert.throws(() => api.pluginRunner({ ...descriptor, runnerRpc: false }, saved, lifetime.signal));
  assert.throws(() => api.pluginRunner({ ...descriptor, digest: '..' }, saved, lifetime.signal));
  assert.equal(request.mock.callCount(), 2);
});

test('cancellation and expiry discard late replies, and an expired snapshot cannot send', async (t) => {
  const lifetime = new AbortController();
  const superseded = new AbortController();
  const runner = new DaemonAPI().pluginRunner(descriptor, saved, lifetime.signal);
  let abort = superseded;
  const request = t.mock.method(globalThis, 'fetch', async (_: string, init: RequestInit) => {
    abort.abort();
    assert.ok(init.signal?.aborted);
    return Response.json({ result: 'late' });
  });
  await assert.rejects(runner.call('read', {}, { signal: superseded.signal }), { code: 'cancelled' });
  abort = lifetime;
  await assert.rejects(runner.call('read', {}), { code: 'stale_target' });
  await assert.rejects(runner.call('read', {}), { code: 'stale_target' });
  assert.equal(request.mock.callCount(), 2);
});

test('runner errors preserve stable codes and never retry', async (t) => {
  const runner = new DaemonAPI().pluginRunner(descriptor, saved, new AbortController().signal);
  const request = t.mock.method(globalThis, 'fetch', async () =>
    Response.json({ error: 'Upgrade the companion', code: 'incompatible' }, { status: 409 }));
  await assert.rejects(runner.call('read', null), { code: 'incompatible', message: 'Upgrade the companion' });
  await assert.rejects(runner.call('read', 1n), { code: 'invalid_input' });
  assert.equal(request.mock.callCount(), 1);
});
