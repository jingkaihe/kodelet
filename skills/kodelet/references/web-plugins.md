# Build a web plugin

A web plugin changes Kodelet's chat page for **every user and project on a server**. Its JavaScript runs unsandboxed, with the signed-in user's privileges.

## Work in this order

1. **Read the code that you build on.** `kodelet web-plugin source` prints a folder with the page's components and CSS, the SDKs and a complete example, for the version you have. See [where to look](#where-to-look).
2. **Write the plugin** in its own folder: `plugin.json` and `index.js`.
3. **Try it, and look at it.** `kodelet web-plugin check ./name` opens it on a temporary server and saves screenshots. **You aren't done until you have looked at them**, with `view_image` or whatever shows you images: text that is too large, clashing colors and overlaps aren't reported as errors. Use `--script` to [do what a user would](#try-it).
4. **Install it only if the user approves.** `kodelet web-plugin install --trust ./name` changes the page for everyone. Leave it in its folder if they didn't ask you to install it.

Kodelet 0.10.0 and older lack `source`, `check`, `build` and [shared slots](#compose-controls-without-losing-native-behavior). There, read [the code on GitHub](https://github.com/jingkaihe/kodelet) at the tag of `kodelet version`, and try plugins on a separate `kodelet serve` with its own `HOME`.

## Pick the smallest change

| Goal | Use | Scope |
| --- | --- | --- |
| Change colors, fonts, artwork or layout | `theme()` | Each browser chooses from installed themes. |
| Change a chat control | `replace()`, usually wrapping `BuiltIn` | All chats, even when another theme is selected. |
| Add a bot to native chat | `composer.footer` and `actions.setSession` | One conversation, fixed on first send. |
| Run a separate chat with live hooks | Injected browser `client` | Sessions the plugin creates or resumes. |
| Save editable templates across devices | Optional plugin service | Scope records by authenticated user and optionally project. |
| Add a workspace page to one project | `panel_get` and `panel_apply` | Sandboxed right rail, not the chat sidebar. |
| Add a tool, result card or command button | [Runner extension](extensions.md) | Runner tool policy; never import its scripts into chat. |

## Where to look

Paths are within the folder that `source` prints. The UI is in `pkg/webui/frontend/src/`.

| For | Read |
| --- | --- |
| Every slot's data and actions, theme options, dictation | `plugins/api.ts` in the UI. It is the contract; the rest can change. |
| What surrounds a slot | `ChatComposer.tsx`, `ChatTranscript.tsx`, `ChatToolActivity.tsx`, `ChatSidebar.tsx` or `ConversationTabs.tsx` in `components/chat/` |
| Selectors and layout | `styles/`: `composer.css`, `chat.css`, `content.css`, `sidebar.css`, `tool-activity.css`. Colors and fonts are in `foundation.css`. |
| What each tool returns in `result.metadata` | `components/tool-renderers/` |
| Sessions, `client.api` and stream events | `client.ts`, `transport.ts` and `types.ts` in `sdk/typescript/src/web/` |
| Plugin services and their storage | `sdk/typescript/src/service.ts` and `service/sqlite.ts` |
| A floating panel, its own chats, live tools and a service | `docs/web-plugins/jeeves/` |

## Wrap the composer without a build step

Create `draft-meter/plugin.json`:

```json
{"name":"draft-meter","apiVersion":1}
```

Create `draft-meter/index.js`:

```js
export default function activate({ React, replace }) {
  const h = React.createElement;
  replace('composer.footer', function Meter({ BuiltIn, data, actions }) {
    return h(React.Fragment, null,
      h(BuiltIn),
      h('button', { type: 'button', className: 'plugin-button', onClick: actions.focus },
        Array.from(data.draft).length + ' characters'));
  });
}
```

Register during activation, once per slot. An unknown slot, a taken theme name or a thrown error discards **all** of that plugin's registrations, not its global side effects. Don't block activation on optional network requests.

## Match the page

Without a class, text and buttons are 16px and an `h2` is 24px, which is larger than the page around them. Start with these, which follow every theme:

| Class | For |
| --- | --- |
| `plugin-button` | Compact button. `aria-pressed` and `aria-expanded` highlight it. |
| `plugin-panel` | Popover or floating panel. Position it yourself. |
| `plugin-input` | Text field |
| `plugin-title` | Heading of a panel or a sidebar section |
| `plugin-note` | Small secondary text. Add `role="alert"` for an error. |

For anything else, use the theme's variables, never fixed colors: `--kodelet-dark` (text), `--kodelet-light` (page), `--kodelet-surface`, `--kodelet-elevated`, `--kodelet-muted`, `--kodelet-link`, `--kodelet-success`, `--kodelet-warning`, `--kodelet-error` and `--kodelet-on-accent`. The names describe the light theme: in a dark one, `--kodelet-dark` is light. Fonts are `--font-mono` for chats and `--font-heading` for the sidebar and dialogs.

Put larger styles in a CSS module, which needs the [build step](#bundle-only-when-needed):

```jsx
import styles from './panel.module.css'; // .card { padding: 0.5rem }
<div className={styles.card} />
```

The page loads the stylesheet with the plugin, and no other plugin can have the same class. `:global(.chat-prose)` reaches a class of the page, and `url(./art.webp)` works. Without a build, use `export const css = '…'` in `index.js`, and start each class with the plugin's name. Don't add style tags.

A floating element must stay clear of the message box and its Send button, on a phone too. Show an error as one short sentence, not the server's whole message.

### Bundle only when needed

Use a name matching `[a-z][a-z0-9-]{0,63}`. A plugin is `plugin.json` (≤16 KiB) and one self-contained UTF-8 ESM `index.js` (≤4 MiB). For JSX, TypeScript, packages or assets, name the source file and let the CLI bundle it when installing:

```json
{"name":"draft-meter","apiVersion":1,"build":{"index":"index.jsx"}}
```

This needs Bun, or Node.js with npm. For JSX, keep the injected React in lexical scope; don't bundle a second one. Include `package-lock.json` for packages. Without `build`, the CLI uploads `index.js` as it is, so don't leave it out if `index.js` imports other files.

Images import as data URLs. A plain `.css` file imports as text, for `theme({ css })`; there, interpolate image URLs, since a relative `url()` won't be bundled. The 4 MiB limit applies after inlining images.

## Make a selectable theme

For a theme-only plugin, use this as `index.js` with a manifest named `forest`. Register multiple choices by calling `theme` again with a different name. No YAML, slot or service is needed.

```js
export default function activate({ theme }) {
  theme({
    name: 'forest', label: 'Forest', base: 'gruvbox-dark',
    colors: { background: '#1b2420', accent: '#7fb069' },
    fonts: { body: 'Inter', mono: 'Menlo' },
    css: '.chat-main-panel { background-image: linear-gradient(#7fb06918, transparent) }',
  });
}
```

- Theme names follow the plugin naming rules. Reserve `system` and the three bases: `kodelet`, `kodelet-classic` and `gruvbox-dark`. Give each choice a single-line label of up to 60 characters.
- Use `#rrggbb` colors and one local family per `body`, `heading` or `mono`. Set `background`, `surface`, `foreground`, `accent` and `onAccent` for contrast. Links inherit `accent` unless you set `link`. Other colors: `muted`, `elevated`, `border`, `selection`, `success`, `warning` and `error`.
- Put shared colors in the palette, not just CSS. First paint and standalone terminal and panel windows use cached palette values, not plugin code. Pass artwork and layout as `css`; the host removes it on switch. A manually appended style tag stays behind.
- These selectors are stable: `.chat-sidebar-surface`, `.chat-main-panel`, `.chat-message-panel-user`, `.chat-message-panel-assistant`, `.chat-prose` (message text), `.composer-surface` (the message box) and `.composer-editor`. Others can change between versions.
- Keep branding in the plugin. CSS-generated names are visual only, not accessible labels or model instructions. Preserve extension labels and non-default placeholders. Test empty **and** populated chats: a centered composer must move out of the transcript's way.

## Compose controls without losing native behavior

Slots receive read-only `data`, `actions` and a ready-to-render `BuiltIn`. Plugins can share a slot: each one's `BuiltIn` includes what the plugins before it, in name order, added. Render it once; omitting it hides the native control **and** those additions. The host restores them on render errors. Handle event and async errors yourself.

| Slot | What to watch for |
| --- | --- |
| `sidebar` | A replacement can hide search, pagination, settings and the **Web plugins** dialog. Keep a path to `BuiltIn`. Use `onClick={() => actions.newChat()}` so React doesn't pass a click event as a project ID. |
| `conversation.tabs` | Draft tabs are real tabs. Use IDs, not titles or positions; pass the full ordered list of IDs to `actions.reorder`. |
| `composer.footer` | A wrapper div breaks the grid. Use a fragment, and put several controls of yours in one `div`, which gets its own row. Use `type="button"`. Preserve draft text and attachments. Respect `canSubmit`, `submitLabel` and `canStop`; sending during streaming may steer or queue. |
| `message.footer` | A footer belongs to a copyable block, not necessarily a whole turn. Check `role`, `streaming` and `extensionId` before adding labels or save buttons. |
| `tool.card` | `data.calls` can have several calls that share one card, and unfinished ones. `result.success` is false for a command that failed; bash's `result.metadata` has `command`, `output` and `exitCode`. `copyInput(index)` and `copyResult(index)` copy JSON, not just the output. Render untrusted output as text; leave sandboxed HTML to `BuiltIn`. |

For sibling slots, share a small store inside `activate` via `React.useSyncExternalStore`. Return the same snapshot until it changes. Keep unsent text in the host. After navigation, wait for the target draft before applying a pending action. Abort or ignore stale responses so a slow tab cannot overwrite the next chat.

To show UI of your own, such as a floating panel, render it beside `BuiltIn` with `position: fixed`. `composer.footer` suits one that needs the draft, `conversation.tabs` one that doesn't. Keep its state in that store, since a slot can remount. For Alt shortcuts, check `event.code`: Option+N on a Mac has the `key` `Dead`.

## Separate a bot template from a conversation

Call this from a user action in `composer.footer`. Disable the action when `setSession` is absent. It replaces settings, so retain unrelated fields and metadata.

```js
function chooseTutor({ data, actions }) {
  actions.setSession?.({
    ...data.session,
    instructions: 'Explain with an analogy, then ask one question.',
    metadata: { ...data.session?.metadata, 'tutor.name': 'Nova', 'composer.placeholder': 'Ask Nova…' },
  });
  actions.focus();
}
```

- Don't prepend “Be Nova…” to `data.draft`: it leaks into titles and history. `setSession` neither edits nor sends the draft. Pass `null` only to clear **all** draft settings. Instructions are inspectable, not secret. Sidebar summaries expose `sessionMetadata`, not the prompt.
- The first send snapshots settings. Edit a reusable template in its store, then start a **new** chat. Render old chats from their saved metadata, not today's template. Keep stable template IDs separate from display names.
- Omit tool settings to inherit normal tools. `noTools: true` and `allowedTools: []` both disable tools. Restrictions can only narrow permissions; don't save a single turn's recipe limits as bot defaults.

### Ask the model something on the side

This leaves the user's chat alone, and nothing in the sidebar:

```js
async function rewrite({ client }, text, onText, signal) {
  const session = await client.createSession({ noTools: true, instructions: 'Rewrite the text for a beginner.' });
  try {
    await session.send(text, {
      signal,
      onEvent: (event) => { if (event.kind === 'text-delta') onText(event.delta); },
    });
  } finally {
    await session.close();
    await client.api.deleteConversation(session.id).catch(() => {});
  }
}
```

`send` rejects if the turn fails. Replies are Markdown: ask for plain text, or bundle a renderer that escapes HTML.

### When you need live hooks

The injected `client` shares authentication, **not** the active chat. Use `await client.api.getProjects()` for direct API access. For a separate session, pass the injected `client` and `defineExtension` to a user-triggered action:

```js
async function ask({ client, defineExtension }, text) {
  const brief = defineExtension(ext => {
    ext.on('agent.init', () => ({ systemPrompt: { append: 'Answer in one sentence.' } }));
  });
  const session = await client.createSession({ extensions: [brief] });
  try {
    return (await session.send(text)).content;
  } finally {
    await session.close();
  }
}
```

Use injected `z` for tool schemas. The runner must permit extensions. Callbacks live in this page; reattach them in the same order on `createSession({ resume: id, extensions })`. Never close the host client or bundle the Node SDK into chat.

## Add persistence only when needed

Use component state for open menus. Browser storage is local to an origin, not an identity or a cross-device database. For durable templates or saved replies, use a separately reviewed service. The plugin owns its schema, migrations and backups.

- **Local:** add `"service":{"transport":"stdio","command":"node","args":["server.mjs"]}` to the manifest. The exact `server.mjs` argument uploads that separate bundle (≤4 MiB). It runs as the daemon OS user. Use `kodelet/service` only there; reserve stdout for JSON-RPC and log to stderr. See [an example](#a-local-service).
- **HTTP:** use `"service":{"transport":"http"}`. Configure HTTPS or literal loopback HTTP under the exact plugin name. Authenticate the daemon before trusting forwarded context. Keep the token in a nonempty, owner-only regular file (e.g. `0600`), never in the browser.
- **Both:** opt in via trusted daemon configuration, not project YAML. Restart with token or OIDC web authentication after changes, including token rotation. Install with an administrator bearer credential; `--trust` covers the service too. Safe mode skips browser plugins; it doesn't stop services.

```yaml
serve:
  web_plugin_services:
    enabled: true
    http: # Omit this section for local services.
      draft-meter:
        url: https://example.com/rpc
        token_file: /run/secrets/draft-meter
```

Call `await service.call('notes.add', { text }, { projectId, signal })`. Any chat user can call it without your UI. Validate input and authorize using daemon-provided `ctx.userId`, `ctx.roles` and `ctx.projectId`. A shared web token means one identity. With `sqlite()` (Node 22.13+), `db.scope(ctx).user` spans projects; `.project` is **per user per project**, not shared team storage.

### A local service

This keeps a list for each user. In `plugin.json`, build both files:

```json
{
  "name": "notes", "apiVersion": 1,
  "build": { "index": "index.jsx", "server": "server.js" },
  "service": { "transport": "stdio", "command": "node", "args": ["server.mjs"] }
}
```

```js
// server.js. Run "npm init -y && npm install --package-lock-only kodelet" in this folder first.
import { defineService, runService, sqlite, z } from 'kodelet/service';

const service = defineService();
const db = await sqlite();
const read = (user) => user.get('notes') ?? [];
service.method('notes.list', z.strictObject({}), (_, ctx) => read(db.scope(ctx).user));
service.method('notes.add', z.strictObject({ text: z.string().trim().min(1).max(10_000) }), ({ text }, ctx) => {
  const { user } = db.scope(ctx);
  user.set('notes', [...read(user), text]);
  return read(user);
});
try {
  await runService(service);
} finally {
  db.close();
}
```

Send changes, such as one note to add, not the whole list, so that two open pages can't undo each other's edits.

If implementing the service without the SDK, expect JSON-RPC 2.0 with `params.input` and `params.context`. Echo the string `id` and return either `result` or `error`. Use one JSON object per line over stdio, or respond to HTTP POST with a 2xx status and a JSON-RPC body.

Version writes so stale tabs cannot overwrite newer edits. On conflict, reload the current state. On timeout, read back before retrying: a write may have committed. Keep below the 1 MiB message and 30-second call limits, including queue time. An old bundle cannot call a replaced service; reload the page.

## Try it

`check` needs Chrome, but no credentials: a scripted model answers every chat, including the plugin's own. It reports slots, themes, errors and covered controls, and saves screenshots of a new chat, a sample chat, a dark theme and a phone. A plugin with themes is shown in each of them.

```bash
cat > /tmp/meter.js <<'EOF'
await type('hello');
await click('5 characters');
return { focused: document.activeElement.matches('.composer-editor') };
EOF
kodelet web-plugin check ./draft-meter --script /tmp/meter.js
```

- Each `--script` runs on the sample chat after a fresh load, and ends with a screenshot. Repeat it to test what survives a reload. `kodelet web-plugin check --help` lists the helpers, and the messages that make the model use tools, reply slowly or fail.
- Leave your UI open at the end of a script, so that its screenshot shows it.
- Cover what the user asked for, then what they would notice: an empty state, a long draft, a failed request and a reply that is still arriving.
- With a service, storage lasts between scripts of one `check`. It can't reach an HTTP service.

## Install and recover

Set `KODELET_SERVER` and `KODELET_AUTH_TOKEN` to use a server other than the local one. After installing, reload the page. `kodelet web-plugin list` shows why a plugin failed on anyone's page. Reinstall the same name to update; a disabled plugin stays off until `web-plugin enable`.

If a plugin breaks the page, open `/?safe-mode=1`, then run `kodelet web-plugin disable name` or use **Web plugins** in the sidebar, and reload all tabs. That stops its service, but can't unload JavaScript already running. `uninstall` also removes its files, and with `--purge` its service data.

To share plugins on GitHub, commit each one to `web-plugins/<name>/`, as source with `build` or already built. `kodelet plugin add owner/repo[@ref]` installs them with the repository's skills, recipes and extensions; `kodelet web-plugin install owner/repo[@ref]` installs only the web plugins. Both ask first. Without a terminal they show the web plugins but don't install them unless given `--trust`; get the user's approval before passing that.
