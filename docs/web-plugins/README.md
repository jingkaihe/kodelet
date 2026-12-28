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

Orbit uses `setSession` to keep instructions separate from your question. Click the large portrait to edit the bot for just this chat before sending. Switching bots or choosing **Chat without a bot** preserves your draft. Selecting a bot from a saved chat opens a new draft instead of changing the old conversation.

Use the pencil beside **any** bot to update its role, portrait or instructions for new chats. In a saved conversation, click the bot's name or portrait to inspect its original instructions, then **Edit bot for new chats** to open the current template. Changes are stored in this browser profile for this origin, not in the project. They never rewrite existing conversations. Do not put secrets in instructions.

Choose **Restore defaults** to undo changes to a built-in bot. Built-in names are fixed. Use **Bots → Create a bot** for a personal template you can also rename or remove.

The daemon appends the instructions as user preferences in the system prompt, not as a chat message. Orbit reads the name, role and portrait from metadata rather than guessing from the user's text. Bots use the conversation's model, tools and project access. They are not separate accounts or permission boundaries.

### Add Flight plan to just one project

The right workspace rail is not a web plugin slot. [Flight plan](orbit/flight-plan.html) is a separate sandboxed checklist that uses the selected project's shared data, even with Orbit disabled. Installing Orbit does not create a collection or publish the panel.

In the target project, from this checkout, ask an agent with the project tools to do the following:

> Create a collection named `flight-plan` with `project_data_apply` for checklist entries with a string `title`, a boolean `done` and optional string `notes`. Use `panel_apply` to publish `docs/web-plugins/orbit/flight-plan.html` as `flight-plan` with the title “Flight plan” and the `checklist` icon.

Select the checklist icon on the right (open the workspace panel first on a phone). Add a task, click its title to edit notes, or tick it to update progress. Reload the page to check persistence; another project has its own panels and items.
