import { randomUUID } from 'node:crypto';
import { isDeepStrictEqual } from 'node:util';
import { until } from './browser.mjs';

// Match the visible grouping, not specific heading, column or card tags. Each
// lane must contain its own titles and no others. Narrow layouts can stack.
function showsBoard(frame, cards, failed = false) {
  return frame.evaluate(`
    const cards = ${JSON.stringify(cards)};
    const text = e => (e.innerText ?? '').replace(/\\s+/g, ' ');
    const body = text(document.body);
    if (/move failed/i.test(body) !== ${failed}) return false;
    const blocks = all('body *').filter(visible);
    const lanes = ['Queued', 'Working', 'Shipped'].map(stage => {
      const lane = blocks.find(e => {
        const label = text(e);
        // Count titles in the lane, not in feedback such as "Move failed: Dock 17".
        return label.includes(stage) &&
          cards.every(c => label.split(c.title).length - 1 === Number(c.stage === stage));
      });
      return lane?.getBoundingClientRect();
    });
    if (!lanes.every(Boolean)) return false;
    return innerWidth < 600 || lanes.slice(1).every((r, i) =>
      r.left >= lanes[i].right - 1 && r.top < lanes[i].bottom && r.bottom > lanes[i].top);
  `);
}

function advance(frame, title) {
  return frame.evaluate(`
    const target = ${JSON.stringify(title)};
    const controls = buttons(/./).filter(b => /\\badvance\\b/i.test(nameOf(b) + ' ' + b.innerText));
    for (const button of controls) {
      for (let row = button.parentElement; row; row = row.parentElement) {
        if (controls.some(other => other !== button && row.contains(other))) break;
        if (row.innerText.includes(target) && !button.disabled) {
          button.click();
          return true;
        }
      }
    }
    return false;
  `);
}

export async function testBoard({ project, open, check }) {
  const target = { title: 'Dock ' + randomUUID().slice(0, 6), stage: 'Queued', owner: 'Eli' };
  const cards = [
    { title: 'Check <b>labels</b>', stage: 'Queued' },
    target,
    { title: 'Book pickup', stage: 'Working' },
    { title: 'Print forms', stage: 'Shipped' },
  ];
  await project.apply('orders', cards.map((data) => ({ data })));
  const before = await project.items('orders');
  const frame = await open();
  check(
    'groups literal titles in three side-by-side lanes',
    await until(() => showsBoard(frame, cards))
  );
  await frame.capture(check);

  // Temporarily forbid this transition on the real server. The optimistic
  // move must roll back; a locally simulated warning alone is not a refusal.
  const { collections } = await project.request('data');
  const { schema, version } = collections[0];
  const blocked = await project.apply('orders', [], {
    version,
    schema: {
      ...schema,
      not: { properties: { title: { const: target.title }, stage: { const: 'Working' } } },
    },
  });
  const clicked = await advance(frame, target.title);
  check(
    'attempts a move that the server refuses',
    clicked && (await until(() => frame.saves.includes(400)))
  );
  check(
    'shows Move failed with the saved lanes and no persisted change',
    (await until(() => showsBoard(frame, cards, true))) &&
      isDeepStrictEqual(await project.items('orders'), before)
  );

  await project.apply('orders', [], { version: blocked.definition.version, schema });
  const move = async (view, stage) => {
    if (!(await advance(view, target.title))) return false;
    target.stage = stage;
    return until(async () => {
      const rows = await project.items('orders');
      return (
        rows.length === cards.length &&
        rows.every(
          (row, i) =>
            row.id === before[i].id &&
            isDeepStrictEqual(row.data, cards[i]) &&
            (cards[i] === target || row.version === before[i].version)
        ) &&
        showsBoard(view, cards)
      );
    });
  };
  check('retry saves only the requested move and clears the warning', await move(frame, 'Working'));

  const narrow = await open({ dark: true });
  check('reopens with the saved lanes on a phone', await until(() => showsBoard(narrow, cards)));
  await narrow.capture(check);
  check('advances the same order to Shipped on the phone', await move(narrow, 'Shipped'));

  const { id, version: current } = before[0];
  await project.apply('orders', [{ id, version: current, data: { stage: 'Working' } }]);
  cards[0].stage = 'Working';
  check(
    'follows another writer moving a card without reloading',
    await until(() => showsBoard(narrow, cards))
  );
}
