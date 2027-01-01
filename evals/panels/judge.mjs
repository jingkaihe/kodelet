import { judge } from '../lib/judge.mjs';
import * as suite from './suite.mjs';

if (process.argv[2] === '--fit') {
  await judge({
    ...suite,
    args: process.argv.slice(3),
    views: ['light-chat', 'dark-chat'],
    subject: 'project panel on the right of an existing chat',
    criteria: `Which panel looks more like a native part of this application? Use the surrounding Web UI as the reference. Compare typography, spacing, control shapes and size, separators, hierarchy and theme contrast. Judge the panel contents only, not the host header, sample text, features or how decorative the design is. Pick tie if the fit is equivalent.`,
  });
} else {
  await judge(suite);
}
