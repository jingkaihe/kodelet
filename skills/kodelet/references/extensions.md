# Extensions

Extensions are Kodelet's unified external extensibility primitive. They are long-running subprocess that can register model tools, prompt commands, dynamic recipes, native TUI shortcuts, and lifecycle event handlers.

Extensions communicate over stdio JSON-RPC using `Content-Length` framing. `stdout` is reserved for protocol messages; `stderr` is used for logs.

## What extensions can provide

- **Model tools**: tools exposed alongside built-in and MCP tools.
- **[Project panel templates](panels.md)**: reusable pages over shared project data, offered by runner extensions in **Add a panel**.
- **[Workspace RPC](#workspace-rpc)**: operations a trusted web plugin calls directly or delegates to its service for one request, never advertised to the model.
- **Prompt commands**: slash-style or named commands checked before the LLM sees the prompt.
- **Dynamic recipes**: command registrations with `kind: "recipe"` that appear in recipe listings and can be run with `kodelet run -r`.
- **Native TUI shortcuts**: direct keyboard handlers registered with `ext.registerShortcut(...)`.
- **Lifecycle event handlers**: observers/mutators/blockers for session, user, agent, turn, and tool events.
- **Persistent TUI UI**: passive styled widgets above/below the composer and interactive overlay surfaces with focus, keyboard, mouse, and resize notifications.

Use the TypeScript or Go SDK to author extension subprocesses, or implement the JSON-RPC protocol directly. See `references/sdk.md` and `references/go-sdk.md` for SDK agent sessions and the full SDK API surfaces.

## Authoring a standalone extension

Most TypeScript extensions use `defineExtension(...)` and `runExtension(...)` from the `kodelet` package:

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
      };
    },
  });

  ext.registerShortcut("ctrl+alt+r", {
    description: "Refresh project context",
    async handler(ctx) {
      await ctx.ui.notify({ title: "Project context", message: `Refreshed ${ctx.cwd}` });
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

During local development, a wrapper can run `tsx` against `src/index.ts`, as shown in `examples/extensions/workspace/kodelet-extension-workspace`.

After changing an installed extension, users can use `/reload` in a runner-backed conversation, or agents can call `reload_resources` to refresh resources between tool batches and continue the same run. Rebuild compiled output first; reload does not compile source or watch files. Extensions restart as fresh processes with a new initialization handshake. Retained background workers and SDK-attached extensions prevent reload. Configuration parse or validation failures refuse reload before old resources are torn down. If the extension fails to start, `/reload` reports the error, while `reload_resources` continues the run without it and reports the error to the agent, which can fix it and reload again.

Embedded and standalone runners also reread trusted top-level `extensions`, `skills`, and `context` settings; other trusted settings remain pinned. See [reload boundaries](../../../docs/MANUAL.md#reloading-extensions).

### Tools, commands, events, and UI helpers

- Tools use `ext.registerTool(...)`, a Zod `inputSchema`, and return either a string or `{ content, data?, structuredContent?, error? }`. `data` carries presentation metadata; `structuredContent` is a machine-readable result that code-mode scripts read as `reply.data`, optionally described by a raw JSON Schema `outputSchema` on the registration. An optional `group` sets the code-mode catalog group (default `extension/<extension-id>`), and an optional `short` sets the one-line summary in code mode's tool listing (default: the description's first sentence). Structured content over 1 MiB is omitted with a notice.
- Installed runner-local tool handlers can use `await ctx.browser.acquire()` when the host advertises `capabilities.browser.version: 1`. It returns `leaseId`, `sessionId`, `cdpUrl`, `pageTargetId`, and an idempotent `release()` method. Browser access still requires daemon authorization and runner Chrome configuration; inline SDK callbacks are unsupported.
- Browser connections use direct browser-level CDP, suitable for Playwright. Match `pageTargetId` to the shared page instead of taking the first tab. Disconnect the automation client and release in `finally`; honor `ctx.signal`. Leases end with the tool invocation, never stop Chrome, and do not restrict raw CDP operations or forcibly revoke direct connections. Keep endpoint details out of tool results.
- Prompt commands use `ext.registerCommand(...)` and return `pass`, `respond`, or `runAgent` actions.
- Native TUI shortcuts use `ext.registerShortcut(key, { description?, handler })` and may return `{ action: "submit", message }`.
- `runAgent` results may set `display` when the visible and persisted user message should differ from the model-facing `prompt`.
- Recipe-like commands use `kind: "recipe"`, appear in `kodelet recipe list` for the selected workspace, and can be invoked through `kodelet run -r` or directly as `/name`.
- Lifecycle handlers use `ext.on(...)` for events like `session.start`, `user.message`, `agent.init`, `turn.start`, `tool.call`, `tool.update`, `tool.result`, `agent.end`, and `agent.finished`.
- `turn.end` runs after each completed iteration and its tool results, even without assistant text. It and `agent.end` may return structured `followUps: [{text, visibility?, key?, revision?}]` or legacy `followUpMessages`. Use a stable key per logical stream, not per message, with increasing positive revisions; repeated unkeyed follow-ups can continue indefinitely with `maxTurns: 0`. Checkpoint save failures intentionally stop before continuation.
- `agent.finished` is an observational termination notification emitted once per started run on a handled exit, after any continuations, independently of session shutdown. It carries required `status` (`succeeded`, `failed`, or `canceled`), optional `reason` (`completed`, `error`, `canceled`, `deadline_exceeded`, or `turn_limit`), and optional `error` text. Returned blocks, mutations, and follow-ups are ignored, and handler failures do not change the outcome. Hosts advertise it in `capabilities.events`. Runs that never start do not emit it, and delivery is not guaranteed after a hard crash or forced process termination.
- `agent.init` includes `allowedTools`, the current tool allowlist including patches from earlier init handlers. Use it to avoid requesting work that requires unavailable tools; an empty list means no tools are allowed. Older hosts may omit this field.
- Tool and event contexts can call host UI helpers such as `ctx.ui.input`, `ctx.ui.confirm`, `ctx.ui.select`, and `ctx.ui.notify`.
- Native TUI contexts can call `ctx.ui.setWidget(...)` and `ctx.ui.openSurface(...)` when the host advertises `ui.widgets` and `ui.surfaces`; multi-line widgets use their first line as a foldable summary in the TUI.

#### Tool presentation data

Extension tools can attach a generic presentation contract to final results and live updates through `data.presentation`. The TypeScript SDK exports `ToolPresentation` for the presentation object and `ExtensionToolData` for the containing data object; `ExtensionToolData` also accepts arbitrary extension-specific keys.

```typescript
import type { ExtensionToolData, ToolPresentation } from "kodelet";

const presentation: ToolPresentation = {
  summary: "Weather ready",
  body: "**London:** cloudy",
  format: "markdown",
};

const updateData: ExtensionToolData = {
  progress: 0.5,
  presentation: { summary: "Fetching weather" },
};
await ctx.update("Fetching the full London forecast", updateData);

return {
  content: "Weather for London: cloudy",
  data: { location: "London", presentation },
};
```

`summary` controls the compact tool label. When `body` is present, it overrides the content shown in the expanded tool UI; only an omitted body falls back to the result or update `content`. `format` may be `"text"` or `"markdown"` and defaults to text when omitted. Presentation metadata is advisory and does not replace model-facing content, tool status, errors, or provenance. Kodelet validates it as untrusted input, sanitizes Markdown, ignores malformed presentations, and may truncate bodies to the configured extension output limit.

Mutating/blocking event handlers run sequentially by priority, discovery order, then registration order. The first blocking handler stops the operation. Events use SDK `timeoutInSec` or the built-in 30 second default. Each `agent.finished` handler is capped at 30 seconds, even when `timeoutInSec` is larger or disables timeouts.

Extensions that sanitize `tool.result` should apply the same policy in `tool.update`; Kodelet suppresses streaming snapshots when a result-subscribing extension does not also subscribe to updates. If an update sanitizer errors or returns invalid output, Kodelet drops that transient snapshot rather than exposing unsanitized output.

Legacy hook mapping:

| Old concept | Extension event |
| --- | --- |
| `before_tool_call` | `tool.call` |
| `after_tool_call` | `tool.result` |

## Runtime protocol

Extension subprocesses communicate with Kodelet over stdio JSON-RPC using `Content-Length` framing. Kodelet sends initialization, tool execution, command execution, and lifecycle event requests to the extension process. Extension code should reserve `stdout` for protocol messages and write logs to `stderr`.

The TypeScript SDK's `runExtension(...)` helper implements this protocol for extensions. Non-SDK extensions can implement the same JSON-RPC methods directly. Shortcut handlers are invoked through `extension.shortcut.execute` and may return `{ "action": "submit", "message": "..." }` when the host advertises `capabilities.shortcuts.submit`. Kodelet supplies an opaque `context.uiScopeId` for conversation-scoped calls, and persistent UI messages carry it as `scopeId`, including an explicit empty string for host-global objects, parentless frame updates, and later surface close requests. Host input and resize arrive as `extension.ui.surface.input` and `extension.ui.surface.resize` notifications with the same scope. Positive sequence numbers reject stale frames/events per scoped object, and the TUI coalesces pending presentation frames to the latest snapshot.

Shortcut keys are case-insensitive ASCII single chords. Supported forms are `ctrl+<ASCII letter>`, `alt+<ASCII letter-or-digit>`, `ctrl+alt+<ASCII letter>`, and an unmodified `f1` through `f12`; `control` and `option` are accepted aliases. `ctrl+i` and `ctrl+m`, including Ctrl+Alt variants, are rejected because terminals report them as Tab and Enter. Shift, Command/Meta/Super, modified function keys, punctuation, spaces, non-ASCII characters, and navigation-key combinations are unsupported. Invalid registrations are not advertised. The native TUI skips conflicts with reserved host keys, allows other built-in composer bindings to be overridden with a warning, and uses the later-loaded extension when two extensions register the same shortcut. Shortcuts currently run only in local native `kodelet chat` sessions.

## Workspace RPC

For a human action on the selected runner, pair the [web plugin](web-plugins.md#workspace-panels-and-runner-rpc) with a globally installed plugin extension. Use [TypeScript `ext.registerRPC`](sdk.md#runner-rpc) or [Go `extension.RegisterRPC`](go-sdk.md#runner-rpc). RPC is always runner-side: no host flag or new runner settings. Only the dedicated runner process can advertise these methods, not daemon extensions, inline callbacks or ordinary tool discovery.

Install an executable `extensions/name/kodelet-extension-name` in the runner's global `owner@repo` plugin, not in the workspace or on `PATH`. The existing extension policy applies. The daemon must authenticate web users, an administrator approves the binding, and callers need the terminal or admin role. Validate every input and return one bounded JSON value. Don't log workspace data or expect agent lifecycle, UI or background APIs.

For a complete example, run `kodelet web-plugin source` and read `docs/web-plugins/files/extensions/files/files.mjs`. In a language without an SDK, return `rpcMethods` only when `extension.initialize` advertises `capabilities.workspaceRpc.version: 1`. Handle `extension.rpc.execute` with the matching name, version, input and context; honor `$/cancelRequest`.

## Where an extension runs

An extension runs in one place, which it declares in its metadata as `host`:

- `runner`, the default: beside a workspace, with everything on this page.
- `daemon`: once in the Kodelet server, for every conversation. It can register only tools.

Both sides find installed extensions [the same way](#discovery), except that the server skips a repository's own. Only starting an extension tells where it belongs, so each side briefly starts them all and stops those that belong to the other. In the initialize hook, `params.extension.host` is `daemon` in the server: skip slow setup there if your extension runs on runners.

When writing a daemon extension:

- **Calls come from many conversations at once.** Use the call context, not globals. It has the conversation, `runnerId` and `cwd`, a folder that may be on another machine.
- **Query saved conversations** during a tool call with `ctx.queryConversations(sql)` (TypeScript) or `tc.QueryConversations(ctx, sql, opts)` (Go).
- **Start background work only when `params.extension.host` is `daemon`** in the initialize hook. The server restarts an extension that exits. Every reload starts a new copy before the old one stops, so take over shared work with a lock and keep nothing important only in memory.
- **UI, conversation forks, the browser, commands, shortcuts, events, profiles and panel templates are unavailable.**
- **To let users choose the host,** read a setting in the initialize hook and set the metadata there. In Go, `extension.ConfiguredHost` reads `config.host`.

## Discovery

Kodelet discovers executable files named `kodelet-extension-*` in this precedence order:

1. `./.kodelet/extensions`.
2. `./.kodelet/plugins/<org@repo>/extensions`.
3. `~/.kodelet/extensions`.
4. `~/.kodelet/plugins/<org@repo>/extensions`.

Within each root, both forms are supported:

```text
<extension-root>/kodelet-extension-xxx
<extension-root>/*/kodelet-extension-xxx
```

The executable filename must be `kodelet-extension-xxx`. Kodelet derives the extension ID/name as `xxx` for a direct executable, or as the parent directory name for a nested executable. Plugin extension IDs are addressed as `org@repo/extension`; standalone extensions are matched by directory or executable path in allow/deny config.

PATH discovery is enabled by default; set `extensions.discover_path: false` to opt out. Kodelet scans direct entries in absolute directories on the selected runner's `PATH`, after the existing roots. Executable symlinks are supported. Empty or relative PATH entries, missing or unreadable directories, subdirectories, empty extension names, and the SDK launcher `kodelet-extension-node` are skipped.

PATH extensions have source `path` and use the filename suffix as their ID. Existing roots take priority for the same ID; within PATH, the first executable wins, even if policy excludes it. Allow/deny rules match absolute executable or directory paths and apply before execution. Discovery automatically starts eligible extensions when the runtime loads, so use a trusted PATH or an allowlist, or disable PATH discovery. Executables must implement the extension protocol. They start in the directory containing the discovered executable, with the workspace supplied through initialization and `KODELET_EXTENSION_WORKSPACE_CWD`.

Absolute PATH entries are not necessarily trusted: `npm run`/`npx` can add a project's `node_modules/.bin`, and mise or direnv can add project-controlled directories. Matching executables there are eligible to start automatically, including executables installed by project dependencies.

Inspect installation paths in the selected workspace. These commands contact the runner without starting extensions:

```bash
kodelet extension list
kodelet extension list --json
kodelet extension inspect weather
kodelet extension inspect org@repo/weather --json
```

## Configuration

```yaml
extensions:
  enabled: true
  global_dir: ~/.kodelet/extensions
  local_dir: ./.kodelet/extensions
  discover_path: true
  max_output_size: 102400

  allow:
    - org@repo/security
    - ./.kodelet/extensions/weather
    - ~/.kodelet/extensions/kodelet-extension-gh

  deny:
    - org@repo/experimental-extension
    - /absolute/path/to/kodelet-extension-experimental

  tools:
    get_weather:
      enabled: true

  config:
    org@repo/weather:
      units: celsius
```

Config semantics:

- `enabled`: disables all extension discovery and execution when false.
- `discover_path`: also discovers extension executables on the runner's PATH when true; enabled by default.
- `global_dir` / `local_dir`: standalone extension roots.
- `max_output_size`: maximum assistant-facing extension tool output.
- `allow` / `deny`: extension allow/deny lists; deny wins when both match.
- `tools`: per-tool enablement.
- `config`: YAML settings keyed by discovered extension ID (full `org@repo/name` for plugins). Each extension's mapping is sent as `extension.config` in the JSON-RPC initialization request (default `{}`). Strings, booleans, numbers, lists and nested mappings are supported; keys follow Viper's case-insensitive, lowercase convention. Extensions validate their own settings, can register tools and profiles from them with `onInitialize` (TypeScript) or `OnInitialize` (Go), and can read them in handlers as `ctx.config` (TypeScript) or `Config()` (Go). Resource reload rereads workspace YAML and trusted top-level resource sections, not pinned profile or explicit runner settings.

Disable for one run:

```bash
kodelet run --no-extensions "query"
kodelet acp --no-extensions
```

## Plugin extensions

Plugins can provide extension executables under `extensions/`:

```bash
kodelet plugin add orgname/extensions
kodelet plugin list
kodelet plugin show orgname/extensions
```

Extension-provided tools, commands, dynamic recipes, and native TUI shortcuts load through the extension runtime when extensions are enabled.

## Example project

See `examples/extensions/workspace/` in this skill. It includes:

- `src/index.ts` — registers `ask_user_question`, shows UI prompts, handles `agent.start`, and intercepts `tool.call` for bash approval.
- `kodelet-extension-workspace` — wrapper that Kodelet runs. Make your copy executable.
- `package.json` / `tsconfig.json` — TypeScript development setup.
