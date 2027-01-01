// Grades saved trials again: node regrade.mjs <results folder> [kodelet binary]
import { resolve } from 'node:path';
import { describe, gradeSaved, savedTrials } from './results.mjs';

export async function regrade(suite) {
  const [results, binary = 'bin/kodelet', only] = process.argv.slice(2);
  const queue = savedTrials(resolve(results)).filter((folder) => !only || folder.includes(only));
  const rows = [];
  await Promise.all(
    Array.from({ length: 4 }, async () => {
      for (let folder = queue.shift(); folder; folder = queue.shift())
        rows.push(await gradeSaved(folder, resolve(binary), suite));
    })
  );
  rows.sort((a, b) => `${a.task}${a.trial}`.localeCompare(`${b.task}${b.trial}`));
  for (const row of rows) console.log(describe(row));
  console.log(`Solved ${rows.filter((row) => row.solved).length} of ${rows.length}`);
}
