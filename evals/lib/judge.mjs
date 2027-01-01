// Asks a model which of two submissions looks better, without saying which is which:
// node judge.mjs <label> <label>
import { existsSync } from 'node:fs';
import { basename, join } from 'node:path';
import { startAgents } from './agent.mjs';
import { savedTrials } from './results.mjs';

export async function judge({
  defaultResults,
  tasks,
  subject = 'add-on for a chat page',
  args = process.argv.slice(2),
  views = ['light', 'dark'],
  criteria = "Judge only what the add-on adds: placement, spacing, size and color next to the page around it, readability in both themes, and whether anything overlaps or looks broken. Ignore the sample text, and features that you can't see.",
}) {
  const [a, b, binary = 'bin/kodelet', model = 'gpt-6.3-astra'] = args;
  const shots = (label, name) =>
    views.map((shot) => join(defaultResults, label, name, `${shot}.png`));
  const pairs = savedTrials(join(defaultResults, a))
    .map((folder) => basename(folder))
    .filter((name) => [a, b].every((label) => shots(label, name).every(existsSync)));
  if (!pairs.length) throw new Error('No pairs with all requested screenshots: ' + views.join(', '));
  const wins = { [a]: 0, [b]: 0, tie: 0 };

  const { daemon, stop } = await startAgents({ binary, model, effort: 'medium' });
  try {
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

${criteria} Answer with one line: "1", "2" or "tie", then a dash and the main reason in under 25 words.`;
          const { code, output } = await daemon.cli([
            'run',
            '--result-only',
            '--no-tools',
            '--no-extensions',
            ...images.flatMap((path) => ['-I', path]),
            prompt,
          ]);
          const verdict = output.trim().split('\n').at(-1);
          const pick = verdict.match(/^\W*(1|2|tie)/i)?.[1].toLowerCase();
          if (code !== 0 || !pick) throw new Error(`No verdict for ${name}: ${verdict}`);
          const winner = pick === '1' ? order[0] : pick === '2' ? order[1] : 'tie';
          wins[winner] += 1;
          console.log(
            `${name.padEnd(16)} ${winner.padEnd(16)} ${verdict.replace(/^\W*(1|2|tie)\W*/i, '')}`
          );
        }
      })
    );
  } finally {
    await stop();
  }
  console.log(wins);
}
