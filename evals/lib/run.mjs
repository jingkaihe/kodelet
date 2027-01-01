// Give each trial its own workspace and grade the saved work on a separate daemon.
import { execFileSync } from 'node:child_process';
import { cpSync, mkdirSync, rmSync, writeFileSync } from 'node:fs';
import { join, resolve } from 'node:path';
import { parseArgs } from 'node:util';
import { startAgents } from './agent.mjs';
import { describe, gradeSaved, measure, saveTrial } from './results.mjs';

export async function run(suite) {
  const { defaultResults, tasks, prepare, checkPattern } = suite;
  const { values: options } = parseArgs({
    options: {
      label: { type: 'string', default: 'trial' },
      binary: { type: 'string', default: 'bin/kodelet' },
      skill: { type: 'string', default: 'skills/kodelet' },
      tasks: { type: 'string', default: tasks.map((task) => task.id).join(',') },
      trials: { type: 'string', default: '1' },
      concurrency: { type: 'string', default: '4' },
      model: { type: 'string', default: 'gpt-6.3-astra' },
      effort: { type: 'string', default: 'xhigh' },
      minutes: { type: 'string', default: '45' },
    },
  });

  const source = resolve(options.binary);
  const results = join(defaultResults, options.label);
  mkdirSync(results, { recursive: true });
  const chosen = options.tasks.split(',').map((id) => {
    const task = tasks.find((candidate) => candidate.id === id);
    if (!task) throw new Error(`Unknown task: ${id}`);
    return task;
  });
  const queue = Array.from({ length: Number(options.trials) }, (_, i) =>
    chosen.map((task) => ({ task, trial: i + 1 }))
  ).flat();
  const summary = [];
  const { daemon, root, stop } = await startAgents(options);

  async function attempt({ task, trial }) {
    const name = `${task.id}-${trial}`;
    const workspace = join(root, 'work', name);
    mkdirSync(workspace, { recursive: true });
    const setup = await prepare?.({ task, daemon, name, workspace });
    const started = Date.now();
    const { code, output, timedOut } = await daemon.cli(
      ['run', '--result-only', '--cwd', workspace, ...(setup?.args ?? []), task.prompt],
      { cwd: workspace, timeout: Number(options.minutes) * 60_000 }
    );
    const minutes = Math.round((Date.now() - started) / 6000) / 10;
    const folder = join(results, name);
    rmSync(folder, { recursive: true, force: true });
    cpSync(workspace, join(folder, 'workspace'), {
      recursive: true,
      filter: (path) => !/node_modules|\/\.git(\/|$)/.test(path),
    });
    writeFileSync(join(folder, 'answer.md'), output);
    const delivery = await setup?.save(folder);
    const { events, ...measured } = measure(daemon.state, `/work/${name}`, checkPattern);
    saveTrial(
      folder,
      { task: task.id, trial, minutes, timedOut, code, delivery, ...measured },
      events
    );
    const result = await gradeSaved(folder, source, suite);
    summary.push(result);
    console.log(describe(result));
  }

  console.log(
    `${options.label}: ${queue.length} trials with ${options.model} (${options.effort}) in ${root}`
  );
  try {
    await Promise.all(
      Array.from({ length: Number(options.concurrency) }, async () => {
        for (let next = queue.shift(); next; next = queue.shift()) {
          const { task, trial } = next;
          await attempt(next).catch((error) =>
            console.log(`broken  ${task.id}-${trial}  ${error.stack}`)
          );
        }
      })
    );
  } finally {
    await stop();
  }
  const version = JSON.parse(execFileSync(source, ['version'], { encoding: 'utf8' }));
  writeFileSync(
    join(results, 'summary.json'),
    JSON.stringify({ options, version, trials: summary }, null, 2)
  );
  const solved = summary.filter((row) => row.solved).length;
  console.log(`${options.label}: solved ${solved} of ${summary.length}. Details in ${results}`);
}
