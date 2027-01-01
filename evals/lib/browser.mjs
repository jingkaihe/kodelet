// A small Chrome driver, so the evals need nothing except Node.js and Chrome.
import { spawn } from 'node:child_process';
import { existsSync, mkdtempSync, readFileSync, rmSync, writeFileSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { join } from 'node:path';

const sleep = (ms) => new Promise((done) => setTimeout(done, ms));

const candidates = [
  process.env.CHROME,
  '/Applications/Google Chrome.app/Contents/MacOS/Google Chrome',
  '/usr/bin/google-chrome',
  '/usr/bin/chromium',
];

export const chromePath = candidates.find((path) => path && existsSync(path));

// Helpers that graders use inside the page. They find controls the way a user does:
// by what is visible and by accessible names.
const helpers = `
  const all = (selector, root = document) => [...root.querySelectorAll(selector)];
  const visible = (element) => {
    if (!element?.isConnected || element.closest('[hidden]')) return false;
    const style = getComputedStyle(element);
    const box = element.getBoundingClientRect();
    return style.visibility !== 'hidden' && style.display !== 'none' && box.width > 0 && box.height > 0;
  };
  const nameOf = (element) => (element.getAttribute('aria-label') || element.innerText || element.title || element.value || '').replace(/\\s+/g, ' ').trim();
  const buttons = (name, root = document) => all('button, [role=button], [role=menuitem], [role=menuitemradio], [role=option], summary, a', root)
    .filter((element) => visible(element) && (name instanceof RegExp ? name.test(nameOf(element)) : nameOf(element) === name));
  const editor = () => document.querySelector('.composer-editor');
  const panels = (role) => all('.chat-message-panel-' + role);
  const sleep = (ms) => new Promise((done) => setTimeout(done, ms));
  const until = async (test, ms = 8000) => {
    for (const end = Date.now() + ms; ; await sleep(50)) {
      const value = await test();
      if (value || Date.now() > end) return value;
    }
  };
  const setValue = (element, value) => {
    const proto = element instanceof HTMLTextAreaElement ? HTMLTextAreaElement : HTMLInputElement;
    if (element.isContentEditable) element.textContent = value;
    else Object.getOwnPropertyDescriptor(proto.prototype, 'value').set.call(element, value);
    element.dispatchEvent(new Event('input', { bubbles: true }));
  };
`;

export async function openBrowser() {
  if (!chromePath) throw new Error('Set CHROME to a Chrome or Chromium executable');
  const profile = mkdtempSync(join(tmpdir(), 'kodelet-eval-chrome-'));
  const chrome = spawn(
    chromePath,
    [
      '--headless=new',
      '--remote-debugging-port=0',
      `--user-data-dir=${profile}`,
      '--no-first-run',
      '--disable-gpu',
      '--use-mock-keychain',
      '--password-store=basic',
      'about:blank',
    ],
    { stdio: 'ignore', detached: true }
  );
  let port;
  for (let i = 0; i < 100 && !port; i++) {
    await sleep(100);
    try {
      port = readFileSync(join(profile, 'DevToolsActivePort'), 'utf8').split('\n')[0];
    } catch {
      // Chrome is still starting.
    }
  }
  if (!port) throw new Error('Chrome did not start');

  /** Opens a page in a new browser context, which shares no storage or cookies. */
  const openPage = async ({ width = 1280, height = 900, onEvent } = {}) => {
    const { webSocketDebuggerUrl } = await (
      await fetch(`http://127.0.0.1:${port}/json/version`)
    ).json();
    const socket = new WebSocket(webSocketDebuggerUrl);
    await new Promise((done, fail) => {
      socket.onopen = done;
      socket.onerror = fail;
    });
    let last = 0;
    const pending = new Map();
    const errors = [];
    let session;
    socket.onmessage = ({ data }) => {
      const message = JSON.parse(data);
      if (message.method) onEvent?.(message.method, message.params);
      if (message.id) {
        if (!pending.has(message.id)) return;
        const { resolve, reject } = pending.get(message.id);
        pending.delete(message.id);
        if (message.error) reject(new Error(message.error.message));
        else resolve(message.result);
      } else if (message.method === 'Runtime.exceptionThrown') {
        const { exception, text } = message.params.exceptionDetails;
        errors.push((exception?.description ?? text).slice(0, 500));
      } else if (message.method === 'Runtime.consoleAPICalled' && message.params.type === 'error') {
        errors.push(
          message.params.args
            .map((arg) => arg.value ?? arg.description)
            .join(' ')
            .slice(0, 500)
        );
      }
    };
    const send = (method, params = {}, sessionId = session) =>
      new Promise((resolve, reject) => {
        const id = ++last;
        pending.set(id, { resolve, reject });
        socket.send(JSON.stringify({ id, method, params, sessionId }));
        setTimeout(
          () => pending.delete(id) && reject(new Error(`${method} timed out`)),
          60_000
        ).unref();
      });
    const { browserContextId } = await send('Target.createBrowserContext');
    const { targetId } = await send('Target.createTarget', {
      url: 'about:blank',
      browserContextId,
    });
    session = (await send('Target.attachToTarget', { targetId, flatten: true })).sessionId;
    await send('Runtime.enable');
    await send('Page.enable');
    const resize = (w, h) =>
      send('Emulation.setDeviceMetricsOverride', {
        width: w,
        height: h,
        deviceScaleFactor: 1,
        mobile: false,
      });
    await resize(width, height);
    const evaluate = async (body, { contextId, sessionId } = {}) => {
      const { result, exceptionDetails } = await send(
        'Runtime.evaluate',
        {
          contextId,
          expression: `(async () => { ${helpers}\n${body}\n})()`,
          awaitPromise: true,
          returnByValue: true,
          userGesture: true,
        },
        sessionId
      );
      if (exceptionDetails)
        throw new Error(exceptionDetails.exception?.description ?? exceptionDetails.text);
      return result.value;
    };
    const page = {
      send,
      errors,
      evaluate,
      resize,
      async goto(url) {
        await send('Page.navigate', { url });
        await sleep(300);
        await page.ready();
      },
      async reload() {
        await send('Page.reload');
        await sleep(300);
        await page.ready();
      },
      /** The composer shows before plugins load, so also wait for those. */
      ready: () =>
        evaluate(
          "await until(() => document.readyState === 'complete' && editor(), 15000); await sleep(1200);"
        ),
      /** Sends a real key press, so shortcuts see what a Mac or PC keyboard gives them. */
      async press({ key, code, modifiers = 0, text }) {
        const event = {
          key,
          code,
          modifiers,
          windowsVirtualKeyCode: code.startsWith('Key')
            ? code.charCodeAt(3)
            : key === 'Enter'
              ? 13
              : 0,
        };
        await send('Input.dispatchKeyEvent', {
          type: text ? 'keyDown' : 'rawKeyDown',
          text,
          ...event,
        });
        await send('Input.dispatchKeyEvent', { type: 'keyUp', ...event });
        await sleep(250);
      },
      type: (text) => send('Input.insertText', { text }),
      async screenshot(path) {
        const { data } = await send('Page.captureScreenshot');
        writeFileSync(path, Buffer.from(data, 'base64'));
      },
      async close() {
        await send('Target.closeTarget', { targetId }).catch(() => {});
        socket.close();
      },
    };
    return page;
  };

  return {
    openPage,
    async close() {
      try {
        process.kill(-chrome.pid, 'SIGKILL');
      } catch {
        // It has already exited.
      }
      await sleep(300);
      rmSync(profile, { recursive: true, force: true, maxRetries: 5, retryDelay: 200 });
    },
  };
}
