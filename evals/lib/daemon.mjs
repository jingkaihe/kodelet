// Runs Kodelet with its own home, state and configuration, away from the real one.
import { spawn } from 'node:child_process';
import {
  closeSync,
  cpSync,
  existsSync,
  mkdirSync,
  openSync,
  readFileSync,
  writeFileSync,
} from 'node:fs';
import { homedir } from 'node:os';
import { delimiter, dirname, join } from 'node:path';

const sleep = (ms) => new Promise((done) => setTimeout(done, ms));

export async function startDaemon({ binary, root, config, env = {} }) {
  const home = join(root, 'home');
  const state = join(root, 'state');
  const workspace = join(root, 'workspace');
  for (const path of [join(home, '.kodelet'), state, workspace])
    mkdirSync(path, { recursive: true, mode: 0o700 });
  // Kodelet downloads its search tools to a new home, which can outlast the wait below.
  const tools = join(homedir(), '.kodelet/bin');
  if (existsSync(tools)) cpSync(tools, join(home, '.kodelet/bin'), { recursive: true });
  const file = join(root, 'config.yaml'); // JSON is valid YAML.
  writeFileSync(
    file,
    JSON.stringify({
      ...config,
      serve: {
        host: '127.0.0.1',
        port: 0,
        web_auth_mode: 'token',
        runner_auth_mode: 'token',
        embedded_runner: true,
        runner_workspace: workspace,
        web_plugin_services: { enabled: true },
        ...config.serve,
      },
    }),
    { mode: 0o600 }
  );
  const inherited = Object.fromEntries(
    Object.entries(process.env).filter(([name]) => !/^KODELET_|_API_KEY$|^GITHUB_TOKEN$/.test(name))
  );
  const environment = {
    ...inherited,
    HOME: home,
    PATH: `${dirname(binary)}${delimiter}${process.env.PATH}`,
    KODELET_BASE_PATH: state,
    KODELET_CONFIG_FILE: file,
    KODELET_CONFIG_FILE_MODE: 'isolated',
    ...env,
  };
  const log = openSync(join(root, 'server.log'), 'a');
  const server = spawn(binary, ['serve'], {
    cwd: workspace,
    env: environment,
    stdio: ['ignore', log, log],
    detached: true,
  });
  closeSync(log);
  let exited = false;
  server.on('exit', () => {
    exited = true;
  });
  const stop = async () => {
    if (exited) return;
    process.kill(-server.pid, 'SIGTERM');
    for (let i = 0; i < 50 && !exited; i++) await sleep(100);
    if (!exited) process.kill(-server.pid, 'SIGKILL');
  };

  let url;
  let token;
  const request = async (path, options = {}) => {
    const response = await fetch(url + path, {
      ...options,
      headers: {
        Authorization: `Bearer ${token}`,
        'Content-Type': 'application/json',
        ...options.headers,
      },
    });
    if (!response.ok) throw new Error(`${path}: HTTP ${response.status} ${await response.text()}`);
    return response;
  };
  for (let tries = 0; ; tries++) {
    if (exited || tries > 150) {
      await stop();
      throw new Error(`Kodelet did not start; see ${join(root, 'server.log')}`);
    }
    try {
      url = JSON.parse(readFileSync(join(state, 'server/connection.json'), 'utf8')).url;
      token = readFileSync(join(state, 'server/client-token'), 'utf8').trim();
      const { runners } = await (await request('/api/runners')).json();
      // A connected runner cannot accept project or workspace requests until its first heartbeat.
      if (runners.some((runner) => runner.connected && runner.status === 'idle')) break;
    } catch {
      // Not ready yet.
    }
    await sleep(200);
  }

  return {
    url,
    workspace,
    home,
    state,
    pageURL: `${url}/?token=${token}`,
    stop,
    request: async (path, options) => (await request(path, options)).json(),
    /** Runs a CLI command against this daemon. */
    cli: (args, { cwd = workspace, timeout = 120_000 } = {}) =>
      new Promise((done) => {
        const child = spawn(binary, args, {
          cwd,
          env: environment,
          stdio: ['ignore', 'pipe', 'pipe'],
          detached: true,
        });
        let output = '';
        for (const stream of [child.stdout, child.stderr]) {
          stream.on('data', (data) => {
            output += data;
          });
        }
        let timedOut = false;
        const timer = setTimeout(() => {
          timedOut = true;
          process.kill(-child.pid, 'SIGKILL');
        }, timeout);
        child.on('close', (code) => {
          clearTimeout(timer);
          done({ code, output, timedOut });
        });
      }),
    /** Sends one message and waits for the turn to end. */
    async chat(message, conversationId, cwd, projectId) {
      const id =
        conversationId ??
        `20260101T000000-${Math.random().toString(16).slice(2, 10).padEnd(16, '0')}`;
      await (
        await request('/api/chat', {
          method: 'POST',
          body: JSON.stringify({ conversationId: id, message, cwd, projectId }),
        })
      ).text();
      for (let i = 0; i < 100; i++) {
        const chat = await (await request(`/api/conversations/${id}`))
          .json()
          .catch(() => undefined);
        const last = chat?.messages?.at(-1);
        if (chat && !chat.isRunning && last?.role === 'assistant') return id;
        await sleep(200);
      }
      throw new Error(`The turn did not finish: ${message}`);
    },
  };
}
