# TypeScript SDK

For Node.js, import `kodelet` for the agent client, extension API and Zod (`z`). For a signed-in browser use `kodelet/web`. [Web plugins](web-plugins.md) already receive a browser client, `defineExtension` and `z`; reserve `kodelet/service` for the separate Node.js process. Its optional `ctx.runner` requires a [workspace-bound service call](web-plugins.md#workspace-panels-and-runner-rpc).

## Agent sessions

Use `Client` to launch the thin `kodelet acp` daemon client from Node/TypeScript. Set `server` and `runner` on `Client`, or use the normal daemon selection configuration. Standalone clients authenticate with client credentials (for example `KODELET_AUTH_TOKEN`); provider credentials stay on the daemon. `cwd` is interpreted by the selected runner, not used as the local subprocess directory.

```typescript
import { Client } from "kodelet";

const client = new Client();
const session = await client.createSession();

const response = await session.runAndWait({
  message: "what is the meaning of life",
});

console.log(response.content);
await client.close();
```

ACP accepts individual stdout messages up to 64 MiB, including large saved-conversation replays and live tool results, and preserves UTF-8 across subprocess chunks. This is not a limit on total conversation history. A message above that bound, a pipe error, or unexpected stdout closure rejects pending requests and stops the child. Always await `session.close()` or `client.close()`: closing rejects pending work immediately, waits for process closure, and escalates from SIGTERM to SIGKILL after one second. If closure is still unconfirmed after another second, cleanup rejects instead of claiming success; keep any background lease until cleanup succeeds. Concurrent closes share the same cleanup attempt, and a failed close can be retried.

Streaming sessions emit typed SDK events derived from ACP `session/update` JSON-RPC notifications:

```typescript
import { Client } from "kodelet";

const client = new Client();
const session = await client.createSession({
  profile: "work", // Daemon-owned model profile; optional.
  environmentProfile: "workspace", // Runner-owned environment profile; optional.
  options: { maxTokens: 8192, maxTurns: 4, noSkills: true },
  streaming: true,
});

session.on("assistant.message_delta", (event) => {
  process.stdout.write(event.data.deltaContent);
});
session.on("tool.call", (event) => {
  console.error(`tool: ${event.data.toolName}`, event.data.input);
});
session.on("tool.update", (event) => {
  // Accumulated snapshots replace earlier updates with the same toolCallId.
  console.error(`partial ${event.data.toolCallId}:`, event.data.result);
});
session.on("tool.result", (event) => {
  console.error(`final ${event.data.toolCallId}:`, event.data.result);
});

const response = await session.runAndWait({ message: "help me choose an approach" });
console.log("\nfinal:", response.content);
await client.close();
```

Listeners receive every `tool.update`. To keep completed responses bounded, `response.events` retains only the latest transient snapshot for each `toolCallId`, followed by the authoritative `tool.result`.

`options` accepts the typed `ExecutionOptions` contract: provider/model/weak model, token and turn limits, reasoning effort, weak-model selection, tool/skill/extension restrictions, and filesystem-search enablement. Explicit `false`, `0` where permitted, and empty lists are preserved. Inline `Profile` values accept the same options (legacy snake_case aliases are converted); an inline `name` is only a label, not a required daemon profile. Arbitrary provider configuration, endpoints, credentials, and client-local prompt paths are rejected. Model settings are locked when resuming a persisted conversation, except `reasoningEffort`, which may change between turns.

Temporary SDK config files and the legacy `extensionTransport` selector no longer configure remote execution. `createSession({ extensions, ui })` uses negotiated inline ACP session extensions, while installed executable extensions run on the runner. Use ordinary `Client` sessions with client authentication for delegated model work. `session.close()` detaches; explicit `session.cancel()` cancels the active turn.

### Steering an active session

Use `session.steer(message)` to add guidance to the prompt that is currently running. Wait for a streaming event that confirms ACP has started the prompt before steering:

```typescript
const active = new Promise<void>((resolve) => {
  session.once("assistant.thinking_start", () => resolve());
});
const run = session.runAndWait({
  message: "Review the persistence implementation",
});

await active;
const steering = await session.steer("Also check transaction boundaries");
const response = await run;
```

`steer()` uses the ACP `_session/steering` extension and returns an outcome such as `{ outcome: "injected" }`. It rejects when the session has no active run or the ACP server does not advertise `_meta.steering.supported`. The SDK requests `idleBehavior: "promptRequired"`, so an end-of-turn race returns `{ outcome: "promptRequired", reason: "noRunningTurn" }` rather than silently starting another turn. `injected` means Kodelet queued the message, not that the model consumed it before the prompt ended; guidance left unconsumed remains on the conversation for a later run. Blank messages are rejected locally.

### Checking and stopping conversations

`client.getConversationStatus(conversationId)` reads a conversation's state without a session or its messages, and `client.stopConversation(conversationId, { turnId })` stops its running turn, for example one a crashed process left behind:

```typescript
const status = await client.getConversationStatus(conversationId); // ConversationNotFoundError if unknown
if (status.latestTurn && ["accepted", "running"].includes(status.latestTurn.status)) {
  await client.stopConversation(conversationId, { turnId: status.latestTurn.id });
}
```

Each call runs a short-lived `kodelet acp` that never selects a runner. `latestTurn.status` is `accepted`, `running`, `succeeded`, `failed`, `cancelled`, or `interrupted`, and `latestTurn.result` holds a succeeded turn's reply. `stopConversation()` resolves once the stop is accepted, and a `turnId` also prevents an accepted turn from starting. Both reject when `kodelet acp` does not advertise `_meta.conversations.version` 1.

### Searching and reading conversations

`client.searchConversations(query, options)` searches saved conversations, most relevant first, and `client.getConversation(conversationId, options)` reads one's transcript, without a session or shelling out to `kodelet conversation`:

```typescript
const { conversations, total, searchPending } = await client.searchConversations('"search index" sqlite', { cwd: "/srv/project", limit: 5 });
for (const found of conversations) {
  console.log(found.id, found.title, found.matches.map((match) => match.snippet));
}
const conversation = await client.getConversation(conversations[0].id); // ConversationNotFoundError if unknown
console.log(conversation.markdown);
```

Search follows `kodelet conversation search`: bare words match as prefixes, `"quoted text"` matches an exact phrase, and all terms must appear in the same message. `cwd` and `runnerId` filter results; `limit` (1-100, default 10) and `offset` page through them; and `matches` (1-10, default 3) sets the highlighted excerpts per conversation, with matched terms wrapped in `**`. `total` counts every match, and a nonzero `searchPending` means the index is still catching up. `getConversation()` returns `markdown` by default, the transcript with tool calls and results after a metadata header, as `kodelet conversation show --format markdown` prints it; `{ format: "messages" }` returns role and content `messages` instead, and `truncateToolResults: true` shortens verbose tool results in Markdown. Both run a short-lived `kodelet acp` that never selects a runner and share the `_meta.conversations.version` 1 requirement.

`client.queryConversations(sql, { maxRows, maxCellChars })` runs one read-only SQL statement against the daemon's conversation event log, the same tables as `kodelet conversation query --help`, and returns `{ columns, rows, truncated, truncatedCells, indexPending, elapsedMs }`. `maxRows` is 1-1000 (default 100) and `maxCellChars` 1-100000 (default 4000); cut text ends with `… [+N chars]`. A query the daemon rejects, such as a syntax error, rejects with an `RPCError` whose message explains why. It requires `_meta.conversations.query` from `kodelet acp` in addition to version 1.

```typescript
const { columns, rows } = await client.queryConversations(
  "SELECT conversation_id, entry_index, content FROM events WHERE kind = 'tool-result' AND is_error ORDER BY id DESC",
  { maxRows: 10 },
);
```

## Extension definitions

```typescript
import { z, defineExtension } from "kodelet";
import { runExtension } from "kodelet/runtime";

const WeatherInput = z.object({
  location: z.string().describe("Location to fetch weather for"),
});

const extension = defineExtension((ext) => {
  ext.setMetadata({ name: "weather", version: "0.1.0" });

  ext.registerTool({
    name: "get_weather",
    description: "Get weather for a location",
    inputSchema: WeatherInput,
    timeoutInSec: 600,
    async execute(input, ctx) {
      ctx.log.info(`Fetching weather for ${input.location}`);
      return {
        content: `Weather for ${input.location}: cloudy`,
        data: { location: input.location, condition: "cloudy" },
      };
    },
  });

  ext.on("tool.call", { priority: 100, timeoutInSec: 5 }, async (event) => {
    if (
      event.tool.name === "bash" &&
      JSON.stringify(event.tool.input).includes("rm -rf /")
    ) {
      return { block: { reason: "Dangerous command denied" } };
    }
  });
});

await runExtension(extension);
```

Recommended extension layout:

```text
.kodelet/extensions/weather/
  package.json
  src/index.ts
  dist/index.js
  kodelet-extension-weather
```

Wrapper example:

```bash
#!/usr/bin/env bash
exec kodelet-extension-node ./dist/index.js
```

During local development, a wrapper can also run `tsx` against `src/index.ts` as shown in `examples/extensions/workspace/kodelet-extension-workspace`.

To register from the extension's `extensions.config` entry, use `ext.onInitialize(...)`. Its handlers run once, at the first initialization and in registration order, before the extension declares its registrations; a throw or rejection fails initialization, and `ctx.signal` aborts if the host cancels it:

```typescript
ext.onInitialize(async ({ extension }) => {
  const model = extension.config?.model;
  if (typeof model === "string") {
    ext.registerProfile({ name: "weather-fast", provider: "openai", model, hidden: true });
  }
});
```

In tests, `await harness.initialize({ extension: { id: "weather", config: { model: "gpt-5" } } })` from `createTestHarness()` runs the handlers with that config.

For settings that only change what a handler does, not what it registers, read `ctx.config`. Tool, command, shortcut, and event contexts carry a deeply frozen copy of the same entry, or `{}` when it is unset.

## Extension tools

Register tools with `ext.registerTool(...)`, provide a Zod `inputSchema`, and return either a string or an object like:

```typescript
return {
  content: "Assistant-facing result",
  data: { structured: true },
  error: undefined,
};
```

For code-mode scripts, also return `structuredContent` as the machine-readable result (`reply.data`) and describe it with an optional raw JSON Schema `outputSchema` on the registration; keep display details in `data`. An optional `group` sets the catalog group that scripts can filter by (default `extension/<extension-id>`), and an optional `short` sets the tool's one-line summary in code mode's tool listing (default: the description's first sentence). Structured content over 1 MiB is omitted with a notice.

Per-tool enablement lives under `extensions.tools.<tool-name>.enabled`. Tool timeouts use SDK `timeoutInSec` or the built-in 10 minute fallback.

### Live conversation forks

Create a named child conversation from an active tool context:

```typescript
const conversationId = await ctx.forkConversation({ name: "Investigate authentication" });
```

Omit `name` to preserve the source title. Unavailable forks raise `ConversationForkUnavailableError`.

To organize the fork beneath the calling conversation, explicitly pass `asChild: true` (`as_child=True` in Python). For a fresh child without inherited context, pass `parentConversationId: ctx.conversationId` to `client.createSession()` (`parent_conversation_id=ctx.conversation_id` in Python). Both paths persist `metadata.parent_conversation_id`; ordinary forks remain unrelated for hierarchy purposes. Resuming retains the saved parent, and parent options cannot be combined with `resume`. These options require hierarchy-capable hosts and fail explicitly on older versions.

### ACP subagents and code search

Use ordinary `Client` sessions with normal client credentials and the intended server/runner. Pass typed `options` directly; `profile` selects a configured or registered daemon profile, and `options.provider` must match it. Scoped `ctx.children` and `get_profile` remain removed.

Use inline `agent.init` hooks for instructions, keeping extensions enabled. Explicitly allowlist search tools and disable skills; runner policy still applies, but the caller's presentation-only tool list is not inherited.

For inherited context, create a named fork inside the tool handler, then load it with `createSession({ resume: conversationId })`. ACP preserves normal history and streaming; `TaskProgress.attach(session)` tracks activity. Steering never starts a new turn. Own cancellation and client cleanup before releasing any background lease. Runner-targeted credentials remain phase two.

### Registered model profiles

Declare a profile, then use its returned name in a later tool handler's `client.createSession({ profile: searchProfile })`:

```typescript
const searchProfile = ext.registerProfile({
  name: "code-search",
  provider: "openai",
  model: "gpt-5.6-luna",
  reasoning_effort: "none",
  max_tokens: 4096,
  openai: {
    platform: "copilot",
    api_mode: "responses",
  },
  hidden: true,
});
```

Profiles use ordinary snake_case configuration and built-in defaults, not daemon or parent model settings. Set `code_mode` in a profile to choose code mode for its sessions; otherwise the runner's `code_mode` applies, except that a profile whose `allowed_tools` omits `code_execute` always runs with code mode off. Session options accept the same choice as `codeMode`. Replace older `reasoningEffort` with `reasoning_effort`; session `ExecutionOptions` stays camelCase. For Claude subscriptions, use `provider: "anthropic"` and `anthropic_api_access: "subscription"`. Credentials stay on the daemon; host/runner restrictions still apply.

Set `tool_mode: "full"` or `"patch"` to select the profile's file tools; omit it to inherit the runner's mode. Runner permission restrictions still apply.

### Runner RPC

In a standalone Node extension (`kodelet`, not `kodelet/web`), expose a method for a [web plugin](web-plugins.md#workspace-panels-and-runner-rpc) during registration or initialization:

```ts
// Import readdir from node:fs/promises in the extension entrypoint.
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
```

Use JSON Schema-compatible Zod schemas. Return a plain JSON value, not a tool result. The [dedicated runner host](extensions.md#workspace-rpc) supplies `cwd`, `runnerId`, optional `conversationId`, `userId`, `roles`, `plugin`, trusted `config` and `signal`. For a UI that only needs to display the CWD, use the web plugin's `useWorkspace()` instead.

### Panel templates

Offer a web page over a project's data. Users add it with **Add a panel** in the Web UI, agents with `panel_get` and `panel_apply`, and the project gets its own copy:

```typescript
ext.registerPanelTemplate({
  name: "board",
  title: "Task board",
  description: "Tasks in columns by status.",
  icon: "board",
  html: await readFile(new URL("./board.html", import.meta.url), "utf8"),
  collections: [{
    name: "tasks",
    description: "One item is one piece of work.",
    schema: {
      type: "object",
      required: ["title", "status"],
      properties: { title: { type: "string" }, status: { enum: ["todo", "doing", "done"] } },
    },
  }],
});
```

The page is one HTML document that uses the global `kodelet`. Read the [panel guide](panels.md) and run `kodelet panel source` for an example. Try your reviewed extension with `kodelet panel check --extension ./my-extension --template board`. A new panel usually starts without data, so make the page say what to do next. List every HTTPS host it loads from in `sites`. Collections that a project lacks are created with the panel, and ones it has keep their meaning, so show items that differ from your schema instead of hiding them.

### Background extension work

Acquire a host lifetime lease before starting work that can continue after the current handler returns, and release it only after the worker and its final state or UI updates finish:

```typescript
const lease = await ctx.acquireBackgroundTask("index repository");
try {
  await runBackgroundWorker();
} finally {
  await lease.close();
}
```

Persistent local runtimes return a no-op lease. Runner-backed runtimes use the lease to retain the conversation's extension process and execution instance after the parent run closes. The lease is not task persistence: extensions that need crash recovery should store their own state beneath `ctx.storage.dataDir` and reconcile it when the process starts again.

## User input from extensions

Tool and event contexts can request UI input from the host:

```typescript
const choice = await ctx.ui.select({
  title: "Choose an option",
  message: "Pick one approach.",
  options: ["Fast", "Safe", "Skip"],
  submitButtonText: "Select",
});

const confirmed = await ctx.ui.confirm({
  title: "Allow?",
  message: "A tool call is about to run.",
});
```

The workspace example uses this to ask users whether to allow or deny bash commands, and can remember exact command decisions in extension storage.

## Persistent TUI widgets and surfaces

The native `kodelet chat` host advertises `capabilities.ui.transcript`, `capabilities.ui.widgets`, and `capabilities.ui.surfaces`. Other hosts currently do not: `ctx.ui.appendTranscript(...)` and `ctx.ui.setWidget(...)` become no-ops without support, and `ctx.ui.openSurface(...)` rejects without surface support.

Use `appendTranscript` for durable informational text that should appear in the transcript without being represented as a user or assistant message.

```typescript
await ctx.ui.appendTranscript({ title: "Drawing saved", message: "./drawing.png" });
```

Use `setWidget` for passive text or styled-line content above or below the composer. For multi-line widgets, make the first line a useful summary: the native TUI keeps it visible while the user folds or unfolds the remaining lines by clicking it or pressing `Ctrl+O`. Widgets start expanded, and reusing an ID updates the widget without resetting its fold state; passing `undefined` removes it.

```typescript
await ctx.ui.setWidget("status", [
  "Extension state",
  { spans: [{ text: " ready", style: { foreground: "#00ff00", bold: true } }] },
]);
await ctx.ui.setWidget("status", ["Moved"], { placement: "belowComposer" });
await ctx.ui.setWidget("status", undefined);
```

Use `openSurface` for an overlay that persists after its opening handler returns. Sizes are cell counts or percentage strings; anchors include all corners, edges, and center. A `nonCapturing` surface does not take keyboard focus.

```typescript
const surface = await ctx.ui.openSurface({
  id: "game",
  initialLines: ["Loading…"],
  width: "75%",
  height: "80%",
  anchor: "center",
  margin: { top: 1, right: 1, bottom: 1, left: 1 },
});

surface.onResize(({ width, height }) => {
  surface.update([`Surface size: ${width}×${height}`]);
});

surface.onInput((event) => {
  if (event.kind === "mouse") console.error(event.mouse?.x, event.mouse?.y);
  if (event.kind === "key" && event.key === "q") void surface.close();
});
```

`surface.update(...)` is intentionally synchronous and replace-in-place. Persistent UI is scoped to the originating conversation, so one extension can use the same widget or surface ID independently in multiple conversations. The SDK keeps one frame in flight and one replaceable latest pending frame per surface, waiting for transport writes before sending the next snapshot; the Bubble Tea host independently keeps only the newest pending sequence per scoped surface. Input, focus, blur, and resize events use a separate ordered sequence, and stale events are discarded. A failed `surface.close()` keeps the handle owned and retryable; successful close releases the ID. If the extension process fails, Kodelet removes its widgets/surfaces and restores focus automatically.

Use `surface.onClose(handler)` to clean up recording, timers, or input waits when the host closes the UI or `surface.close()` succeeds. It returns an unsubscribe function and calls the handler once, immediately if already closed. Surface closure does not cancel the daemon execution.

## Commands and dynamic recipes

Prompt commands are checked before the LLM receives user input.

```typescript
ext.registerCommand({
  name: "review",
  aliases: ["/review"],
  description: "Run an extension-provided review recipe",
  kind: "recipe",
  inputSchema: z.object({ target: z.string().default("HEAD") }),
  timeoutInSec: 1800,
  async execute(input) {
    return {
      action: "runAgent",
      recipeName: "review",
      prompt: `Review ${input.target}. Focus on correctness, simplicity, and tests.`,
      display: `Please review ${input.target}`,
    };
  },
});
```

Command result actions:

- `pass`: decline handling and continue normal prompt routing.
- `respond`: display a direct terminal/Web UI response; it is not fed into the LLM.
- `runAgent`: replace the prompt and run the normal agent flow; this prompt becomes LLM input. Set optional `display` to replace the slash command with different visible and persisted user text.

Recipe-like commands use `kind: "recipe"`, appear in `kodelet recipe list` for the selected workspace, can be invoked with `kodelet run -r review --arg target=main`, and can be invoked directly as `/review target=main`. Recipe listing starts discovery extensions on the runner; recipe rendering can execute template commands in the selected directory.

## Native TUI shortcuts

Register a direct keyboard handler with `ext.registerShortcut(...)`:

```typescript
ext.registerShortcut("ctrl+alt+r", {
  description: "Refresh project context",
  async handler(ctx) {
    await ctx.ui.notify({ title: "Project context", message: `Refreshed ${ctx.cwd}` });
  },
});
```

The handler executes directly with a `ShortcutContext`. With `capabilities.shortcuts.submit`, it may return `{ action: "submit", message }`; unsupported submit results fail explicitly. Effective shortcuts appear in the native TUI's `?` dialog. Supported case-insensitive ASCII forms are `ctrl+<ASCII letter>`, `alt+<ASCII letter-or-digit>`, `ctrl+alt+<ASCII letter>`, and unmodified `f1` through `f12`; `control` and `option` are aliases. `ctrl+i` and `ctrl+m`, including Ctrl+Alt variants, are rejected because terminals report them as Tab and Enter. Shift, Command/Meta/Super, modified function keys, punctuation, spaces, non-ASCII characters, and navigation-key combinations are unsupported, and registration fails rather than advertising an unreachable binding. Reserved host bindings are skipped, other built-in composer bindings may be overridden with a warning, and later-loaded extensions win extension-to-extension conflicts.

Shortcuts currently execute only in local native `kodelet chat` sessions, not Web UI, ACP, or runner-backed hosts.

## Lifecycle events

Subscribe with `ext.on(...)`.

Common events:

- `session.start`, `resources.discover`, `session.end`.
- `user.message`.
- `agent.init`, `agent.start`, `agent.end`, `agent.finished`.
- `turn.start`, `turn.end`.
- `tool.call`, `tool.update`, `tool.result`.

Mutating/blocking events run sequentially by priority, discovery order, then registration order. The first blocking handler stops the operation. Events use SDK `timeoutInSec` or the built-in 30 second default. Each `agent.finished` handler is capped at 30 seconds, even when `timeoutInSec` is larger or disables timeouts.

`turn.end` runs after each completed iteration and its tool results, including tool-only iterations. It and `agent.end` may return `followUps: [{text, visibility?, key?, revision?}]` or legacy `followUpMessages` to continue. Use a stable key per logical stream, not per message, and increasing positive revisions; repeated unkeyed follow-ups can continue indefinitely with `maxTurns: 0`. Checkpoint save failures intentionally stop before continuation. See [Extension events](../../../docs/MANUAL.md#extension-events) for visibility and validation.

`agent.end` is not a termination notification. Subscribe to `agent.finished` for one termination notification per started run on a handled exit, after any continuations. It covers success, failure, cancellation, deadline expiry, and turn limits, independently of session shutdown. Runs that never start do not emit it; delivery is not guaranteed after a hard crash or forced process termination.

The SDK exports `AgentFinishedEvent` and `AgentFinishedEventPayload`. The payload contains required `status: "succeeded" | "failed" | "canceled"`, optional `reason: "completed" | "error" | "canceled" | "deadline_exceeded" | "turn_limit"`, and optional `error: string`. A turn limit without an error is `succeeded` with reason `turn_limit`; deadline expiry is `canceled` with reason `deadline_exceeded`. `ext.on("agent.finished", (event, ctx) => { /* observe event.status */ })` infers these fields. The host ignores returned blocks, mutations, and follow-up messages; handler failures do not change the run outcome. Support is advertised in `capabilities.events`.

Legacy mapping:

| Old concept | Extension event |
| --- | --- |
| `before_tool_call` | `tool.call` |
| `after_tool_call` | `tool.result` |

## Examples

Runnable TypeScript SDK examples live in `skills/kodelet/examples/sdk/`:

- `basic-agent-session.ts` runs one prompt and prints the final response.
- `streaming-agent-session.ts` streams assistant deltas as they arrive.
