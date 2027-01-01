# Kodelet TypeScript SDK

Choose `kodelet` for Node.js (starts `kodelet acp`) or `kodelet/web` for a signed-in browser (HTTP and WebSockets). The daemon owns the model loop and conversation history; the selected embedded or standalone runner owns workspace execution and tool policy. Configure credentials and model profiles on the daemon, not in client code.

## Browser SDK

Use `kodelet/web` on the daemon's origin. It handles session cookies and CSRF. [Web plugins](../../docs/web-plugins/README.md#use-the-browser-sdk-in-a-plugin) receive `client`, `defineExtension` and `z` directly; skip the import and close only sessions you create.

```ts
import { Client, defineExtension, z } from "kodelet/web";

const clock = defineExtension((ext) => {
  ext.on("agent.init", () => ({ systemPrompt: { append: "Use browser_time for local time." } }));
  ext.registerTool({
    name: "browser_time",
    description: "Read the user's local time",
    inputSchema: z.object({}),
    async execute() { return new Date().toString(); },
  });
});

const client = new Client();
try {
  const session = await client.createSession({
    instructions: "Answer in one sentence.",
    allowedTools: ["browser_time"],
    extensions: [clock],
  });
  console.log((await session.send("What time is it here?")).content);
  await session.close();
  const resumed = await client.createSession({ resume: session.id, extensions: [clock] });
  console.log((await resumed.getConversation()).session);
} finally {
  await client.close();
}
```

Select `projectId`, `runner` or `profile` at creation. Pass `{ onEvent, signal }` to `send` to observe or abort a turn. Use `session.steer(text)` or `session.cancel()` during a run. Use `client.api` for lower-level calls such as `getProjects()` or `streamConversation()`.

### Talk with the agent

With [live voice](../../docs/MANUAL.md#live-voice), a voice model talks with the user and hands each request to the session's agent. Call from a click:

```ts
const call = session.call({ instructions: "You are Ada, a science tutor.", onEvent, onTurnEvent });
call.mute(true);
call.end();
await call.ended; // rejects with a message to show if the call failed
```

`instructions` (up to 4,096 bytes) replace only the voice's introduction, not the server's rules or the agent's prompt. `send` still works during a call, but fails with `status` 409 while a spoken turn runs. Closing the session stops that turn; hanging up doesn't.

### What survives a reload?

- **Saved:** the first send fixes `instructions`, `metadata`, `noTools` and `allowedTools`. Resume by ID without repeating them. Instructions are literal system prompt preferences, not messages. Only metadata appears in lists. Never store secrets here.
- **Permissions:** `noTools: true` or `allowedTools: []` blocks all tools. Session and turn restrictions can only narrow permissions. Use `options` for handle-specific overrides such as `maxTurns`.
- **Live only:** reattach extensions in the same order after disconnect. Hooks use the Node SDK dispatcher but run in the page, without Node APIs or runner reverse RPC. The runner must allow extensions. Never execute runner-provided code.

Limits in UTF-8 bytes: instructions 8,192; metadata 8,192 total, up to 32 keys (64 each) with nonempty single-line values (1,024 each); 128 unique tool names (128 each).

## Extension model profiles

`ext.registerProfile({ name, provider, model, ...configuration })` declares a self-contained profile using ordinary snake_case configuration keys and built-in defaults. See the [registration example](../../skills/kodelet/references/sdk.md#registered-model-profiles). Session `ExecutionOptions` remains a separate camelCase API.

## Web UI registrations

After registering the `tasks` tool and `review` command, pass self-contained HTML strings to the same extension:

```ts
ext.registerToolCard({ tool: "tasks", html: cardHTML });
ext.registerComposerButton({ command: "review", title: "Review", icon: "check" });
ext.registerPanelTemplate({
  name: "board", title: "Task board", html: boardHTML,
  sidebar: { title: "Open tasks", collection: "tasks", label: "name", where: { status: "open" } },
});
```

See [card limits, button names and sidebar filters](../../docs/extension-design.md#tool-cards-and-composer-buttons).

## Runner RPC for web plugins

Use `ext.registerRPC` for a human-facing workspace operation, not a model tool. Install the extension globally as a plugin on each runner and approve the web plugin's `runnerRpc` binding for the exact extension, method names and positive contract version. There is no host option: only a dedicated runner stdio process advertises these methods, never a daemon extension, inline session or ordinary agent discovery. This API is not part of `kodelet/web`.

```ts
import { readdir } from "node:fs/promises";
import { defineExtension, z } from "kodelet";

export default defineExtension(ext => {
  ext.registerRPC({
    name: "files.count",
    version: 1,
    inputSchema: z.strictObject({ prefix: z.string() }),
    outputSchema: z.int().nonnegative(),
    async execute({ prefix }, ctx) {
      const entries = await readdir(ctx.cwd);
      ctx.signal.throwIfAborted();
      return entries.filter(name => name.startsWith(prefix)).length;
    },
  });
});
```

Register in the entrypoint or `onInitialize`. Use Zod schemas that can be exported as JSON Schema. The SDK validates the input before calling `execute` and validates the returned JSON value before replying. Return the value itself, not a tool result. Handler exceptions and invalid outputs become generic failures.

`RPCContext` supplies canonical `cwd`, `runnerId`, `conversationId` (omitted for drafts), `userId`, `roles`, `plugin`, trusted frozen `config` and an abort `signal`. Honor cancellation; there are no UI, host-call or agent lifecycle APIs. Treat the input as untrusted and enforce operation-specific permissions and path restrictions in the handler.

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

Use `kodelet/service` for a trusted [stdio service](../../docs/web-plugins/README.md#local-process), never in the browser. It runs as the daemon user. Validate inputs with Zod and authorize using `ctx.userId`, `ctx.roles` and optional `ctx.projectId`, not caller-supplied identity.

```ts
import { defineService, runService, sqlite, z } from "kodelet/service";

const service = defineService();
const db = await sqlite();
const name = z.string().trim().min(1).max(80);
service.method("name.get", z.object({}), (_, ctx) => db.scope(ctx).user.get("name", name) ?? null);
service.method("name.set", z.object({ name }), (input, ctx) => {
  db.scope(ctx).user.set("name", input.name);
  return input.name;
});
try {
  await runService(service);
} finally {
  db.close();
}
```

Bundle with `npx esbuild server.ts --bundle --platform=node --format=esm --outfile=server.mjs`. From the plugin call `await service.call("name.set", { name: "Ada" })`. Omitted input defaults to `{}`. Return JSON, pass `ctx.signal` to cancellable work, and use stderr for logs. Throw `forbidden()` to deny access or `conflict(message)` with public text only.

When both a service and a runner binding are approved, a panel can use `workspace.service.call` to grant that service request access to the selected runner. Check `if (!ctx.runner) throw forbidden()` before `await ctx.runner.call("files.read", { path: "README.md" })`. Validate the unknown result. Use `Promise.all` for independent operations: the SDK keeps up to four calls in flight, queuing the rest under the same deadline. Await dependent operations in order and finish before returning. Plain `api.service.call` has no runner. See [service runner RPC](../../docs/web-plugins/README.md#call-the-runner-from-a-service) for limits and the wire protocol.

Optional `sqlite()` requires Node.js 22.13+ and opens `kv.sqlite` under `ctx.dataDir`. Both stores support synchronous `get(key, schema?)`, `set(key, value)` and `delete(key)`. The `user` store spans projects. The `project` store isolates each user by project and requires `{ projectId }` as the third argument to `service.call`.

## Development

From the repository root, run `mise run sdk-test` for TypeScript checking, build, SDK tests, and package dry-run. `KODELET_TEST_EXTENSION_SDKS=typescript mise run sdk-acceptance` builds the SDK and runs the real SDK, ACP, daemon, and runner acceptance gates. CI runs both.
