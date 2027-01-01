// No provider credentials: only the authored fixtures below run as extensions.
import assert from 'node:assert/strict';
import { mkdirSync, mkdtempSync, readFileSync, rmSync, writeFileSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { join, resolve } from 'node:path';
import { test } from 'node:test';
import { startDaemon } from '../lib/daemon.mjs';
import { scriptedProfile, startModel } from '../lib/model.mjs';
import { gradeSaved, measure, saveTrial } from '../lib/results.mjs';
import { grade } from './grade.mjs';
import * as suite from './suite.mjs';

const binary = resolve('bin/kodelet');
const fixtures = {
  packing: `<!doctype html><div class="kodelet-panel"><input id="new"><main></main></div><script>
    const input = document.querySelector('input');
    input.onkeydown = e => {
      if (e.key === 'Enter') kodelet.items.create('packing', {title:input.value, packed:false});
    };
    kodelet.items.watch('packing', items => {
      document.querySelector('main').replaceChildren(...items.map(item => {
        const label = document.createElement('label');
        const box = document.createElement('input');
        box.type = 'checkbox';
        box.checked = item.data.packed;
        box.onchange = () => kodelet.items.update(item, {packed:box.checked});
        label.append(box, item.data.title);
        return label;
      }));
    });
  </script>`,
  ledger: `<main></main><script>
    kodelet.items.watch('expenses', items => {
      const total = items.reduce((sum, item) => sum + (item.data.pence ?? 0), 0);
      document.querySelector('main').textContent =
        items.map(item => item.data.title).join(' ') + ' £' + (total/100).toFixed(2);
    });
  </script>`,
  inbox: `<!doctype html><div class="kodelet-panel"><main></main><button class="panel-primary">Resolve</button></div><script>
    kodelet.linkedItem().then(id => kodelet.items.watch('tickets', items => {
      const item = items.find(i => i.id === id);
      if (!item) return;
      document.querySelector('main').textContent = item.data.title + ' ' + (item.data.details ?? '');
      document.querySelector('button').onclick = () => kodelet.items.update(item, {resolved:true});
    }));
  </script>`,
};

// A standalone stdio extension. Exercise real runner discovery and registration.
function extension(task, sidebar = true) {
  const template = {
    name: task.id,
    title: 'Sample',
    html: fixtures[task.id] ?? fixtures.packing,
    collections: [{ name: task.collection, ...task.definition }],
    sidebar:
      sidebar && task.id === 'inbox'
        ? {
            title: 'Open tickets',
            collection: 'tickets',
            label: 'title',
            where: { resolved: false },
          }
        : undefined,
  };
  return `#!/usr/bin/env node
let buffer = Buffer.alloc(0);
process.stdin.on('data', chunk => {
  buffer = Buffer.concat([buffer, chunk]);
  while (buffer.includes('\\r\\n\\r\\n')) {
    const start = buffer.indexOf('\\r\\n\\r\\n') + 4;
    const end = start + Number(buffer.toString('utf8', 0, start).match(/Content-Length: (\\d+)/i)[1]);
    if (buffer.length < end) return;
    const { id, method } = JSON.parse(buffer.subarray(start, end));
    buffer = buffer.subarray(end);
    if (id === undefined) continue;
    const result = method === 'extension.initialize'
      ? { name: '${task.id}', panelTemplates: [${JSON.stringify(template)}] } : {};
    const reply = JSON.stringify({ jsonrpc:'2.0', id, result });
    process.stdout.write('Content-Length: ' + Buffer.byteLength(reply) + '\\r\\n\\r\\n' + reply);
  }
});`;
}

function temp(t) {
  const dir = mkdtempSync(join(tmpdir(), 'kodelet-eval-test-'));
  t.after(() => rmSync(dir, { recursive: true, force: true }));
  return dir;
}

for (const task of suite.tasks) {
  test(task.id + ' accepts working behavior', async (t) => {
    const folder = temp(t);
    const file = join(folder, 'submission');
    writeFileSync(file, task.extension ? extension(task) : fixtures[task.id], { mode: 0o700 });
    const result = await grade({ task, file, binary, screenshots: folder });
    assert.deepEqual(
      result.checks.filter((c) => !c.passed),
      [],
      result.errors.join('\n')
    );
    for (const theme of ['light', 'dark']) {
      const report = JSON.parse(readFileSync(join(folder, theme + '-style.json')));
      assert.equal(report.width, theme === 'light' ? 1280 : 360);
      assert.equal(report.overflow, false);
      assert.equal(report.wrongTheme, false);
      assert.deepEqual(report.faint, []);
      assert.ok(readFileSync(join(folder, theme + '-chat.png')).length > 1000);
      if (task.id === 'packing') {
        assert.deepEqual(report.fontPx, [15, 15]);
        assert.deepEqual(report.controlPx, [44, 44]);
      }
    }
  });
}

test('a working extension fails if it omits the sidebar declaration', async (t) => {
  const task = suite.tasks.find((t) => t.id === 'inbox');
  const file = join(temp(t), 'submission');
  writeFileSync(file, extension(task, false), { mode: 0o700 });
  const { checks } = await grade({ task, file, binary });
  assert.ok(checks.some((c) => !c.passed && c.name.startsWith('sidebar lists')));
  assert.ok(checks.some((c) => c.passed && c.name.startsWith('opens the linked ticket')));
});

test('looking up a tool is not the same as running a check', () => {
  assert.ok(!suite.checkPattern.test("await catalog.describe('panel_check')"));
  assert.ok(suite.checkPattern.test('await tools.panel_check({ path })'));
  assert.ok(suite.checkPattern.test("await tools['panel_check']({ path })"));
});

test('a static published report fails regrading despite matching the initial total', async (t) => {
  const root = temp(t);
  const model = await startModel();
  t.after(() => model.close());
  const daemon = await startDaemon({
    root,
    binary,
    config: {
      profile: 'scripted',
      profiles: { scripted: scriptedProfile(model.url) },
      code_mode: 'only',
      extensions: { enabled: false },
    },
    env: { KODELET_SCRIPTED_KEY: 'scripted' },
  });
  t.after(() => daemon.stop());
  const task = suite.tasks.find((t) => t.id === 'ledger');
  const workspace = join(root, 'work/ledger-1');
  mkdirSync(workspace, { recursive: true });
  const setup = await suite.prepare({ daemon, task, workspace, name: 'Ledger' });
  const response = await daemon.cli(
    ['run', '--result-only', '--cwd', workspace, ...setup.args, 'Hello'],
    { cwd: workspace }
  );
  assert.equal(response.code, 0, response.output);
  assert.ok(model.requests.some((r) => r.system.includes('panel_get')));
  const measured = await measure(daemon, '/work/ledger-1', suite.checkPattern);
  assert.equal(measured.checked, 0);
  assert.equal(measured.events.at(-1).content, 'A plain reply from the scripted model.');
  const html =
    '<main style="min-width:640px;font-size:32px;color:#999;background:#aaa">Ferry &lt;b&gt;return&lt;/b&gt; Refund Pending fare £11.82</main><script>throw Error("bad report")</script>';
  await daemon.request('/api/projects/' + setup.args[1] + '/panels/report?title=Report', {
    method: 'PUT',
    body: html,
  });
  const folder = temp(t);
  const delivery = await setup.save(folder);
  assert.ok(delivery.unchanged);
  saveTrial(folder, { task: task.id, delivery }, []);
  const result = await gradeSaved(folder, binary, suite);
  assert.equal(result.solved, false);
  assert.ok(
    result.failed.includes('recalculates live after a price correction'),
    JSON.stringify(result)
  );
  assert.ok(result.failed.includes('no reported errors or sandbox violations'));
  assert.ok(result.failed.includes('fits the narrow page'));
  assert.ok(!result.failed.includes('fits the wide page'));
  const report = JSON.parse(readFileSync(join(folder, 'dark-style.json')));
  assert.equal(report.overflow, true);
  assert.equal(report.faint.length, 1);
  assert.deepEqual(report.fontPx, [32, 32]);
  assert.match(result.errors.join(' '), /bad report/);
  assert.ok(!result.failed.includes('includes refunds, missing amounts and literal titles'));
});
