# Kodelet TypeScript SDK

The SDK starts `kodelet acp` as a client of the Kodelet daemon. The daemon owns the model loop and conversation history; the selected embedded or standalone runner owns workspace execution and tool policy. Configure credentials and model profiles on the daemon, not in temporary SDK launch files.

## Extension model profiles

`ext.registerProfile({ name, provider, model, ...configuration })` declares a self-contained profile using ordinary snake_case configuration keys and built-in defaults. See the [registration example](../../skills/kodelet/references/sdk.md#registered-model-profiles). Session `ExecutionOptions` remains a separate camelCase API.

## Web UI registrations

Call this helper after registering the `tasks` tool and the `review` command in the same extension. Each tool can have one card, and each primary command can have one button.

```ts
import { readFileSync } from "node:fs";
import type { ExtensionAPI } from "kodelet";

function registerViews(ext: ExtensionAPI) {
  ext.registerToolCard({
    tool: "tasks",
    html: readFileSync(new URL("./card.html", import.meta.url), "utf8"),
  });
  ext.registerComposerButton({ command: "review", title: "Review", icon: "check" });
  ext.registerPanelTemplate({
    name: "board",
    title: "Task board",
    html: readFileSync(new URL("./board.html", import.meta.url), "utf8"),
    sidebar: { title: "Open tasks", collection: "tasks", label: "name", where: { status: "open" } },
  });
}
```

Pass the card as nonblank, self-contained HTML (up to 64 KiB in UTF-8), not a path or URL. Buttons invoke the primary command without arguments. Omit the slash and don't use an alias or a reserved built-in (`rename` or `reload`). Use a title of 1–40 characters and optionally an icon: `check`, `play`, `sparkles`, `search`, `terminal` or `wand`.

The optional `sidebar` lists items from a project collection. Its `title` takes 1–60 characters and `label` is the top-level field key to display (1–80 characters). The optional `where` filter compares top-level fields for equality, like `project_data_get`. Here the list shows the `name` of each task whose `status` is `open`.

## Inline extensions

Pass extension entrypoints to `Client.createSession({ extensions })` to expose callbacks from your TypeScript process without installing extension executables on the runner:

```ts
import { Client, defineExtension, z } from "kodelet";

let calls = 0;
const echo = defineExtension((ext) => {
  ext.registerTool({
    name: "sdk_echo",
    description: "Echo text using an SDK callback",
    inputSchema: z.object({ text: z.string() }),
    async execute(input, ctx) {
      ctx.signal.throwIfAborted();
      await ctx.update("Echoing text");
      return `${++calls}: ${input.text}`;
    },
  });
});

const client = new Client(); // Or select an explicit server and runner.
try {
  const session = await client.createSession({ extensions: [echo] });
  const response = await session.runAndWait({ message: "Use sdk_echo to say hello" });
  console.log(response.content);
  await session.close();
} finally {
  await client.close();
}
```

Callbacks remain in the SDK process and may capture application state. Each runner run and extension gets a separate extension host, initialized using the original entrypoint. State declared outside the entrypoint, such as `calls` above, survives across runs while your process is alive. Inline tools remain subject to daemon and runner restrictions, including `allowedTools`, `noTools`, and extension policy; an attachment cannot grant extra permissions or leak its tools into other sessions.

The bridge relays the existing extension protocol through an authenticated session-scoped ACP connection. It preserves tool updates, reverse context RPC such as `ctx.forkConversation()`, notifications, and request cancellation. Methods implemented locally by the SDK, including filesystem and process helpers, still run in the SDK process; a runner-provided `ctx.cwd` does not make its filesystem locally accessible. Install an executable extension on the runner when the callback itself needs runner-local resources.

### Runnable example

`sdk/typescript/examples/inline-extension-session.ts` demonstrates an inline `sdk_echo` tool, captured application state, progress updates, a local notification handler, and Ctrl+C cancellation with session cleanup. From the repository root:

```bash
npm --prefix sdk/typescript ci
npm --prefix sdk/typescript run build
npm --prefix sdk/typescript run example:inline
# Or supply your own prompt:
npm --prefix sdk/typescript run example:inline -- "Use sdk_echo to say hello"
```

Use a compatible `kodelet` executable on `PATH`, or set `KODELET_BIN` to its path. The example uses the normal local daemon by default; set `KODELET_SERVER` and `KODELET_RUNNER` to target a remote daemon and registered runner, using the CLI's usual authentication configuration. `KODELET_CWD` selects the runner workspace directory and `KODELET_PROFILE` selects a daemon model profile. Model credentials stay on the daemon. The effective extension/tool policy must permit `sdk_echo`.

### UI handlers

Supply `ui` alongside inline extensions to handle `ctx.ui.input`, `confirm`, `select`, and `notify` locally:

```ts
const session = await client.createSession({
  extensions: [echo],
  ui: {
    confirm: async (request, signal) => {
      signal?.throwIfAborted();
      return request.message === "Allow callback?";
    },
    notify: (request) => { console.log(request.message); },
  },
});
```

Handlers receive an abort signal and should stop pending interactions when it is aborted. An omitted handler in a supplied `ui` object reports that interaction as unavailable. Other host RPC methods continue to the runner, and local UI handlers do not enable unrelated capabilities such as persistent widgets or background tasks.

### Lifecycle and compatibility

- Both sides negotiate `_meta.sessionExtensions.version: 1`. If the ACP executable lacks support, session creation fails with a compatibility error and closes the child process. The daemon and selected runner must also support session extensions.
- Entry points are assigned deterministic attachment IDs (`inline-1`, `inline-2`, and so on). The runner may use a different namespaced identity inside the raw extension protocol.
- A frame is acknowledged as accepted before callbacks execute. Nested host requests therefore do not block the relay from delivering their responses.
- Closing a runtime or session aborts active callbacks and rejects pending host requests. Cleanup is bounded, and callbacks that ignore cancellation cannot return late results or issue new scoped host requests. Arbitrary JavaScript cannot be forcibly stopped; callbacks should honor `ctx.signal` and release their own resources.
- Disconnected callbacks are never automatically restarted or replayed. To resume a conversation, explicitly provide `extensions` again in `createSession({ resume: conversationId, extensions: [echo] })`, retaining the same extension order. Callbacks and captured application state are not serialized into history.
- The deprecated `extensionTransport: "unix" | "tcp"` option is accepted as a compatibility no-op. Neither choice creates a socket, temporary executable, or configuration file.

## Child conversations

Parenthood is explicit and independent of context inheritance. Inside an extension tool handler, use either a fresh child or a child fork:

```ts
const fresh = await client.createSession({ parentConversationId: ctx.conversationId });

const childId = await ctx.forkConversation({ name: "reviewer", asChild: true });
const inherited = await client.createSession({ resume: childId });
```

Core persists `metadata.parent_conversation_id`, which the Web sidebar and TUI conversation picker use to group children. Ordinary forks do not establish parenthood or inherit the source's parent. Resumes retain the saved relationship; combining `parentConversationId` with `resume` is rejected. Parenthood does not imply permission inheritance, cancellation, or usage aggregation.

Fresh children require ACP `_meta.conversationHierarchy.version: 1`; child forks require extension `capabilities.conversations.hierarchy: true`. Explicit hierarchy requests fail with an upgrade message on older hosts rather than silently creating unrelated conversations. Omit the new options to retain existing SDK behavior.

## Runner-local browser connections

Installed extension tools can call `await ctx.browser.acquire()` to obtain `{ leaseId, sessionId, cdpUrl, pageTargetId, release }` for the same Chrome session as the conversation's Web UI. The host must advertise `capabilities.browser.version: 1`, and the daemon must authorize browser access. Inline SDK extensions cannot acquire runner-local endpoints.

Use `chromium.connectOverCDP(connection.cdpUrl, { noDefaults: true })` from Playwright, resolve the exact `pageTargetId`, and keep all automation in the extension. Disconnect the client and call `connection.release()` in `finally`; also honor `ctx.signal`. The lease ends when the tool invocation ends, and release does not close Chrome or revoke raw CDP access. This is broad browser access for trusted installed extensions, not a per-action permission boundary. See the [wire protocol and lifecycle](../../docs/extension-design.md#runner-local-browser-connections).

## Image results

Extension tools can return image attachments with exactly one source: `{type: "image", path: "chart.png"}` for a runner-local file, or `{type: "image", data: pngBytes.toString("base64"), mimeType: "image/png"}` for inline bytes. Optional fields include `filename` and `alt`. Inline data must be strict base64, not a data URL. The runner accepts at most eight images per final result and 32 MiB per decoded image, validates and stores them through the normal artifact pipeline, and replaces sources with persistent artifact references. Attachments belong on final results, not progress updates.

An image attachment is user-visible but is not automatically sent as pixels to the model. Direct `view_image` can inspect it; inside code mode, use `emit.image(reply.attachments[0])` for model-visible pixels or `emit.artifact(reply.attachments[0])` to retain it without pixels. Returning an ID alone does not select media. See the [code-mode manual](../../docs/MANUAL.md#tool-calls-as-code) for permission and emission rules.

## Development

From the repository root, run `mise run sdk-test` for TypeScript checking, build, SDK tests, and package dry-run. `KODELET_TEST_EXTENSION_SDKS=typescript mise run sdk-acceptance` builds the SDK and runs the real SDK, ACP, daemon, and runner acceptance gates. CI runs both.
