import assert from 'node:assert/strict';
import { spawn } from 'node:child_process';
import { mkdtempSync, rmSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { join } from 'node:path';
import { createInterface } from 'node:readline';
import { test } from 'node:test';
import { fileURLToPath } from 'node:url';
import { keepProject } from './project.js';

/** The plugin's real service, and projects as the daemon keeps them. */
function start(t) {
  const dir = mkdtempSync(join(tmpdir(), 'jeeves-test-'));
  const server = fileURLToPath(new URL('dist/server.mjs', import.meta.url));
  const child = spawn(process.execPath, [server], {
    env: { ...process.env, KODELET_PLUGIN_DATA_DIR: dir, KODELET_PLUGIN_NAME: 'jeeves' },
    stdio: ['pipe', 'pipe', 'inherit'],
  });
  t.after(() => {
    child.kill();
    rmSync(dir, { recursive: true, force: true });
  });
  const waiting = [];
  createInterface(child.stdout).on('line', (line) => waiting.shift()(JSON.parse(line).result));
  const context = { userId: 'alice', plugin: 'jeeves', roles: ['user'] };
  const service = {
    call(method, input = {}) {
      const request = { jsonrpc: '2.0', id: 'call', method, params: { input, context } };
      child.stdin.write(JSON.stringify(request) + '\n');
      return new Promise((resolve) => waiting.push(resolve));
    },
  };
  const projects = new Map();
  let made = 0;
  const api = {
    async getProject(id) {
      if (!projects.has(id)) throw Object.assign(new Error('not found'), { status: 404 });
      return { id, name: projects.get(id) };
    },
    async createProject({ name }) {
      const id = 'project-' + ++made;
      projects.set(id, name);
      return { id };
    },
    updateProject: async (id, { name }) => projects.set(id, name),
    deleteProject: async (id) => projects.delete(id),
  };
  return { projects, ...keepProject(api, service) };
}

test('chats started at the same moment share one project, even after it is deleted', async (t) => {
  const { projects, findOrCreate } = start(t);
  for (let round = 0; round < 2; round += 1) {
    const [id, other] = await Promise.all([findOrCreate('Bess'), findOrCreate('Bess')]);
    assert.equal(other, id);
    assert.equal(await findOrCreate('Bess'), id);
    assert.deepEqual([...projects], [[id, 'Bess']]);
    projects.clear();
  }
});

test('the project follows the assistant’s name until the user renames it', async (t) => {
  const { projects, find, findOrCreate } = start(t);
  const id = await findOrCreate('Jeeves');
  await find('Bess');
  assert.equal(projects.get(id), 'Bess');
  projects.set(id, 'Household');
  assert.equal(await findOrCreate('Ada'), id);
  assert.equal(projects.get(id), 'Household');
});
