// Runs a model on an isolated server, with a copy of the user's sign-in.
import { execFileSync } from 'node:child_process';
import {
  chmodSync,
  copyFileSync,
  cpSync,
  existsSync,
  mkdirSync,
  mkdtempSync,
  readFileSync,
  rmSync,
  writeFileSync,
} from 'node:fs';
import { homedir } from 'node:os';
import { dirname, join, resolve } from 'node:path';
import { chromePath } from './browser.mjs';
import { startDaemon } from './daemon.mjs';

const live = join(homedir(), '.kodelet');

/** Copies a sign-in without what renews it, so a trial can't replace the real one. */
function copySignIn(name, home) {
  const strip = (value) =>
    value && typeof value === 'object'
      ? Object.fromEntries(
          Object.entries(value).map(([key, item]) => [
            key,
            /refresh/i.test(key) && typeof item === 'string' ? 'unavailable' : strip(item),
          ])
        )
      : value;
  const copy = strip(JSON.parse(readFileSync(join(live, name), 'utf8')));
  writeFileSync(join(home, '.kodelet', name), JSON.stringify(copy), { mode: 0o600 });
}

/**
 * Gives the home folder an empty keychain. Without one, macOS shows a dialog when an
 * agent starts its own Chrome.
 */
function addKeychain(home) {
  if (process.platform !== 'darwin') return;
  const folder = join(home, 'Library/Keychains');
  const keychain = join(folder, 'login.keychain-db');
  mkdirSync(folder, { recursive: true });
  const env = { ...process.env, HOME: home };
  execFileSync('security', ['create-keychain', '-p', '', keychain], { env });
  // Never lock it, since unlocking it needs a dialog too.
  execFileSync('security', ['set-keychain-settings', keychain], { env });
}

export async function startAgents({ binary, skill, model, effort }) {
  // The folder's name must not tell the agent that this is a test.
  const root = mkdtempSync('/tmp/kodelet-');
  chmodSync(root, 0o700);
  const home = join(root, 'home');
  mkdirSync(join(home, '.kodelet/skills'), { recursive: true });
  mkdirSync(join(root, 'bin'));
  copyFileSync(resolve(binary), join(root, 'bin/kodelet'));
  // Pinned baselines may predate the combined UI companion.
  for (const tool of ['kodelet-command-ui', 'kodelet-command-web-plugin']) {
    const companion = join(dirname(resolve(binary)), tool);
    if (!existsSync(companion)) continue;
    copyFileSync(companion, join(root, 'bin', tool));
    break;
  }
  if (skill) {
    cpSync(resolve(skill), join(home, '.kodelet/skills/kodelet'), {
      recursive: true,
      filter: (path) => !path.includes('node_modules'),
    });
  }
  const claude = model.startsWith('claude');
  addKeychain(home);
  copySignIn(claude ? 'anthropic-credentials.json' : 'codex-credentials.json', home);
  const provider = claude
    ? { provider: 'anthropic', anthropic_api_access: 'subscription' }
    : {
        provider: 'openai',
        openai: { platform: 'codex', api_mode: 'responses', websocket_mode: true },
      };
  const daemon = await startDaemon({
    binary: join(root, 'bin/kodelet'),
    root,
    config: {
      profile: 'agent',
      profiles: {
        agent: {
          ...provider,
          model,
          weak_model: model,
          reasoning_effort: effort,
          max_tokens: 32_000,
        },
      },
      code_mode: 'only',
      extensions: { enabled: false },
      browser: { executable: chromePath },
      serve: { browser_enabled: true },
    },
  });
  return {
    daemon,
    root,
    async stop() {
      await daemon.stop();
      rmSync(root, { recursive: true, force: true, maxRetries: 5, retryDelay: 200 });
    },
  };
}
