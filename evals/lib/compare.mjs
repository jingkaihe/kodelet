// Compares graded runs: node compare.mjs <label> <label>...
import { existsSync, readFileSync } from 'node:fs';
import { join } from 'node:path';
import { savedTrials } from './results.mjs';

export function compare({ defaultResults }) {
  const labels = process.argv.slice(2);
  const runs = labels.map((label) =>
    savedTrials(join(defaultResults, label))
      .map((folder) => join(folder, 'result.json'))
      .filter(existsSync)
      .map((path) => JSON.parse(readFileSync(path, 'utf8')))
  );
  const median = (values) => values.toSorted((a, b) => a - b)[Math.floor(values.length / 2)] ?? 0;
  const cell = (rows) =>
    rows.length
      ? `${rows.filter((row) => row.solved).length}/${rows.length} in ${median(rows.map((row) => Number(row.minutes)))} min`
      : '-';
  const row = (cells) => console.log(`| ${cells.join(' | ')} |`);

  row(['Task', ...labels]);
  row(['---', ...labels.map(() => '---')]);
  for (const task of [...new Set(runs.flat().map((result) => result.task))].sort()) {
    row([task, ...runs.map((results) => cell(results.filter((result) => result.task === task)))]);
  }
  row(['**All**', ...runs.map((results) => `**${cell(results)}**`)]);
  const totals = [
    [
      'Checks passed',
      (rows) =>
        `${Math.round((100 * rows.reduce((n, r) => n + r.passed, 0)) / rows.reduce((n, r) => n + r.checks, 0))}%`,
    ],
    ['Median tool calls', (rows) => median(rows.map((r) => r.calls ?? 0))],
    ['Median output tokens', (rows) => median(rows.map((r) => r.outputTokens ?? 0))],
    [
      'Mean cost',
      (rows) => `$${(rows.reduce((n, r) => n + (r.cost ?? 0), 0) / rows.length).toFixed(2)}`,
    ],
    ['Used check', (rows) => `${rows.filter((r) => r.checked).length}/${rows.length}`],
  ];
  for (const [name, value] of totals)
    row([name, ...runs.map((rows) => (rows.length ? value(rows) : '-'))]);
  for (const [i, results] of runs.entries()) {
    const failures = Map.groupBy(
      results.flatMap((result) => result.failed.map((check) => `${result.task}: ${check}`)),
      (name) => name
    );
    if (!failures.size) continue;
    console.log(`\n${labels[i]} failed:`);
    for (const [name, times] of [...failures].sort((a, b) => b[1].length - a[1].length))
      console.log(`- ${name}${times.length > 1 ? ` (${times.length} times)` : ''}`);
  }
}
