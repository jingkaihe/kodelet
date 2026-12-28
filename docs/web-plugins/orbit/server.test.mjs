import assert from 'node:assert/strict';
import { spawnSync } from 'node:child_process';
import { mkdtempSync, rmSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { join } from 'node:path';
import test from 'node:test';
import { fileURLToPath } from 'node:url';
import faces from './portraits.json' with { type: 'json' };

test('Orbit keeps bookmarks and templates per user across restarts and rejects stale edits', (t) => {
  const dir = mkdtempSync(join(tmpdir(), 'orbit-test-'));
  t.after(() => rmSync(dir, { recursive: true, force: true }));
  function run(...calls) {
    const input = calls
      .map(([userId, change], i) =>
        JSON.stringify({
          jsonrpc: '2.0',
          id: String(i),
          method: change ? 'shelf.update' : 'shelf.get',
          params: { input: change ?? {}, context: { userId, plugin: 'orbit', roles: ['user'] } },
        })
      )
      .join('\n');
    const child = spawnSync(
      process.execPath,
      [fileURLToPath(new URL('dist/server.mjs', import.meta.url))],
      {
        env: { ...process.env, KODELET_PLUGIN_DATA_DIR: dir, KODELET_PLUGIN_NAME: 'orbit' },
        input: `${input}\n`,
        encoding: 'utf8',
        timeout: 10000,
      }
    );
    assert.equal(child.status, 0, child.stderr);
    const responses = child.stdout
      .trim()
      .split('\n')
      .map((line) => JSON.parse(line));
    assert.deepEqual(
      responses.map(({ id }) => id),
      calls.map((_, i) => String(i))
    );
    return responses;
  }

  const bots = [{ name: 'Nova', face: 'astro', role: 'Tutor', instructions: 'Ask one question.' }];
  const clips = [{ id: 'chat', text: 'A saved reply.' }];
  const [create, save, stale, duplicate, impersonate] = run(
    ['alice', { version: 0, bots }],
    ['alice', { version: 1, clips }],
    ['alice', { version: 1, bots: [] }],
    ['alice', { version: 2, bots: [...bots, ...bots] }],
    ['bob', { version: 2, userId: 'alice', clips: [] }]
  );
  assert.deepEqual(create.result, { version: 1, bots, clips: [] });
  assert.deepEqual(save.result, { version: 2, bots, clips });
  assert.equal(stale.error.code, -32009);
  assert.equal(duplicate.error.code, -32602);
  assert.equal(impersonate.error.code, -32602);
  const [alice, bob, removed] = run(['alice'], ['bob'], ['alice', { version: 2, bots: [] }]);
  assert.deepEqual(alice.result, save.result);
  assert.deepEqual(bob.result, { version: 0, bots: [], clips: [] });
  assert.deepEqual(removed.result, { version: 3, bots: [], clips });

  const collection = Object.keys(faces).map((face) => ({ ...bots[0], face, name: faces[face] }));
  assert.equal(collection.length, 16);
  const [saved, invalid] = run(
    ['bob', { version: 0, bots: collection }],
    ['bob', { version: 1, bots: [{ ...bots[0], face: 'unknown' }] }]
  );
  assert.deepEqual(saved.result.bots, collection);
  assert.equal(invalid.error.code, -32602);
  assert.deepEqual(run(['bob'])[0].result.bots, collection);
});
