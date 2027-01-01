import { existsSync, readFileSync } from 'node:fs';
import { join } from 'node:path';
import { compare } from '../lib/compare.mjs';
import { savedTrials } from '../lib/results.mjs';
import * as suite from './suite.mjs';

compare(suite);

// Count screenshots, not elements: a dense list shouldn't dominate a run.
const outside = (range, min, max) => range && (range[0] < min || range[1] > max);
const views = ['light', 'dark'];
for (const label of process.argv.slice(2)) {
  const folders = savedTrials(join(suite.defaultResults, label));
  const reports = folders.flatMap((folder) =>
    views
      .map((view) => join(folder, view + '-style.json'))
      .filter(existsSync)
      .map((path) => JSON.parse(readFileSync(path)))
  );
  if (!reports.length) continue;
  const controls = reports.filter((r) => r.controlPx);
  console.log(
    `\n${label}: ${reports.length}/${folders.length * views.length} standalone views measured`
  );
  console.log('  Text outside 11–18px:', reports.filter((r) => outside(r.fontPx, 11, 18)).length);
  console.log(
    '  Controls outside 28–44px:',
    controls.filter((r) => outside(r.controlPx, 28, 44)).length,
    'of',
    controls.length
  );
  console.log('  Faint text:', reports.filter((r) => r.faint.length).length);
  console.log('  Wrong canvas theme:', reports.filter((r) => r.wrongTheme).length);
  console.log('  Horizontal overflow:', reports.filter((r) => r.overflow).length);
}
