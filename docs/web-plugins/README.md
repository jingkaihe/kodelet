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

## Try Orbit, a complete chat example

[Orbit](orbit/index.js) replaces the expanded sidebar, wraps the composer footer with a searchable prompt library and adds **Save** beside the native reply copy button. It uses your existing model and permissions. The centred welcome screen, typography and compact footer also style internal host CSS classes, which are not part of the v1 contract.

Review the source first. On a test daemon, disable any plugins that claim the same slots (including the two examples above), then run:

```bash
kodelet web-plugin install --trust ./docs/web-plugins/orbit
# Reload the chat page to use Orbit. To turn it off, run this and reload:
kodelet web-plugin disable orbit
```

Choose **Prompts** or a starter to add text to your draft without sending it. Use **Save → View in library → Quote in draft** to reuse a reply. Saved replies live in memory in this browser tab until reload. Clicking a project filters the sidebar; its **+** starts a chat in that project. Choose **Kodelet** at the bottom to reach the original sidebar and settings.

### Give a conversation a named bot

Try **Nova** (science tutor), **Pip** (coding partner) or **Miso** (travel guide) in the sidebar or under **Bots** in a new chat. Try asking Nova and Pip the same question: “Introduce yourself by name and explain a loop.” For a chat in a specific project, start in that project first, then choose the bot in the composer.

Orbit uses `setDraft` to add a visible, editable introduction above your question. Nothing is sent until you send the draft. Switching bots replaces only the unmodified introduction, leaving your question intact. Choose **Chat without a bot** in the picker to remove it. Selecting a bot from a saved chat opens the new-chat draft instead of changing the old conversation.

Choose **Bots → Create a bot** to set a portrait, name, role and instructions. The pencil edits or removes a personal bot. Definitions are stored in this browser profile for this origin, not in the project. Do not put secrets in them. The introduction you send becomes ordinary chat history and is visible wherever that conversation is shared. Editing or removing a bot does not rewrite past chats.

These are prompt-based personalities, not separate accounts, system prompts or permission boundaries. They use the conversation's model, tools and project access. Orbit recognises the introduction in a user message to display a name beside replies; it does not change Kodelet's native role or grant any privileges.

### Add Flight plan to just one project

The right workspace rail is not a web plugin slot. [Flight plan](orbit/flight-plan.html) is a separate sandboxed checklist that uses the selected project's shared data, even with Orbit disabled. Installing Orbit does not create a collection or publish the panel.

In the target project, from this checkout, ask an agent with the project tools to do the following:

> Create a collection named `flight-plan` with `project_data_apply` for checklist entries with a string `title`, a boolean `done` and optional string `notes`. Use `panel_apply` to publish `docs/web-plugins/orbit/flight-plan.html` as `flight-plan` with the title “Flight plan” and the `checklist` icon.

Select the checklist icon on the right (open the workspace panel first on a phone). Add a task, click its title to edit notes, or tick it to update progress. Reload the page to check persistence; another project has its own panels and items.
