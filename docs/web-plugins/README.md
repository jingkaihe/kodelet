# Trusted web plugins

A plugin runs as **each signed-in user** on the daemon's chat page. Read [installation and recovery](../MANUAL.md#trusted-web-plugins) first. Start with the [five-minute plugin recipe](../../skills/kodelet/references/web-plugins.md), then see [Jeeves](#try-jeeves-an-assistant-beside-your-chats) for a complete example. The right workspace rail uses [project panels](../MANUAL.md#panels), not plugins.

## Try a plugin before you install it

```bash
kodelet web-plugin source              # print a folder with the UI's code and CSS, the SDKs and the guide
kodelet web-plugin check ./draft-meter # try a plugin on a temporary server
```

`check` builds the plugin and opens it in headless Chrome, with sample chats and a scripted model. It reports errors and covered controls, and saves screenshots in light, dark and phone layouts. `--script` runs JavaScript that does what a user would. It never contacts your server, but it runs the plugin's code, including a local service, on this machine. The [web plugin evals](../../evals/web-plugins/README.md) measure how well agents build plugins with these commands.

## Build a plugin directory

| File | Contract |
| --- | --- |
| `plugin.json` | Up to 16 KiB. Example: `{"name":"draft-meter","apiVersion":1}`. Names match `[a-z][a-z0-9-]{0,63}`. |
| `index.js` | One self-contained UTF-8 ES module up to 4 MiB. It may also export a stylesheet as `css`. Default export: `function activate({ React, replace, theme, client, defineExtension, z, service, voice })`. |
| `server.mjs` | Optional, for a [local process](#local-process) only. Never served to the browser. |

These are the built files. Kodelet can [build them from source](#build-from-source) when it installs the plugin. Use the supplied React, including for classic JSX. Don't import another runtime, fetch executable code or rely on sibling files. The [v1 types and optional `definePlugin` helper](../../pkg/webui/frontend/src/plugins/api.ts) describe the full API.

### Build from source

Name your source files in `plugin.json`, and Kodelet bundles them into `index.js` and `server.mjs` on the installing machine:

```json
{
  "name": "notebook",
  "apiVersion": 1,
  "build": { "index": "index.jsx", "server": "server.js" },
  "service": { "transport": "stdio", "command": "node", "args": ["server.mjs"] }
}
```

Leave out `server` unless the service uses `server.mjs`. Building needs [Bun](https://bun.sh), or Node.js with npm. Both run the same esbuild version.

- **JSX and TypeScript** work without settings; Kodelet ignores `tsconfig.json`. JSX uses the `React` passed to `activate`, so keep that name in scope.
- **Styles:** import a `*.module.css` file to get its class names. They are unique to the plugin, and the page loads the stylesheet, with any images in it. `:global(.name)` reaches the page's own classes. Other CSS files are imported as text, for [themes](#theme-options).
- **Assets:** AVIF, GIF, JPEG, PNG, SVG, WebP and WOFF2 files as data URLs.
- **Packages:** commit `package-lock.json`, even if you use Bun. Every package must come from an `https://` address, and install scripts don't run.
- **Files:** a plugin can't import links, files outside its folder, or files and folders whose names start with a dot.

Kodelet builds in a temporary copy, so your folder doesn't change. Without `build`, it uploads `index.js` and any `server.mjs` as they are. For other build tools, commit their output and leave out `build`. Kodelet 0.10.0 and older reject `build`.

### Share plugins on GitHub

Put each plugin in its own `web-plugins/<name>/` folder. Commit its source with `build`, or its built `index.js` and any `server.mjs`. Folders without a `plugin.json` are ignored. Users install every plugin in the repository with `kodelet plugin add owner/repo[@ref]`. The daemon records the repository and commit, which `kodelet web-plugin list` and the **Web plugins** dialog show.

## Lifecycle and slots

Call `replace(slot, Component)` or [`theme(options)`](#theme-options) during activation. Plugins activate in name order and can share a slot: each one wraps what the plugins before it made of it. An unknown slot, a taken theme name or an activation error discards that plugin's registrations. Reload to pick up changes.

Components receive `{ data, actions, BuiltIn }`. Treat data as read-only. Include `<BuiltIn />` to wrap the native UI and other plugins' additions; omit it to replace them all. A rendering error restores them, but doesn't undo side effects. The page reports it to the server, where `kodelet web-plugin list` and the **Web plugins** dialog show administrators why.

To match the page, use the `plugin-button`, `plugin-panel`, `plugin-input`, `plugin-title` and `plugin-note` classes from [plugins.css](../../pkg/webui/frontend/src/styles/plugins.css). For your own, use a [CSS module](#build-from-source), or export a `css` string from `index.js`. The page loads that stylesheet whichever theme is selected. The `plugin-` names, and the [selectors and variables in the recipe](../../skills/kodelet/references/web-plugins.md#match-the-page), are part of the contract.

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

## Let users speak

```js
const { dictation, calls } = await voice.status(); // each { enabled, available, reason? }
const text = await voice.dictate({ signal }); // null if cancelled
```

`voice` is missing on older servers. Hide your control unless `enabled`, and disable it with the `reason` unless `available`. Call `dictate` from a click; it rejects with a message to show. For calls, use [`session.call`](../../sdk/typescript/README.md#talk-with-the-agent) and end them when your UI closes. To handle `Alt+Shift+V` and `Alt+Shift+R` yourself, put `data-voice-shortcuts` on your container.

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

Declare `"service":{"transport":"http"}`. Configure the endpoint under the exact plugin name in the trusted daemon configuration before installing. Local services don't need the `http` section.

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

## Try Jeeves, an assistant beside your chats

[Jeeves](jeeves/index.jsx) starts and follows agents, manages projects, organizes chats and searches past ones. It can't use the shell, files or web itself: each chat's saved `allowedTools` list has only its own tools and a few [read-only ones](jeeves/core.js). The agents it starts have your usual tools.

Use Node.js 22.13+ and a daemon with [services enabled](../MANUAL.md#trusted-web-plugins).

```bash
kodelet web-plugin install ./docs/web-plugins/jeeves
```

Reload and press `Cmd+J` (`Ctrl+J` elsewhere). The runner must allow extensions. Click the portrait to change the name or choose one of eight avatars. Its [service](jeeves/server.js) saves them per identity in `web-plugins/data/jeeves/kv.sqlite` under the daemon base directory, so they apply on every device.

Your chats with Jeeves share one project, which the first new chat creates. The project takes the assistant's name, and follows changes to it until you rename the project yourself. If you delete it, the next chat creates another. It has no profile, runner or folder of its own, so chats use the server's defaults; any that you set apply to new chats. The agents that Jeeves starts go where their work belongs instead. To add earlier chats, start a new one and ask Jeeves to move them there.

Jeeves opens on the right. Drag its left edge to resize it. Choose **Float chat** to move it by the header and resize it by any edge or corner, or **Dock chat on the right** to put it back. The browser remembers the mode, dock width and floating layout separately. On phones the chat still fills the screen.

You can also tab to a resize handle or the floating header and use the arrow keys. On an edge, `Home` and `End` select the smallest and largest size. On the floating header, `Home` resets the layout.

Paste, drop or choose up to 10 PNG, JPEG, GIF or WebP images per message. This also works over plain HTTP. The browser opens files of up to 100 MB and 67 megapixels, and shrinks large ones to send at most 5 MB each. An animation over 5 MB becomes a still of its first frame. Jeeves can pass images to the agents it starts or messages, and the panel shows which ones it sent.

With [dictation](../MANUAL.md#microphone-dictation) or [live voice](../MANUAL.md#live-voice) enabled, use the microphone and waveform buttons, or `Alt+Shift+V` and `Alt+Shift+R`. The avatar sets the [voice](jeeves/voices.js) in new calls; if the server doesn't offer it, they use its default. Closing the panel ends a call. Agents' reports aren't read out, and confirmations always need a click.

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

[Hedgerow](https://github.com/jingkaihe/skills/tree/main/web-plugins/hedgerow) builds its palette, paintings and stylesheet into one plugin, with no packages. It keeps the native controls, and wraps `composer.footer` to name the assistant.

```bash
kodelet web-plugin install jingkaihe/skills
```

Reload and choose **Hedgerow** in the sidebar. While it is selected, the page shows the name Wren from `--assistant`, and new chats save instructions telling the model to use it. Hedgerow hides that text above the composer, but not other conversation instructions. Existing chats keep their settings. Its CSS targets internal classes outside the v1 contract.
