import assert from 'node:assert/strict';
import test from 'node:test';
import { DaemonAPI } from '../web.js';

test('plugin calls pin the installed digest and send the CSRF token, not caller identity', async (t) => {
  class Authenticated extends DaemonAPI {
    protected getCSRFCookie() { return 'csrf'; }
  }
  const descriptor = { name: 'notebook', apiVersion: 1, digest: 'a'.repeat(64), service: true };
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
