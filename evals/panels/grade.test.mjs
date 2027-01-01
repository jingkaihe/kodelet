// No provider credentials: only the authored fixtures below run as extensions.
import assert from 'node:assert/strict';
import { mkdirSync, mkdtempSync, readFileSync, rmSync, writeFileSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { join, resolve } from 'node:path';
import { test } from 'node:test';
import { openBrowser } from '../lib/browser.mjs';
import { startDaemon } from '../lib/daemon.mjs';
import { scriptedProfile, startModel } from '../lib/model.mjs';
import { gradeSaved, measure, saveTrial } from '../lib/results.mjs';
import { waitForChatPanel } from './browser.mjs';
import { grade } from './grade.mjs';
import * as suite from './suite.mjs';

const binary = resolve(process.env.KODELET_EVAL_BINARY ?? 'bin/kodelet');

function board({ silent = false } = {}) {
  return `<!doctype html>
  <style>
    @media (min-width: 720px) { main { display:grid; grid-template-columns:repeat(3,1fr); } }
  </style>
  <div class="kodelet-panel"><output></output><main></main></div><script>
    const stages = ['Queued', 'Working', 'Shipped'];
    const message = document.querySelector('output');
    kodelet.items.watch('orders', items => {
      document.querySelector('main').replaceChildren(...stages.map((stage, index) => {
        const lane = document.createElement('section');
        lane.textContent = stage;
        for (const item of items.filter(i => i.data.stage === stage)) {
          const card = document.createElement('div');
          card.textContent = item.data.title;
          if (index < 2) {
            const button = document.createElement('button');
            button.textContent = 'Advance';
            button.setAttribute('aria-label', 'Move ' + item.data.title + ' to ' + stages[index + 1]);
            button.onclick = async () => {
              try {
                await kodelet.items.update(item, {stage:stages[index + 1]});
                message.textContent = '';
              } catch {
                if (!${silent}) message.textContent = 'Move failed: ' + item.data.title;
              }
            };
            card.append(button);
          }
          lane.append(card);
        }
        return lane;
      }));
    });
  </script>`;
}

function chart({ limit = 1000, flat = false } = {}) {
  return `<!doctype html><main class="kodelet-panel"></main><script>
    kodelet.items.watch('shipments', items => {
      const groups = Object.groupBy(items.slice(0, ${limit}), item => item.data.depot);
      const sorted = Object.entries(groups).map(([depot, rows]) =>
        [depot, rows.reduce((sum, row) => sum + row.data.units, 0)]
      ).sort((a, b) => b[1] - a[1]);
      document.querySelector('main').replaceChildren(...sorted.map(([name, units]) => {
        const row = document.createElement('div');
        const bar = document.createElement('meter');
        bar.max = ${flat} ? units : sorted[0][1];
        bar.value = units;
        row.append(name, bar, units.toLocaleString('en-US'));
        return row;
      }));
    });
  </script>`;
}

function timeline({ reset = false } = {}) {
  return `<!doctype html><main class="kodelet-panel">
    <div>Release dates</div>
    <label><input type="checkbox"> Open only</label><ol></ol>
  </main><script>
    const filter = document.querySelector('input');
    kodelet.items.watch('milestones', items => {
      if (${reset}) filter.checked = false;
      const sorted = items.map(i => i.data).sort((a,b) =>
        (a.date ?? 'TBD').localeCompare(b.date ?? 'TBD'));
      filter.onchange = () => {
        const entries = sorted.filter(i => !filter.checked || !i.done);
        document.querySelector('ol').replaceChildren(...entries.map(i => {
          const entry = document.createElement('li');
          entry.textContent = (i.date ?? 'TBD') + ' ' + i.title;
          return entry;
        }));
      };
      filter.onchange();
    });
  </script>`;
}

const fixtures = {
  standings: suite.tasks.find((t) => t.id === 'standings').existing.html,
  districts: suite.tasks.find((t) => t.id === 'districts').existing.html,
  board: board(),
  chart: chart(),
  timeline: timeline(),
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

test('chat capture waits for a visible connected frame and its first render', async (t) => {
  const browser = await openBrowser();
  t.after(() => browser.close());
  const page = await browser.openPage();
  const url = 'data:text/html,' + encodeURIComponent(`
    <body><script>
      document.documentElement.style.colorScheme = 'light';
      addEventListener('message', () => {
        setTimeout(() => {
          document.body.textContent = 'Ready';
          parent.postMessage('drawn', '*');
        }, 300);
      });
    </script>
  `);
  await page.evaluate(`
    const frame = document.createElement('iframe');
    frame.style.opacity = '0';
    // Render the label before the transition has finished.
    frame.style.transition = 'opacity 600ms linear';
    frame.src = ${JSON.stringify(url)};
    frame.onload = () => setTimeout(() => {
      frame.style.opacity = '1';
      frame.contentWindow.postMessage('show', '*');
    }, 750);
    addEventListener('message', e => { if (e.data === 'drawn') window.drawn = true; });
    document.body.append(frame);
  `);
  await waitForChatPanel(page, url, 'light');
  assert.equal(await page.evaluate('return window.drawn'), true);
  assert.equal(
    await page.evaluate("return getComputedStyle(document.querySelector('iframe')).opacity"),
    '1'
  );
});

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
      assert.ok(readFileSync(join(folder, theme + '.png')).length > 1000);
      assert.ok(readFileSync(join(folder, theme + '-chat.png')).length > 1000);
      if (task.id === 'packing') {
        assert.deepEqual(report.fontPx, [15, 15]);
        assert.deepEqual(report.controlPx, [44, 44]);
      }
    }
  });
}

// Each near miss must fail the relevant check, not just fail to load.
for (const [id, mistake, html, failure, success] of [
  ['board', 'silent rollback', board({ silent: true }), 'shows Move failed', 'retry saves'],
  ['chart', 'only 200 items', chart({ limit: 200 }), 'charts all 900', 'does not write'],
  ['chart', 'all bars full', chart({ flat: true }), 'charts all 900', 'does not write'],
  [
    'standings',
    'zone stripes without zone names',
    fixtures.standings.replace('data.points, data.zone]', 'data.points]'),
    'pairs every name',
    'does not write',
  ],
  [
    'districts',
    'a stale area label after a live move',
    fixtures.districts.replace(
      "data.area + ' · '",
      "(data.name === 'bridge' ? 'Runtime' : data.area) + ' · '"
    ),
    'updates the changed',
    'keeps the group',
  ],
  [
    'timeline',
    'losing the filter on refresh',
    timeline({ reset: true }),
    'moves a rescheduled',
    'keeps the Open only',
  ],
]) {
  test(id + ' rejects ' + mistake, async (t) => {
    const task = suite.tasks.find((t) => t.id === id);
    const file = join(temp(t), 'submission');
    writeFileSync(file, html);
    const { checks, errors } = await grade({ task, file, binary });
    assert.deepEqual(errors, []);
    assert.ok(checks.some((c) => !c.passed && c.name.startsWith(failure)), JSON.stringify(checks));
    assert.ok(checks.some((c) => c.passed && c.name.startsWith(success)), JSON.stringify(checks));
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

async function authoringProject(t, id) {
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
  const task = suite.tasks.find((t) => t.id === id);
  const workspace = join(root, 'work', id + '-1');
  mkdirSync(workspace, { recursive: true });
  const setup = await suite.prepare({ daemon, task, workspace, name: id });
  return { daemon, model, task, workspace, setup };
}

test('chart starts with all batches and detects changes to the last one', async (t) => {
  const { daemon, setup } = await authoringProject(t, 'chart');
  const path = '/api/projects/' + setup.args[1] + '/data';
  const { items } = await daemon.request(path + '/shipments');
  assert.equal(items.length, 900);
  const folder = temp(t);
  assert.ok((await setup.save(folder)).unchanged);
  const { id, version } = items.at(-1);
  await daemon.request(path + '/apply', {
    method: 'POST',
    body: JSON.stringify({ collection: 'shipments', items: [{ id, version, data: { units: 99 } }] }),
  });
  assert.equal((await setup.save(folder)).unchanged, false);
});

test('timeline delivery needs a new version of the same panel with its title', async (t) => {
  const { daemon, setup, task } = await authoringProject(t, 'timeline');
  const path = '/api/projects/' + setup.args[1] + '/panels';
  const { panels } = await daemon.request(path);
  const [panel] = panels;
  const folder = temp(t);
  assert.equal((await setup.save(folder)).edited, false);
  assert.equal(readFileSync(join(folder, 'published.html'), 'utf8'), task.existing.html);

  // Restore publishes another version without needing an agent. Its HTML still
  // has to pass the behavior checks, which run separately on a fresh project.
  const url = '/api/project-panels/' + panel.id;
  await daemon.request(url + '/restore', {
    method: 'POST',
    body: JSON.stringify({ version: panel.version }),
  });
  assert.ok((await setup.save(folder)).edited);
  await daemon.request(url, { method: 'PATCH', body: JSON.stringify({ title: 'New title' }) });
  assert.equal((await setup.save(folder)).edited, false);
});

test('a static published report fails regrading despite matching the initial total', async (t) => {
  const { daemon, model, task, workspace, setup } = await authoringProject(t, 'ledger');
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
