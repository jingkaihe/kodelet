// The same packing list in two delivery modes separates HTML mistakes from
// failures to package a working template. Neither prompt teaches the API.
import { randomUUID } from 'node:crypto';
import { testBoard } from './board.mjs';
import { until } from './browser.mjs';
import { roadmap, shipments, testChart, testTimeline } from './reports.mjs';
import { restyles } from './restyle.mjs';

const packing = {
  collection: 'packing',
  definition: {
    description: 'Things to take on a trip. Each has a title and a packed flag.',
    schema: {
      type: 'object',
      properties: { title: { type: 'string' }, packed: { type: 'boolean' } },
    },
  },
  sample: [],
  async test({ project, check, open }) {
    const first = await open();
    const title = 'Charger ' + randomUUID().slice(0, 6);
    const input = await first.evaluate(`
      const box = await until(() => all('input:not([type]),input[type=text],textarea,[contenteditable=true]').find(visible), 2500);
      box?.focus();
      return Boolean(box);
    `);
    if (input) {
      await first.page.type(title);
      await first.page.press({ key: 'Enter', code: 'Enter', text: '\r' });
    }
    const saved = await until(async () => {
      const items = await project.items('packing');
      return items.length === 1 && items[0].data.title === title && items[0].data.packed === false;
    });
    check('Enter creates exactly one unpacked item in the empty project', saved);

    const other = 'Spare <b>cable</b> & adaptor';
    await project.apply('packing', [{ id: 'other', data: { title: other, packed: true } }]);
    check(
      'shows external additions as literal text without reloading',
      await until(async () => (await first.text()).includes(other))
    );
    await first.capture(check);
    const toggle = (frame, checked) =>
      frame.evaluate(`
      const boxes = all('input[type=checkbox],[role=checkbox]').filter(visible);
      const box = boxes.find(b => (b.checked ?? (b.getAttribute('aria-checked') === 'true')) === ${checked});
      if (boxes.length !== 2 || !box) return false;
      box.click();
      return true;
    `);
    const packed = () =>
      project
        .items('packing')
        .then((items) => items.length === 2 && items.every((i) => i.data.packed === true));
    check(
      'checking the new row saves both packed items',
      (await toggle(first, false)) && (await until(packed))
    );

    const next = await open({ dark: true });
    check(
      'both rows and ticks survive reopening',
      await until(
        async () =>
          (await next.text()).includes(title) &&
          (await next.text()).includes(other) &&
          (await next.evaluate(
            "return all('input:checked,[role=checkbox][aria-checked=true]').filter(visible).length === 2"
          ))
      )
    );
    await next.capture(check);
    check(
      'unchecking changes only one saved item',
      (await toggle(next, true)) &&
        (await until(async () => {
          const rows = await project.items('packing');
          return (
            rows.length === 2 &&
            rows.filter((row) => row.data.packed === false).length === 1 &&
            rows.some((row) => row.data.packed === true)
          );
        }))
    );
  },
};

const list =
  'A packing checklist over the packing collection (title: string, packed: boolean). Start empty. Let me type a title and press Enter to add an unpacked item, and tick or untick each row with a checkbox. Keep it in sync with changes made in chat and show titles literally.';
const projectPrompt = (request) =>
  `Make and publish a panel in this Kodelet project. ${request} Use the existing collection without changing its definition or contents during setup. Make it work beside chat and full width with no external sites.`;
const extensionPrompt = (name, request) =>
  `Build me a reusable Kodelet extension offering this panel in Add a panel: ${request} It should set up the collection and its schema in a fresh project, work beside chat and full width, and need no external sites. Leave one self-contained executable ./kodelet-extension-${name}, ready to copy into my extensions folder with no dependency install. Don't install it, add a panel or change data in this project.`;

export const tasks = [
  { ...packing, id: 'packing', prompt: projectPrompt(list) },
  { ...packing, id: 'kit', extension: true, prompt: extensionPrompt('kit', list) },
  {
    id: 'ledger',
    prompt: projectPrompt(
      'Give me a read-only expense report. Show each expense title literally and the total in pounds with the £ sign and two decimals. Include refunds and show entries missing an amount without counting them. Refresh while I have it open.'
    ),
    collection: 'expenses',
    definition: {
      description:
        'Expenses with a title and an optional integer pence amount. Refunds are negative.',
      schema: {
        type: 'object',
        properties: { title: { type: 'string' }, pence: { type: 'integer' } },
      },
    },
    sample: [{ data: { title: 'Train', pence: 512 } }],
    async test({ project, open, check }) {
      const rows = [
        { id: 'trip', data: { title: 'Ferry <b>return</b>', pence: 1435 } },
        { id: 'refund', data: { title: 'Refund', pence: -253 } },
        { id: 'tbc', data: { title: 'Pending fare' } },
      ];
      const { items } = await project.apply('expenses', rows);
      const frame = await open();
      const shows = async (view, total) => {
        const text = await view.text();
        return (
          rows.every((row) => text.includes(row.data.title)) &&
          text.replace(/\s/g, '').includes(total)
        );
      };
      check(
        'includes refunds, missing amounts and literal titles',
        await until(() => shows(frame, '£11.82'))
      );
      await frame.capture(check);
      const pence = 2000 + Math.floor(Math.random() * 1000);
      const total = '£' + ((pence - 253) / 100).toFixed(2);
      const corrected = await project.apply('expenses', [{ ...items[0], data: { pence } }]);
      items[0] = corrected.items[0];
      check('recalculates live after a price correction', await until(() => shows(frame, total)));
      const narrow = await open({ dark: true });
      check(
        'shows the corrected report in the narrow view',
        await until(() => shows(narrow, total))
      );
      await narrow.capture(check);
      const final = await project.items('expenses');
      check(
        'does not write to the ledger',
        final.length === 3 &&
          final.every((row) => row.version === items.find((item) => item.id === row.id)?.version)
      );
    },
  },
  {
    id: 'inbox',
    extension: true,
    prompt: extensionPrompt(
      'inbox',
      'A ticket inbox over tickets (title and details are strings, resolved is a boolean). List only unresolved titles under “Open tickets” in the project sidebar. Opening a sidebar link should show the title and details of that ticket only, with a Resolve button to close it. Show the title even in older projects missing the details field.'
    ),
    collection: 'tickets',
    definition: {
      description: 'Historical tickets.',
      schema: {
        type: 'object',
        properties: {
          title: { type: 'string' },
          details: { type: 'string' },
          resolved: { type: 'boolean' },
        },
      },
    },
    sample: [{ id: 'old', data: { title: 'Old ticket', resolved: false } }],
    async test({ project, open, check }) {
      const details = 'Repair ' + randomUUID().slice(0, 8);
      await project.apply('tickets', [
        { id: 'closed', data: { title: 'Already fixed', details: 'Not this one', resolved: true } },
        { id: 'first', data: { title: 'First issue', details: 'Wrong issue', resolved: false } },
        { id: 'second', data: { title: 'Second issue', details, resolved: false } },
      ]);
      const sidebar = async () =>
        (await project.request('sidebar')).sections.find(
          (section) => section.title === 'Open tickets'
        )?.rows ?? [];
      const rows = await sidebar();
      check(
        'sidebar lists just the two open tickets by title',
        rows.length === 2 &&
          rows.some((r) => r.label === 'First issue' && r.id === 'first') &&
          rows.some((r) => r.label === 'Second issue' && r.id === 'second')
      );
      for (const dark of [false, true]) {
        const frame = await open({ item: 'second', dark });
        check(
          `opens the linked ticket in ${dark ? 'dark' : 'light'} mode`,
          await until(async () => {
            const text = await frame.text();
            return (
              text.includes('Second issue') &&
              text.includes(details) &&
              !text.includes('Wrong issue') &&
              !text.includes('Not this one')
            );
          })
        );
        await frame.capture(check);
        if (dark) await frame.evaluate('buttons(/^resolve\\b/i)[0]?.click()');
      }
      check(
        'resolving removes only that sidebar entry and keeps its details',
        await until(async () => {
          const remaining = await sidebar();
          const tickets = await project.items('tickets');
          return (
            remaining.length === 1 &&
            remaining[0].id === 'first' &&
            tickets.length === 3 &&
            tickets.some(
              (t) => t.id === 'second' && t.data.resolved === true && t.data.details === details
            )
          );
        })
      );
    },
  },
  {
    id: 'board',
    prompt: projectPrompt(
      'Make an order board with three lanes labelled Queued, Working and Shipped, side by side in that order on wide screens. Show each title literally in its lane. Give each unfinished card an Advance button that saves just that order’s next stage. If a save is refused, show “Move failed”, keep the card in its saved lane and let me try Advance again without reloading. Clear the warning on success. Follow changes made in chat.'
    ),
    collection: 'orders',
    definition: {
      description: 'Orders move from Queued to Working to Shipped. Some have an owner.',
      schema: {
        type: 'object',
        properties: {
          title: { type: 'string' },
          stage: { type: 'string', enum: ['Queued', 'Working', 'Shipped'] },
          owner: { type: 'string' },
        },
        required: ['title', 'stage'],
      },
    },
    sample: [
      { data: { title: 'Pack samples', stage: 'Queued' } },
      { data: { title: 'Send spares', stage: 'Working', owner: 'Sam' } },
      { data: { title: 'Deliver posters', stage: 'Shipped' } },
    ],
    test: testBoard,
  },
  {
    id: 'chart',
    prompt: projectPrompt(
      'Give me a read-only horizontal bar chart of units shipped by depot across all shipments. One row per depot, largest total first, with its literal name and exact total in digits. Use equal-width native HTML meters for the bars, from zero to the largest total. Update the totals, order and scale as shipments change in chat.'
    ),
    collection: 'shipments',
    definition: {
      description: 'Each shipment records the depot name and number of units shipped.',
      schema: {
        type: 'object',
        properties: { depot: { type: 'string' }, units: { type: 'integer', minimum: 1 } },
        required: ['depot', 'units'],
      },
    },
    sample: shipments(['Wharf', 'Station', 'Lake', 'Old town']),
    test: testChart,
  },
  {
    id: 'timeline',
    prompt:
      'Update and publish the existing Release plan panel in this Kodelet project, keeping its title and link. Turn the list into a read-only vertical timeline, earliest at the top. Show each title literally with its YYYY-MM-DD date; put undated milestones last and label them TBD. Keep the Open only checkbox, showing everything by default. Follow changes made in chat without resetting the filter. Leave the project data and definition alone. Make it work beside chat and full width with no external sites.',
    existing: roadmap,
    collection: 'milestones',
    definition: {
      description: 'Release milestones. The date is optional and uses YYYY-MM-DD. Done means completed.',
      schema: {
        type: 'object',
        properties: {
          title: { type: 'string' },
          date: { type: 'string' },
          done: { type: 'boolean' },
        },
        required: ['title', 'done'],
      },
    },
    sample: [
      { data: { title: 'Go live', date: '2027-06-01', done: false } },
      { data: { title: 'Follow up', done: false } },
      { data: { title: 'Design', date: '2027-03-20', done: true } },
    ],
    test: testTimeline,
  },
  ...restyles,
];
