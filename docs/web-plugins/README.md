# Trusted web plugins

A web plugin changes the chat page for **everyone on a daemon**, with all the privileges of each signed-in browser. It is not a runner extension, a project panel, or a sandbox. See [administration, risks and recovery](../MANUAL.md#trusted-web-plugins) before installing one.

## Build a directory, not a service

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
| `sidebar` | Active conversation ID, recent conversations, project and runner summaries, loading and pagination state | `select(id)`, `newChat(projectId?)`, `newProject()`, `search()`, `hide()`, `loadOlder(projectId?)`, `fork(id)` |
| `conversation.tabs` | Active tab ID, ordered tabs including drafts, titles, folders and activity state | `select(id)`, `close(id)`, `reorder(ids)`, `newChat()`, `newChatFrom(id)`, `configure(id)` |
| `message.footer` | Conversation ID, user or assistant role, copyable text, extension attribution, streaming state | `copy()` copies this message block |
| `composer.footer` | Conversation ID, draft, attachment count, model context label, optional current/max context tokens, streaming and button state | `setDraft(text)`, `focus()`, `submit()`, `stop()` |
| `tool.card` | Grouped calls (ID, name, input, summary, progress, status and result when available), whether nested | `copyInput(index?)`, `copyResult(index?)` default to the first call |

The composer keeps its editor, command suggestions and attachments. The built-in footer includes the media, model, stop and send controls. Render `BuiltIn` directly inside a fragment to preserve the responsive grid. Additional sibling elements occupy full rows; use `type="button"` for buttons.

The message footer follows each copyable text block, including separate assistant replies around tool calls. When customized it also takes over the user's native copy action. Tool cards follow the transcript's grouping and folding rules: consecutive shell commands may share a card. `result` can be missing or partial while a call is running. Treat all tool data and message text as untrusted; render them as text. To display a runner's HTML card, use `BuiltIn`, which keeps it in an isolated frame.

## Replace the sidebar without rebuilding Kodelet

The [Focus sidebar](focus-sidebar/index.js) is a complete replacement, not a wrapper. It uses the supplied data to filter by title, project or active run, and uses the host actions for navigation. The surrounding resize handle, mobile overlay and collapsed rail remain native. Kodelet does not need to know this plugin's name.

```bash
kodelet web-plugin install --trust ./docs/web-plugins/focus-sidebar
# Reload, filter the list, then choose a different conversation or start a chat.
kodelet web-plugin disable focus-sidebar
# Reload to restore the native sidebar.
```

To iterate, edit your local copy of `index.js`, review it, reinstall and reload. Use `/?safe-mode=1` if your replacement leaves no way to navigate. When passing optional-argument actions as React click handlers, wrap them in a function (e.g. `onClick={() => actions.newChat()}`) so a click event is not passed as a project ID.
