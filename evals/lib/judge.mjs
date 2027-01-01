// Asks a model which of two submissions looks better, without saying which is which:
// node judge.mjs <label> <label>
import { existsSync } from 'node:fs';
import { basename, join } from 'node:path';
import { startAgents } from './agent.mjs';
import { savedTrials } from './results.mjs';

export async function judge({ defaultResults, tasks, subject = 'add-on for a chat page' }) {
  const [a, b, binary = 'bin/kodelet', model = 'gpt-6.3-astra'] = process.argv.slice(2);
  const shots = (label, name) =>
    ['light', 'dark']
      .map((shot) => join(defaultResults, label, name, `${shot}.png`))
      .filter(existsSync);
  const pairs = savedTrials(join(defaultResults, a))
    .map((folder) => basename(folder))
    .filter((name) => shots(a, name).length && shots(a, name).length === shots(b, name).length);
  const wins = { [a]: 0, [b]: 0, tie: 0 };

  const { daemon, stop } = await startAgents({ binary, model, effort: 'medium' });
  await Promise.all(
    Array.from({ length: 3 }, async () => {
      for (let name = pairs.shift(); name; name = pairs.shift()) {
        // Swap half of them, since models can prefer whatever comes first.
        const order =
          [...name].reduce((sum, char) => sum + char.charCodeAt(0), 0) % 2 ? [a, b] : [b, a];
        const images = order.flatMap((label) => shots(label, name));
        const request = tasks.find(({ id }) => name.startsWith(`${id}-`)).prompt.split('\n')[0];
        const prompt = `Two people built the same ${subject}. The first ${images.length / 2} screenshot(s) show version 1, the rest show version 2, in light and dark themes.

The request was: "${request}"

Judge only what the add-on adds: placement, spacing, size and color next to the page around it, readability in both themes, and whether anything overlaps or looks broken. Ignore the sample text, and features that you can't see. Answer with one line: "1", "2" or "tie", then a dash and the main reason in under 25 words.`;
        const { output } = await daemon.cli([
          'run',
          '--result-only',
          '--no-tools',
          '--no-extensions',
          ...images.flatMap((path) => ['-I', path]),
          prompt,
        ]);
        const verdict = output.trim().split('\n').at(-1);
        const pick = verdict.match(/^\W*(1|2|tie)/i)?.[1].toLowerCase();
        const winner = pick === '1' ? order[0] : pick === '2' ? order[1] : 'tie';
        wins[winner] += 1;
        console.log(
          `${name.padEnd(16)} ${winner.padEnd(16)} ${verdict.replace(/^\W*(1|2|tie)\W*/i, '')}`
        );
      }
    })
  );
  await stop();
  console.log(wins);
}
