// Saved trials. An agent's work is kept, so better graders can score it again.
import { existsSync, mkdirSync, readdirSync, readFileSync, writeFileSync } from 'node:fs';
import { join } from 'node:path';
import { DatabaseSync } from 'node:sqlite';
import { setTimeout as sleep } from 'node:timers/promises';

const repo = join(import.meta.dirname, '../..');

const readJSON = (path) => JSON.parse(readFileSync(path, 'utf8'));
const writeJSON = (path, value) => writeFileSync(path, JSON.stringify(value, null, 2));

/** Reads what an agent did in a folder from its daemon's saved chats. */
export async function measure(daemon, workspace, checkPattern) {
  const { state } = daemon;
  const store = new DatabaseSync(join(state, 'storage.db'), { readOnly: true });
  const chat = store
    .prepare(
      'SELECT id, CAST(usage AS TEXT) AS usage FROM conversations WHERE cwd LIKE ? ORDER BY created_at LIMIT 1'
    )
    .get(`%${workspace}`);
  store.close();
  if (!chat) return { events: [] };
  // The background indexer runs only every 30s. A read-only query asks the
  // daemon to catch up before we archive the full, untruncated event bodies.
  for (let attempt = 0; ; attempt++) {
    const { indexPending } = await daemon.request('/api/conversations/query', {
      method: 'POST',
      body: JSON.stringify({ sql: 'SELECT 1' }),
    });
    if (!indexPending) break;
    if (attempt >= 9) throw new Error('Event log still catching up for ' + workspace);
    await sleep(100);
  }
  const log = new DatabaseSync(join(state, 'conversation-events.db'), { readOnly: true });
  const events = log
    .prepare(
      'SELECT kind, role, tool_name AS tool, is_error AS failed, content FROM events WHERE conversation_id = ? ORDER BY entry_index'
    )
    .all(chat.id);
  log.close();
  const calls = events.filter((event) => event.kind === 'tool-use').map((event) => event.content);
  const usage = JSON.parse(chat.usage);
  return {
    events,
    calls: calls.length,
    outputTokens: usage.outputTokens,
    cost: Object.entries(usage).reduce(
      (sum, [key, value]) => (/cost$/i.test(key) && key !== 'totalCost' ? sum + value : sum),
      0
    ),
    checked: calls.filter((call) => checkPattern.test(call)).length,
    // This spoils a trial: the agent found the checkout under test.
    leaked: calls.some((call) => call.includes(repo)),
  };
}

/** Grades a saved trial and records the result next to it. */
export async function gradeSaved(folder, binary, { tasks, grade }) {
  const trial = readJSON(join(folder, 'trial.json'));
  const task = tasks.find(({ id }) => id === trial.task);
  if (!task) throw new Error(`Unknown task: ${trial.task} in ${folder}`);
  const { checks, errors } = await grade({
    task,
    folder,
    trial,
    binary,
    screenshots: folder,
  });
  const failed = checks.filter(({ passed }) => !passed).map(({ name }) => name);
  const result = {
    ...trial,
    solved: !failed.length,
    passed: checks.length - failed.length,
    checks: checks.length,
    failed,
    errors,
  };
  writeJSON(join(folder, 'result.json'), result);
  return result;
}

export const describe = (row) =>
  [
    row.solved ? 'SOLVED' : 'failed',
    `${row.task}-${row.trial}`.padEnd(15),
    `${row.passed}/${row.checks}`.padEnd(6),
    `${row.minutes} min`.padEnd(9),
    `${row.calls ?? '?'} calls`.padEnd(9),
    `${row.checked ?? '?'} checks`.padEnd(9),
    row.failed.join('; '),
    row.leaked ? '(read this checkout!)' : '',
  ].join('  ');

export function saveTrial(folder, trial, events) {
  mkdirSync(folder, { recursive: true });
  writeJSON(join(folder, 'trial.json'), trial);
  writeJSON(join(folder, 'events.json'), events);
}

/** Reads a label's graded trials. */
export const savedTrials = (results) =>
  readdirSync(results, { withFileTypes: true })
    .filter((entry) => entry.isDirectory() && existsSync(join(results, entry.name, 'trial.json')))
    .map((entry) => join(results, entry.name));
