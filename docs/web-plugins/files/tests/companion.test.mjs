// Exercises the runner companion over stdio, without a Kodelet installation.
import assert from 'node:assert/strict';
import { execFileSync, spawn } from 'node:child_process';
import fs from 'node:fs';
import { createServer } from 'node:net';
import { join } from 'node:path';
import { after, afterEach, beforeEach, test } from 'node:test';
import { fileURLToPath } from 'node:url';
import { limits, list, openFolder, preview, search } from '../extensions/files/files.mjs';

const textLimit = 128 * 1024;
const launcher = fileURLToPath(
  new URL('../extensions/files/kodelet-extension-files', import.meta.url)
);
const defaults = { ...limits };
let base;
let root;
beforeEach(() => {
  base = fs.mkdtempSync(fs.realpathSync('/tmp') + '/files-test-');
  root = join(base, 'workspace');
  fs.mkdirSync(root);
});
afterEach(() => {
  Object.assign(limits, defaults);
  fs.rmSync(base, { recursive: true, force: true });
});

function write(name, data = '') {
  fs.mkdirSync(join(root, name, '..'), { recursive: true });
  fs.writeFileSync(join(root, name), data);
}
const mkfifo = (name) => execFileSync('mkfifo', [join(root, name)]);

const companion = spawn(launcher, { stdio: ['pipe', 'pipe', 'inherit'] });
after(() => companion.stdin.end());
const replies = new Map();
let received = Buffer.alloc(0);
companion.stdout.on('data', (chunk) => {
  received = Buffer.concat([received, chunk]);
  for (;;) {
    const body = received.indexOf('\r\n\r\n') + 4;
    const end = body + Number(/^Content-Length: (\d+)/.exec(received)?.[1]);
    if (body < 4 || !(received.length >= end)) return;
    const reply = JSON.parse(received.subarray(body, end));
    received = received.subarray(end);
    replies.get(reply.id)(reply);
  }
});
let lastID = 0;
function send(message) {
  const data = JSON.stringify({ jsonrpc: '2.0', ...message });
  companion.stdin.write(`Content-Length: ${Buffer.byteLength(data)}\r\n\r\n${data}`);
}
function request(method, params) {
  const id = ++lastID;
  send({ id, method, params });
  return new Promise((resolve) => replies.set(id, resolve));
}
function call(method, input, { cwd = root, version = 1 } = {}) {
  const context = { cwd, plugin: 'files', runnerId: 'runner', userId: 'user', roles: ['terminal'] };
  return request('extension.rpc.execute', { name: 'files.' + method, version, input, context });
}
const result = async (...args) => (await call(...args)).result;
const paths = ({ matches }) => matches.map(({ path }) => path);
const find = (query, signal = new AbortController().signal) => search(root, query, signal);
const registered = await request('extension.initialize', {
  capabilities: { workspaceRpc: { version: 1 } },
  extension: { host: 'runner' },
});
const skip = (await find({ content: 'x' }).catch(() => ({}))).error === 'no_rg' && 'needs ripgrep';

test('registers only the three methods', () => {
  const { tools, rpcMethods } = registered.result;
  assert.deepEqual(tools, []);
  assert.deepEqual(
    rpcMethods.map(({ name, version }) => [name, version]),
    [
      ['files.list', 1],
      ['files.read', 1],
      ['files.search', 1],
    ]
  );
});

test('lists folders first, in pages, with hidden files on request', async () => {
  fs.mkdirSync(join(root, 'Z'));
  write('.dot');
  for (let i = 0; i < 200; i++) write('a' + String(i).padStart(3, '0'));
  const page = await result('list', { path: '.' });
  assert.equal(page.nextCursor, '200');
  assert.equal(page.entries.length, 200);
  assert.deepEqual(page.entries[0], { name: 'Z', kind: 'directory' });
  assert.equal(page.entries.at(-1).name, 'a198');
  assert.deepEqual(await result('list', { path: '.', cursor: '200' }), {
    entries: [{ name: 'a199', kind: 'file' }],
  });
  assert.equal((await result('list', { path: '.', hidden: true })).entries[1].name, '.dot');
  assert.deepEqual(await result('list', { path: 'Z' }), { entries: [] });
  limits.folderEntries = 100;
  assert.deepEqual(list(root, { path: '.', cursor: '0' }), { error: 'too_many' });
});

test('previews text up to the limit and marks the rest as binary', async () => {
  const prefix = 'a'.repeat(textLimit - 1);
  write('🪶.txt', '\uFEFF<b>hi!</b>\n');
  write('empty');
  write('nul', 'hi\0there');
  write('invalid', Buffer.from([0x68, 0xff]));
  write('huge', prefix + '🎉!');
  write('exact', '\x01'.repeat(textLimit)); // Six bytes each in JSON.
  const read = (path) => result('read', { path });
  assert.equal((await read('🪶.txt')).text, '\uFEFF<b>hi!</b>\n');
  assert.equal((await read('empty')).text, '');
  assert.deepEqual(await read('nul'), { binary: true, size: 8 });
  assert.deepEqual(await read('invalid'), { binary: true, size: 2 });
  assert.deepEqual(await read('huge'), {
    binary: false,
    size: textLimit + 4,
    text: prefix,
    truncated: true,
  });
  const exact = await read('exact');
  assert.equal(exact.truncated, false);
  assert.equal(exact.text.length, textLimit);
  assert.deepEqual(await read('missing'), { error: 'missing' });
});

test('rejects unsafe paths, unknown fields and unbounded queries', async () => {
  const unsafe = ['', '../other', 'a/..', '/etc', './a', 'a//b', 'a/', 'a\0', '\ud800', null];
  const invalid = [...unsafe, '🍓'.repeat(1025)].flatMap((path) => [
    call('list', { path }),
    call('read', { path }),
  ]);
  for (const cursor of ['0', '-200', '1', '20000', '../', {}, 200, null]) {
    invalid.push(call('list', { path: '.', cursor }));
  }
  invalid.push(
    call('read', { path: '.' }),
    call('read', { path: 'file', cwd: '/' }),
    call('read', { path: 'file' }, { version: 2 }),
    call('list', { path: '.', hidden: 1 })
  );
  for (const query of [
    {},
    { name: '' },
    { name: 'a', regex: true },
    { content: 'a\nb' },
    { name: 'a\0' },
    { content: 'x'.repeat(257) },
    { content: ['x'] },
    { content: 'x', regex: 'yes' },
    { name: 'x', path: '../' },
  ]) {
    invalid.push(call('search', query));
  }
  for (const { error } of await Promise.all(invalid)) {
    assert.equal(error?.code, -32602);
    assert.ok(!error.message.includes(root));
  }
});

test('lists links and special files but never follows or reads them', async (t) => {
  write('file');
  fs.symlinkSync('..', join(root, 'outside'));
  fs.symlinkSync('.', join(root, 'inside'));
  fs.symlinkSync('file', join(root, 'link'));
  mkfifo('pipe');
  const server = createServer();
  await new Promise((resolve) => server.listen(join(root, 'sock'), resolve));
  t.after(() => server.close());

  const { entries } = await result('list', { path: '.' });
  const kinds = Object.fromEntries(entries.map(({ name, kind }) => [name, kind]));
  assert.deepEqual([kinds.pipe, kinds.sock, kinds.link], ['special', 'special', 'symlink']);
  assert.deepEqual(await result('list', { path: 'outside' }), { error: 'unsupported' });
  // A missing file behind a link looks the same as one that exists.
  for (const path of ['outside/file', 'outside/no', 'inside/file', 'link', 'pipe', 'sock']) {
    assert.deepEqual(await result('read', { path }), { error: 'unsupported' }, path);
  }
});

test('does not follow a link that replaces an open folder or the workspace', async () => {
  write('dir/file', 'safe');
  fs.writeFileSync(join(base, 'file'), 'private');
  const folder = openFolder(root, ['dir']);
  fs.renameSync(join(root, 'dir'), join(root, 'moved'));
  fs.symlinkSync('..', join(root, 'dir'));
  fs.symlinkSync('../file', join(root, 'moved/link'));
  try {
    if (process.platform === 'linux') {
      assert.equal(preview(folder, 'file').text, 'safe');
      assert.throws(() => preview(folder, 'link'), { code: 'ELOOP' });
    } else {
      assert.throws(() => preview(folder, 'file'), { code: 'ELOOP' });
    }
  } finally {
    fs.closeSync(folder.fd);
  }
  fs.symlinkSync(root, join(base, 'alias'));
  const cwd = join(base, 'alias/moved');
  assert.deepEqual(await result('read', { path: 'file' }, { cwd }), { error: 'unsupported' });
});

test('reports what the runner account cannot read', { skip: !process.getuid() }, async () => {
  write('private');
  write('pass/folder/file', 'ok');
  fs.mkdirSync(join(root, 'locked'));
  fs.chmodSync(join(root, 'private'), 0);
  fs.chmodSync(join(root, 'locked'), 0);
  fs.chmodSync(join(root, 'pass'), 0o111);
  assert.deepEqual(await result('read', { path: 'private' }), { error: 'denied' });
  assert.deepEqual(await result('list', { path: 'locked' }), { error: 'denied' });
  assert.deepEqual(await result('list', { path: 'pass' }), { error: 'denied' });
  assert.equal((await result('read', { path: 'pass/folder/file' })).text, 'ok');
  for (const name of ['locked', 'pass']) fs.chmodSync(join(root, name), 0o700);
});

test('finds files by name or glob', async () => {
  for (const path of ['src/Release.ts', 'src/lib/release2.ts', 'release.js']) write(path);
  for (const folder of ['.private', 'node_modules', '.git']) write(folder + '/release.ts');
  fs.symlinkSync('release.js', join(root, 'link.ts'));
  fs.symlinkSync('..', join(root, 'outside'));
  mkfifo('pipe.ts');
  for (const [name, expected, hidden] of [
    ['lease', ['release.js', 'src/lib/release2.ts', 'src/Release.ts']],
    ['SRC/rele', ['src/Release.ts']],
    ['src/*.ts', ['src/Release.ts']],
    ['src/**/*.ts', ['src/lib/release2.ts', 'src/Release.ts']],
    ['**/lib/**', ['src/lib/release2.ts']],
    ['release?.ts', ['src/lib/release2.ts']],
    ['r*e*.?s', ['release.js', 'src/lib/release2.ts', 'src/Release.ts']],
    ['a*'.repeat(128), []],
    ['*.ts', ['.private/release.ts', 'src/lib/release2.ts', 'src/Release.ts'], true],
  ]) {
    const found = await result('search', { name, hidden });
    assert.deepEqual(paths(found), expected, name);
    assert.equal(found.limited, false);
  }
});

test('finds lines in previews', { skip }, async () => {
  write('src/app.ts', '\uFEFFstart\r\n  🍏 version: 12\r\nversion: 34  \n--help');
  write('a.txt', 'version: 56\nversion: .*');
  write('binary', 'version: 78\0');
  write('huge', 'x'.repeat(textLimit) + 'version: 99');
  write('.dot', 'version: 11');
  fs.writeFileSync(join(base, 'private'), 'version: 42');
  fs.symlinkSync('../private', join(root, 'link'));
  mkfifo('pipe');
  assert.deepEqual((await result('search', { content: 'VERSION: .*' })).matches, [
    { path: 'a.txt', line: 2, snippet: 'version: .*' },
  ]);
  const inApp = [
    { path: 'src/app.ts', line: 2, snippet: '🍏 version: 12' },
    { path: 'src/app.ts', line: 3, snippet: 'version: 34' },
  ];
  const regex = await result('search', { content: 'version:\\s+\\d+\\s*$', regex: true });
  assert.deepEqual(regex.matches, [{ path: 'a.txt', line: 1, snippet: 'version: 56' }, ...inApp]);
  assert.deepEqual(await result('search', { name: '*.ts', content: 'version' }), {
    matches: inApp,
    limited: false,
  });
  assert.equal((await result('search', { content: '--help' })).matches[0].line, 4);
  for (const name of ['*', 'no such file']) {
    assert.deepEqual(await result('search', { name, content: '(', regex: true }), {
      error: 'invalid_pattern',
    });
  }
});

test('keeps files in a batch apart and shortens long lines', { skip }, async () => {
  write('a', 'prefix');
  write('b', 'suffix');
  write('c', 'é'.repeat(50000) + ' needle ' + 'é'.repeat(1000));
  write('d', 'hit\n'.repeat(101));
  assert.deepEqual(paths(await result('search', { content: 'prefixsuffix' })), []);
  const { snippet } = (await result('search', { content: 'needle' })).matches[0];
  assert.match(snippet, /^é+ needle é+$/);
  assert.ok(snippet.length <= 200);
  const hits = await result('search', { content: 'hit' });
  assert.equal(hits.limited, true);
  assert.equal(hits.matches.length, 100);
  limits.batchBytes = 1;
  const ends = { content: '^(prefix|suffix)$', regex: true };
  assert.deepEqual(paths(await find(ends)), ['a', 'b']);
  limits.matches = 1;
  const first = await find(ends);
  assert.deepEqual([first.matches.length, first.limited], [1, true]);
});

test('stops a search at its limits or when it is cancelled', async () => {
  for (const name of ['a', 'b', 'c']) write(name);
  limits.searchEntries = 2;
  const some = await find({ name: '*' });
  assert.deepEqual([some.matches.length, some.limited], [2, true]);

  // A cancellation arrives in the middle of a search, and the companion still answers others.
  limits.searchEntries = defaults.searchEntries;
  for (let i = 0; i < 3000; i++) write('many/' + i);
  const controller = new AbortController();
  const searching = find({ name: 'nothing' }, controller.signal);
  setImmediate(() => controller.abort());
  await assert.rejects(searching, { name: 'AbortError' });
  call('search', { name: 'nothing' });
  send({ method: '$/cancelRequest', params: { id: lastID } });
  assert.deepEqual(await result('read', { path: 'a' }), {
    binary: false,
    size: 0,
    text: '',
    truncated: false,
  });
});
