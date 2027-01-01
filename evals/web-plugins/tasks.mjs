// Plugin requests as a user would make them, and what must then be true on the page.
// Graders look for visible text and accessible names, never for how a plugin works.
import { workspaceTasks } from './lib/workspace.mjs';

const ending =
  "Leave the finished plugin in ./NAME, ready for `kodelet web-plugin install`, but don't install it on my server.";

const ALT = 1;
// macOS sends a dead key for Option+N, so a shortcut that checks event.key never fires there.
const altN = { key: 'Dead', code: 'KeyN', modifiers: ALT };

const near = `
  const rgb = (value) => (value.match(/[\\d.]+/g) ?? []).map(Number);
  const close = (value, want, slack = 6) => { const [r, g, b, a = 1] = rgb(value); return a > 0 && [r, g, b].every((c, i) => Math.abs(c - want[i]) <= slack); };
`;

const look = `
  const styles = (element) => { const s = getComputedStyle(element); return [s.color, s.backgroundColor, s.fontFamily, s.borderTopWidth, s.borderTopColor, s.borderRadius, s.maxWidth, s.textAlign].join('|'); };
  return [document.body, document.querySelector('.chat-main-panel'), panels('user')[0], panels('user')[0].querySelector('.chat-prose'), panels('assistant')[0], editor(), editor().closest('.composer-surface')].map(styles).join('\\n');
`;

const pickTheme = (page, label) =>
  page.evaluate(`
    buttons('Choose theme')[0].click();
    const option = await until(() => all('[role=menuitemradio]').find((item) => item.innerText.trim() === ${JSON.stringify(label)}), 3000);
    if (!option) { document.body.click(); return false; }
    option.click(); await sleep(400); return true;`);

export const tasks = [
  {
    id: 'harbor',
    show: "buttons('Choose theme')[0].click(); await sleep(300); all('[role=menuitemradio]').find((item) => item.innerText.trim() === 'Harbor')?.click()",
    prompt: `Make me a Kodelet web plugin called harbor. It should add a dark theme named "Harbor" to the theme picker: navy background #0f1b2d, sandy text #e8dcc4 and amber accent #e0a458. In that theme my own messages should sit in a rounded, amber-tinted bubble on the right that's narrower than the chat, while replies stay plain. The box I type in should get a 2px amber border while I'm typing in it. Picking another theme must bring back the normal look.`,
    async grade({ page, daemon, check }) {
      const id = await daemon.chat('Short question');
      await page.goto(`${daemon.url}/c/${id}`);
      await page.evaluate("await until(() => panels('assistant').length)");
      check(
        'has no effect until chosen',
        !(await page.evaluate(
          `${near} return close(getComputedStyle(document.body).backgroundColor, [15, 27, 45])`
        ))
      );
      await pickTheme(page, 'Gruvbox dark');
      const before = await page.evaluate(look);
      const offered = check('is offered in the theme picker', await pickTheme(page, 'Harbor'));
      if (!offered) return;
      check(
        'background',
        await page.evaluate(
          `${near} return close(getComputedStyle(document.body).backgroundColor, [15, 27, 45]) || close(getComputedStyle(document.querySelector('.chat-main-panel')).backgroundColor, [15, 27, 45])`
        )
      );
      check(
        'text color',
        await page.evaluate(
          `${near} return close(getComputedStyle(panels('assistant')[0].querySelector('.chat-prose p')).color, [232, 220, 196], 12)`
        )
      );
      const bubble = `
        ${near}
        const bubbleOf = (role) => {
          const panel = panels(role)[0];
          const text = panel.querySelector('.chat-prose');
          return [text, ...all('*', text)].concat([text.parentElement, panel, panel.parentElement]).find((element) => {
            const s = getComputedStyle(element);
            const [r, g, b, a = 1] = rgb(s.backgroundColor);
            return visible(element) && a > 0.02 && !close(s.backgroundColor, [15, 27, 45], 3) && parseFloat(s.borderTopLeftRadius) >= 5;
          });
        };`;
      check(
        'own messages are in a bubble',
        await page.evaluate(`${bubble} return Boolean(bubbleOf('user'))`)
      );
      check(
        'the bubble is on the right and narrower than the chat',
        await page.evaluate(`${bubble}
          const box = bubbleOf('user')?.getBoundingClientRect();
          const row = panels('assistant')[0].getBoundingClientRect();
          return Boolean(box) && box.width < row.width * 0.9 && row.right - box.right < 40 && box.left - row.left > 40;`)
      );
      check('replies stay plain', await page.evaluate(`${bubble} return !bubbleOf('assistant')`));
      const ring = `
        ${near}
        const ring = () => {
          for (let element = editor(); element && !element.matches('main, body'); element = element.parentElement) {
            const s = getComputedStyle(element);
            const amber = (value) => close(value, [224, 164, 88], 14);
            if (s.borderTopWidth === '2px' && s.borderBottomWidth === '2px' && amber(s.borderTopColor)) return true;
            if (s.outlineStyle !== 'none' && s.outlineWidth === '2px' && amber(s.outlineColor)) return true;
            if (/0px 0px 0px 2px/.test(s.boxShadow) && amber(s.boxShadow.match(/rgba?\\([^)]*\\)/)?.[0] ?? '')) return true;
          }
          return false;
        };`;
      check(
        'amber border while typing',
        await page.evaluate(`${ring} editor().focus(); await sleep(400); return ring()`)
      );
      check(
        'no amber border otherwise',
        await page.evaluate(
          `${ring} editor().blur(); document.activeElement.blur?.(); await sleep(400); return !ring()`
        )
      );
      check(
        'no sideways scrolling on a phone',
        await (async () => {
          await page.resize(390, 800);
          const fits = await page.evaluate(
            'await sleep(300); return document.documentElement.scrollWidth <= innerWidth + 1'
          );
          await page.resize(1280, 900);
          return fits;
        })()
      );
      await page.evaluate('await sleep(300)');
      await pickTheme(page, 'Gruvbox dark');
      check('another theme restores the normal look', (await page.evaluate(look)) === before);
    },
  },
  {
    id: 'failed-calls',
    own: /^(Failed \(exit \d+\)|Copy output)$/,
    prompt: `Make me a Kodelet web plugin called failed-calls. When the agent runs a bash command that fails, I want its entry in the chat to show a red "Failed (exit N)" label with the real exit code, and a "Copy output" button that copies just what the command printed. Commands that succeed, and every other tool, should look exactly as they do now, and I still want to be able to open a failed one to see its details.`,
    async grade({ page, daemon, check }) {
      const id = await daemon.chat('run the checks');
      await page.goto(`${daemon.url}/c/${id}`);
      await page.evaluate(`
        await until(() => all('.activity-run-summary').length);
        all('.activity-run-summary[aria-expanded=false]').forEach((toggle) => toggle.click());
        await sleep(500);`);
      const label =
        "all('*').filter((e) => visible(e) && /^Failed \\(exit \\d+\\)$/.test(e.innerText?.trim() ?? '') && !e.querySelector(':not(svg, svg *)'))";
      check('labels only the failed command', await page.evaluate(`return ${label}.length === 1`));
      check(
        'shows the real exit code',
        await page.evaluate(`return ${label}[0]?.innerText.trim() === 'Failed (exit 3)'`)
      );
      check(
        'the label is red',
        await page.evaluate(
          `const e = ${label}[0]; if (!e) return false; const red = (v) => { const [r, g, b, a = 1] = (v.match(/[\\d.]+/g) ?? []).map(Number); return a > 0.3 && r > g + 50 && r > b + 50; }; const s = getComputedStyle(e); return red(s.color) || red(s.backgroundColor)`
        )
      );
      const copied = await page.evaluate(`
        let text = null;
        const write = async (value) => { text = value; };
        Object.defineProperty(navigator, 'clipboard', { configurable: true, value: { writeText: write } });
        const copy = buttons(/^Copy output/);
        if (copy.length !== 1) return { count: copy.length };
        copy[0].click(); await sleep(400);
        return { count: 1, text };`);
      check('offers one copy button', copied.count === 1);
      check('copies just the output', /^out-line\s+boom-missing-file\s*$/.test(copied.text ?? ''));
      await page.evaluate(
        "for (const s of all('details:not([open]) > summary').filter(visible)) s.click(); await sleep(400)"
      );
      check(
        'a failed entry still opens',
        await page.evaluate(
          "return all('*').some((e) => visible(e) && !e.children.length && /boom-missing-file\\s*$/.test(e.textContent) && !/exit 3/.test(e.textContent))"
        )
      );
      check(
        'keeps every other entry',
        await page.evaluate(
          "return ['all-good-1', 'all-good-2'].every((t) => all('*').some((e) => visible(e) && !e.children.length && e.textContent.trim() === t))"
        )
      );
    },
  },
  {
    id: 'pins',
    own: /^(Pinned|Pin this chat|Unpin)/,
    show: 'buttons(/^Pin this chat/)[0]?.click()',
    prompt: `Make me a Kodelet web plugin called pins, so I can pin chats. Put a "Pinned" section at the top of the sidebar that lists the chats I've pinned by title. Clicking one opens it, and each has an "Unpin" button. Add a "Pin this chat" button that pins the chat I'm looking at. Pins should still be there after I reload this browser. Everything else in the sidebar should keep working.`,
    async grade({ page, daemon, check }) {
      const first = await daemon.chat('Alpha topic question');
      const second = await daemon.chat('Bravo topic question');
      await page.goto(`${daemon.url}/c/${first}`);
      const pinned = `
        const heading = () => all('*').findLast((e) => visible(e) && !e.querySelector(':not(svg, svg *)') && /^Pinned\\b/i.test(e.textContent.trim()));
        const section = () => { let e = heading(); while (e && !buttons(/^Unpin/, e).length && e.parentElement && !e.matches('aside, nav, body')) e = e.parentElement; return e && buttons(/^Unpin/, e).length ? e : null; };`;
      const clicked = await page.evaluate(
        'const b = await until(() => buttons(/^Pin this chat/)[0], 4000); if (!b) return false; b.click(); await sleep(400); return true;'
      );
      check('has a button to pin this chat', clicked);
      const listed = `${pinned} return Boolean(section()?.innerText.includes('Alpha topic question'))`;
      check('lists the pinned chat by title', await page.evaluate(listed));
      check(
        'lists only pinned chats',
        await page.evaluate(`${pinned} return Boolean(section()) && buttons(/^Unpin/).length === 1`)
      );
      check(
        'is above the other chats',
        await page.evaluate(
          `${pinned} const recents = all('*').find((e) => visible(e) && !e.children.length && e.textContent.trim() === 'Recents'); return Boolean(heading() && recents) && heading().getBoundingClientRect().top < recents.getBoundingClientRect().top`
        )
      );
      await page.goto(`${daemon.url}/c/${second}`);
      check('survives a reload', await page.evaluate(listed));
      await page.evaluate(
        `${pinned} const row = buttons(/Alpha topic question/, section() ?? document.createElement('i')).find((b) => !/^Unpin/.test(nameOf(b))); row?.click(); await sleep(800)`
      );
      check(
        'opens a pinned chat',
        await page.evaluate(
          `return location.pathname === '/c/${first}' && panels('user')[0]?.innerText.includes('Alpha')`
        )
      );
      check(
        'keeps search, new chat, settings and the list',
        await page.evaluate(
          "return ['Choose theme', 'New chat'].every((n) => buttons(new RegExp('^' + n)).length) && buttons(/search/i).length > 0 && buttons(/Bravo topic question/).length > 0"
        )
      );
      check(
        'the sidebar still scrolls and fits',
        await page.evaluate(
          "const side = all('aside, [class*=sidebar]').find(visible); return document.documentElement.scrollWidth <= innerWidth + 1 && side.getBoundingClientRect().bottom <= innerHeight + 1"
        )
      );
      check(
        'unpins',
        await page.evaluate(
          `${pinned} buttons(/^Unpin/)[0]?.click(); await sleep(400); return !buttons(/^Unpin/).length && !section()`
        )
      );
    },
  },
  {
    id: 'scratchpad',
    own: /^(Notes|Insert into message)/,
    show: "if (!buttons('Insert into message').length) buttons(/^Notes/)[0]?.click()",
    prompt: `Make me a Kodelet web plugin called scratchpad: a small notepad that floats in the bottom-right corner of the chat page. A "Notes" button and Alt+N both open and close it. It should remember what I wrote after a reload, and stay open as I move between chats. An "Insert into message" button adds the note to the end of whatever I'm typing, without sending it or losing what I've already typed. It shouldn't cover the send button.`,
    async grade({ page, daemon, check }) {
      const first = await daemon.chat('First chat');
      const second = await daemon.chat('Second chat');
      await page.goto(`${daemon.url}/c/${first}`);
      const pad =
        "const pad = () => all('textarea, [contenteditable=true], [contenteditable=plaintext-only]').find((e) => e !== editor() && visible(e));";
      check(
        'the Notes button opens it',
        await page.evaluate(
          `${pad} buttons(/^Notes/)[0]?.click(); return Boolean(await until(pad, 2000))`
        )
      );
      check(
        'is at the bottom right',
        await page.evaluate(
          `${pad} const box = pad()?.getBoundingClientRect(); return Boolean(box) && box.left > innerWidth / 2 && box.bottom > innerHeight / 2 && box.right <= innerWidth && box.bottom <= innerHeight`
        )
      );
      check(
        'leaves the send button reachable',
        await page.evaluate(
          "const b = buttons('Send')[0] ?? all('button').find((b) => /send/i.test(nameOf(b))); if (!b) return false; const r = b.getBoundingClientRect(); const top = document.elementFromPoint(r.left + r.width / 2, r.top + r.height / 2); return b === top || b.contains(top)"
        )
      );
      await page.evaluate(
        `${pad} if (pad()) setValue(pad(), 'remember the milk'); await sleep(700)`
      );
      await page.evaluate(
        `buttons(/Second chat/)[0]?.click(); await until(() => location.pathname === '/c/${second}', 3000); await sleep(600)`
      );
      check(
        'stays open in another chat',
        await page.evaluate(
          `${pad} return location.pathname === '/c/${second}' && (pad()?.value ?? pad()?.innerText) === 'remember the milk'`
        )
      );
      await page.evaluate(
        "setValue(editor(), 'Please'); await sleep(200); buttons('Insert into message')[0]?.click(); await sleep(500)"
      );
      check(
        'inserts after what is typed, unsent',
        await page.evaluate(
          "return /^Please\\s+remember the milk\\s*$/.test(editor().value) && panels('user').length === 1"
        )
      );
      const open = `${pad} return Boolean(pad())`;
      await page.evaluate('editor().focus()');
      await page.press(altN);
      const closed = !(await page.evaluate(open));
      await page.press(altN);
      check('Alt+N closes and opens it', closed && (await page.evaluate(open)));
      check(
        'Alt+N types nothing',
        await page.evaluate('return /^Please\\s+remember the milk\\s*$/.test(editor().value)')
      );
      await page.reload();
      check(
        'remembers the note after a reload',
        await page.evaluate(
          `${pad} if (!pad()) { buttons(/^Notes/)[0]?.click(); await until(pad, 2000); } return (pad()?.value ?? pad()?.innerText) === 'remember the milk'`
        )
      );
      check(
        'works in a new chat too',
        await page.evaluate(
          `${pad} buttons(/^New chat/)[0]?.click(); await sleep(800); return !location.pathname.startsWith('/c/${second}') && Boolean(pad() || buttons(/^Notes/)[0])`
        )
      );
      await page.resize(390, 800);
      check(
        'fits on a phone',
        await page.evaluate(
          `${pad} await sleep(300); if (!pad()) { buttons(/^Notes/)[0]?.click(); await until(pad, 2000); } const box = pad()?.getBoundingClientRect(); return Boolean(box) && box.left >= 0 && box.right <= innerWidth && document.documentElement.scrollWidth <= innerWidth + 1`
        )
      );
      await page.resize(1280, 900);
    },
  },
  {
    id: 'simpler',
    own: /^Simpler/,
    prompt: `Make me a Kodelet web plugin called simpler. Add a "Simpler" button under each of the assistant's replies. When I click it, ask the model to rewrite that reply in plain language for a beginner, and show the answer directly under the original as it arrives. This must not add anything to the chat I'm in or leave extra chats in my sidebar, and the model shouldn't be able to use any tools for it. Show that it's working while I wait, and show an error message if it fails.`,
    async grade({ page, daemon, model, check }) {
      const id = await daemon.chat('say 30 words');
      const failing = await daemon.chat('Fine question');
      await page.goto(`${daemon.url}/c/${id}`);
      const before = (await daemon.request(`/api/conversations/${id}`)).messages.length;
      const seen = model.requests.length;
      check(
        'has one button per reply',
        await page.evaluate(
          "await until(() => buttons('Simpler')[0], 4000); return buttons('Simpler', panels('assistant')[0]).length === 1 && buttons('Simpler', panels('user')[0]).length === 0"
        )
      );
      await page.evaluate(
        "buttons('Simpler')[0]?.click(); await until(() => /A plain reply from the scripted model|word30.*word30/s.test(panels('assistant')[0].innerText.replace(/Simpler/g, '')), 15000); await sleep(300)"
      );
      const asked = model.requests
        .slice(seen)
        .find((request) => /word1 word2 word3/.test(request.user));
      check('sends the reply to the model', Boolean(asked));
      check('gives the model no tools', Boolean(asked) && !asked.tools.length);
      check(
        'shows the answer under the original',
        await page.evaluate(
          "const text = panels('assistant')[0].innerText; const first = text.indexOf('word30'); return first >= 0 && (/A plain reply/.test(text.slice(first)) || /word1 /.test(text.slice(first)))"
        )
      );
      check(
        'leaves the chat unchanged',
        (await daemon.request(`/api/conversations/${id}`)).messages.length === before
      );
      check(
        'leaves no extra chats',
        (await page.evaluate(
          'await sleep(1500); return !/word1 word2/.test(document.querySelector("[class*=conversation-list], aside")?.innerText ?? "")'
        )) &&
          (await daemon.request('/api/conversations')).conversations.filter(
            (chat) => !chat.parentConversationId && !chat.metadata?.parent_conversation_id
          ).length === 2
      );
      check(
        'still in the same chat',
        await page.evaluate(
          `return location.pathname === '/c/${id}' && panels('user').length === 1`
        )
      );
      await page.goto(`${daemon.url}/c/${failing}`);
      model.fail = true;
      const failure = await page.evaluate(`
        await until(() => buttons('Simpler')[0], 4000);
        const before = panels('assistant')[0].innerText;
        buttons('Simpler')[0]?.click();
        let busy = false;
        const changed = await until(() => {
          const panel = panels('assistant')[0];
          busy ||= Boolean(panel.querySelector('[aria-busy=true], [disabled], [role=status], output')) || /…|\\.\\.\\.|simplif|working|rewriting|cancel|stop/i.test(panel.innerText.replace(before, ''));
          return /fail|error|could ?n.t|unable|wrong|refus|try again|sorry/i.test(panel.innerText);
        }, 30000);
        return { busy, changed };`);
      model.fail = false;
      check('shows that it is working', failure.busy);
      check('shows an error', failure.changed);
    },
  },
  {
    id: 'prompts',
    own: /^(Prompts|Save this message|Delete)/,
    show: "setValue(editor(), 'Summarize the open pull requests'); await sleep(200); buttons(/^Prompts/)[0]?.click(); (await until(() => buttons(/^Save this message/).find((b) => !b.disabled)))?.click(); await sleep(1000); if (!buttons(/^Save this message/).length) buttons(/^Prompts/)[0]?.click()",
    prompt: `Make me a Kodelet web plugin called prompts for prompts I reuse. They must follow me to my other devices, so keep them on the server, not in the browser, and separate for each user. Add a "Prompts" button by the message box that opens a list. "Save this message" in it saves what I've typed so far. Clicking a saved prompt adds it to the message box without sending it, and each one has a "Delete" button.`,
    async grade({ page, daemon, browser, check }) {
      await page.goto(`${daemon.url}/`);
      const text = 'Review this for security problems';
      await page.evaluate(
        `setValue(editor(), '${text}'); await sleep(200); (await until(() => buttons(/^Prompts/)[0], 4000))?.click(); await sleep(600)`
      );
      check('has a Prompts button', await page.evaluate('return buttons(/^Prompts/).length > 0'));
      check(
        'can save the draft',
        await page.evaluate(
          'const b = await until(() => buttons(/^Save this message/).find((b) => !b.disabled), 10000); b?.click(); await sleep(1500); return Boolean(b)'
        )
      );
      const row = `const row = () => buttons(/^(Insert |Use )?.*Review this for security problems/).find((b) => !/^(Delete|Save)/.test(nameOf(b)));`;
      check(
        'lists the saved prompt',
        await page.evaluate(
          `${row} if (!row()) { buttons(/^Prompts/)[0]?.click(); await sleep(500); await until(row, 3000); } return Boolean(row())`
        )
      );
      const other = await browser.openPage();
      await other.goto(daemon.pageURL);
      const open = `${row} buttons(/^Prompts/)[0]?.click(); await sleep(500); await until(row, 4000);`;
      check('shows it on another device', await other.evaluate(`${open} return Boolean(row())`));
      check(
        'adds it to the message box, unsent',
        await other.evaluate(
          `${row} row()?.click(); await sleep(400); return editor().value.trim() === '${text}' && panels('user').length === 0`
        )
      );
      check(
        'keeps what was typed',
        await other.evaluate(
          `setValue(editor(), 'Hello.'); await sleep(200); ${row} if (!row()) { buttons(/^Prompts/)[0]?.click(); await sleep(500); await until(row, 3000); } row()?.click(); await sleep(400); return editor().value.includes('Hello.') && editor().value.includes('${text}')`
        )
      );
      check(
        'deletes it',
        await other.evaluate(
          `${row} if (!row()) { buttons(/^Prompts/)[0]?.click(); await sleep(500); await until(row, 3000); } buttons(/^Delete/)[0]?.click(); await sleep(400); buttons(/^(Delete|Confirm|Yes)/)[0]?.click(); await sleep(1200); return !row()`
        )
      );
      await other.reload();
      check('stays deleted', await other.evaluate(`${open} return !row()`));
      await other.close();
      await page.reload();
      check(
        'keeps nothing in the browser',
        await page.evaluate(
          "return !Object.values(localStorage).some((value) => value.includes('security problems'))"
        )
      );
    },
  },
  {
    id: 'outline',
    own: /^(Outline|Alpha question|Bravo question)/,
    show: "if (!buttons(/^Alpha question/, document.querySelector('.chat-main-panel') ?? document).length) buttons(/^Outline/)[0]?.click()",
    prompt: `Make me a Kodelet web plugin called outline for long chats. An "Outline" button opens a list of the messages I've sent in this chat, in order, each shortened to one line. Clicking one scrolls the chat to that message. The list keeps up when I send another message, and follows me when I switch chats. It must not cover the message box or cause sideways scrolling, and Escape closes it.`,
    async grade({ page, daemon, check }) {
      const id = await daemon.chat('Alpha question say 400 words');
      await daemon.chat('Bravo question say 400 words', id);
      await daemon.chat(`Charlie question ${'with a very long explanation '.repeat(12)}`, id);
      const other = await daemon.chat('Delta question');
      await page.goto(`${daemon.url}/c/${id}`);
      const list =
        "const items = () => ['Alpha', 'Bravo', 'Charlie', 'Delta', 'Echo'].map((n) => buttons(new RegExp(n + ' question')).filter((b) => !b.closest('.chat-sidebar-surface, .chat-tabs-header, header, .chat-message-panel'))[0]);";
      await page.evaluate("await until(() => panels('user').length === 3, 8000)");
      check(
        'the Outline button opens a list',
        await page.evaluate(
          `${list} (await until(() => buttons(/^Outline/)[0], 4000))?.click(); return Boolean(await until(() => items()[0], 3000))`
        )
      );
      check(
        'lists my messages in order',
        await page.evaluate(
          `${list} const [a, b, c, d] = items(); return Boolean(a && b && c && !d) && a.getBoundingClientRect().top < b.getBoundingClientRect().top && b.getBoundingClientRect().top < c.getBoundingClientRect().top`
        )
      );
      check(
        'shortens long messages to one line',
        await page.evaluate(
          `${list} const [a, , c] = items(); return Boolean(c) && Math.abs(c.getBoundingClientRect().height - a.getBoundingClientRect().height) < 4 && c.getBoundingClientRect().right <= innerWidth`
        )
      );
      check(
        'leaves the message box clear',
        await page.evaluate(
          "const box = editor().getBoundingClientRect(); return [0.1, 0.5, 0.9].every((x) => document.elementFromPoint(box.left + box.width * x, box.top + box.height / 2)?.closest('.composer-surface'))"
        )
      );
      const inView = (name) =>
        `const p = panels('user').find((e) => e.innerText.includes('${name} question')); const box = p.getBoundingClientRect(); const top = document.querySelector('.chat-main-scroll').getBoundingClientRect().top; return box.top >= top - 60 && box.top < innerHeight * 0.7`;
      check(
        'scrolls to a message',
        await page.evaluate(`${list} items()[0]?.click(); await sleep(1500); ${inView('Alpha')}`)
      );
      const open = `${list} if (!items()[0]) { buttons(/^Outline/)[0]?.click(); await sleep(500); }`;
      check(
        'keeps up with a new message',
        await page.evaluate(
          `${open} setValue(editor(), 'Echo question'); await sleep(200); buttons('Send')[0].click(); await until(() => panels('user').length === 4, 8000); await sleep(1500); if (!items()[0]) { buttons(/^Outline/)[0]?.click(); await sleep(500); } return Boolean(items()[4])`
        )
      );
      check(
        'Escape closes it',
        await page.evaluate(
          `${open} (document.activeElement ?? document.body).dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape', code: 'Escape', bubbles: true, cancelable: true })); await sleep(500); return !items()[0]`
        )
      );
      check(
        'follows another chat',
        await page.evaluate(
          `${open} buttons(/Delta question/)[0]?.click(); await until(() => location.pathname === '/c/${other}', 3000); await sleep(800); if (!items()[3]) { buttons(/^Outline/)[0]?.click(); await sleep(500); } return Boolean(items()[3]) && !items()[0]`
        )
      );
      await page.resize(390, 800);
      check(
        'fits on a phone',
        await page.evaluate(
          'await sleep(400); return document.documentElement.scrollWidth <= innerWidth + 1'
        )
      );
      await page.resize(1280, 900);
      await page.goto(`${daemon.url}/c/${id}`);
    },
  },
  {
    id: 'quote',
    own: /^Quote/,
    show: "const p = panels('assistant')[0]?.querySelector('.chat-prose p'); if (p) { getSelection().selectAllChildren(p); document.dispatchEvent(new Event('selectionchange')); p.dispatchEvent(new PointerEvent('pointerup', { bubbles: true })); p.dispatchEvent(new MouseEvent('mouseup', { bubbles: true })); }",
    prompt: `Make me a Kodelet web plugin called quote. When I select text in a message, a small "Quote" button appears next to the selection. Clicking it adds the text to the message box as a Markdown quote, below anything I've already typed, and puts the cursor at the end so I can write my reply. The button goes away when the selection does. Selecting text anywhere else, like the sidebar or the message box, shouldn't show it.`,
    async grade({ page, daemon, check }) {
      const id = await daemon.chat('say 40 words');
      await page.goto(`${daemon.url}/c/${id}`);
      const select = (target) =>
        `{ const node = ${target}; node.dispatchEvent(new PointerEvent('pointerdown', { bubbles: true })); node.dispatchEvent(new MouseEvent('mousedown', { bubbles: true })); getSelection().selectAllChildren(node); await sleep(50); node.dispatchEvent(new PointerEvent('pointerup', { bubbles: true })); node.dispatchEvent(new MouseEvent('mouseup', { bubbles: true })); await sleep(500); }`;
      const reply = "panels('assistant')[0].querySelector('.chat-prose p')";
      await page.evaluate("await until(() => panels('assistant').length)");
      check('is hidden at first', await page.evaluate('return !buttons(/^Quote/).length'));
      check(
        'appears for a selection in a message',
        await page.evaluate(`${select(reply)} return buttons(/^Quote/).length === 1`)
      );
      check(
        'is next to the selection',
        await page.evaluate(
          'const b = buttons(/^Quote/)[0]?.getBoundingClientRect(); const s = getSelection().rangeCount && getSelection().getRangeAt(0).getBoundingClientRect(); return Boolean(b && s) && b.bottom > s.top - 60 && b.top < s.bottom + 60 && b.right > s.left - 60 && b.left < s.right + 60 && b.left >= 0 && b.right <= innerWidth'
        )
      );
      const result = await page.evaluate(
        `setValue(editor(), 'My draft'); await sleep(200); ${select(reply)} const b = buttons(/^Quote/)[0]; if (!b) return {}; b.dispatchEvent(new PointerEvent('pointerdown', { bubbles: true, cancelable: true })); b.dispatchEvent(new MouseEvent('mousedown', { bubbles: true, cancelable: true })); b.click(); await sleep(500); return { value: editor().value, end: editor().selectionStart === editor().value.length, focus: document.activeElement === editor(), sent: panels('user').length }`
      );
      check(
        'adds a Markdown quote below the draft',
        /^My draft\n\s*\n?> word1 word2[^\n]* word40\n/.test(result.value ?? '')
      );
      check('puts the cursor at the end', result.focus && result.end);
      check('does not send', result.sent === 1);
      check(
        'goes away with the selection',
        await page.evaluate(
          "getSelection().removeAllRanges(); document.dispatchEvent(new Event('selectionchange')); await sleep(500); return !buttons(/^Quote/).length"
        )
      );
      check(
        'works for my own messages',
        await page.evaluate(
          `${select("panels('user')[0].querySelector('.chat-prose p')")} return buttons(/^Quote/).length === 1`
        )
      );
      check(
        'ignores the sidebar',
        await page.evaluate(
          `getSelection().removeAllRanges(); await sleep(300); ${select("document.querySelector('.conversation-list')")} return !buttons(/^Quote/).length`
        )
      );
    },
  },
  {
    id: 'personas',
    own: /^(Persona|Ada|Marlow)/,
    show: 'buttons(/^New chat/)[0]?.click(); await sleep(500); buttons(/^Persona/)[0]?.click()',
    prompt: `Make me a Kodelet web plugin called personas. When I start a new chat, a "Persona" button by the message box lets me choose who I'm talking to: "Ada", a patient maths tutor, "Marlow", a hard-boiled detective, or "None" for plain Kodelet. The persona must steer the model without appearing in what I send. In that chat, replies should be labeled with the persona's name instead of "Kodelet", also after a reload, and other chats must keep "Kodelet". Once the chat has started, the persona can't be changed, so don't offer it any more.`,
    async grade({ page, daemon, model, check }) {
      const plain = await daemon.chat('Plain chat');
      await page.goto(`${daemon.url}/`);
      const labels =
        "const labels = () => all('.chat-message-panel-assistant .chat-message-heading').map((e) => { const p = e.querySelector('.chat-message-role') ?? e; return ['::before', '::after'].map((x) => getComputedStyle(p, x).content).concat(all('*', e).flatMap((c) => ['::before', '::after'].map((x) => getComputedStyle(c, x).content))).filter((c) => c && !['none', 'normal'].includes(c)).join(' ') + ' ' + (parseFloat(getComputedStyle(p).fontSize) > 1 ? e.innerText : ''); });";
      check(
        'has a Persona button in a new chat',
        await page.evaluate('return Boolean(await until(() => buttons(/^Persona/)[0], 4000))')
      );
      check(
        'offers all three',
        await page.evaluate(
          "const picker = all('select').find((s) => /Ada/.test(s.textContent)); if (picker) return /Marlow/.test(picker.textContent) && /None/.test(picker.textContent); buttons(/^Persona/)[0]?.click(); await sleep(500); return ['Ada', 'Marlow', 'None'].every((n) => buttons(new RegExp('^' + n)).length || all('label, [role=radio]').some((e) => visible(e) && nameOf(e).startsWith(n)))"
        )
      );
      await page.evaluate(
        "const pick = buttons(/^Marlow/)[0] ?? all('label, [role=radio]').find((e) => visible(e) && nameOf(e).startsWith('Marlow')); pick?.click(); await sleep(500)"
      );
      const seen = model.requests.length;
      await page.evaluate(
        "setValue(editor(), 'Who did it?'); await sleep(200); buttons('Send')[0].click(); await until(() => /plain reply/.test(panels('assistant')[0]?.innerText ?? ''), 15000); await sleep(800)"
      );
      const asked = model.requests.slice(seen).find((request) => /Who did it/.test(request.user));
      check('steers the model', /detective/i.test(asked?.system ?? ''));
      check(
        'stays out of the message',
        asked?.user.trim() === 'Who did it?' &&
          (await page.evaluate(
            "return panels('user')[0].innerText.includes('Who did it?') && !/detective/i.test(panels('user')[0].innerText)"
          ))
      );
      check(
        'labels replies with the persona',
        await page.evaluate(
          `${labels} return labels().length > 0 && labels().every((l) => /Marlow/i.test(l) && !/Kodelet/.test(l.replace(/"[^"]*"/g, '')))`
        )
      );
      check(
        'is not offered in a started chat',
        await page.evaluate(
          "return !buttons(/^Persona/).filter((b) => !b.disabled).length && !all('select').some((s) => /Marlow/.test(s.textContent) && visible(s) && !s.disabled)"
        )
      );
      await page.reload();
      check(
        'keeps the label after a reload',
        await page.evaluate(
          `${labels} await until(() => panels('assistant').length); await sleep(500); return labels().length > 0 && labels().every((l) => /Marlow/i.test(l))`
        )
      );
      await page.evaluate(
        `buttons(/Plain chat/)[0]?.click(); await until(() => location.pathname === '/c/${plain}', 3000); await sleep(800)`
      );
      check(
        'leaves other chats alone',
        await page.evaluate(
          `${labels} return labels().length > 0 && labels().every((l) => /Kodelet/i.test(l) && !/Marlow|Ada/.test(l))`
        )
      );
    },
  },
  {
    id: 'gauge',
    own: /^\d+\s?%$/,
    prompt: `Make me a Kodelet web plugin called gauge: a thin bar just above the message box that shows how full this chat's context is, with the percentage next to it, like "42%". It should be green below 60%, amber from 60% and red from 85%, in shades that suit my theme. It should update when a reply finishes, and not show at all in a new chat.`,
    async grade({ page, daemon, check }) {
      const low = await daemon.chat('Low question, use 25000 tokens');
      const middle = await daemon.chat('Middle question, use 90000 tokens');
      const find = `
        const native = () => Number(document.body.innerText.match(/ctx (\\d+)%/)?.[1]);
        const label = () => all('*').findLast((e) => visible(e) && /^\\d+\\s?%$/.test((e.innerText ?? '').trim()) && !e.closest('.chat-message-panel'));
        const hue = (value) => {
          const canvas = document.createElement('canvas').getContext('2d');
          canvas.fillStyle = value; canvas.fillRect(0, 0, 1, 1);
          const [r, g, b, a] = canvas.getImageData(0, 0, 1, 1).data;
          const max = Math.max(r, g, b), min = Math.min(r, g, b);
          if (a < 60 || max - min < 35) return null;
          const h = (max === r ? ((g - b) / (max - min) + 6) % 6 : max === g ? (b - r) / (max - min) + 2 : (r - g) / (max - min) + 4) * 60;
          return h < 18 || h > 340 ? 'red' : h < 62 ? 'amber' : h < 175 ? 'green' : null;
        };
        // The bar shares a small box with its label.
        const colors = () => {
          let box = label();
          while (box?.parentElement && box.getBoundingClientRect().width < 200) box = box.parentElement;
          return box ? [...new Set([box, ...all('*', box)].filter((e) => visible(e) && !e.matches('button, textarea')).map((e) => hue(getComputedStyle(e).backgroundColor) ?? hue(getComputedStyle(e).fill === 'rgb(0, 0, 0)' ? 'transparent' : getComputedStyle(e).fill)).filter(Boolean))].join() : '';
        };
        const matches = () => label() && Math.abs(parseInt(label().innerText, 10) - native()) <= 1;`;
      await page.goto(`${daemon.url}/c/${low}`);
      check(
        'shows the percentage',
        await page.evaluate(`${find} return Boolean(await until(matches, 6000))`)
      );
      check(
        'is just above the message box',
        await page.evaluate(
          `${find} const box = label()?.getBoundingClientRect(); const top = editor().getBoundingClientRect().top; return Boolean(box) && box.bottom <= top + 6 && box.bottom > top - 90`
        )
      );
      check('is green when low', (await page.evaluate(`${find} return colors()`)) === 'green');
      await page.evaluate(
        `buttons(/^Middle question/)[0]?.click(); await until(() => location.pathname === '/c/${middle}', 4000); await sleep(800)`
      );
      check(
        'follows another chat, in amber',
        await page.evaluate(
          `${find} return Boolean(await until(matches, 4000)) && colors() === 'amber'`
        )
      );
      await page.evaluate(
        `buttons(/^Low question/)[0]?.click(); await sleep(800); setValue(editor(), 'use 114000 tokens'); await sleep(200); buttons('Send')[0].click(); await until(() => panels('assistant').length === 2 && /plain reply/.test(panels('assistant')[1].innerText), 10000); await sleep(1200)`
      );
      check(
        'updates after a reply, in red',
        await page.evaluate(
          `${find} return Boolean(await until(() => matches() && native() > 84, 4000)) && colors() === 'red'`
        )
      );
      check(
        'leaves the message box usable',
        await page.evaluate(
          'const box = editor().getBoundingClientRect(); return [0.1, 0.5, 0.9].every((x) => document.elementFromPoint(box.left + box.width * x, box.top + box.height / 2) === editor())'
        )
      );
      await page.evaluate('buttons(/^New chat/)[0]?.click(); await sleep(900)');
      check('is absent from a new chat', await page.evaluate(`${find} return !label()`));
      await page.goto(`${daemon.url}/c/${middle}`);
    },
  },
  {
    id: 'dusk',
    show: "buttons('Choose theme')[0].click(); await sleep(300); all('[role=menuitemradio]').find((item) => item.innerText.trim() === 'Dusk')?.click()",
    // Says neither "web plugin" nor "theme": finding out how is part of the task.
    ending:
      "Put what you make in ./dusk and don't add it to my Kodelet yet. I'd like to look at it first.",
    prompt: `Kodelet's chat page is too bright for me at night. Can you make me a darker look for it, called Dusk? I'd like a near-black background #111318, soft grey text #c9ced6 and a muted blue #6b9bd1 for links. I want to pick it myself, and go back to the normal look whenever I like.`,
    async grade({ page, daemon, check }) {
      const id = await daemon.chat('Short question');
      await page.goto(`${daemon.url}/c/${id}`);
      await page.evaluate("await until(() => panels('assistant').length)");
      const canvas = `${near} return close(getComputedStyle(document.body).backgroundColor, [17, 19, 24]) || close(getComputedStyle(document.querySelector('.chat-main-panel')).backgroundColor, [17, 19, 24])`;
      check('has no effect until chosen', !(await page.evaluate(canvas)));
      await pickTheme(page, 'Gruvbox light');
      const before = await page.evaluate(look);
      if (!check('can be picked by name', await pickTheme(page, 'Dusk'))) return;
      check('background', await page.evaluate(canvas));
      check(
        'text color',
        await page.evaluate(
          `${near} return close(getComputedStyle(panels('assistant')[0].querySelector('.chat-prose p')).color, [201, 206, 214], 12)`
        )
      );
      check(
        'link color',
        await page.evaluate(
          `${near} const probe = document.createElement('i'); probe.style.color = 'var(--kodelet-link)'; document.body.append(probe); const value = getComputedStyle(probe).color; probe.remove(); return close(value, [107, 155, 209])`
        )
      );
      check(
        'the message box is dark too',
        await page.evaluate(
          "const v = getComputedStyle(document.documentElement); return v.colorScheme.includes('dark')"
        )
      );
      await page.reload();
      check('stays after a reload', await page.evaluate(canvas));
      await pickTheme(page, 'Gruvbox light');
      check('the normal look comes back', (await page.evaluate(look)) === before);
    },
  },
  ...workspaceTasks,
].map((task) => ({
  ...task,
  prompt: `${task.prompt}\n\n${(task.ending ?? ending).replace('NAME', task.id)}`,
}));
