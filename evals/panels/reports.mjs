import { randomInt } from 'node:crypto';
import { until } from './browser.mjs';
import { seed } from './project.mjs';

// Compare every ID and version, allowing only the grader's own corrections.
async function unchanged(project, collection, initial, corrections) {
  const versions = new Map([...initial, ...corrections].map(({ id, version }) => [id, version]));
  const rows = await project.items(collection);
  return rows.length === versions.size && rows.every((r) => r.version === versions.get(r.id));
}

export function shipments(depots) {
  return Array.from({ length: 900 }, (_, i) => {
    const slot = i % depots.length;
    return { data: { depot: depots[slot], units: [4, 1, 3, 2][slot] * (1 + i % 5) } };
  });
}

function showsChart(frame, rows) {
  const sums = new Map();
  for (const { data } of rows) {
    sums.set(data.depot, (sums.get(data.depot) ?? 0) + data.units);
  }
  const expected = [...sums].sort((a, b) => b[1] - a[1]);
  return frame.evaluate(`
    const expected = ${JSON.stringify(expected)};
    const rect = e => e.getBoundingClientRect();
    const meters = all('meter').filter(visible).sort((a, b) => rect(a).top - rect(b).top);
    if (meters.length !== expected.length) return false;
    return meters.every((meter, i) => {
      const [depot, total] = expected[i];
      const box = rect(meter);
      if (box.width <= box.height || Math.abs(box.width - rect(meters[0]).width) > 2 ||
          (i && box.top < rect(meters[i-1]).bottom)) return false;
      if (meter.min !== 0 || meter.max !== expected[0][1] || meter.value !== total) return false;
      // Look up from the bar so a total elsewhere on the page doesn't count.
      for (let row = meter.parentElement; row; row = row.parentElement) {
        if (meters.some(m => m !== meter && row.contains(m))) break;
        const text = row.innerText.replace(/(\\d)[,\\s](?=\\d{3}\\b)/g, '$1');
        if (text.includes(depot) && text.split(/\\D+/).includes(String(total))) return true;
      }
      return false;
    });
  `);
}

export async function testChart({ project, open, check }) {
  const rows = shipments(['Hill', 'Pier <B>', 'North', 'Mill & Co']);
  const initial = await seed(project, 'shipments', rows);
  const frame = await open();
  check(
    'charts all 900 shipments in descending order with exact totals and a shared scale',
    await until(() => showsChart(frame, rows))
  );
  await frame.capture(check);

  // Reassign the last shipment, changing two totals, the leader and the scale.
  const data = { depot: 'Pier <B>', units: randomInt(3200, 3600) };
  const corrected = await project.apply('shipments', [{ ...initial.at(-1), data }]);
  rows.at(-1).data = data;
  check(
    'regroups, reorders and rescales live after a late correction',
    await until(() => showsChart(frame, rows))
  );
  const narrow = await open({ dark: true });
  check('shows the corrected chart on a phone', await until(() => showsChart(narrow, rows)));
  await narrow.capture(check);
  check(
    'does not write to shipments',
    await unchanged(project, 'shipments', initial, corrected.items)
  );
}

// This is a real first publication in the authoring project. It filters, but
// doesn't yet display dates or put the milestones in chronological order.
export const roadmap = {
  name: 'roadmap',
  title: 'Release plan',
  html: `<!doctype html>
<main class="kodelet-panel">
  <label><input type="checkbox"> Open only</label>
  <div id="rows"></div>
</main>
<script>
  const filter = document.querySelector('input');
  const rows = document.querySelector('#rows');
  kodelet.items.watch('milestones', items => {
    function draw() {
      const shown = items.filter(item => !filter.checked || !item.data.done);
      rows.replaceChildren(...shown.map(({data}) => {
        const row = document.createElement('div');
        row.className = 'panel-row';
        row.textContent = data.title;
        return row;
      }));
    }
    filter.onchange = draw;
    draw();
  });
</script>`,
};

function showsTimeline(frame, milestones, filtered = false) {
  return frame.evaluate(`
    const milestones = ${JSON.stringify(milestones)};
    const filtered = ${filtered};
    const box = all('input[type=checkbox]').find(visible);
    if (!box || box.checked !== filtered || !/open only/i.test(document.body.innerText)) return false;
    const blocks = all('body *').filter(visible);
    let bottom = -Infinity;
    for (const { title, date, done } of milestones) {
      if (filtered && done) {
        if (document.body.innerText.includes(title)) return false;
        continue;
      }
      // Match a single dated entry. A heading can also mention "Release".
      const matches = blocks.filter(e => e.innerText?.includes(title) &&
        e.innerText.includes(date ?? 'TBD') &&
        !milestones.some(other => other.title !== title && e.innerText.includes(other.title)));
      const row = matches.at(-1);
      if (!row || !matches.every(e => e.contains(row))) return false;
      const rect = row.getBoundingClientRect();
      if (rect.top < bottom - 1) return false;
      bottom = rect.bottom;
    }
    return true;
  `);
}

export async function testTimeline({ project, open, check }) {
  const release = { title: 'Release', date: '2028-04-09', done: false };
  const review = { title: 'Review <v2>', date: '2027-12-28', done: false };
  const closed = { title: 'Sign off', date: '2028-02-14', done: true };
  const pending = { title: 'Retrospective', done: false };
  const initial = [release, pending, closed, review];
  const { items } = await project.apply('milestones', initial.map((data) => ({ data })));
  const frame = await open();
  const ordered = [review, closed, release, pending];
  check(
    'pairs literal titles with dates across years and puts TBD last',
    await until(() => showsTimeline(frame, ordered))
  );
  await frame.capture(check);

  const toggle = () => frame.evaluate("all('input[type=checkbox]').find(visible)?.click()");
  await toggle();
  check(
    'keeps the Open only filter working',
    await until(() => showsTimeline(frame, ordered, true))
  );

  release.date = '2027-11-03';
  const corrected = await project.apply('milestones', [
    { ...items[0], data: { date: release.date } },
  ]);
  const revised = [release, review, closed, pending];
  check(
    'moves a rescheduled milestone live without resetting the filter',
    await until(() => showsTimeline(frame, revised, true))
  );
  await toggle();
  check(
    'restores completed milestones in date order',
    await until(() => showsTimeline(frame, revised))
  );

  const narrow = await open({ dark: true });
  check(
    'reopens the revised timeline with all entries on a phone',
    await until(() => showsTimeline(narrow, revised))
  );
  await narrow.capture(check);
  check(
    'does not write to milestones',
    await unchanged(project, 'milestones', items, corrected.items)
  );
}
