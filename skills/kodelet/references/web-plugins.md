# Build a web plugin

Install a local folder with `kodelet web-plugin install`, or plugins from GitHub with `kodelet plugin add owner/repo`. An administrator installs one version for **every user and project on a daemon**. Its JavaScript runs unsandboxed in signed-in chat, with the current user's privileges. Review the code and its packages, confirm the target and get approval before installing.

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
      h('button', { type: 'button', onClick: actions.focus },
        Array.from(data.draft).length + ' characters'));
  });
}
```

Register during activation. Plugins activate in name order; the first successful claim wins. A duplicate slot or theme name, invalid registration or thrown error discards **all** of that plugin's registrations, not its global side effects. Don't block activation on optional network requests. [Test this example](#prove-it-works-and-recover) before adding features.

### Bundle only when needed

Use a name matching `[a-z][a-z0-9-]{0,63}`. A plugin is `plugin.json` (≤16 KiB) and one self-contained UTF-8 ESM `index.js` (≤4 MiB). For JSX, TypeScript, packages or assets, name the source file and let the CLI bundle it when installing:

```json
{"name":"draft-meter","apiVersion":1,"build":{"index":"index.jsx"}}
```

This needs Bun, or Node.js with npm. For JSX, keep the injected React in lexical scope; don't bundle a second one. List packages in `package.json` and include `package-lock.json`. Add `"server":"server.js"` to `build` for a service's `server.mjs`. Without `build`, the CLI uploads `index.js` as it is, so never leave `build` out of a plugin whose `index.js` imports other files. See [the build rules](https://github.com/jingkaihe/kodelet/blob/main/docs/web-plugins/README.md#build-from-source).

Import CSS as text and images as data URLs; interpolate the URLs into that CSS. A relative `url(./meadow.webp)` in a text import won't be bundled. The 4 MiB limit applies after inlining images.

To share plugins on GitHub, commit each one to `web-plugins/<name>/`, as source with `build` or already built. `kodelet plugin add owner/repo[@ref]` installs them with the repository's skills, recipes and extensions; it asks first, and without a terminal it skips them unless given `--trust`. Get the user's approval before passing that. `kodelet web-plugin install --trust owner/repo[@ref]` installs only the web plugins.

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
- Keep branding in the plugin. Internal selectors can change. CSS-generated names are visual only, not accessible labels or model instructions. Preserve extension labels and non-default placeholders. Test empty **and** populated chats: a centered composer must move out of the transcript's way.

## Compose controls without losing native behavior

Slots receive read-only `data`, `actions` and a ready-to-render `BuiltIn`. Render it once to wrap the native control; omit it only to replace it. The host restores native UI on render errors. Handle event and async errors yourself.

| Slot | What to watch for |
| --- | --- |
| `sidebar` | A replacement can hide search, pagination, settings and the **Web plugins** dialog. Keep a path to `BuiltIn`. Use `onClick={() => actions.newChat()}` so React doesn't pass a click event as a project ID. |
| `conversation.tabs` | Draft tabs are real tabs. Use IDs, not titles or positions; pass the full ordered list of IDs to `actions.reorder`. |
| `composer.footer` | A wrapper div breaks the grid. Use a fragment and `type="button"`. Preserve draft text and attachments. Respect `canSubmit`, `submitLabel` and `canStop`; sending during streaming may steer or queue. |
| `message.footer` | A footer belongs to a copyable block, not necessarily a whole turn. Check `role`, `streaming` and `extensionId` before adding labels or save buttons. |
| `tool.card` | Calls can be grouped, nested or unfinished. Use `copyInput(index)` and `copyResult(index)`. Render untrusted output as text; leave sandboxed HTML to `BuiltIn`. |

For sibling slots, share a small store inside `activate` via `React.useSyncExternalStore`. Return the same snapshot until it changes. Keep unsent text in the host. After navigation, wait for the target draft before applying a pending action. Abort or ignore stale responses so a slow tab cannot overwrite the next chat.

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

- **Local:** add `"service":{"transport":"stdio","command":"node","args":["server.mjs"]}` to the manifest. The exact `server.mjs` argument uploads that separate bundle (≤4 MiB). It runs as the daemon OS user. Use `kodelet/service` only there; reserve stdout for JSON-RPC and log to stderr.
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

If implementing the service without the SDK, expect JSON-RPC 2.0 with `params.input` and `params.context`. Echo the string `id` and return either `result` or `error`. Use one JSON object per line over stdio, or respond to HTTP POST with a 2xx status and a JSON-RPC body.

Version writes so stale tabs cannot overwrite newer edits. On conflict, reload the current state. On timeout, read back before retrying: a write may have committed. Keep below the 1 MiB message and 30-second call limits, including queue time. An old bundle cannot call a replaced service; reload the page.

## Prove it works and recover

Use an isolated test daemon. Set `KODELET_SERVER` to its base URL and `KODELET_AUTH_TOKEN` to its administrator credential. Keep token URLs out of screenshots and logs. Check the **running daemon's** build, not just the CLI: a new local binary doesn't upgrade an old page.

```bash
: "${KODELET_SERVER:?Set the test daemon URL first}"
kodelet web-plugin list --server "$KODELET_SERVER"
kodelet web-plugin install --server "$KODELET_SERVER" --trust ./draft-meter
kodelet web-plugin list --server "$KODELET_SERVER"
```

1. **Load:** Check enabled status and digest. Reload signed-in chat, type `hello`, verify **5 characters** and click the count. Focus should return without sending. If missing, check the console for activation errors and inspect `/api/web-plugins`. A successful install doesn't prove activation.
2. **Switch:** Try a narrow viewport, keyboard navigation, a long draft and rapid tab changes. For a theme, select it, switch to a built-in, then reload. Check computed colors and the absence of leftover artwork. Change themes with a terminal and project panel already open.
3. **Persist:** For bots, compare submitted text with the saved session. Edit a template and check both old and new chats. For services, test a second window, a different identity and a restart. To prove a tool ran, ask it to read a fresh fixture value absent from the prompt and inspect the saved tool result.
4. **Recover:** Open `/?safe-mode=1`: native controls should return without erasing the theme choice or saved session policy. Reinstall the same name to update; a disabled plugin stays off until `web-plugin enable`. Run `kodelet web-plugin disable --server "$KODELET_SERVER" draft-meter`, or use **Web plugins** in the sidebar, and reload all tabs. Disabling stops the service but cannot unload JavaScript already running. `uninstall` also removes its files, and with `--purge` its service data.

## Read the code on GitHub

- [TypeScript SDK source](https://github.com/jingkaihe/kodelet/tree/main/sdk/typescript/src) — start with the [browser client and sessions](https://github.com/jingkaihe/kodelet/blob/main/sdk/typescript/src/web/client.ts) or the [Node service API](https://github.com/jingkaihe/kodelet/blob/main/sdk/typescript/src/service.ts).
- [Jeeves](https://github.com/jingkaihe/kodelet/tree/main/docs/web-plugins/jeeves) — see how a [panel beside the chat](https://github.com/jingkaihe/kodelet/blob/main/docs/web-plugins/jeeves/index.jsx) runs its own chats with live browser tools and a saved tool allowlist.
- [Plugin API](https://github.com/jingkaihe/kodelet/blob/main/pkg/webui/frontend/src/plugins/api.ts) — check the slot and theme types alongside the [Forest example](#make-a-selectable-theme).
