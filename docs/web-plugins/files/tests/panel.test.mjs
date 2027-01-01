import assert from 'node:assert/strict';
import { readFileSync } from 'node:fs';
import { createRequire } from 'node:module';
import { after, afterEach, test } from 'node:test';
import { fileURLToPath } from 'node:url';

// Reuse the checkout's frontend tools. Nothing from here is installed or bundled.
const require = createRequire(
  new URL('../../../../pkg/webui/frontend/package.json', import.meta.url)
);
const { JSDOM } = require('jsdom');
const { window } = new JSDOM('<!doctype html><html lang="en"><body></body></html>');
Object.assign(globalThis, { window, document: window.document, IS_REACT_ACT_ENVIRONMENT: true });
Object.defineProperty(globalThis, 'navigator', { value: window.navigator, configurable: true });
const React = require('react');
const { z } = require('zod');
const { act, cleanup, fireEvent, render, screen, waitFor } = require('@testing-library/react');
afterEach(cleanup);
after(() => window.close());

const dir = new URL('../web-plugins/files/', import.meta.url);
const manifest = JSON.parse(readFileSync(new URL('plugin.json', dir), 'utf8'));
const bundle = require('esbuild').buildSync({
  absWorkingDir: fileURLToPath(dir),
  entryPoints: [manifest.build.index],
  outfile: 'index.js',
  format: 'esm',
  jsx: 'transform',
  loader: { '.css': 'text' },
  tsconfigRaw: {},
  bundle: true,
  write: false,
});
const [js, css] = bundle.outputFiles;
const { default: activate } = await import(
  `data:text/javascript;base64,${Buffer.from(js.contents).toString('base64')}`
);

const file = (name) => ({ name, kind: 'file' });
const folder = (name) => ({ name, kind: 'directory' });
const text = (value) => ({ binary: false, text: value, size: value.length, truncated: false });
const button = (name) => screen.getByRole('button', { name });
const click = (name) => fireEvent.click(button(name));
const wait = (name) => screen.findByRole('button', { name });
const searchBox = (name) => screen.getByRole('searchbox', { name });
const fill = (name, value) => fireEvent.change(searchBox(name), { target: { value } });

function mount(handle, { mobile = false, visible = true } = {}) {
  const media = new window.EventTarget();
  media.matches = mobile;
  window.matchMedia = () => media;
  const calls = [];
  const inserted = [];
  const copied = [];
  navigator.clipboard = { writeText: async (path) => copied.push(path) };
  let workspace;
  let panel;
  activate({
    React,
    z,
    useWorkspace: () => workspace,
    registerWorkspacePanel: (registration) => {
      panel = registration;
    },
  });
  const draw = () =>
    React.createElement(panel.component, {
      visible,
      insertText: (path) => {
        inserted.push(path);
        return true;
      },
    });
  function select(key) {
    workspace = {
      key,
      cwd: '/work/repo',
      runner: {
        async call(method, input, { signal }) {
          calls.push({ key, method, input, signal });
          return handle(method, input, key);
        },
      },
    };
  }
  select('one');
  const view = render(draw());
  return {
    panel,
    calls,
    copied,
    inserted,
    select(key) {
      select(key);
      view.rerender(draw());
    },
    show(next) {
      visible = next;
      view.rerender(draw());
    },
    disconnect() {
      workspace = null;
      view.rerender(draw());
    },
  };
}

test('the source bundle registers a retained, runner-only panel on compatible hosts', async () => {
  assert.ok(css.text.includes('var(--kodelet-link)'));
  assert.equal(manifest.name, 'files');
  assert.deepEqual(manifest.runnerRpc, {
    extension: 'kodelet@files/files',
    version: 1,
    methods: ['files.list', 'files.read', 'files.search'],
  });
  activate({ registerWorkspacePanel: () => assert.fail('registered without useWorkspace') });
  const { panel, calls, show } = mount(() => ({ entries: [] }), { visible: false });
  assert.equal(panel.id, 'files');
  assert.equal(panel.icon, 'folder');
  assert.equal(panel.keepMounted, true);
  assert.equal(panel.requiresRunner, true);
  assert.equal(calls.length, 0);
  show(true);
  await screen.findByText('No visible files');
  assert.equal(calls.length, 1);
  assert.equal(calls[0].method, 'files.list');
  assert.deepEqual(calls[0].input, { path: '.', hidden: false });
});

test('keyboard expansion, escaped text preview, literal relative paths and retained scroll', async () => {
  const html = '<img src=x onerror=alert(1)><script>unsafe()</script>';
  const path = 'src/a b.html';
  const { calls, show, copied, inserted } = mount((method, input) => {
    if (method === 'files.read') return text(html);
    if (input.path === 'src') return { entries: [file('a b.html')] };
    return {
      entries: [
        folder('src'),
        { name: 'link', kind: 'symlink' },
        { name: 'socket', kind: 'special' },
      ],
    };
  });
  const src = await wait('src');
  assert.equal(calls.length, 1);
  assert.equal(button(/link Symlink/).disabled, true);
  assert.equal(button(/socket Special file/).disabled, true);
  fireEvent.keyDown(src, { key: 'ArrowRight' });
  const row = await wait('a b.html');
  assert.equal(src.getAttribute('aria-expanded'), 'true');
  fireEvent.keyDown(src, { key: 'ArrowDown' });
  assert.equal(document.activeElement, row);
  fireEvent.keyDown(row, { key: 'ArrowLeft' });
  assert.equal(document.activeElement, src);
  fireEvent.click(row);
  await screen.findByText(html);
  assert.equal(document.querySelector('img, script'), null);
  assert.deepEqual(calls[2].input, { path });
  assert.deepEqual(inserted, []);
  const header = screen.getByRole('region', { name: 'File preview' }).querySelector('header');
  assert.equal(header.querySelector('bdi').textContent, path);
  assert.equal(document.querySelector('footer'), null);
  for (const action of ['Copy path', 'Insert path']) {
    const control = button(action);
    assert.ok(header.contains(control));
    assert.equal(control.textContent, '');
    assert.ok(control.title);
  }
  click('Copy path');
  await screen.findByText('Copied');
  assert.ok(button('Copy path').querySelector('[data-icon="check"]'));
  click('Insert path');
  assert.deepEqual(copied, [path]);
  assert.deepEqual(inserted, [path]);
  click('Wrap lines');
  assert.equal(button('Wrap lines').getAttribute('aria-pressed'), 'true');
  click('Expand preview');
  assert.equal(screen.queryByRole('button', { name: 'src' }), null);
  click('Restore preview');
  const nav = screen.getByRole('navigation', { name: 'Workspace files' });
  nav.scrollTop = 48;
  show(false);
  show(true);
  assert.equal(nav.scrollTop, 48);
  assert.equal(calls.length, 3);
  assert.equal(src.getAttribute('aria-expanded'), 'true');
  click('Close preview');
  assert.equal(document.activeElement, row);
  click('Collapse folders');
  assert.equal(screen.queryByText('a b.html'), null);
});

test('paging, hidden files, binary state, refresh, truncation and empty directories', async () => {
  let binary = true;
  const { calls } = mount((method, input) => {
    if (method === 'files.read')
      return binary
        ? { binary: true, size: 1024 }
        : { ...text('new content'), truncated: true, size: 200000 };
    if (input.hidden) return { entries: [] };
    if (input.cursor) return { entries: [file('later')] };
    return { entries: [file('first')], nextCursor: '200' };
  });
  fireEvent.click(await wait('Load more'));
  await wait('later');
  assert.deepEqual(calls[1].input, { path: '.', hidden: false, cursor: '200' });
  assert.ok(button('first'));
  click('first');
  await screen.findByText(/Binary file/);
  assert.ok(screen.getByText('1 KiB'));
  binary = false;
  click('Refresh files');
  await screen.findByText('new content');
  assert.ok(screen.getByText(/128 KiB/));
  click('Close preview');
  click('Show hidden files');
  await screen.findByText('Empty folder');
  assert.equal(calls.at(-1).input.hidden, true);
  assert.equal(button('Show hidden files').getAttribute('aria-pressed'), 'true');
});

test('mobile browses one directory at a time, restores the file and navigates via crumbs', async () => {
  const { calls, copied, inserted } = mount(
    (method, input) => {
      if (method === 'files.read') return text('mobile');
      return { entries: input.path === '.' ? [folder('src'), file('top')] : [file('nested')] };
    },
    { mobile: true }
  );
  fireEvent.click(await wait('src'));
  const row = await wait('nested');
  assert.equal(screen.queryByText('top'), null);
  fireEvent.click(row);
  await screen.findByText('mobile');
  assert.equal(
    screen.getByText('src/nested').closest('header'),
    button('Insert path').closest('header')
  );
  click('Insert path');
  assert.deepEqual(inserted, ['src/nested']);
  assert.equal(screen.queryByRole('navigation', { name: 'Workspace files' }), null);
  assert.equal(button('Wrap lines').getAttribute('aria-pressed'), 'true');
  click('Back to folder');
  assert.equal(document.activeElement, row);
  click('Copy path');
  await screen.findByText('Copied');
  click('Insert path');
  assert.deepEqual(copied, ['src']);
  assert.deepEqual(inserted, ['src/nested', 'src']);
  assert.equal(calls.length, 3);
  click('Go to /work/repo');
  await wait('top');
  assert.equal(screen.queryByRole('button', { name: 'Copy path' }), null);
  assert.equal(calls.at(-1).input.path, '.');
});

test('copy failure offers a selectable relative path without replacing the preview', async () => {
  mount((method, input) => {
    if (method === 'files.read') return text('still open');
    return { entries: input.path === '.' ? [folder('src')] : [file('release.ts')] };
  });
  navigator.clipboard = undefined;
  fireEvent.click(await wait('src'));
  fireEvent.click(await wait('release.ts'));
  await screen.findByText('still open');
  click('Copy path');
  const fallback = await screen.findByText('Copy manually:');
  assert.equal(fallback.querySelector('bdi').textContent, 'src/release.ts');
  assert.ok(screen.getByText('still open'));
  click('Close preview');
  assert.equal(screen.queryByText('Copy manually:'), null);
});

test('file search debounces input, retains the tree, and uses only the selected workspace', async () => {
  const { calls, show, select, inserted } = mount((method, input) => {
    if (method === 'files.list') return { entries: [file('original')] };
    if (method === 'files.search') return { matches: [{ path: 'lib/release.ts' }], limited: false };
    return text(input.path === 'original' ? 'old file' : 'new file');
  });
  const original = await wait('original');
  fireEvent.click(original);
  await screen.findByText('old file');
  const tree = screen.getByRole('navigation', { name: 'Workspace files' });
  tree.scrollTop = 35;
  fireEvent.keyDown(original, { key: '/' });
  assert.equal(document.activeElement, searchBox('File name or glob'));
  assert.equal(calls.length, 2);
  fill('File name or glob', 'li');
  fill('File name or glob', 'lib/');
  fill('File name or glob', 'lib/*.ts');
  click('Show hidden files');
  const row = await wait('lib/release.ts');
  assert.equal(calls.length, 3);
  assert.equal(calls[2].method, 'files.search');
  assert.deepEqual(calls[2].input, { name: 'lib/*.ts', hidden: true });
  fireEvent.keyDown(searchBox('File name or glob'), { key: 'ArrowDown' });
  assert.equal(document.activeElement, row);
  fireEvent.keyDown(row, { key: 'ArrowRight' });
  await screen.findByText('new file');
  click('Use regular expression');
  assert.equal(button('lib/release.ts'), row);
  assert.ok(screen.getByText('new file'));
  click('Insert path');
  assert.deepEqual(inserted, ['lib/release.ts']);
  show(false);
  show(true);
  assert.equal(calls.length, 4);
  fireEvent.keyDown(row, { key: 'Escape' });
  assert.equal(document.activeElement, row);
  fireEvent.keyDown(row, { key: 'Escape' });
  await screen.findByText('old file');
  assert.equal(tree.scrollTop, 35);
  click('Search files');
  fill('File name or glob', 'release');
  await wait('lib/release.ts');
  select('new runner');
  await wait('original');
  assert.equal(screen.queryByRole('searchbox'), null);
  assert.equal(document.body.textContent.includes('release'), false);
});

test('combined searches jump between highlighted lines without re-reading the file', async () => {
  const path = 'src/a b.ts';
  const snippet = '<img src=x onerror=alert(1)>';
  const { calls, copied } = mount((method) => {
    if (method === 'files.list') return { entries: [] };
    if (method === 'files.read') return text(`intro\n${snippet}\nthird\nfourth\n`);
    return {
      matches: [
        { path, line: 2, snippet },
        { path, line: 4, snippet: 'fourth' },
      ],
      limited: true,
    };
  });
  await screen.findByText('No visible files');
  click('Search files');
  fill('File name or glob', '*.ts');
  fill('File contents', 'img|fourth');
  click('Use regular expression');
  assert.equal(button('Use regular expression').getAttribute('aria-pressed'), 'true');
  await screen.findByText(/2 matches.*Partial/);
  assert.equal(document.querySelector('img'), null);
  assert.deepEqual(calls[1].input, {
    name: '*.ts',
    content: 'img|fourth',
    regex: true,
    hidden: false,
  });
  fireEvent.keyDown(searchBox('File contents'), { key: 'Enter' });
  await wait('Copy path');
  const preview = await screen.findByRole('region', { name: 'File contents' });
  assert.equal(preview.querySelector('mark').textContent, snippet);
  click('Copy path');
  await screen.findByText('Copied');
  assert.deepEqual(copied, [path]);
  click(/fourth/);
  assert.equal(preview.querySelector('mark').textContent, 'fourth');
  assert.equal(calls.filter(({ method }) => method === 'files.read').length, 1);
  assert.equal(document.querySelector('img'), null);
  click('Close preview');
  assert.equal(document.activeElement, button(/fourth/));
  click('Refresh files');
  await wait(/fourth/);
  assert.equal(calls.at(-1).method, 'files.search');
});

test('mobile returns from the preview to the same results, query, scroll and focused line', async () => {
  const { calls } = mount(
    (method) => {
      if (method === 'files.list') return { entries: [] };
      if (method === 'files.read') return text('first\nsecond');
      return { matches: [{ path: 'nested/file.ts', line: 2, snippet: 'second' }], limited: false };
    },
    { mobile: true }
  );
  await screen.findByText('No visible files');
  click('Search files');
  fill('File contents', 'Second');
  const row = await wait(/second/);
  assert.deepEqual(calls[1].input, { content: 'Second', regex: false, hidden: false });
  const results = screen.getByRole('navigation', { name: 'Search results' });
  results.scrollTop = 50;
  fireEvent.click(row);
  await screen.findByRole('region', { name: 'File contents' });
  assert.equal(screen.queryByRole('searchbox'), null);
  assert.equal(document.activeElement, button('Back to results'));
  click('Back to results');
  assert.equal(document.activeElement, row);
  assert.equal(results.scrollTop, 50);
  assert.equal(searchBox('File contents').value, 'Second');
  assert.equal(calls.length, 3);
});

test('superseded searches abort, empty fields make no call and late matches stay hidden', async () => {
  const pending = [];
  const { calls, show } = mount((method) => {
    if (method === 'files.list') return { entries: [] };
    return new Promise((resolve) => pending.push(resolve));
  });
  await screen.findByText('No visible files');
  click('Search files');
  fill('File contents', 'one');
  await waitFor(() => assert.equal(calls.length, 2));
  fill('File contents', 'two');
  assert.equal(calls[1].signal.aborted, true);
  await waitFor(() => assert.equal(calls.length, 3));
  show(false);
  assert.equal(calls[2].signal.aborted, true);
  show(true);
  fill('File contents', '');
  await act(async () => {
    for (const resolve of pending) {
      resolve({ matches: [{ path: 'old', line: 1, snippet: 'stale' }], limited: false });
    }
    await new Promise((resolve) => setTimeout(resolve, 200));
  });
  assert.equal(document.body.textContent.includes('stale'), false);
  assert.equal(calls.length, 3);
});

test('invalid patterns and invalid search responses do not expose paths or unsafe data', async () => {
  const replies = [
    { error: 'invalid_pattern' },
    { matches: [{ path: '../private', line: 1, snippet: 'secret' }], limited: false },
    { matches: [{ path: 'file', line: 0, snippet: 'secret' }], limited: false },
    { matches: [{ path: 'private' }], limited: false },
    { matches: [], limited: false },
  ];
  mount((method) => (method === 'files.list' ? { entries: [] } : replies.shift()));
  await screen.findByText('No visible files');
  click('Search files');
  click('Use regular expression');
  fill('File contents', '(');
  await screen.findByText(/Check your regular expression/);
  fill('File contents', 'safe');
  for (let i = 0; i < 3; i++) {
    await screen.findByRole('alert');
    assert.doesNotMatch(document.body.textContent, /private|secret/);
    click('Try again');
  }
  await screen.findByText('No matches');
});

test('superseded reads, hidden work and workspace changes abort and ignore late replies', async () => {
  const pending = [];
  const { select, calls, show, disconnect } = mount((method, _, key) => {
    if (method === 'files.list') return { entries: [file('same'), file('other')] };
    if (key === 'two') return text('second runner');
    return new Promise((resolve) => pending.push(resolve));
  });
  fireEvent.click(await wait('same'));
  click('other');
  assert.equal(calls[1].signal.aborted, true);
  show(false);
  assert.equal(calls[2].signal.aborted, true);
  show(true);
  assert.equal(calls[3].input.path, 'other');
  select('two');
  assert.equal(calls[3].signal.aborted, true);
  assert.equal(screen.queryByRole('region', { name: 'File preview' }), null);
  fireEvent.click(await wait('same'));
  await screen.findByText('second runner');
  await act(async () => {
    for (const resolve of pending) resolve(text('stale'));
  });
  assert.equal(screen.queryByText('stale'), null);
  assert.ok(screen.getByText('second runner'));
  disconnect();
  assert.equal(document.body.textContent, '');
});

test('malformed data is not rendered, failure hints are safe and retries are explicit', async () => {
  const replies = [
    { entries: [file('../private')] },
    { error: 'denied' },
    { entries: [file('safe')] },
    { ...text('large'), text: '😀'.repeat(33000) },
  ];
  const { calls } = mount(() => {
    if (replies.length > 0) return replies.shift();
    throw Object.assign(new Error('secret stderr'), { code: 'unavailable' });
  });
  await screen.findByRole('alert');
  assert.equal(calls.length, 1);
  assert.equal(document.body.textContent.includes('private'), false);
  click('Try again');
  await screen.findByText(/permissions/);
  click('Try again');
  fireEvent.click(await wait('safe'));
  await screen.findByRole('alert');
  assert.equal(document.body.textContent.includes('😀'), false);
  click('Try again');
  await screen.findByText(/kodelet@files/);
  assert.equal(document.body.textContent.includes('secret stderr'), false);
  assert.equal(calls.length, 5);
});
