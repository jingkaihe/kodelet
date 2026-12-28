# Trusted web plugins

A plugin runs as **each signed-in user** on the daemon's chat page. Read [installation and recovery](../MANUAL.md#trusted-web-plugins) first. Start with the [five-minute plugin recipe](../../skills/kodelet/references/web-plugins.md), then see [Orbit](#try-orbit-a-complete-chat-example) or [Jeeves](#try-jeeves-an-assistant-beside-your-chats) for complete examples. The right workspace rail uses [project panels](../MANUAL.md#panels), not plugins.

## Build a plugin directory

| File | Contract |
| --- | --- |
| `plugin.json` | Up to 16 KiB. Example: `{"name":"draft-meter","apiVersion":1}`. Names match `[a-z][a-z0-9-]{0,63}`. |
| `index.js` | One self-contained UTF-8 ES module up to 4 MiB. Default export: `function activate({ React, replace, theme, client, defineExtension, z, service })`. |
| `server.mjs` | Optional, for a [local process](#local-process) only. Never served to the browser. |

Bundle dependencies and assets yourself. Use the supplied React, including for classic JSX. Don't import another runtime, fetch executable code or rely on sibling files. The [v1 types and optional `definePlugin` helper](../../pkg/webui/frontend/src/plugins/api.ts) describe the full API.

## Lifecycle and slots

Call `replace(slot, Component)` or [`theme(options)`](#theme-options) during activation. Plugins activate in name order. The first successful claim wins. An invalid registration, duplicate slot or theme name, or activation error discards that plugin's registrations. Reload to pick up changes.

Components receive `{ data, actions, BuiltIn }`. Treat data as read-only. Include `<BuiltIn />` to wrap the native UI; omit it to replace it. Rendering errors restore the native control, not side effects or failed event handlers.

| Slot | Data | Actions |
| --- | --- | --- |
| `sidebar` | Active ID, conversations, projects, runners, pagination | `select`, `newChat`, `newProject`, `search`, `hide`, `loadOlder`, `fork` |
| `conversation.tabs` | Active ID, ordered tabs and activity | `select`, `close`, `reorder`, `newChat`, `newChatFrom`, `configure` |
| `message.footer` | One copyable text block, role, session, streaming state | `copy` |
| `composer.footer` | Draft, session, attachments, model, tokens, button state | `setDraft`, optional `setSession`, `focus`, `submit`, `stop` |
| `tool.card` | Grouped calls, partial or final results, nesting | `copyInput(index?)`, `copyResult(index?)` |

Keep the built-in composer footer in a fragment to preserve its grid. Use `type="button"` and wrap optional arguments: `onClick={() => actions.newChat()}`. Render untrusted messages and tool results as text. Only `BuiltIn` should display a runner's HTML card in its sandbox.

## Use the browser SDK in a plugin

For the **native composer**, call this from a user action before the first turn:

```js
actions.setSession?.({
  instructions: 'Explain with an analogy.',
  metadata: { 'composer.placeholder': 'Ask about physics…' },
});
```

Pass `null` to clear. The first send saves `data.session` separately from the transcript. Instructions are inspectable, not secret. The sidebar receives only metadata hints. Omit tool settings to inherit permissions; restrictions can only narrow them. Start another chat to change a saved session.

For an **independent chat**, use the [browser SDK](../../sdk/typescript/README.md#browser-sdk) with the injected `client`. It shares authentication, not the current draft or project. Live hooks apply only to sessions that attach them. Close your session, not the host client. Use `client.api` for direct daemon requests.

## Add a plugin service

Use a service only for durable state or server logic. It owns its data, migrations, backups and retention. Review both bundles. Follow the [daemon opt-in instructions](../MANUAL.md#trusted-web-plugins); installation requires an administrator bearer credential, not a browser cookie. Keep untrusted runners away from the daemon's OS account.

### Local process

```json
{
  "name": "notebook",
  "apiVersion": 1,
  "service": { "transport": "stdio", "command": "node", "args": ["server.mjs"] }
}
```

The exact argument `server.mjs` uploads that self-contained file (UTF-8, up to 4 MiB) and substitutes its installed path. Otherwise deploy the executable yourself. No shell or dependency installation is implied.

The daemon starts one process per plugin on first use, **with its own environment, secrets and OS permissions**. It sets `KODELET_PLUGIN_NAME` and `KODELET_PLUGIN_DATA_DIR` (`$KODELET_BASE_PATH/web-plugins/data/<name>`). All users and later versions share that directory. See the [Node service SDK](../../sdk/typescript/README.md#web-plugin-server-nodejs) for per-user and project storage.

### External HTTP service

Declare `"service":{"transport":"http"}`. Configure the endpoint under the exact plugin name in the trusted daemon configuration before installing. Local services such as Orbit don't need the `http` section.

```yaml
serve:
  web_plugin_services:
    enabled: true
    http:
      notebook:
        url: https://notebook.example.com/rpc
        token_file: /run/secrets/notebook-token
```

Use HTTPS or literal loopback HTTP. Store the bearer token in a nonempty, owner-only regular file (e.g. `0600`). Restart the daemon after changing settings or rotating the token. Validate the bearer token before trusting context. The daemon sends JSON POSTs without redirects, environment proxies or browser cookies. Return JSON-RPC with HTTP 2xx even for application errors.

### Wire format and authorization

The injected `service.call('notes.add', { text: 'Hello' }, { projectId, signal })` sends a request to the installed plugin. Both transports use JSON-RPC 2.0. For stdio use one UTF-8 object per line; reserve stdout for replies. Echo the string ID:

```jsonl
{"jsonrpc":"2.0","id":"abc","method":"notes.add","params":{"input":{"text":"Hello"},"context":{"plugin":"notebook","userId":"issuer|alice","roles":["user"],"projectId":"sky"}}}
{"jsonrpc":"2.0","id":"abc","result":{"saved":true}}
```

Any chat user can call the service without its UI. Validate `input` and authorize against daemon-provided `context`. A shared web token means a shared identity. Callers select optional `projectId`; the daemon checks read access. Reject missing scope for project operations.

Calls run serially per plugin: 30 seconds including queue time, 1 MiB per message. Method names match `[A-Za-z][A-Za-z0-9_.-]{0,127}` excluding `rpc.`. Only errors `-32601`, `-32602`, `-32003` and `-32009` expose messages; keep them public. Failed writes may have completed and aren't replayed. A failed process restarts on the next call. Reinstalling, disabling or uninstalling stops it and rejects stale clients.

## Try Orbit, a complete chat example

Review the [UI](orbit/index.jsx) and [service](orbit/server.ts). Use Node.js 22.13+ and a test daemon with services enabled. Disable competing slot owners first.

```bash
(cd sdk/typescript && npm ci)
mise run orbit-test
kodelet web-plugin install --trust --trust-service ./docs/web-plugins/orbit/dist
```

Reload. Choose a bot or add your own with one of [16 portraits](orbit/portraits.json). Click the portrait to edit a draft; the pencil updates future chats only. Existing chats keep their original instructions, model and tools. **Save → View in library → Quote in draft** reuses a reply without sending it.

Bot templates and saved replies live per identity across projects in `web-plugins/data/orbit/kv.sqlite` under the daemon base directory. Deleting a chat doesn't delete its saved copies. The optional local import leaves browser data intact. Orbit's [stylesheet](orbit/orbit.css) also targets internal classes outside the v1 contract.

### Add Flight plan to just one project

[Flight plan](orbit/flight-plan.html) works independently of Orbit. Ask an agent in the target project to create a `flight-plan` collection with `project_data_apply` (string `title`, boolean `done`, optional string `notes`) and publish the HTML with `panel_apply` as `flight-plan`, title “Flight plan”, icon `checklist`. Add a task, reload and check it in the right rail.

## Try Jeeves, an assistant beside your chats

[Jeeves](jeeves/index.jsx) starts and follows agents, manages projects, organizes chats and searches past ones. It can't use the shell, files or web itself: each chat's saved `allowedTools` list has only its own tools and a few [read-only ones](jeeves/core.js). The agents it starts have your usual tools.

```bash
(cd sdk/typescript && npm ci)
(cd pkg/webui/frontend && npm ci)
mise run jeeves-test
kodelet web-plugin install --trust ./docs/web-plugins/jeeves/dist
```

Reload and press `Cmd+J` (`Ctrl+J` elsewhere). The runner must allow extensions.

Jeeves asks before deleting anything or stopping a chat it didn't start. Agents keep running if you close the browser; it reports back when you reopen the chat that started them. Continue its chats in the panel, since they [need its live tools](#use-the-browser-sdk-in-a-plugin). It wraps `conversation.tabs` and uses some host methods and CSS classes outside the v1 contract.

## Theme options

Register one or more themes without replacing any slots. Installing the plugin adds choices to the sidebar; each browser remembers its own selection.

```js
export default function activate({ theme }) {
  theme({
    name: 'forest', label: 'Forest', base: 'gruvbox-dark',
    colors: { background: '#1b2420', accent: '#7fb069' },
    fonts: { body: 'Inter', mono: 'Menlo' },
  });
}
```

Use the plugin naming rules for `name`. The three bases (`kodelet`, `gruvbox-dark`, `kodelet-classic`) and `system` are reserved. Supply a single-line `label` of up to 60 characters. See [`PluginTheme`](../../pkg/webui/frontend/src/plugins/api.ts) for optional `#rrggbb` colors and local font families. Links follow the accent unless overridden.

Pass optional `css` as a string. Chat mounts it only while selected, so don't add style tags yourself. The browser caches the palette for first paint, terminals and panels, not the stylesheet. Switching themes doesn't unload plugin JavaScript; use `/?safe-mode=1` to skip it.

## Try Hedgerow, an illustrated theme

[Hedgerow](hedgerow/index.js) bundles its palette, paintings and [stylesheet](hedgerow/hedgerow.css) in one plugin. It keeps the native controls, but claims `composer.footer` to name the assistant, so it can't be enabled alongside another plugin that replaces that slot.

```bash
(cd sdk/typescript && npm ci)
mise run hedgerow-build
kodelet web-plugin install --trust ./docs/web-plugins/hedgerow/dist
```

Reload and choose **Hedgerow** in the sidebar. While it is selected, the page shows the name Jeeves from `--assistant`, and new chats save instructions telling the model to use it. Hedgerow hides that text above the composer, but not other conversation instructions. Existing chats keep their settings. Its CSS targets internal classes outside the v1 contract.
