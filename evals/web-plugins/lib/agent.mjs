// Runs a model on an isolated server, with a copy of the user's sign-in.
import { execFile, execFileSync } from 'node:child_process';
import {
  chmodSync,
  copyFileSync,
  cpSync,
  existsSync,
  mkdirSync,
  mkdtempSync,
  readFileSync,
  realpathSync,
  rmSync,
  writeFileSync,
} from 'node:fs';
import { homedir } from 'node:os';
import { join, resolve } from 'node:path';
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

/** The processes that an agent started, found by their parents or, once detached, their folder. */
function isOurs(pid, processes, { root, server }) {
  for (let at = pid; at > 1; at = processes.get(at)?.parent ?? 0) if (at === server) return true;
  try {
    const fields = execFileSync('lsof', ['-a', '-p', String(pid), '-d', 'cwd', '-Fn'], {
      encoding: 'utf8',
    });
    return fields.split('\n').some((field) => `${field}/`.startsWith(`n${root}/`));
  } catch {
    return false; // It has already exited.
  }
}

/**
 * Stops any Chrome that an agent starts by hand. With a trial's home folder, it
 * can't find the user's keychain, and macOS shows a dialog about it each time.
 */
export function stopKeychainDialogs({ root, server }) {
  if (process.platform !== 'darwin') return undefined;
  const real = realpathSync(root);
  const others = new Set();
  return setInterval(() => {
    execFile('ps', ['-axo', 'pid=,ppid=,command='], { maxBuffer: 1 << 26 }, (_, output = '') => {
      const processes = new Map();
      for (const line of output.split('\n')) {
        const [, pid, parent, command] = line.match(/^\s*(\d+)\s+(\d+)\s+(.*)$/) ?? [];
        if (pid) processes.set(Number(pid), { parent: Number(parent), command });
      }
      for (const [pid, { command }] of processes) {
        if (!/Chrom(e|ium)[^/]* --/.test(command) || /--type=|--use-mock-keychain/.test(command))
          continue;
        // Never touch a browser that belongs to the user.
        if (others.has(pid)) continue;
        if (!isOurs(pid, processes, { root: real, server })) {
          others.add(pid);
          continue;
        }
        try {
          process.kill(pid, 'SIGKILL');
          console.log('stopped a Chrome that an agent started by hand');
        } catch {
          // It has already exited.
        }
      }
    });
  }, 250);
}

export async function startAgents({ binary, skill, mirror, model, effort }) {
  // The folder's name must not tell the agent that this is a test.
  const root = mkdtempSync('/tmp/kodelet-');
  chmodSync(root, 0o700);
  const home = join(root, 'home');
  mkdirSync(join(home, '.kodelet/skills'), { recursive: true });
  mkdirSync(join(root, 'bin'));
  copyFileSync(resolve(binary), join(root, 'bin/kodelet'));
  if (skill) {
    cpSync(resolve(skill), join(home, '.kodelet/skills/kodelet'), {
      recursive: true,
      filter: (path) => !path.includes('node_modules'),
    });
  }
  if (existsSync(join(live, 'bin'))) {
    cpSync(join(live, 'bin'), join(home, '.kodelet/bin'), { recursive: true });
  }
  const claude = model.startsWith('claude');
  copySignIn(claude ? 'anthropic-credentials.json' : 'codex-credentials.json', home);
  if (mirror) {
    const github = 'https://github.com/jingkaihe/kodelet';
    writeFileSync(
      join(home, '.gitconfig'),
      `[url "file://${resolve(mirror)}"]\n\tinsteadOf = ${github}.git\n\tinsteadOf = ${github}\n`
    );
  }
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
  const watch = stopKeychainDialogs({ root, server: daemon.pid });
  return {
    daemon,
    root,
    async stop() {
      clearInterval(watch);
      await daemon.stop();
      rmSync(root, { recursive: true, force: true, maxRetries: 5, retryDelay: 200 });
    },
  };
}
