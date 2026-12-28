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
| `composer.footer` | Conversation ID, draft, attachment count, model context label, optional current/max context tokens, streaming and button state | `setDraft(text)`, `focus()`, `submit()`, `stop()` |

The composer keeps its editor, command suggestions and attachments. The built-in footer includes the media, model, stop and send controls. Render `BuiltIn` directly inside a fragment to preserve the responsive grid. Additional sibling elements occupy full rows; use `type="button"` for buttons.
