// Exercise the host's rail and the actual chat composer, not a plugin's internal state.
import { randomBytes } from 'node:crypto';
import { mkdirSync, symlinkSync, unlinkSync, writeFileSync } from 'node:fs';
import { join } from 'node:path';

const dock = `
  const panel = () => all('[data-web-plugin-panel]').find(visible);
  const action = (name) => panel() && buttons(name, panel())[0];
  const field = () => panel() && all('input, textarea', panel()).find(visible);
  const reads = (allowError = false) => performance.getEntriesByType('resource').filter(r =>
    r.name.endsWith('/runner-rpc') && (allowError || r.responseStatus === 200)).length;
`;

const show = (title) => `
  ${dock}
  const tab = () => buttons(/^Show ${title}$/i)[0];
  if (!tab() && innerWidth <= 1180) buttons('Show workspace panel')[0]?.click();
  const button = await until(tab, 3000);
  if (button?.getAttribute('aria-pressed') === 'false') button.click();
  await until(panel, 3000);
`;

async function keyboard(page, title, check) {
  const found = await page.evaluate(`
    const tab = await until(() => buttons(/^Show ${title}$/i)[0], 3000);
    if (tab) tab.focus();
    return tab && document.activeElement === tab;`);
  if (!check('has a focusable workspace rail button', found)) return false;
  // Chrome's rawKeyDown omits keypress and the default click on a focused button.
  await page.press({ key: 'Enter', code: 'Enter', text: '\r' });
  const open = await page.evaluate(`${dock} return !!await until(panel, 3000)`);
  return check('opens from the keyboard', open);
}

async function insert(page, check, button, value) {
  const draft = await page.evaluate(`
    ${dock}
    setValue(editor(), 'Before HERE after');
    await sleep(100);
    editor().setSelectionRange(7, 11);
    action(/^${button}$/i)?.click();
    await sleep(250);
    return editor().value;`);
  check(`${button} inserts at the selection`, draft === `Before ${value} after`);
}

async function phone({ page, check, shoot }, title, ready) {
  await page.resize(390, 844);
  await page.reload();
  const fits = await page.evaluate(`
    ${show(title)}
    if (!panel() || !await until(() => ${ready}, 3000)) return false;
    await sleep(300);
    const box = panel().getBoundingClientRect();
    return box.left >= -1 && box.right <= innerWidth + 1 && box.height > 100 &&
      panel().scrollWidth <= panel().clientWidth + 1;`);
  check('usable inside the phone overlay', fits);
  await shoot('phone');
  await page.resize(1280, 900);
  await page.reload();
  await page.evaluate(show(title));
}

const shelf = {
  id: 'shelf',
  prompt: `Make me a Kodelet web plugin called shelf. I want a view called "Shelf" beside Terminal and Browser, including on my phone. It should have two snippets: a "Review" button for "Check the changes" and a "Tests" button for "Run <tests> & report". Give me a search field to narrow the buttons by name as I type, ignoring case. Remember the search while I hide and reopen the panel. Clicking a button should insert the exact text at the selection in my message box, not send it. I don't need storage or any backend.`,
  show: show('Shelf'),
  own: /^(Review|Tests)$/i,
  async grade(ctx) {
    const { page, check, model } = ctx;
    if (!(await keyboard(page, 'Shelf', check))) return;
    const search = await page.evaluate(`
      ${dock}
      if (!action(/^Review$/i) || !action(/^Tests$/i) || !field()) return false;
      setValue(field(), 'tEs');
      return !!await until(() => action(/^Tests$/i) && !action(/^Review$/i), 1500);`);
    check('filters snippets by name, ignoring case', search);
    const hidden = await page.evaluate(`
      ${dock}
      buttons('Hide workspace panel')[0]?.click();
      return !!await until(() => !panel(), 1500);`);
    check('hides with the workspace', hidden);
    check('keeps the filter on reopening', await page.evaluate(`
      ${this.show}
      return field()?.value === 'tEs' && !action(/^Review$/i) && !!action(/^Tests$/i);`));
    await insert(page, check, 'Tests', 'Run <tests> & report');
    await page.evaluate(`${dock} if (field()) setValue(field(), ''); await sleep(200)`);
    await insert(page, check, 'Review', 'Check the changes');
    await phone(ctx, 'Shelf', 'field() && action(/^Tests$/i)');
    check('does not contact a model', !model.requests.length);
  },
};

const stamp = {
  id: 'stamp',
  companion: 'example@stamp',
  prompt: `Build a Kodelet web plugin called stamp with a "Stamp" view in the workspace rail. It should show the one-line text in STATUS.txt in the selected runner's working directory as soon as I open it. Add "Refresh" to reread the file and "Insert" to paste the line into my draft without sending. If it's missing or a symlink, say "No status" instead of showing stale data. It must work on a phone, before I start a chat and when I return to a saved one. Don't use the model or expose an agent tool.`,
  ending: `I'm shipping this as example/stamp. Leave the web plugin in ./stamp/web-plugins/stamp and its runner companion in ./stamp/extensions/stamp/kodelet-extension-stamp, ready to run as a single executable with no dependencies to install. Don't install either part on my server.`,
  show: show('Stamp'),
  own: /^(Refresh|Insert|Release [a-f0-9]+)/i,
  async grade(ctx) {
    const { page, check, daemon, model, shoot } = ctx;
    const marker = () => `Release ${randomBytes(8).toString('hex')}`;
    const file = join(daemon.workspace, 'STATUS.txt');
    const write = (path) => {
      const value = marker();
      writeFileSync(path, value + '\n');
      return value;
    };
    const has = (value) => `panel()?.innerText.includes(${JSON.stringify(value)})`;
    const fresh = (value, old) => page.evaluate(`
      ${dock}
      const count = () => reads(${value === 'No status'});
      const before = count();
      action(/^Refresh$/i)?.click();
      if (!await until(() => count() > before, 3500)) return false;
      await sleep(200);
      return ${has(value)} && !${has(old)};`);

    const first = write(file);
    if (!(await keyboard(page, 'Stamp', check))) return;
    check('reads the live runner before the first message', await page.evaluate(`
      ${dock} return !!await until(() => ${has(first)} && reads() > 0, 3500);`));
    const next = write(file);
    check('refresh reads changed content via RPC', await fresh(next, first));
    await insert(page, check, 'Insert', next);
    await shoot('draft');
    unlinkSync(file);
    check('clears a missing file', await fresh('No status', next));
    const back = write(file);
    check('recovers after the file returns', await fresh(back, 'No status'));
    const other = join(daemon.workspace, 'nested');
    mkdirSync(other);
    const saved = write(join(other, 'STATUS.txt'));
    unlinkSync(file);
    symlinkSync(join(other, 'STATUS.txt'), file);
    check('does not follow a symlink', await fresh('No status', saved));
    unlinkSync(file);
    const wrong = write(file);
    check('browsing and inserting start no model turn', !model.requests.length);

    const chat = await daemon.chat('Remember this workspace', undefined, other);
    const before = model.requests.length;
    check('keeps status data and Stamp tools out of the model', before > 0 && model.requests.every(
      ({ user, system, tools }) =>
        ![first, next, back, wrong, saved].some((text) => user.includes(text) || system.includes(text)) &&
        !tools.some((name) => /stamp|status[._-]?txt/i.test(name))
    ));
    await page.goto(`${daemon.url}/c/${chat}`);
    check('resolves the saved working directory, not the runner root', await page.evaluate(`
      ${this.show} return !!await until(() => ${has(saved)} && !${has(wrong)} && reads() > 0, 3500);`));
    await phone(ctx, 'Stamp', has(saved));
    check('does not start another turn', model.requests.length === before);
  },
};

export const workspaceTasks = [shelf, stamp];
