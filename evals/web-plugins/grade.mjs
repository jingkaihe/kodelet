// Installs a plugin on a clean daemon and uses it as a user would.
import {
  copyFileSync,
  existsSync,
  lstatSync,
  mkdirSync,
  mkdtempSync,
  realpathSync,
  rmSync,
  writeFileSync,
} from 'node:fs';
import { homedir, tmpdir } from 'node:os';
import { join, resolve } from 'node:path';
import { openBrowser } from '../lib/browser.mjs';
import { startDaemon } from '../lib/daemon.mjs';
import { scriptedProfile, startModel } from '../lib/model.mjs';
import { polish } from './lib/polish.mjs';
import { tasks } from './tasks.mjs';

// Wraps every slot, as another plugin that the user already has might.
const neighbor = `export default ({ React: { createElement: h, Fragment }, replace }) => {
  for (const slot of ['sidebar', 'conversation.tabs', 'message.footer', 'composer.footer', 'tool.card']) {
    replace(slot, ({ BuiltIn }) => h(Fragment, null, h(BuiltIn), h('i', { hidden: true, 'data-neighbor': slot })));
  }
};`;

// The task, never an agent's manifest, selects the executable and its global ID.
function stageCompanion(root, { folder, id, owner }) {
  if (!lstatSync(folder).isDirectory()) return false;
  const name = `kodelet-extension-${id}`;
  const path = join(realpathSync(folder), 'extensions', id, name);
  const file = lstatSync(path, { throwIfNoEntry: false });
  if (!file?.isFile() || !(file.mode & 0o111) || realpathSync(path) !== path) return false;
  const target = join(root, 'home', '.kodelet', 'plugins', owner, 'extensions', id);
  mkdirSync(target, { recursive: true });
  copyFileSync(path, join(target, name));
  return join(target, name);
}

export async function grade({ task, plugin, binary, screenshots }) {
  const checks = [];
  const check = (name, value) => {
    checks.push({ name, passed: Boolean(value) });
    return Boolean(value);
  };
  const result = { checks, errors: [] };
  const crashes = [];
  const web = task.companion ? join(plugin, 'web-plugins', task.id) : plugin;
  if (!check('left a plugin in the right folder', existsSync(join(web, 'plugin.json'))))
    return result;
  const root = mkdtempSync(join(tmpdir(), 'kodelet-grade-'));
  const model = await startModel();
  const browser = await openBrowser();
  let daemon;
  try {
    const source = task.companion
      ? { folder: plugin, id: task.id, owner: task.companion }
      : task.fixture;
    const companion = source && stageCompanion(root, source);
    if (source && !check('stages a runnable companion', companion)) return result;
    daemon = await startDaemon({
      binary,
      root,
      config: {
        profile: 'scripted',
        profiles: { scripted: scriptedProfile(model.url) },
        extensions: { enabled: true, discover_path: false },
        skills: { enabled: false },
      },
      env: { KODELET_SCRIPTED_KEY: 'scripted', npm_config_cache: join(homedir(), '.npm') },
    });
    const install = await daemon.cli(['web-plugin', 'install', '--trust', resolve(web)]);
    if (!check('installs', install.code === 0)) {
      result.errors.push(install.output.slice(-1500));
      return result;
    }
    const page = await browser.openPage();
    await page.goto(daemon.pageURL);
    // The page keeps going when a plugin fails, so only the console says why.
    const failed = () => page.errors.filter((error) => /web plugin/i.test(error));
    if (!check('loads', !failed().length)) {
      result.errors.push(...failed());
      return result;
    }
    const shoot = async (name) => {
      if (!screenshots) return;
      mkdirSync(screenshots, { recursive: true });
      await page.screenshot(join(screenshots, `${name}.png`));
    };
    try {
      await task.grade({ page, daemon, model, browser, check, shoot, companion });
      await shoot('after');
      result.errors.push(...(await polish({ task, page, check, shoot })));
      crashes.push(...failed());
      check('never crashes', !crashes.length);
      const other = join(root, 'a-neighbor');
      mkdirSync(other);
      writeFileSync(join(other, 'plugin.json'), '{"name":"a-neighbor","apiVersion":1}');
      writeFileSync(join(other, 'index.js'), neighbor);
      await daemon.cli(['web-plugin', 'install', '--trust', other]);
      const before = failed().length;
      await page.goto(daemon.pageURL);
      check(
        'works next to another plugin',
        failed().length === before &&
          (await page.evaluate("return document.querySelectorAll('[data-neighbor]').length > 0"))
      );
      page.errors.length = 0;
    } catch (error) {
      check('the grader finished', false);
      result.errors.push(String(error.stack ?? error).slice(0, 1500));
    }
    result.errors.push(...crashes);
  } finally {
    await browser.close();
    await daemon?.stop();
    model.close();
    rmSync(root, { recursive: true, force: true, maxRetries: 5, retryDelay: 200 });
  }
  return result;
}

if (import.meta.main ?? process.argv[1] === import.meta.filename) {
  const [id, plugin, binary = 'bin/kodelet'] = process.argv.slice(2);
  const task = tasks.find((candidate) => candidate.id === id);
  if (!task || !plugin) {
    console.error(
      `Usage: node grade.mjs <${tasks.map((t) => t.id).join('|')}> <plugin folder> [kodelet binary]`
    );
    process.exit(2);
  }
  const { checks, errors } = await grade({
    task,
    plugin,
    binary: resolve(binary),
    screenshots: join(tmpdir(), `kodelet-grade-${id}`),
  });
  for (const { name, passed } of checks) console.log(passed ? '  ok  ' : ' FAIL ', name);
  for (const error of errors) console.log(error);
  process.exit(checks.every(({ passed }) => passed) ? 0 : 1);
}
