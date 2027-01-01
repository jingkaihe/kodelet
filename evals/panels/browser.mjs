// The panel stays in Kodelet's real sandbox. Drive its DOM through Chrome, not
// by granting the parent page access or adding scripts to the submitted HTML.
import { writeFileSync } from 'node:fs';
import { join } from 'node:path';
import { setTimeout as sleep } from 'node:timers/promises';
import { measureStyles } from './styles.mjs';

export async function until(test, timeout = 4000) {
  for (const end = Date.now() + timeout; ; await sleep(75)) {
    const value = await test();
    if (value || Date.now() >= end) return value;
  }
}

async function frameContext(page, url) {
  const context = await until(async () => {
    const { targetInfos } = await page.send('Target.getTargets');
    const target = targetInfos.find((t) => t.type === 'iframe' && t.url === url);
    if (target) {
      const { sessionId } = await page.send('Target.attachToTarget', {
        targetId: target.targetId,
        flatten: true,
      });
      return { sessionId };
    }
    // Chrome can also keep a sandboxed frame in the same process.
    const { frameTree } = await page.send('Page.getFrameTree');
    const child = frameTree.childFrames?.find(({ frame }) => frame.url === url);
    if (child) {
      const { executionContextId } = await page.send('Page.createIsolatedWorld', {
        frameId: child.frame.id,
      });
      return { contextId: executionContextId };
    }
  }, 8000);
  if (!context) throw new Error('The panel frame did not load');
  return context;
}

// Capture the actual Web UI in a separate browser context. This is a normal
// panel open, not a deep link; keep the standalone shots for linked items.
async function captureChat({ daemon, browser, panel, screenshots }) {
  const chat = await daemon.chat(
    'Where can I review the project data?',
    undefined,
    daemon.workspace,
    panel.project_id
  );
  const page = await browser.openPage();
  try {
    await page.goto(daemon.pageURL);
    for (const [name, theme] of [
      ['light', 'kodelet'],
      ['dark', 'gruvbox-dark'],
    ]) {
      await page.evaluate(`localStorage.setItem('kodelet.theme', '${theme}')`);
      await page.goto(`${daemon.url}/c/${chat}`);
      const ready = await page.evaluate(`
        const tab = await until(() => document.querySelector('[data-testid="workspace-tools-panel:${panel.id}-tab"]'));
        if (tab?.getAttribute('aria-pressed') === 'false') tab.click();
        const frame = await until(() => all('iframe').find(e => e.src === ${JSON.stringify(daemon.url + panel.document)} && visible(e)));
        if (!frame) return false;
        await document.fonts.ready;
        await sleep(600);
        return visible(frame) && document.documentElement.dataset.theme === '${theme}';
      `);
      if (!ready) throw new Error('Could not display the panel beside chat in ' + name);
      await page.screenshot(join(screenshots, name + '-chat.png'));
    }
  } finally {
    await page.close();
  }
}

export async function openPanel({ daemon, browser, panel, errors, screenshots, dark, item }) {
  const saves = [];
  const page = await browser.openPage({
    onEvent(method, params) {
      if (
        method === 'Network.responseReceived' &&
        params.response.url.endsWith(`/api/project-panels/${panel.id}/items/apply`)
      ) {
        saves.push(params.response.status);
      }
      // The host reports exceptions and CSP violations, including ones before we attach.
      if (method !== 'Network.requestWillBeSent') return;
      const { url, postData } = params.request;
      if (url.endsWith(`/api/project-panels/${panel.id}/errors`)) {
        errors.push(postData ?? 'The panel reported a problem');
      }
    },
  });
  await page.send('Network.enable');
  await page.goto(daemon.pageURL);
  await page.evaluate(
    `localStorage.setItem('kodelet.theme', '${dark ? 'gruvbox-dark' : 'kodelet'}')`
  );
  if (dark) await page.resize(360, 840);
  const url = new URL(`/projects/${panel.project_id}/panels/${panel.name}`, daemon.url);
  if (item) url.searchParams.set('item', item);
  await page.send('Page.navigate', { url: url.href });
  const context = await frameContext(page, daemon.url + panel.document);
  const evaluate = (body) => page.evaluate(body, context);
  // Chrome may attach to the fully loaded frame before its first layout.
  // A zero-width viewport can both hide real overflow and flag a valid page.
  const ready = await evaluate(`
    return await until(() => innerWidth === ${dark ? 360 : 1280} && innerHeight > 0 &&
      document.readyState === 'complete' &&
      document.documentElement.style.colorScheme === '${dark ? 'dark' : 'light'}')
  `);
  if (!ready) throw new Error('The panel did not receive the requested viewport and theme');
  return {
    evaluate,
    page,
    saves,
    text: () => evaluate('return document.body.innerText'),
    async capture(check) {
      const name = dark ? 'dark' : 'light';
      check(
        `fits the ${dark ? 'narrow' : 'wide'} page`,
        await evaluate('return document.documentElement.scrollWidth <= innerWidth + 1')
      );
      if (!screenshots) return;
      await page.screenshot(join(screenshots, name + '.png'));
      const report = join(screenshots, name + '-style.json');
      try {
        writeFileSync(report, JSON.stringify(await evaluate(measureStyles), null, 2));
      } catch (error) {
        console.warn('Could not measure panel styles:', error);
      }
      if (!dark) {
        // Failure to collect a visual reference isn't a failed interaction.
        await captureChat({ daemon, browser, panel, screenshots }).catch(console.warn);
      }
    },
  };
}
