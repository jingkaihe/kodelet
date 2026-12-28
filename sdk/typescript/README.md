# Kodelet TypeScript SDK

Choose `kodelet` for Node.js (starts `kodelet acp`) or `kodelet/web` for a signed-in browser (HTTP and WebSockets). The daemon owns the model loop and conversation history; the selected embedded or standalone runner owns workspace execution and tool policy. Configure credentials and model profiles on the daemon, not in client code.

## Browser SDK

Bundle this entry point for a page served from the daemon's origin. It uses the browser's session cookie and CSRF token, not a pasted admin key. [Trusted web plugins](../../docs/web-plugins/README.md#use-the-browser-sdk-in-a-plugin) already receive `client`, `defineExtension` and `z`; they don't need to import or bundle the SDK.

```ts
import { Client, defineExtension, z } from "kodelet/web";

const clock = defineExtension((ext) => {
  ext.on("agent.init", () => ({
    systemPrompt: { append: "Use browser_time for questions about my local time." },
  }));
  ext.registerTool({
    name: "browser_time",
    description: "Read the local time in the user's browser",
    inputSchema: z.object({}),
    async execute() {
      return new Date().toString();
    },
  });
});

const client = new Client();
try {
  const session = await client.createSession({
    instructions: "Explain things simply, in one sentence.",
    metadata: { "example.label": "Clock" },
    allowedTools: ["browser_time"],
    extensions: [clock],
  });
  const reply = await session.send("What time is it here?", {
    onEvent(event) {
      if (event.kind === "text-delta") console.log(event.delta);
    },
  });
  console.log(reply.content);
  await session.close();

  const resumed = await client.createSession({ resume: session.id, extensions: [clock] });
  console.log((await resumed.getConversation()).session?.metadata);
} finally {
  await client.close();
}
```

The first submitted turn creates the conversation. Select a `projectId`, `runner` or `profile` on creation, or use daemon defaults. Pass execution overrides such as `options: { reasoningEffort: "low", maxTurns: 4 }` only when the selected model and policy support them. `session.runAndWait({ message, content, signal, onEvent })` is the object form of `send`. While a run is active, use `session.steer(text)` to send guidance or `session.cancel()` to stop that turn. Closing a handle stops its active run and detaches its callbacks, not its saved history. Use `client.api` for lower-level operations such as `getProjects()`, `getConversations()` and `streamConversation()`.

### What survives a reload?

- **Saved settings:** `instructions`, `metadata`, `noTools` and `allowedTools` are an immutable snapshot, sent as `session` in the initial chat request. Resume by ID without supplying them again. Instructions are literal user preferences appended to the rendered system prompt, not chat messages or executable templates. Conversation detail exposes the snapshot; lists include only its metadata hints. Don't store secrets here.
- **Tool limits:** `noTools: true` or `allowedTools: []` denies all tools. An allowlist restricts existing permissions; it never grants access. Restrictions inside `options` apply to turns sent through that handle and cannot widen saved restrictions.
- **Live code:** `onEvent` observes the chat stream. To intercept events, pass `extensions`: these share the Node SDK's typed hook dispatcher, including `agent.init`, `user.message`, `tool.call`, `tool.result`, `turn.end` and `agent.finished`. The runner must support and allow session extensions; `options.noExtensions` prevents attachment. Callbacks stay in the page. After a reload or connection loss, resume with the same entrypoints in the same order to reattach them. Browser contexts have no Node filesystem, subprocess or runner reverse-RPC helpers. Treat tool input as untrusted; never evaluate runner-provided code.

Instructions are limited to 8,192 UTF-8 bytes. Metadata accepts up to 32 identifier keys (64 bytes each) with nonempty single-line string values (1,024 bytes each), 8,192 bytes total. An allowlist accepts up to 128 unique tool names (128 bytes each).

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

## Web plugin server (Node.js)

Use `kodelet/service` for a trusted [web plugin](../../docs/web-plugins/README.md) with a stdio backend. Keep this entry point out of the browser bundle. A service runs as the daemon user, **not** in a sandbox. The daemon authenticates each call; authorize it using `ctx.userId`, `ctx.roles` and optional `ctx.projectId`, never identity fields from the browser's input.

For example, save this as `server.ts`. The browser plugin can call `await service?.call<string[]>("bots.list")` or `await service?.call<string[]>("bots.add", { name: "Nova" })` using the optional injected client.

```ts
import { conflict, defineService, runService, sqlite, z } from "kodelet/service";

const service = defineService();
const db = await sqlite();
const names = z.array(z.string());

service.method("bots.list", z.object({}), (_, ctx) => {
  return db.scope(ctx).user.get("bots", names) ?? [];
});

service.method("bots.add", z.object({ name: z.string().trim().min(1).max(80) }), ({ name }, ctx) => {
  const { user } = db.scope(ctx);
  const bots = user.get("bots", names) ?? [];
  if (bots.includes(name)) throw conflict("That bot already exists");
  const updated = [...bots, name];
  user.set("bots", updated);
  return updated;
});

try {
  await runService(service);
} finally {
  db.close();
}
```

Bundle the server, including the SDK and Zod, separately from `index.js`. With esbuild installed, run `npx esbuild server.ts --bundle --platform=node --format=esm --outfile=server.mjs`. Add `"service": {"transport":"stdio","command":"node","args":["server.mjs"]}` to `plugin.json`. The exact `server.mjs` argument selects the reviewed, uploaded file; no wrapper, shell expansion or dependency installation is needed on the daemon. Review both bundles before installing with **both** `--trust` and `--trust-service`.

`service.method(name, schema, handler)` parses the input with Zod before invoking the handler, inferring the transformed type. Omitted input defaults to `{}`. Return JSON or a promise of JSON. Use `throw conflict(message)` only for public text (up to 512 UTF-8 bytes) or `throw forbidden()` to deny access. Validation errors and unexpected exceptions don't send private details to the browser.

`runService` handles one newline-delimited JSON-RPC 2.0 call at a time. Each request and response, including its envelope, is limited to 1 MiB of UTF-8. Pass `ctx.signal` to cancellable work; the daemon enforces a 30-second deadline and can kill the process. Reserve stdout exclusively for replies. Use stderr for diagnostics; the SDK also redirects the global console to stderr while serving.

Storage is optional and plugin-owned. `ctx.plugin` and the absolute, persistent `ctx.dataDir` come from `KODELET_PLUGIN_NAME` and `KODELET_PLUGIN_DATA_DIR`. Only `sqlite()` requires Node.js 22.13+; it dynamically loads `node:sqlite` and opens `kv.sqlite` in that directory. Pass the original context to `db.scope(ctx)`. Its `user` store spans that user's projects; `project` isolates the same user by project and throws if no project was selected. Pass `{ projectId }` as the third argument to the browser's `service.call` for project access.

Both stores have synchronous `get(key, schema?)` (returns `undefined` if absent), `set(key, value)` and `delete(key)` (returns whether the key existed). Use a synchronous Zod schema to validate stored JSON on read. Read/check/write within one handler cannot interleave with another call on the same process; this is not a transaction across processes.

## Development

From the repository root, run `mise run sdk-test` for TypeScript checking, build, SDK tests, and package dry-run. `KODELET_TEST_EXTENSION_SDKS=typescript mise run sdk-acceptance` builds the SDK and runs the real SDK, ACP, daemon, and runner acceptance gates. CI runs both.
