// Whether a plugin looks like part of the page. Agents rarely look at what they made.

const inspect = (own) => `
  const numbers = (value) => (value.match(/[\\d.]+/g) ?? []).map(Number);
  const canvas = document.createElement('canvas').getContext('2d', { willReadFrequently: true });
  // Resolves any CSS color, including color-mix() and system colors.
  const color = (value) => { canvas.clearRect(0, 0, 1, 1); canvas.fillStyle = value; canvas.fillRect(0, 0, 1, 1); const [r, g, b, a] = canvas.getImageData(0, 0, 1, 1).data; return [r, g, b, a / 255]; };
  const over = (top, under) => top.slice(0, 3).map((c, i) => c * top[3] + under[i] * (1 - top[3]));
  const behind = (element) => {
    const layers = [];
    for (let e = element; e; e = e.parentElement) layers.push(color(getComputedStyle(e).backgroundColor));
    return layers.reverse().reduce((under, layer) => over(layer, under), color(getComputedStyle(document.body).backgroundColor).slice(0, 3));
  };
  const light = (rgb) => { const [r, g, b] = rgb.map((c) => { const v = c / 255; return v <= 0.03928 ? v / 12.92 : ((v + 0.055) / 1.055) ** 2.4; }); return 0.2126 * r + 0.7152 * g + 0.0722 * b; };
  const contrast = (a, b) => { const [x, y] = [light(a), light(b)].sort((m, n) => n - m); return (x + 0.05) / (y + 0.05); };
  const mine = all('body *').filter((e) => visible(e) && !e.closest('.conversation-list, .chat-tabs-header, .composer-editor') && ${own}.test((e.innerText ?? '').trim()) && ![...e.children].some((child) => ${own}.test((child.innerText ?? '').trim())));
  const describe = (e) => (e.innerText ?? '').trim().slice(0, 30);
  const report = { found: mine.length, large: [], faint: [], stretched: [], bright: [] };
  const dark = getComputedStyle(document.documentElement).colorScheme.includes('dark');
  for (const e of mine) {
    const style = getComputedStyle(e);
    if (parseFloat(style.fontSize) > 14.5) report.large.push(describe(e) + ' ' + style.fontSize);
    const under = behind(e);
    const opacity = (() => { let o = 1; for (let p = e; p; p = p.parentElement) o *= Number(getComputedStyle(p).opacity); return o; })();
    const [r, g, b, a] = color(style.color);
    const ratio = contrast(over([r, g, b, a * opacity], under), under);
    if (!e.closest(':disabled, [aria-disabled=true]') && ratio < 4) report.faint.push(describe(e) + ' ' + ratio.toFixed(1));
    const button = e.closest('button');
    // One can fill a small dialog, but not the message box.
    if (button && button.getBoundingClientRect().width > 500) report.stretched.push(describe(button));
    if (dark && light(under) > 0.45 && !button) report.bright.push(describe(e));
    if (dark) for (let p = e.parentElement; p && p !== document.body; p = p.parentElement) {
      const box = p.getBoundingClientRect();
      const own = color(getComputedStyle(p).backgroundColor);
      if (own[3] > 0.8 && light(own) > 0.45 && box.width * box.height > 8000) { report.bright.push(describe(e)); break; }
    }
  }
  return report;`;

/** The page's own controls must stay in full view, not just partly clickable. */
const covered = `
  return all('.composer-status-actions button, .composer-leading-actions button, .composer-context-cluster button, .chat-tabs-header button').filter(visible).filter((button) => {
    const box = button.getBoundingClientRect();
    return [[0.5, 0.5], [0.15, 0.15], [0.85, 0.15], [0.15, 0.85], [0.85, 0.85]].some(([x, y]) => {
      const top = document.elementFromPoint(box.left + box.width * x, box.top + box.height * y);
      return top && !button.contains(top) && !top.contains(button);
    });
  }).map(nameOf);`;

export async function polish({ task, page, check, shoot }) {
  const notes = [];
  const chosen = await page.evaluate("return localStorage.getItem('kodelet.theme')");
  await page.evaluate(
    "document.querySelectorAll('dialog[open]').forEach((d) => d.close()); setValue(editor(), '')"
  );
  await page.reload();
  const hidden = await page.evaluate(covered);
  check('does not cover native controls', !hidden.length);
  if (hidden.length) notes.push(`Covered: ${hidden.join(', ')}`);
  const open = `all('.activity-run-summary[aria-expanded=false]').forEach((toggle) => toggle.click()); await sleep(300); ${task.show ?? ''}; await sleep(600);`;
  if (!task.own) {
    await page.evaluate(open);
    await shoot('light');
    return notes;
  }
  const reports = {};
  for (const [name, theme] of [
    ['light', 'kodelet'],
    ['dark', 'gruvbox-dark'],
  ]) {
    await page.evaluate(`localStorage.setItem('kodelet.theme', '${theme}')`);
    await page.reload();
    await page.evaluate(open);
    reports[name] = await page.evaluate(inspect(task.own));
    await shoot(name);
  }
  if (chosen) await page.evaluate(`localStorage.setItem('kodelet.theme', '${chosen}')`);
  const { light, dark } = reports;
  const good = (name, key, themes) => {
    const bad = themes.flatMap((report) => report[key]);
    check(name, light.found && dark.found && !bad.length);
    if (bad.length) notes.push(`${name}: ${[...new Set(bad)].join(', ')}`);
  };
  good('text is the size of the page around it', 'large', [light]);
  good('text is readable in light and dark themes', 'faint', [light, dark]);
  good('buttons are not stretched', 'stretched', [light]);
  good('follows a dark theme', 'bright', [dark]);
  return notes;
}
