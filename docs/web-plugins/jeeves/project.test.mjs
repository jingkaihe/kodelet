import assert from 'node:assert/strict';
import { spawn } from 'node:child_process';
import { mkdtempSync, rmSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { join } from 'node:path';
import { createInterface } from 'node:readline';
import { test } from 'node:test';
import { fileURLToPath } from 'node:url';
import { keepProject } from './project.js';

const missing = () => Object.assign(new Error('project not found'), { status: 404 });

/** Projects as the daemon keeps them, and the plugin's real service. */
function startServer(t) {
  const projects = new Map();
  let made = 0;
  const api = {
    async getProject(id) {
      if (!projects.has(id)) throw missing();
      return { id, name: projects.get(id) };
    },
    async createProject({ name }) {
      const id = 'project-' + ++made;
      projects.set(id, name);
      return { id, name };
    },
    async updateProject(id, { name }) {
      if (!projects.has(id)) throw missing();
      projects.set(id, name);
    },
    async deleteProject(id) {
      if (!projects.delete(id)) throw missing();
    },
  };

  const dir = mkdtempSync(join(tmpdir(), 'jeeves-test-'));
  const server = fileURLToPath(new URL('dist/server.mjs', import.meta.url));
  const child = spawn(process.execPath, [server], {
    env: { ...process.env, KODELET_PLUGIN_DATA_DIR: dir, KODELET_PLUGIN_NAME: 'jeeves' },
    stdio: ['pipe', 'pipe', 'inherit'],
  });
  t.after(async () => {
    child.stdin.end();
    await new Promise((resolve) => child.once('exit', resolve));
    rmSync(dir, { recursive: true, force: true });
  });
  const waiting = new Map();
  createInterface({ input: child.stdout }).on('line', (line) => {
    const { id, result, error } = JSON.parse(line);
    const { resolve, reject } = waiting.get(id);
    if (error) reject(new Error(error.message));
    else resolve(result);
  });
  let calls = 0;
  const serviceFor = (userId) => ({
    call: (method, input = {}) =>
      new Promise((resolve, reject) => {
        const id = String(++calls);
        waiting.set(id, { resolve, reject });
        const params = { input, context: { userId, plugin: 'jeeves', roles: ['user'] } };
        child.stdin.write(JSON.stringify({ jsonrpc: '2.0', id, method, params }) + '\n');
      }),
  });
  /** The project as one tab sees it. */
  const openTab = (userId = 'alice') => keepProject(api, serviceFor(userId));
  return { api, projects, openTab, serviceFor };
}

/** Holds each caller until this many have arrived, so that none sees what another did. */
function together(count, act) {
  let release;
  const all = new Promise((resolve) => (release = resolve));
  return async (...args) => {
    count -= 1;
    if (!count) release();
    await all;
    return act(...args);
  };
}

test('the first chat creates a project, and every tab and device then uses it', async (t) => {
  const { projects, openTab } = startServer(t);
  assert.deepEqual(await openTab().find('Bess'), {});
  assert.equal(projects.size, 0);
  const id = await openTab().findOrCreate('Bess');
  assert.equal(await openTab().findOrCreate('Bess'), id);
  assert.deepEqual([...projects], [[id, 'Bess']]);
  assert.notEqual(await openTab('bob').findOrCreate('Jeeves'), id);
});

test('tabs that start a first chat at the same moment share one project', async (t) => {
  const { api, projects, openTab } = startServer(t);
  api.createProject = together(3, api.createProject);
  const start = () => Promise.all([1, 2, 3].map(() => openTab().findOrCreate('Bess')));
  const [id, ...others] = await start();
  assert.deepEqual(others, [id, id]);
  assert.deepEqual([...projects.keys()], [id]);
});

test('a deleted project is replaced once, by the next chat', async (t) => {
  const { api, projects, openTab } = startServer(t);
  const first = await openTab().findOrCreate('Bess');
  projects.delete(first);
  await openTab().find('Ada');
  assert.equal(projects.size, 0);
  api.createProject = together(2, api.createProject);
  const [second, other] = await Promise.all([
    openTab().findOrCreate('Ada'),
    openTab().findOrCreate('Ada'),
  ]);
  assert.notEqual(second, first);
  assert.equal(other, second);
  assert.deepEqual([...projects], [[second, 'Ada']]);
});

test('the project takes each new name until the user renames it', async (t) => {
  const { api, projects, openTab } = startServer(t);
  const id = await openTab().findOrCreate('Jeeves');
  await openTab().find('Bess');
  assert.equal(projects.get(id), 'Bess');
  // A rename that failed happens with the next chat, which joins the project either way.
  const { updateProject } = api;
  api.updateProject = async () => {
    throw new Error('offline');
  };
  assert.equal(await openTab().findOrCreate('Ada'), id);
  assert.equal(projects.get(id), 'Bess');
  api.updateProject = updateProject;
  assert.equal(await openTab().findOrCreate('Ada'), id);
  assert.equal(projects.get(id), 'Ada');

  projects.set(id, 'Household');
  await openTab().find('Bess');
  assert.equal(await openTab().findOrCreate('Bess'), id);
  assert.deepEqual([...projects], [[id, 'Household']]);
});

test('nothing is left behind when the project cannot be found or remembered', async (t) => {
  const { api, projects, serviceFor, openTab } = startServer(t);
  const service = serviceFor('alice');
  const failOn = (failing) => ({
    call: (method, input) =>
      method === failing ? Promise.reject(new Error('unavailable')) : service.call(method, input),
  });
  for (const method of ['project.get', 'project.set'])
    await assert.rejects(keepProject(api, failOn(method)).findOrCreate('Bess'), /unavailable/);
  assert.equal(projects.size, 0);

  // A daemon that cannot answer has not said that the project is gone.
  const id = await openTab().findOrCreate('Bess');
  const { getProject } = api;
  api.getProject = async () => {
    throw Object.assign(new Error('busy'), { status: 500 });
  };
  await assert.rejects(openTab().findOrCreate('Bess'), /busy/);
  api.getProject = getProject;
  assert.equal(await openTab().findOrCreate('Bess'), id);
  assert.equal(projects.size, 1);
});
