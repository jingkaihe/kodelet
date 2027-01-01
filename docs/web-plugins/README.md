# Trusted web plugins

A web plugin changes Kodelet's chat page for **every user and project on a server**. Its JavaScript runs unsandboxed, as **each signed-in user**. Ask before installing it. If a plugin breaks the page, see [how to recover](#when-plugins-load-and-fail).

`kodelet web-plugin source` prints a folder with this guide and the code that it points to, for the version you have. The code is right wherever this guide is vague.

## Start from this

`draft-meter/plugin.json`:

```json
{"name":"draft-meter","apiVersion":1}
```

`draft-meter/index.js`:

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

## Pick the smallest change

| Goal | Use |
| --- | --- |
| Change colors, fonts, artwork or layout | `theme()`. Each browser chooses from the installed themes. |
| Add to or change a chat control | `replace()`, around `BuiltIn`. Shows in every theme. |
| Add a view beside Terminal and Browser | [`registerWorkspacePanel()`](#add-a-workspace-panel) |
| Read or act on the selected runner from a panel or slot | [`useWorkspace()` and a runner companion](#call-a-runner-extension) |
| Give a chat its own instructions or persona | `actions.setSession` in `composer.footer`, before the first message |
| Ask the model something outside the user's chat | The injected [`client`](#use-the-browser-sdk-in-a-plugin) |
| Keep data across devices | A [plugin service](#add-a-plugin-service) |
| Combine server-side data with a runner operation | [Call the runner from a service](#call-the-runner-from-a-service) |
| Save a page with one project's items | A sandboxed project panel, not a web plugin |
| Give the agent a tool, or show its result as a card | A runner extension, not a web plugin |

## Try a plugin before you install it

```bash
cat > /tmp/meter.js <<'EOF'
await type('hello');
await click('5 characters');
return { focused: document.activeElement.matches('.composer-editor') };
EOF
kodelet web-plugin check ./draft-meter --script /tmp/meter.js
```

`check` builds the plugin and opens it in headless Chrome on a temporary server, with sample chats and a scripted model. It never contacts your server, but it runs the plugin's code, including a local service, on this machine. It reports errors and covered controls, and saves screenshots in light, dark and phone layouts. **Look at them**: text that is too large, clashing colors and overlaps aren't reported.

Each `--script` does what a user would. It starts from a fresh load and ends with a screenshot, so leave your UI open, and repeat a script to test what survives a reload. `--help` lists the helpers, and the messages that make the model use tools, reply slowly or fail. Cover what the user asked for, then an empty state, a long draft, a failed request and a reply that is still arriving.

## Where to look

The UI is in `pkg/webui/frontend/src/`.

| For | Read |
| --- | --- |
| Every slot's data and actions, theme options and dictation | [`plugins/api.ts`](../../pkg/webui/frontend/src/plugins/api.ts) in the UI |
| What surrounds a slot | `ChatComposer.tsx`, `ChatTranscript.tsx`, `ChatToolActivity.tsx`, `ChatSidebar.tsx` or `ConversationTabs.tsx` in `components/chat/` |
| Ready-made classes, colors and fonts | [`styles/plugins.css`](../../pkg/webui/frontend/src/styles/plugins.css) and `styles/foundation.css` |
| Selectors and layout | `composer.css`, `chat.css`, `content.css`, `sidebar.css` and `tool-activity.css` in `styles/` |
| What each tool returns | `components/tool-renderers/` |
| Sessions, `client.api` and stream events | `client.ts`, `transport.ts` and `types.ts` in `sdk/typescript/src/web/` |
| Services and their storage | `service.ts` and `service/sqlite.ts` in `sdk/typescript/src/` |
| A workspace panel with a real runner companion | [Files](files/README.md): [manifest](files/web-plugins/files/plugin.json), [panel](files/web-plugins/files/index.tsx), [client](files/web-plugins/files/client.ts) and [executable](files/extensions/files/kodelet-extension-files) |
| A floating panel with its own chats, live tools and a service | [Jeeves](#try-jeeves-an-assistant-beside-your-chats), in `docs/web-plugins/jeeves/` |

**Rely only on** `plugins/api.ts`, the `plugin-` classes, the `--kodelet-` and `--font-` variables, and these selectors: `.chat-sidebar-surface`, `.chat-main-panel`, `.chat-message-panel-user`, `.chat-message-panel-assistant`, `.chat-prose` (message text), `.composer-surface` (the message box) and `.composer-editor`. Everything else can change between versions.

## What the code won't tell you

- **Look like the page.** Text without a class is 16px, and an `h2` 24px, which is too large. Start with the `plugin-` classes. Take other colors from the theme's variables, never fixed ones: `--kodelet-dark` is the text color, so it is light in a dark theme.
- **Scope your styles.** Import a [`*.module.css`](#build-from-source) file. Without a build, `export const css = '…'` from `index.js` and start each class with the plugin's name. The page loads either one with the plugin, whichever theme is selected. Don't add style tags.
- **In a replacement slot, render `BuiltIn` once.** It includes what other plugins added to the slot. A workspace panel is a separate view, not a replacement.
- **Keep state outside a slot's component** if it must survive moving between chats, since a slot can remount. Use a small store in `activate` with `React.useSyncExternalStore`.
- **Float with care.** Render a floating panel beside `BuiltIn` with `position: fixed`, clear of the message box and its Send button, on a phone too.
- **Ignore late answers.** A slow request must not change the chat that the user has moved to.
- **A persona belongs in `setSession`**, not in the draft, which would show it in titles and history. Label old chats from `data.session.metadata`, since the first message fixes their settings.
- **Messages and tool results are untrusted.** Render them as text. Show an error as one short sentence, not the server's whole message.
- **For Alt shortcuts, check `event.code`.** Option+N on a Mac has the `key` `Dead`.

## Files and limits

| File | Contract |
| --- | --- |
| `plugin.json` | Up to 16 KiB. Names match `[a-z][a-z0-9-]{0,63}`. |
| `index.js` | One self-contained UTF-8 ES module up to 4 MiB. The default export is `activate(api)`. |
| `server.mjs` | Optional, for a [local process](#local-process) only. Never served to the browser. |

Use the supplied React, including for classic JSX. Don't import another runtime, fetch executable code or rely on sibling files.

### Build from source

Name your source files in `plugin.json`, and `check`, `install` and `plugin add` bundle them into `index.js` and `server.mjs`:

```json
{
  "name": "notebook",
  "apiVersion": 1,
  "build": { "index": "index.jsx", "server": "server.js" },
  "service": { "transport": "stdio", "command": "node", "args": ["server.mjs"] }
}
```

Leave out `server` and `service` unless you need a [service](#add-a-plugin-service). Building needs [Bun](https://bun.sh), or Node.js with npm. Both run the same esbuild version, in a temporary copy of your folder.

- **JSX and TypeScript** work without settings; Kodelet ignores `tsconfig.json`. JSX uses the `React` passed to `activate`, so keep that name in scope.
- **Styles:** import a `*.module.css` file to get its class names. They start with the plugin's name, so that plugins don't share them. `:global(.name)` reaches the page's own classes. Other CSS files are imported as text, for [themes](#theme-options).
- **Assets:** AVIF, GIF, JPEG, PNG, SVG, WebP and WOFF2 files are imported as data URLs, and so are those that a CSS module uses.
- **Packages:** commit `package-lock.json`, even if you use Bun. Every package must come from an `https://` address, and install scripts don't run.
- **Files:** a plugin can't import links, files outside its folder, or files and folders whose names start with a dot.

Without `build`, Kodelet uploads `index.js` and any `server.mjs` as they are. For other build tools, commit their output and leave out `build`. Kodelet 0.10.0 and older reject `build`.

### Share plugins on GitHub

Put each plugin in its own `web-plugins/<name>/` folder. Commit its source with `build`, or its built files. Folders without a `plugin.json` are ignored. Users install every plugin in the repository with `kodelet plugin add owner/repo[@ref]`. The daemon records the repository and commit, which `kodelet web-plugin list` and the **Web plugins** dialog show.

## When plugins load and fail

Plugins activate in name order. Call `replace`, `theme` and `registerWorkspacePanel` during activation, and don't make it wait for requests that can fail. An unknown slot, a taken theme name or an activation error discards all of that plugin's registrations. A rendering error brings back `BuiltIn` in a slot or an error message in a panel, but doesn't undo side effects. Handle errors in event handlers and requests yourself.

The page reports activation and rendering errors to the server. `kodelet web-plugin list` and the **Web plugins** dialog show them to administrators. If a plugin breaks the page, open `/?safe-mode=1` and run `kodelet web-plugin disable name`.

## Add a workspace panel

For a view in the workspace rail, let Kodelet handle its button, resizing and phone overlay. A UI-only panel needs no extension, service or extra manifest permissions. For example, use `{"name":"notes","apiVersion":1,"build":{"index":"index.jsx"}}` with this `index.jsx`:

```jsx
export default function activate({ React, registerWorkspacePanel }) {
  function Notes({ insertText }) {
    const [note, setNote] = React.useState('');
    return <div className="plugin-panel">
      <textarea aria-label="Note" className="plugin-input" value={note}
        onChange={event => setNote(event.target.value)} />
      <button type="button" className="plugin-button" disabled={!note}
        onClick={() => insertText(note)}>Insert note</button>
    </div>;
  }
  registerWorkspacePanel({ id: 'notes', title: 'Notes', icon: 'note',
    component: Notes, keepMounted: true });
}
```

See [`WorkspacePanel`, `WorkspacePanelProps` and `PluginWorkspace`](../../pkg/webui/frontend/src/plugins/api.ts) for lifecycle, icons and insertion. Keep the content scrollable inside its dock. To show just the current directory, call `const workspace = api.useWorkspace()` inside a component and display `workspace?.cwd`. That also works in a replacement slot, without RPC.

## Call a runner extension

The browser can't open a file on a remote runner. A plugin service lives elsewhere and a model tool would involve a turn. Instead, ship two parts:

1. **Web plugin**, under `web-plugins/files/` in this example. Add an explicit binding to `plugin.json`:

   ```json
   {
     "name": "files", "apiVersion": 1, "build": { "index": "index.tsx" },
     "runnerRpc": { "extension": "kodelet@files/files", "version": 1, "methods": ["files.list", "files.read"] }
   }
   ```

   Call from a panel with `requiresRunner: true` or from an existing slot. Inside the component use `const workspace = api.useWorkspace()`. If `workspace?.runner` exists, an event handler or effect can run:

   ```js
   const result = await workspace.runner.call('files.read', { path: 'README.md' }, { signal });
   ```

   Validate the returned value with `api.z` before displaying it as text. Cancel superseded requests with an `AbortController`, including on hide and unmount. Keep results local to the snapshot; don't put them in plugin globals. Offer an explicit retry, not an automatic one. No raw HTTP, session, tool call or chat message is needed.

2. **Runner extension**, under `extensions/files/` with an executable `kodelet-extension-files`. Bindings use `owner@repo/name`, a positive integer contract version (not the package version) and exact method names. Register just those operations with `ext.registerRPC` in the Node SDK or `extension.RegisterRPC` in Go. These are always runner-side, never tools. See the [TypeScript declarations](../../sdk/typescript/src/types.ts) and [dispatcher](../../sdk/typescript/src/workspace-rpc.ts).

   For a self-contained companion without SDK dependencies, adapt the [Files executable](files/extensions/files/kodelet-extension-files). Change the extension name, method declarations, schemas and handler together. Keep the framed stdio loop and capability check: only advertise `rpcMethods` on `extension.initialize` with `capabilities.workspaceRpc.version === 1`. Handle `extension.rpc.execute` with `{ name, version, input, context }` and return one JSON value, not a tool result. Use `context.cwd`, not the process's directory or a caller-supplied root.

Treat calls as untrusted even if the UI doesn't offer the action. Any terminal user or administrator can call the approved methods directly. Bound the work and output (30 seconds, 1 MiB including envelopes), honor cancellation and restrict paths, symlinks and file types on the runner. Don't log payloads. For real use, [review and install both parts](files/README.md): the daemon needs authenticated web access and an administrator's bearer credential for installation; each runner needs the exact global plugin extension permitted by its existing policy. A local workspace copy or a program on `PATH` won't do.

### Try both parts together

Review the executable before passing `--extension`: it runs as you, **not in a sandbox**. This example uses the exported Files plugin and the sample workspace:

```bash
cd "$(kodelet web-plugin source)/docs/web-plugins/files"
script=$(mktemp)
cat > "$script" <<'EOF'
const panel = await openPanel('files');
await click('src');
await click('main.ts');
await until(() => panel.innerText.includes('Hello from the runner'));
await click('Insert path');
return document.querySelector('.composer-editor').value;
EOF
kodelet web-plugin check web-plugins/files --extension extensions/files --script "$script"
```

`openPanel` takes the registration ID. Use `--fixture ./sample` to copy your own small test directory instead. Also run without `--extension` to see how the panel handles a missing companion. Inspect the desktop and phone screenshots.

## Use the browser SDK in a plugin

The injected [`client`](../../sdk/typescript/src/web/client.ts) shares the page's sign-in, not its current chat, draft or project. Close your sessions, never `client` itself. This asks the model something on the side, and leaves nothing in the sidebar:

```js
const session = await client.createSession({ noTools: true, instructions: 'Rewrite the text for a beginner.' });
try {
  await session.send(text, { signal, onEvent: (event) => { if (event.kind === 'text-delta') onText(event.delta); } });
} finally {
  await session.close();
  await client.api.deleteConversation(session.id).catch(() => {});
}
```

Replies are Markdown. Saved instructions are inspectable, not secret. Live hooks from `defineExtension` apply only to sessions that attach them. For dictation and calls, see `PluginVoice` in `plugins/api.ts` and `session.call` in [`client.ts`](../../sdk/typescript/src/web/client.ts).

## Theme options

One plugin can register several themes, without replacing any slots. Installing it adds them to the sidebar's theme picker.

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

- `PluginTheme` in `plugins/api.ts` lists the options. `system` and the names of the three bases are reserved. Links follow the accent unless you set `link`.
- Put colors in `colors`, and only artwork and layout in `css`. The browser saves the palette for the first paint, terminals and panels, but not the stylesheet, which it removes when the user picks another theme.
- A new chat centers the message box, so check your artwork there as well as in a long chat.
- Names drawn by CSS are only visual: screen readers and the model don't get them.

## Add a plugin service

Browser storage stays in one browser. Use a service for data that follows its user, or for server logic. It owns its data, migrations, backups and retention. Review both bundles. Keep untrusted runners away from the daemon's OS account.

Services are off by default. To enable them, set `serve.web_plugin_services.enabled: true` in the trusted daemon configuration and restart with token or OIDC web authentication. Installation requires an administrator bearer credential, not a browser cookie.

### Local process

Declare it as in [the manifest above](#build-from-source). The exact argument `server.mjs` uploads that self-contained file (UTF-8, up to 4 MiB) and substitutes its installed path. Otherwise deploy the executable yourself. No shell or dependency installation is implied.

The daemon starts one process per plugin on first use, **with its own environment, secrets and OS permissions**. It sets `KODELET_PLUGIN_NAME` and `KODELET_PLUGIN_DATA_DIR` (`$KODELET_BASE_PATH/web-plugins/data/<name>`). All users and later versions share that directory. Use the [Node service SDK](../../sdk/typescript/src/service.ts), as [Jeeves's small service](jeeves/server.js) does. With its `sqlite()`, `db.scope(ctx).user` holds one user's data, and `.project` one user's data in one project, which isn't shared.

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

Calls run serially per plugin: 30 seconds including queue time, 1 MiB per message. Method names match `[A-Za-z][A-Za-z0-9_.-]{0,127}` excluding `rpc.`. Only errors `-32601`, `-32602`, `-32003` and `-32009` expose messages; keep them public. Failed writes may have completed and aren't replayed, so read back before you retry. Send a change, such as one item to add, not the whole list, so that two open pages can't undo each other. A failed process restarts on the next call. Reinstalling, disabling or uninstalling stops it and rejects stale clients.

### Call the runner from a service

Use this when your service needs the runner's answer, for example to compare a file with a saved baseline. If only the UI needs it, [call the runner directly](#call-a-runner-extension). Declare both `service` and `runnerRpc` in the **same** manifest and review what data the service receives and keeps.

Inside a panel or slot, get `const workspace = api.useWorkspace()`. In your event handler, check for `workspace?.service` and call `await workspace.service.call('readme.size', {}, { signal })`. This opts **one request** into the selected workspace. Ordinary `api.service.call` never grants runner access. In a Node service with the Files companion's `files.read` binding:

```js
import { defineService, forbidden, runService, z } from 'kodelet/service';

const service = defineService();
service.method('readme.size', z.object({}), async (_, ctx) => {
  if (!ctx.runner) throw forbidden();
  const file = await ctx.runner.call('files.read', { path: 'README.md' });
  return z.object({ size: z.number() }).parse(file);
});
await runService(service);
```

Use `Promise.all` for independent operations. For example, after checking `ctx.runner`:

```js
const runner = ctx.runner;
const files = await Promise.all(paths.map(path => runner.call('files.read', { path })));
```

The SDK keeps up to four calls in flight and queues the rest. There's no total call limit, but all calls share the original 30-second deadline. Overlapping operations may run in different companion processes and finish in any order. Await dependent operations in order, especially writes. Validate results, handle errors by `error.code` and never retry automatically. Use `Promise.allSettled` if you need every outcome even after an error.

The handle expires with the request. No runner selection, extension ID, directory, user credentials or background jobs. `projectId` still selects service storage, not a workspace. Use `check --extension` with a reviewed local companion to try a stdio service.

**HTTP and custom stdio services:** Only when the daemon sets `params.context.runner: true`, you can answer a service request (here ID `abc`) with a nested request instead of the final result. These are the service's request, the daemon's answer and the service's final response, in order:

```jsonl
{"jsonrpc":"2.0","id":"abc:1","method":"rpc.runner.call","params":{"method":"files.read","input":{"path":"README.md"}}}
{"jsonrpc":"2.0","id":"abc:1","result":{"binary":false,"size":3,"text":"Hi!","truncated":false}}
{"jsonrpc":"2.0","id":"abc","result":{"size":3}}
```

Send IDs in sequence by appending `:1`, `:2` and so on to the original ID. Match replies by ID, not arrival order. On failure the daemon replaces `result` with e.g. `"error":{"code":-32000,"message":"forbidden"}`. Respect `params.context.runnerConcurrency` (currently 4, assume 1 if absent) and collect all outstanding replies before sending the final response.

- **Stdio:** Send one request per line. Each reply frees one slot, even if earlier requests are still running.
- **HTTP:** Return a single request or a JSON-RPC array of up to that many independent requests with 2xx. The daemon POSTs a single answer or the array of answers together to the same configured endpoint. The whole array must fit in 1 MiB in each direction. Validate the token on every POST, resume the operation rather than rerunning it, and expire abandoned requests. Never send the daemon a callback URL.

## Try Jeeves, an assistant beside your chats

[Jeeves](jeeves/index.jsx) starts and follows agents, manages projects, organizes chats and searches past ones. It can't use the shell, files or web itself: each chat's saved `allowedTools` list has only its own tools and a few [read-only ones](jeeves/core.js). The agents it starts have your usual tools.

Use Node.js 22.13+ and a daemon with [services enabled](#add-a-plugin-service).

```bash
kodelet web-plugin install ./docs/web-plugins/jeeves
```

Reload and press `Cmd+J` (`Ctrl+J` elsewhere). The runner must allow extensions. Click the portrait to change the name or choose one of eight avatars. Its [service](jeeves/server.js) saves them per identity in `web-plugins/data/jeeves/kv.sqlite` under the daemon base directory, so they apply on every device.

Your chats with Jeeves share one project, which the first new chat creates. The project takes the assistant's name, and follows changes to it until you rename the project yourself. If you delete it, the next chat creates another. It has no profile, runner or folder of its own, so chats use the server's defaults; any that you set apply to new chats. The agents that Jeeves starts go where their work belongs instead. To add earlier chats, start a new one and ask Jeeves to move them there.

Jeeves opens on the right. Drag its left edge to resize it. Choose **Float chat** to move it by the header and resize it by any edge or corner, or **Dock chat on the right** to put it back. The browser remembers the mode, dock width and floating layout separately. On phones the chat still fills the screen.

You can also tab to a resize handle or the floating header and use the arrow keys. On an edge, `Home` and `End` select the smallest and largest size. On the floating header, `Home` resets the layout.

Paste, drop or choose up to 10 PNG, JPEG, GIF or WebP images per message. This also works over plain HTTP. The browser opens files of up to 100 MB and 67 megapixels, and shrinks large ones to send at most 5 MB each. An animation over 5 MB becomes a still of its first frame. Jeeves can pass images to the agents it starts or messages, and the panel shows which ones it sent.

With dictation or live voice enabled, use the microphone and waveform buttons, or `Alt+Shift+V` and `Alt+Shift+R`. The avatar sets the [voice](jeeves/voices.js) in new calls; if the server doesn't offer it, they use its default. Closing the panel ends a call. Agents' reports aren't read out, and confirmations always need a click.

Jeeves asks before deleting anything or stopping a chat it didn't start. Agents keep running if you close the browser; it reports back when you reopen the chat that started them. Continue its chats in the panel, since they [need its live tools](#use-the-browser-sdk-in-a-plugin). It wraps `conversation.tabs` and uses some host methods and CSS classes outside the v1 contract.

## Try Hedgerow, an illustrated theme

[Hedgerow](https://github.com/jingkaihe/skills/tree/main/web-plugins/hedgerow) builds its palette, paintings and stylesheet into one plugin, with no packages. It keeps the native controls, and wraps `composer.footer` to name the assistant.

```bash
kodelet web-plugin install jingkaihe/skills
```

Reload and choose **Hedgerow** in the sidebar. While it is selected, the page shows the name Wren from `--assistant`, and new chats save instructions telling the model to use it. Hedgerow hides that text above the composer, but not other conversation instructions. Existing chats keep their settings. Its CSS targets internal classes outside the v1 contract.
