# Build a web plugin

Use `kodelet web-plugin` for trusted chat themes and UI code, not `kodelet plugin`. Installation affects **every user and project on the daemon**. For a project workspace use a sandboxed panel; for a tool result or command button use a [runner extension](extensions.md).

## Wrap a slot without a build step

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

Each slot gets read-only `data`, host `actions` and a ready-to-render `BuiltIn`. Omit `BuiltIn` to replace the control. Register during activation; don't claim a slot already in use.

For a theme, take `theme` instead of (or alongside) `replace` and call `theme({ name: 'forest', label: 'Forest', base: 'gruvbox-dark', colors: { accent: '#7fb069' } })`. Each unique name adds a sidebar choice. Pass optional CSS as `css` rather than injecting a style tag. Switch themes to verify it comes off.

| Slot | Typical use |
| --- | --- |
| `sidebar` | Filter `data.conversations` and call `actions.select(id)`. |
| `conversation.tabs` | Render `data.tabs` and call `actions.reorder(ids)`. |
| `composer.footer` | Set a draft with `actions.setDraft(text)` without sending. |
| `message.footer` | Show actions such as `actions.copy()` for a text block. |
| `tool.card` | Render `data.calls` as text. Never inject tool HTML into the page. |

Use the host's React. For JSX, bundle a single ESM file with classic JSX and `React` in scope, e.g. `esbuild src.jsx --bundle --format=esm --outfile=draft-meter/index.js`. Don't bundle another React or import scripts from the runner.

## Verify on a test daemon

Review the built JavaScript and dependencies before trusting them: they can act as any signed-in user. Confirm the target daemon and get administrator approval before installing.

```bash
kodelet web-plugin install --trust ./draft-meter
kodelet web-plugin list
```

Reload chat, type `orbit` and check for **5 characters**. Click the count: the editor should regain focus without sending. Verify that `/?safe-mode=1` shows the native UI. Reinstall and reload to update; run `kodelet web-plugin disable draft-meter` and reload to remove it from the page.

## Choose where state belongs

- **Native chat:** Before the first turn, call `actions.setSession?.({ instructions: 'Answer in French.' })` from a composer action. Pass `null` to clear. The first send saves a snapshot without changing the user's text. Never store secrets here. Omit tool settings to inherit normal permissions.
- **Separate chat:** Use the injected `client.createSession({ extensions })` with `defineExtension` and `z` for live callbacks. Close the session in `finally`, not the shared client. Use `client.api` for direct daemon requests.
- **Durable plugin data:** Add a separately reviewed stdio or HTTP service only if needed. Call `service.call(method, input, { projectId })`. Validate input and authorize using daemon-provided identity, not fields supplied by the page. A local command has the daemon user's full privileges. Require explicit opt-in (`KODELET_ALLOW_WEB_PLUGIN_SERVICES=1`), token or OIDC authentication and both `--trust` and `--trust-service`. Keep `kodelet/service` out of the browser bundle.

In a checkout, see `docs/web-plugins/README.md` for service configuration, `pkg/webui/frontend/src/plugins/api.ts` for slot types, and `docs/web-plugins/orbit/` for a working UI and SQLite example.
