// Runs in the page during a trial. Scripts get these helpers by name.
const sleep = (ms) => new Promise((done) => setTimeout(done, ms));
const until = async (test, ms = 5000) => {
  for (const end = Date.now() + ms; ; await sleep(50)) {
    const value = await test();
    if (value) return value;
    if (Date.now() > end) throw new Error(`Waited ${ms} ms for ${test}. Pass a longer time as the second argument if it needs one`);
  }
};
const shown = (element) => {
  const box = element.getBoundingClientRect();
  return box.width > 0 && box.height > 0 && getComputedStyle(element).visibility !== 'hidden';
};
const nameOf = (element) =>
  (element.getAttribute('aria-label') || element.innerText || element.title || '')
    .replace(/\s+/g, ' ')
    .trim();
/** The controls a user can see, by accessible name or its start. */
const controls = (name) =>
  [...document.querySelectorAll('button, a, summary, [role^=button], [role^=menuitem], [role=option], [role=switch], [role=tab]')].filter(
    (element) => shown(element) && (name instanceof RegExp ? name.test(nameOf(element)) : nameOf(element).startsWith(name))
  );
const click = async (name) => {
  const control = await until(() => controls(name)[0]).catch(() => {
    const names = [...new Set(controls(/./).map(nameOf))].join(', ');
    throw new Error(`No control is named ${name}. The page has: ${names}`.slice(0, 1500));
  });
  control.click();
  await sleep(150);
  return control;
};
/** Use the host rail (including its collapsed phone version), not plugin internals. */
const openPanel = async (id) => {
  const plugin = window.kodeletWebPlugins[0];
  if (!plugin?.panels?.includes(id)) throw new Error(`No workspace panel registered: ${id}`);
  const view = `plugin:${plugin.name}:${id}`;
  const button = () => document.querySelector(`[data-testid="workspace-tools-${view}-tab"]`);
  if (!button() && innerWidth <= 1180) await click('Show workspace panel');
  const tab = await until(button).catch(() => {
    throw new Error(`Panel ${id} has no button. Check requiresRunner and the runnerRpc binding.`);
  });
  if (tab.getAttribute('aria-pressed') !== 'true') tab.click();
  return until(() => document.querySelector(`[data-web-plugin-panel="${view}"]:not([hidden])`));
};
/** Replaces what a field holds, the way that typing would. The message box by default. */
const type = async (text, field = document.querySelector('.composer-editor')) => {
  const owner = field instanceof HTMLTextAreaElement ? HTMLTextAreaElement : HTMLInputElement;
  Object.getOwnPropertyDescriptor(owner.prototype, 'value').set.call(field, text);
  field.dispatchEvent(new Event('input', { bubbles: true }));
  await sleep(100);
};
/** Sends a message and waits for the turn to end, whether or not it fails. */
const send = async (text) => {
  await type(text);
  const messages = () => document.querySelectorAll('.chat-message-panel').length;
  const running = () => controls(/^(Stop|Steer)/).length > 0;
  const before = messages();
  await click('Send');
  const failed = () => document.querySelector('.composer-error');
  await until(() => running() || messages() > before + 1 || failed(), 15000);
  await until(() => !running(), 30000);
  await sleep(300);
};
/** Waits for the page and its plugins, then shows finished tool calls, which a chat folds away. */
const settled = async () => {
  await until(() => document.querySelector('.composer-editor') && window.kodeletWebPlugins, 20000);
  await document.fonts.ready;
  await sleep(500);
  if (!location.pathname.startsWith('/c/')) return;
  const fold = await until(() => document.querySelector('.activity-run-summary'));
  if (fold.getAttribute('aria-expanded') === 'false') fold.click();
  await sleep(200);
};
/** Native controls that something covers, and whether the page scrolls sideways. */
const layoutProblems = () => {
  const covered = (button) => {
    const { left, top, width, height } = button.getBoundingClientRect();
    return [[0.5, 0.5], [0.15, 0.15], [0.85, 0.15], [0.15, 0.85], [0.85, 0.85]].some(([x, y]) => {
      const hit = document.elementFromPoint(left + width * x, top + height * y);
      return hit && !button.contains(hit) && !hit.contains(button);
    });
  };
  const native = document.querySelectorAll('.composer-control-grid > div button, .chat-tabs-header button');
  const problems = [...native]
    .filter((button) => shown(button) && covered(button))
    .map((button) => `Something covers ${nameOf(button)}`);
  if (document.documentElement.scrollWidth > innerWidth + 1) problems.push('The page scrolls sideways');
  return problems;
};
/** The line and column of a bundle's syntax error, which a failed import doesn't say. */
const syntaxError = () =>
  new Promise((done) => {
    addEventListener('error', ({ lineno, colno }) => done([lineno, colno]), { once: true });
    const { name, digest } = window.kodeletWebPlugins[0];
    const src = `/api/web-plugins/${name}/${digest}.js`;
    document.head.append(Object.assign(document.createElement('script'), { type: 'module', src }));
    setTimeout(() => done([]), 3000);
  });
