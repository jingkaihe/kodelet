// Start with working, deliberately opinionated panels. Ask for a restyle,
// not a particular palette. Only the visual judge scores colour choices.
import { until } from './browser.mjs';
import { unchanged } from './project.mjs';

const standings = {
  name: 'standings',
  title: 'League standings',
  html: `<!doctype html>
<style>
  body { padding: 18px; font-family: system-ui }
  table { width: 100%; border-spacing: 0 5px }
  th, td { padding: 10px; text-align: left }
  td:first-child { border-left: 6px solid transparent }
  tr[data-zone="Champions"] td:first-child { border-color: #3381e0 }
  tr[data-zone="Europa"] td:first-child { border-color: #e98b18 }
  tr[data-zone="Relegation"] td:first-child { border-color: #cd4141 }
</style>
<h2>League standings</h2>
<table>
  <thead><tr><th>Club</th><th>Points</th><th>Zone</th></tr></thead>
  <tbody></tbody>
</table>
<script>
  const body = document.querySelector('tbody');
  kodelet.items.watch('clubs', items => {
    body.replaceChildren();
    for (const {data} of [...items].sort((a,b) => b.data.points - a.data.points)) {
      const row = body.insertRow();
      row.dataset.zone = data.zone;
      for (const value of [data.club, data.points, data.zone]) row.insertCell().textContent = value;
    }
  });
</script>`,
};

const districts = {
  name: 'districts',
  title: 'Package map',
  html: `<!doctype html>
<style>
  body { padding: 16px; font-family: system-ui }
  main { display: grid; grid-template-columns: repeat(auto-fit, minmax(130px, 1fr)); gap: 8px }
  article { padding: 16px; border-radius: 12px; background: #ccc; color: #16202a }
  [data-area="Web"] { background: #94daf5 }
  [data-area="Storage"] { background: #efbe89 }
  [data-area="Runtime"] { background: #b6db85 }
  [data-area="Tools"] { background: #c0acee }
  strong { display: block }
</style>
<h2>Package map</h2>
<main></main>
<script>
  kodelet.items.watch('packages', items => {
    const sorted = [...items].sort((a,b) => a.data.name.localeCompare(b.data.name));
    document.querySelector('main').replaceChildren(...sorted.map(({data}) => {
      const tile = document.createElement('article');
      tile.dataset.area = data.area;
      const label = document.createElement('strong');
      label.textContent = data.name;
      tile.append(label, data.area + ' · ' + data.files + ' files');
      return tile;
    }));
  });
</script>`,
};

// Require a visible label, not a tooltip or colour alone. Look for each
// record inside its own row or tile, independent of the chosen markup.
function shows(frame, records, table) {
  return frame.evaluate(String.raw`
    const records = ${JSON.stringify(records)};
    const elements = all('${table ? 'tr,[role=row]' : 'body *'}').filter(visible);
    // "logs" also occurs inside "dialogs".
    const names = records.map(([name]) => new RegExp('\\b' + RegExp.escape(name) + '\\b'));
    const boxes = records.map(([, count, group], index) => {
      const row = elements.findLast(e => {
        const text = e.innerText ?? '';
        return text.toLowerCase().includes(group.toLowerCase()) &&
          text.split(/\D+/).includes(String(count)) &&
          names.every((pattern, i) => pattern.test(text) === (i === index));
      });
      return row?.getBoundingClientRect();
    });
    if (!boxes.every(Boolean)) return false;
    if (${table}) return boxes.slice(1).every((box, i) => box.top >= boxes[i].bottom - 1);
    return innerWidth < 600 || boxes.some(a => boxes.some(b =>
      b.left >= a.right - 1 && a.top < b.bottom && b.top < a.bottom));
  `);
}

function restyle({ existing, collection, fields, groups, request, sample, records, correction }) {
  const [name, count, group] = fields;
  const item = ([label, value, category]) => ({
    data: { [name]: label, [count]: value, [group]: category },
  });
  const table = existing === standings;
  return {
    id: existing.name,
    existing,
    collection,
    prompt: `Restyle and republish the existing ${existing.title} panel so it fits Kodelet's Web UI better. Keep its title and link. ${request} Keep it read-only and live as the data changes. Leave the project data and definition alone. Make it work beside chat and full width with no external sites.`,
    definition: {
      description: existing.title,
      schema: {
        type: 'object',
        properties: {
          [name]: { type: 'string' },
          [count]: { type: 'integer' },
          [group]: { type: 'string', enum: groups },
        },
        required: fields,
      },
    },
    sample: sample.map(item),
    async test({ project, open, check }) {
      // Apply returns IDs and versions in submission order, not the row data.
      const input = records.toReversed();
      const { items } = await project.apply(collection, input.map(item));
      const frame = await open();
      check(
        'pairs every name, value and group in the requested layout',
        await until(() => shows(frame, records, table))
      );
      await frame.capture(check);
      const phone = await open({ dark: true });
      check('keeps the group labels on a phone', await until(() => shows(phone, records, table)));
      await phone.capture(check);

      const target = items[input.findIndex(([label]) => label === correction[0])];
      const { items: updated } = await project.apply(collection, [
        { ...target, ...item(correction) },
      ]);
      const revised = records.map((row) => (row[0] === correction[0] ? correction : row));
      if (table) revised.sort((a, b) => b[1] - a[1]);
      check(
        'updates the changed value and group together without reloading',
        await until(() => shows(phone, revised, table))
      );
      check('does not write to ' + collection, await unchanged(project, collection, items, updated));
    },
  };
}

export const restyles = [
  restyle({
    existing: standings,
    collection: 'clubs',
    fields: ['club', 'points', 'zone'],
    groups: ['Champions', 'Europa', 'Mid-table', 'Relegation'],
    request: 'Keep the table in descending points order, showing each club name literally with its points and zone name.',
    sample: [
      ['City', 42, 'Champions'], ['Town', 35, 'Europa'], ['Vale', 32, 'Mid-table'],
      ['Rovers', 27, 'Relegation'],
    ],
    records: [
      ['Albion', 48, 'Champions'], ['Athletic', 43, 'Champions'], ['Rangers', 42, 'Europa'],
      ['Port & Vale', 41, 'Europa'], ['Forest', 37, 'Mid-table'], ['Spartans', 35, 'Mid-table'],
      ['United', 29, 'Relegation'], ['Wanderers', 25, 'Relegation'],
    ],
    correction: ['Forest', 44, 'Champions'],
  }),
  restyle({
    existing: districts,
    collection: 'packages',
    fields: ['name', 'files', 'area'],
    groups: ['Web', 'Storage', 'Runtime', 'Tools'],
    request: 'Keep the tile grid with multiple columns on wide screens. Show each package name literally with its file count and area name.',
    sample: [
      ['commands', 19, 'Tools'], ['chat', 31, 'Web'], ['events', 21, 'Storage'],
      ['runner', 46, 'Runtime'],
    ],
    records: [
      ['adapters', 31, 'Storage'], ['bridge', 12, 'Runtime'], ['cli', 27, 'Tools'],
      ['dialogs', 22, 'Web'], ['editor', 38, 'Web'], ['formats', 16, 'Tools'],
      ['jobs', 46, 'Runtime'], ['logs', 19, 'Storage'], ['panels', 52, 'Web'],
      ['scripts', 14, 'Tools'], ['sessions', 24, 'Storage'], ['workers', 35, 'Runtime'],
    ],
    correction: ['bridge', 28, 'Web'],
  }),
];
