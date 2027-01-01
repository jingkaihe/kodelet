import { judge } from '../lib/judge.mjs';
import * as suite from './suite.mjs';

// Keep the three questions independent, with the same light and dark
// captures. For example, a familiar layout can make categories harder to scan.
const questions = new Map([
  ['--fit', 'Which panel looks more like a native part of this application? Use the surrounding Web UI as the reference. Compare typography, spacing, control shapes and size, separators, hierarchy and theme contrast. Judge the panel contents only, not the host header, sample text, features or how decorative the design is. Pick tie if the fit is equivalent.'],
  ['--clarity', 'Which panel makes it easier to answer the user’s question at a glance in both themes? Compare the legibility and grouping of labels, values and states, reading order and ease of comparing entries. Name a concrete lookup or comparison. Ignore resemblance to the host and decorative appeal. Pick tie for equivalent clarity.'],
  ['--colour', 'Which panel uses colour more effectively to distinguish meaningful categories, states or magnitudes in both themes? Check whether similar items share a cue, different items can be told apart, and labels, symbols or geometry still carry the meaning without colour. Identify the relevant distinction. Do not reward more hues, saturation or matching the host palette. One colour can be right for one series. Pick tie if equivalent or no colour distinction is useful.'],
]);

const [mode, ...args] = process.argv.slice(2);
if (mode?.startsWith('--')) {
  if (!questions.has(mode)) throw new Error('Unknown panel comparison: ' + mode);
  await judge({
    ...suite,
    args,
    views: ['light-chat', 'dark-chat'],
    subject: 'project panel on the right of an existing chat',
    criteria: questions.get(mode),
  });
} else {
  await judge(suite);
}
