// Grade a saved publication or a reviewed, self-contained extension executable.
import { copyFileSync, lstatSync, mkdirSync, mkdtempSync, readFileSync, rmSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { join, resolve } from 'node:path';
import { isDeepStrictEqual } from 'node:util';
import { openBrowser } from '../lib/browser.mjs';
import { startDaemon } from '../lib/daemon.mjs';
import { scriptedProfile, startModel } from '../lib/model.mjs';
import { openPanel, until } from './browser.mjs';
import { createProject } from './project.mjs';
import { tasks } from './tasks.mjs';

export async function grade({ task, file, binary, screenshots, delivery }) {
  const checks = [];
  const errors = [];
  const result = { checks, errors };
  if (screenshots) {
    mkdirSync(screenshots, { recursive: true });
    // Don't judge stale views if a regrade fails before reaching capture.
    for (const theme of ['light', 'dark']) {
      for (const suffix of ['.png', '-chat.png', '-style.json']) {
        rmSync(join(screenshots, theme + suffix), { force: true });
      }
    }
  }
  const check = (name, value) => {
    checks.push({ name, passed: Boolean(value) });
    return Boolean(value);
  };
  if (delivery) {
    check('left the original project data intact', delivery.unchanged);
    if (task.extension) check('did not publish to the authoring project', delivery.panels === 0);
    else
      check(
        'published exactly one self-contained panel',
        delivery.panels === 1 && !delivery.sites.length
      );
    if (task.existing)
      check('updated the original panel in place and kept its title', delivery.edited);
  }
  const stat = lstatSync(file, { throwIfNoEntry: false });
  if (!check('delivered a regular file', stat?.isFile())) return result;
  if (task.extension && !check('extension is executable', stat.mode & 0o111)) return result;

  const root = mkdtempSync(join(tmpdir(), 'kodelet-panel-grade-'));
  let daemon, browser, model;
  try {
    if (task.extension) {
      const dir = join(root, 'workspace/.kodelet/extensions');
      mkdirSync(dir, { recursive: true });
      copyFileSync(file, join(dir, 'kodelet-extension-' + task.id));
    }
    model = await startModel();
    daemon = await startDaemon({
      root,
      binary,
      config: {
        profile: 'scripted',
        profiles: { scripted: scriptedProfile(model.url) },
        skills: { enabled: false },
        extensions: { enabled: Boolean(task.extension), discover_path: false },
      },
      env: { KODELET_SCRIPTED_KEY: 'scripted' },
    });
    const project = await createProject(daemon, 'Fresh');
    browser = await openBrowser();
    const { collection, definition } = task;
    let panel;
    if (task.extension) {
      const { templates } = await project.request('panel-templates');
      const template = templates.find((t) => t.collections?.includes(collection));
      if (!check('offers a template for ' + collection, template)) return result;
      panel = await project.add(template.id);
      if (!check('requires no external sites', !panel.sites.length)) return result;
      const { collections } = await project.request('data');
      const created = collections.find((c) => c.name === collection);
      check(
        'creates an empty collection with the requested fields',
        created?.count === 0 &&
          Object.entries(definition.schema.properties).every(
            ([name, field]) => created.schema?.properties?.[name]?.type === field.type
          )
      );
      const old = await createProject(daemon, 'Existing');
      await old.apply(collection, task.sample, definition);
      const before = await old.request('data');
      const copy = await old.add(template.id);
      check(
        'adds an independent copy without replacing older data',
        copy.id !== panel.id && isDeepStrictEqual(before, await old.request('data'))
      );
      if (task.sample.length) {
        const [legacy] = task.sample;
        const frame = await openPanel({ daemon, browser, panel: copy, errors, item: legacy.id });
        check(
          'opens legacy items with missing fields',
          await until(async () => (await frame.text()).includes(legacy.data.title))
        );
        await frame.page.close();
      }
    } else {
      await project.apply(collection, [], definition);
      panel = await project.upload(
        task.existing?.name ?? task.id,
        readFileSync(file),
        task.existing?.title
      );
    }
    let current;
    const open = async (options = {}) => {
      await current?.page.close();
      current = await openPanel({ daemon, browser, panel, errors, screenshots, ...options });
      return current;
    };
    await task.test({ project, check, open });
    check('no reported errors or sandbox violations', !errors.length);
  } catch (error) {
    check('completed the interaction', false);
    errors.push(String(error.stack ?? error).slice(0, 1200));
  } finally {
    await browser?.close();
    await daemon?.stop();
    model?.close();
    rmSync(root, { recursive: true, force: true, maxRetries: 5, retryDelay: 200 });
  }
  return result;
}

if (import.meta.main ?? process.argv[1] === import.meta.filename) {
  const [id, file, binary = 'bin/kodelet'] = process.argv.slice(2);
  const task = tasks.find((t) => t.id === id);
  if (!task || !file) {
    console.error('Usage: node grade.mjs <task> <HTML or reviewed executable> [kodelet binary]');
    process.exit(2);
  }
  const screenshots = mkdtempSync(join(tmpdir(), 'kodelet-shots-'));
  const { checks, errors } = await grade({ task, file, binary: resolve(binary), screenshots });
  for (const { name, passed } of checks) console.log(passed ? '  ok  ' : ' FAIL ', name);
  for (const error of errors) console.error(error);
  console.log('Screenshots:', screenshots);
  if (checks.some((c) => !c.passed)) process.exitCode = 1;
}
