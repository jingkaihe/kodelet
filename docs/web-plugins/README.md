# Trusted web plugins

A web plugin changes the chat page for **everyone on a daemon**, with all the privileges of each signed-in browser. It is not a runner extension, a project panel, or a sandbox. See [administration, risks and recovery](../MANUAL.md#trusted-web-plugins) before installing one.

## Build a plugin directory

- `plugin.json` (up to 16 KiB) declares the name and host API version, for example `{"name":"token-budget","apiVersion":1}`. Use a lowercase letter followed by up to 63 lowercase letters, digits or dashes.
- `index.js` is one self-contained UTF-8 ES module (up to 4 MiB) with a default activation function. Do not include React, use bare imports, depend on sibling files, or fetch code at runtime. The daemon does not run build scripts. The [token budget example](token-budget/index.js) can be installed directly without a build.

```js
export default function activate({ apiVersion, React, replace }) {
  replace('composer.footer', function Footer({ BuiltIn, data, actions }) {
    return React.createElement(React.Fragment, null,
      React.createElement(BuiltIn),
      React.createElement('button', { type: 'button', onClick: actions.focus },
        'Draft length: ' + data.draft.length));
  });
}
```

Use the host's `React` for hooks and elements. For TypeScript, the [v1 contract and optional `definePlugin` helper](../../pkg/webui/frontend/src/plugins/api.ts) have no runtime imports. Bundle the helper with your code, and compile JSX in classic mode with `React.createElement` and `React.Fragment` in scope instead of importing a second runtime.

## Lifecycle and slots

The browser loads versioned modules once on chat startup. The daemon lists enabled plugins by name. The first successful registration wins; unknown slots, a duplicate claim or an activation exception discard that plugin's entire set of replacements. Call `replace` during activation. The browser checks for changes on focus and every 30 seconds while visible; changes require a reload. No plugins run on sign-in, enrollment, standalone terminal or standalone panel pages.

Each component gets `{ data, actions, BuiltIn }`. Treat data as read-only. To replace, return your own UI; to wrap, include `<BuiltIn />`, which already has its current props. A render error falls back to the native component. Boundaries cannot undo side effects or catch arbitrary event-handler or asynchronous errors. Use safe mode to recover.

| Slot | Data | Actions |
| --- | --- | --- |
| `sidebar` | Active conversation ID, recent conversations with optional `sessionMetadata` hints, project and runner summaries, loading and pagination state | `select(id)`, `newChat(projectId?)`, `newProject()`, `search()`, `hide()`, `loadOlder(projectId?)`, `fork(id)` |
| `conversation.tabs` | Active tab ID, ordered tabs including drafts, titles, folders and activity state | `select(id)`, `close(id)`, `reorder(ids)`, `newChat()`, `newChatFrom(id)`, `configure(id)` |
| `message.footer` | Conversation ID, optional `session`, user or assistant role, copyable text, extension attribution, streaming state | `copy()` copies this message block |
| `composer.footer` | Conversation ID, optional `session`, draft, attachment count, model context label, optional current/max context tokens, streaming and button state | `setDraft(text)`, optional `setSession(settingsOrNull)`, `focus()`, `submit()`, `stop()` |
| `tool.card` | Grouped calls (ID, name, input, summary, progress, status and result when available), whether nested | `copyInput(index?)`, `copyResult(index?)` default to the first call |

The composer keeps its editor, command suggestions and attachments. The built-in footer includes the media, model, stop and send controls. Render `BuiltIn` directly inside a fragment to preserve the responsive grid. Additional sibling elements occupy full rows; use `type="button"` for buttons.

The message footer follows each copyable text block, including separate assistant replies around tool calls. When customized it also takes over the user's native copy action. Tool cards follow the transcript's grouping and folding rules: consecutive shell commands may share a card. `result` can be missing or partial while a call is running. Treat all tool data and message text as untrusted; render them as text. To display a runner's HTML card, use `BuiltIn`, which keeps it in an isolated frame.

## Use the browser SDK in a plugin

**To configure the native composer**, call `actions.setSession` from a user action. It's available only before the first turn. It replaces the settings for this draft without editing or submitting the text. Pass `null` to clear them. For example:

```js
actions.setSession?.({
  instructions: 'Explain with an analogy and ask one question.',
  metadata: { 'tutor.subject': 'Physics', 'composer.placeholder': 'Ask about physics…' },
  noTools: true,
});
```

The daemon saves the snapshot with the first turn. Read it from `data.session`; the sidebar gets only its metadata. Treat hints as untrusted display data, never authority. The optional `composer.placeholder` hint changes the editor's empty state. Tool restrictions can only narrow existing permissions. To change a saved conversation's settings, start a new chat.

**To run an independent conversation**, use the supplied [browser SDK](../../sdk/typescript/README.md#browser-sdk). It shares the page's authenticated connection, not the selected conversation, project or draft. This complete plugin adds a button that asks a separate agent for an analogy. Only clicking the button sends a request. The example requires an extension-enabled runner.

```js
export default function activate({ React, replace, client, defineExtension }) {
  const h = React.createElement;
  const tutor = defineExtension((ext) => {
    ext.on('agent.init', () => ({ systemPrompt: { append: 'Use a cooking analogy.' } }));
  });
  replace('composer.footer', function Footer({ BuiltIn }) {
    const [busy, setBusy] = React.useState(false);
    const [answer, setAnswer] = React.useState('');
    async function ask() {
      setBusy(true);
      let session;
      try {
        session = await client.createSession({ extensions: [tutor], noTools: true });
        setAnswer((await session.send('Explain inertia in one sentence.')).content);
      } catch (error) {
        setAnswer(String(error));
      } finally {
        setBusy(false);
        await session?.close();
      }
    }
    return h(React.Fragment, null, h(BuiltIn),
      h('button', { type: 'button', onClick: ask, disabled: busy }, busy ? 'Thinking…' : 'Explain inertia'),
      answer && h('output', null, answer));
  });
}
```

Activation also supplies `z` for tool schemas. Use `client.api` to call the daemon directly. Only code in the reviewed plugin runs in the browser; the runner sends event data, not JavaScript. Live hooks belong to SDK sessions, not every conversation open in the Web UI. Closing a session releases its callbacks without deleting the chat or closing the page's event socket.

## Add a plugin service

Most plugins need only `index.js`. If you need durable state or custom server logic, declare one **separately trusted** service in `plugin.json`. Kodelet routes calls; your service owns its schema, migrations, backups and retention. No generic database or arbitrary HTTP proxy is exposed to the page.

1. Start the daemon with `KODELET_ALLOW_WEB_PLUGIN_SERVICES=1` and token or OIDC web authentication. Without both, service plugins are omitted from the browser list and the RPC route refuses calls. Ordinary UI plugins require no change.
2. Review both the browser bundle and the command, dependencies or remote service. Install with `kodelet web-plugin install --trust --trust-service ./my-plugin` from an authenticated administrator CLI. A browser session cannot grant server execution. Installation is daemon-wide, not per project.
3. Reload the chat page. A service plugin receives `service` at activation; a UI-only plugin does not. For example, a component can call `await service.call('bots.list')` or `await service.call('notes.add', { text }, { projectId, signal })`. The third argument is optional. Outside activation, use `client.api.getWebPlugins()` and `client.api.pluginService(descriptor)` from `kodelet/web`.

### Local process

```json
{
  "name": "notebook",
  "apiVersion": 1,
  "service": { "transport": "stdio", "command": "node", "args": ["server.mjs"] }
}
```

An argument exactly equal to `server.mjs` uploads that fixed file (self-contained UTF-8, up to 4 MiB) and substitutes its absolute path when starting the command. Its contents and the service configuration are included in the installed digest alongside `index.js`. The daemon never serves the backend file to the page. Alternatively, use a program already installed on the daemon host; pin and update that executable yourself. There is no implicit shell, build, dependency install or upload of arbitrary paths.

The daemon starts one process lazily per plugin. It inherits the daemon's environment and OS access, including access to secrets: **not a sandbox**. It also receives `KODELET_PLUGIN_NAME` and `KODELET_PLUGIN_DATA_DIR`, a private (0700) directory at `$KODELET_BASE_PATH/web-plugins/data/<name>`. The directory is shared across versions and users of the plugin. Reusing the name gives the new service access to that data. Stop the plugin before removing or moving its files. See [the Node SDK example](../../sdk/typescript/README.md#web-plugin-server-nodejs) for typed handlers and an optional plugin-owned SQLite helper.

### External HTTP service

Use `"service": {"transport":"http"}` instead. Configure `KODELET_WEB_SERVICE_NOTEBOOK_URL` and `KODELET_WEB_SERVICE_NOTEBOOK_TOKEN` on the daemon, **not** in the plugin. Replace `NOTEBOOK` with the uppercase plugin name, substituting underscores for dashes. Use HTTPS or literal loopback HTTP (for example `http://127.0.0.1:9050/rpc`). The daemon sends one JSON POST with `Authorization: Bearer <service-token>`, without following redirects, using environment proxies or forwarding browser cookies. The endpoint must validate that credential before trusting the context. Return the JSON-RPC response with a 2xx HTTP status, including for application errors. Run, secure and back up this service separately.

### Wire format and authorization

On the browser side, the SDK posts `{method, params?, projectId?}` to `/api/web-plugins/{name}/{digest}/rpc` with normal session/CSRF handling, unwraps `{result}` and throws on HTTP errors. A stale digest after an update requires a page reload. On the service side both transports use JSON-RPC 2.0. For stdio use one UTF-8 JSON object per line, terminated by LF; keep stdout exclusively for replies. Echo the string ID:

```json
{"jsonrpc":"2.0","id":"abc","method":"notes.add","params":{"input":{"text":"Hello"},"context":{"plugin":"notebook","userId":"issuer|alice","roles":["user"],"projectId":"sky"}}}
{"jsonrpc":"2.0","id":"abc","result":{"saved":true}}
```

Any signed-in user with chat access can call enabled services, even without their UI. Validate all `input`. Authorize using only the daemon-provided `context`. OIDC identities are distinct; people sharing one web token share one identity. Optional `projectId` is selected by the caller and checked like a project read, not proof that a tab belongs to that project. Never use a missing project ID to fall back to a broader scope implicitly. The SDK's `db.scope(ctx).project` separates users even within a project.

Calls are serialized per plugin, limited to 30 seconds including queue time and 1 MiB per message including the envelope. Method names match `[A-Za-z][A-Za-z0-9_.-]{0,127}` except the reserved `rpc.` prefix. Instead of `result` a service can return `"error":{"code":-32009,"message":"Reload before saving"}`. Only method not found (`-32601`), invalid params (`-32602`), forbidden (`-32003`) and conflict (`-32009`) expose messages; use public text only. On timeout or transport failure a write may already have completed. Kodelet does not replay it. A failed local process restarts on the next call. Reinstall, disable and daemon shutdown stop the local process; disabling also blocks old pages from making further calls.

## Replace the sidebar without rebuilding Kodelet

The [Focus sidebar](focus-sidebar/index.js) is a complete replacement, not a wrapper. It uses the supplied data to filter by title, project or active run, and uses the host actions for navigation. The surrounding resize handle, mobile overlay and collapsed rail remain native. Kodelet does not need to know this plugin's name.

```bash
kodelet web-plugin install --trust ./docs/web-plugins/focus-sidebar
# Reload, filter the list, then choose a different conversation or start a chat.
kodelet web-plugin disable focus-sidebar
# Reload to restore the native sidebar.
```

To iterate, edit your local copy of `index.js`, review it, reinstall and reload. Use `/?safe-mode=1` if your replacement leaves no way to navigate. When passing optional-argument actions as React click handlers, wrap them in a function (e.g. `onClick={() => actions.newChat()}`) so a click event is not passed as a project ID.

## Try Orbit, a complete chat example

[Orbit](orbit/index.js) replaces the expanded sidebar, wraps the composer footer with a searchable prompt library and adds **Save** beside the native reply copy button. It uses your existing model and permissions. The [citadel backdrop](orbit/citadel.webp) fills the chat area and dims behind messages. The build embeds it alongside the [stylesheet](orbit/orbit.css) and [16 portraits](orbit/portraits.webp) directly in the browser bundle. The command deck, typography and compact footer also style internal host CSS classes, which are not part of the v1 contract.

Review the UI and [Orbit service](orbit/server.ts) first. Use a test daemon with services enabled as above and Node.js 22.13+ on its PATH. Disable plugins that claim the same slots (including the two examples above), then run from the checkout:

```bash
(cd sdk/typescript && npm ci)
mise run orbit-test  # builds orbit/dist and tests it with temporary storage
kodelet web-plugin install --trust --trust-service ./docs/web-plugins/orbit/dist
# Reload the chat page to use Orbit. To turn it off, run this and reload:
kodelet web-plugin disable orbit
```

Choose **Prompts** or a prompt card to add text to your draft without sending it. **More ideas** rotates the cards without changing the draft. Use **Save → View in library → Quote in draft** to reuse a reply. Saved copies remain until you remove them from the library, even if you delete the chat. Clicking a project filters the sidebar; its **+** starts a chat in that project. Choose **Kodelet** at the bottom to reach the original sidebar and settings.

### Give a conversation a named bot

Try **Asterion** (science tutor), **Helix-9** (coding partner) or **Vesper** (travel guide) in the sidebar or under **Bots** in a new chat. Try asking Asterion and Helix-9 the same question: “Introduce yourself by name and explain a loop.” For a chat in a specific project, start in that project first, then choose the bot in the composer.

These call signs replace Nova, Pip and Miso for new chats. Saved chats keep their original names and your edits to the built-ins carry over. If a personal bot already uses a call sign, the corresponding built-in keeps its original name.

Orbit uses `setSession` to keep instructions separate from your question. Click the large portrait to edit the bot for just this chat before sending. Switching bots or choosing **Chat without a bot** preserves your draft. Selecting a bot from a saved chat opens a new draft instead of changing the old conversation.

Use the pencil beside **any** bot to update its role, portrait or instructions for new chats. In a saved conversation, click the bot's name or portrait to inspect its original instructions, then **Edit bot for new chats** to open the current template. Changes never rewrite existing conversations. Do not put secrets in instructions.

Orbit stores custom bot templates, overrides and bookmarked replies per signed-in identity across projects in `web-plugins/data/orbit/kv.sqlite` under the daemon base path. Reload a second browser to see changes. The service rejects stale writes instead of overwriting a newer edit. **Bots → Copy local bots to this server** appears if older browser-only templates on this origin can be imported. This optional copy skips existing saved names and leaves the old local copy untouched.

Choose **Restore defaults** to undo changes to a built-in bot. Built-in names are fixed. Use **Bots → Create a bot** for a personal template you can also rename or remove. Pick any of the 16 avatars independently of the bot’s name, role and instructions. The [portrait catalogue](orbit/portraits.json) lists the tiles in reading order; its keys are stable identifiers shared by the UI and service, including the four original IDs.

The daemon appends the instructions as user preferences in the system prompt, not as a chat message. Orbit reads the name, role and portrait from metadata rather than guessing from the user's text. Bots use the conversation's model, tools and project access. They are not separate accounts or permission boundaries.

### Add Flight plan to just one project

The right workspace rail is not a web plugin slot. [Flight plan](orbit/flight-plan.html) is a separate sandboxed checklist that uses the selected project's shared data, even with Orbit disabled. Installing Orbit does not create a collection or publish the panel.

In the target project, from this checkout, ask an agent with the project tools to do the following:

> Create a collection named `flight-plan` with `project_data_apply` for checklist entries with a string `title`, a boolean `done` and optional string `notes`. Use `panel_apply` to publish `docs/web-plugins/orbit/flight-plan.html` as `flight-plan` with the title “Flight plan” and the `checklist` icon.

Select the checklist icon on the right (open the workspace panel first on a phone). Add a task, click its title to edit notes, or tick it to update progress. Reload the page to check persistence; another project has its own panels and items.
