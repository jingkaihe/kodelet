# Kodelet Extension Design

## Context

Kodelet currently has two separate extension mechanisms:

- **Custom tools**: executable files discovered from configured tool directories. Each tool exposes a small executable protocol (`description`, optional `config`, and `run`).
- **Lifecycle hooks**: executable files discovered from hook directories. Each hook exposes a hook type and is invoked by shelling out on every matching lifecycle event.

This is simple, but it creates a poor authoring experience:

- Each hook must be maintained as a standalone executable.
- Hook and custom-tool protocols are separate.
- The interface is not type-safe or consistent.
- Hook execution is stateless unless authors persist state externally.
- Shelling out for every event is inefficient and makes richer event flows brittle.

This document proposes replacing hooks and executable custom tools with a unified **Extension** primitive.

## Goals

- Provide one primitive that covers:
  - model-invoked tools;
  - agent lifecycle event handlers;
  - prompt-level extension commands.
- Allow extension implementations to keep in-memory state during a Kodelet process.
- Provide a consistent TypeScript-friendly DSL with Zod-based schema definitions.
- Use a structured protocol between Kodelet and extension processes.
- Rip out the existing hooks and executable custom tools as part of the change. This is a breaking change, but acceptable because current usage is minimal.
- Add explicit `extensions` configuration.

## Non-goals

- This design does not require embedding a JavaScript runtime inside the Go binary.
- This design does not preserve the current hook or custom-tool executable protocols.
- This design does not define a full sandboxing model beyond process isolation and explicit configuration.

## User-facing extension API

An extension is an executable process that registers tools, commands, native TUI shortcuts, and lifecycle event handlers. A TypeScript authoring package can hide the JSON-RPC details.

Example:

```typescript
import { z, type ExtensionAPI } from "kodelet";

const WeatherInput = z.object({
  location: z.string().describe("Location to fetch weather for"),
});

export default function (ext: ExtensionAPI) {
  ext.registerTool({
    name: "get_weather",
    description: "Get the current weather for a location",
    inputSchema: WeatherInput,
    timeoutInSec: 600,
    async execute(input, ctx) {
      ctx.log.info(`Fetching weather for ${input.location}`);

      return {
        content: `Weather for ${input.location}: 18°C, cloudy`,
        data: {
          location: input.location,
          temperatureC: 18,
          condition: "cloudy",
        },
      };
    },
  });

  ext.on("tool.call", { timeoutInSec: 5 }, async (event) => {
    if (
      event.tool.name === "bash" &&
      typeof event.tool.input.command === "string" &&
      event.tool.input.command.includes("rm -rf /")
    ) {
      return {
        block: {
          reason: "Refusing dangerous shell command",
        },
      };
    }
  });

  ext.on("tool.result", async (event) => {
    // Observe or modify tool output before it is rendered/sent back to the model.
    return;
  });

  ext.on("tool.update", async (event) => {
    // Apply the same redaction policy to transient accumulated snapshots.
    return;
  });

  ext.on("agent.init", async () => {
    return {
      systemPrompt: {
        append: "Prefer concise answers unless the user explicitly asks for detail.",
      },
    };
  });
}
```

For TypeScript extensions, `inputSchema` accepts either a Zod schema or a raw JSON Schema object. The `kodelet` SDK re-exports `z` from Zod so extension authors get an all-in-one import and do not need to depend on or import `zod` directly. The SDK converts and validates Zod schemas during registration and execution, while raw JSON Schema is passed through unchanged and its input is left for the tool handler or upstream server to validate. Non-TypeScript extensions can still speak the protocol directly by returning JSON Schema in their `extension.initialize` result.

The SDK should infer the handler input type from the schema, equivalent to:

```typescript
type WeatherInput = z.infer<typeof WeatherInput>;
```

Kodelet itself should only need the generated JSON Schema for LLM tool registration and input validation. Zod is an SDK authoring convenience, not a protocol dependency.

## Extension discovery

### Session callback attachments

SDK sessions can additionally attach in-memory extensions without installing executables on the runner. TypeScript uses `client.createSession({ extensions: [entrypoint] })`; Python uses `client.create_session(extensions=[ext])` with ordinary `@ext.tool` registrations; Go uses `client.CreateSession(ctx, agent.SessionOptions{Extensions: []*extension.Extension{ext}})`. The SDKs and ACP negotiate `_meta.sessionExtensions = { "version": 1 }`; new/load requests provide `{ "version": 1, "extensionIds": ["inline-1", ...] }` in that metadata key.

ACP opens an authenticated WebSocket at `/api/session/extensions` with subprotocol `kodelet.session.extensions.v1.jsonrpc`. `session.extensions.attach` binds one live connection to a client/principal, conversation, and runner generation. `session.extension.frame` carries `{ attachmentId, runId, extensionId, message }`, or `close: true` instead of `message`; ACP relays the same inner payload using `kodelet/extensionFrame` and replaces the attachment identity with the session ID. Frames acknowledge delivery, not callback execution. The inner extension JSON-RPC, including IDs, `parentId`, cancellations, errors, and updates, is unchanged.

The runner mounts each callback as a nonrestartable `Process` in an isolated runtime before lifecycle startup. It uses the logical policy identity `session:<extensionId>`, ordinary registration/collision checks, effective extension settings, and model tool ceilings. Only run.open-pinned channels accept frames, including bounded cancellation and session-end replies during cleanup. A late close notice carries no execution authority. The manifest persists the required extension IDs, not the live attachment capability, so resuming requires explicit reattachment even after daemon restart. Session callbacks are excluded from ordinary workspace discovery and shared runtime caches.

Basic SDK UI handlers may service input, confirm, select, and notify locally. Other supported context RPCs use the normal runner execution handler and its originating-request authority. Callback channels cannot acquire background leases, cannot transfer to another runner generation, and close at run end or transport failure without reconnect/replay. Installed extensions retain their existing subprocess and background-lifetime behavior. Callback closures execute on the SDK host; workspace paths in their context do not make direct language-runtime file or process operations remote.

### Installed extension discovery

Kodelet should discover extension executables from configured extension roots. By default these roots are:

1. `./.kodelet/extensions`
2. `~/.kodelet/extensions`
3. repo-local plugin extension directories
4. global plugin extension directories

Within each root, Kodelet loads executables matching either of these shapes:

```text
.kodelet/extensions/kodelet-extension-xxx
.kodelet/extensions/*/kodelet-extension-xxx
```

The same matching rule applies to any configured global root or plugin extension root:

```text
<extension-root>/kodelet-extension-xxx
<extension-root>/*/kodelet-extension-xxx
```

Where:

- `kodelet-extension-xxx` is an executable file and the required extension process entry point name.
- The extension ID/name is derived as:
  - `xxx` for `<root>/kodelet-extension-xxx`;
  - the parent directory name for `<root>/<name>/kodelet-extension-xxx`.
- No manifest is required. Extension metadata is reported by the executable during JSON-RPC initialization.

Examples:

```text
.kodelet/extensions/kodelet-extension-weather
.kodelet/extensions/security/kodelet-extension-guardrails
~/.kodelet/extensions/kodelet-extension-gh
~/.kodelet/extensions/cloud/kodelet-extension-aws
```

Recommended package layout for a TypeScript extension:

```text
.kodelet/extensions/weather/
  package.json
  src/index.ts
  dist/index.js
  kodelet-extension-weather
```

The executable `kodelet-extension-weather` can be a small wrapper around a shared runner:

```bash
#!/usr/bin/env bash
exec kodelet-extension-node ./dist/index.js
```

### Discovery precedence

Use the same precedence model as existing Kodelet plugin discovery:

1. Repo-local standalone extensions.
2. Repo-local plugin extensions.
3. Global standalone extensions.
4. Global plugin extensions.

If two extensions provide the same extension ID, the earlier source wins and the lower-precedence extension is skipped with a debug log.

If two extensions register the same tool or command name, the runtime should reject the later registration unless explicitly configured to allow shadowing.

## Configuration

Add a top-level `extensions` config block.

Configuration is read from the normal Kodelet config locations, including:

- global config: `~/.kodelet/config.yaml`
- repo-local config: `./kodelet-config.yaml`

Example:

```yaml
extensions:
  enabled: true

  global_dir: ~/.kodelet/extensions
  local_dir: ./.kodelet/extensions

  max_output_size: 102400

  # Plugin extensions are addressed by plugin package and extension name.
  # Standalone extensions are addressed by extension path, either relative
  # to the current working directory or absolute.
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

```

Configuration semantics:

- `enabled`: disables all extension discovery and execution when false.
- `global_dir`: global standalone extension root.
- `local_dir`: repo-local standalone extension root.
- `max_output_size`: max assistant-facing output accepted from extension tools.
- `allow`: optional extension allowlist. Plugin entries use `org@repo/extension`; standalone entries use extension paths, either relative or absolute.
- `deny`: optional extension denylist using the same addressing rules as `allow`.
- `tools`: per-tool enablement configuration.
Timeouts are controlled by SDK-declared `timeoutInSec`. Events use SDK `timeoutInSec` or the built-in `30s` default, tools use SDK `timeoutInSec` or the built-in `10m` default, and commands use SDK `timeoutInSec` or no timeout.

Each `agent.finished` handler has its own timeout, capped at `30s` even when SDK timeouts are disabled. Handlers run sequentially, independently of run cancellation; one handler's timeout does not consume the next handler's budget. There is no shared deadline, so termination notification handlers can add up to `N × 30s` to run cleanup.

Allow/deny path entries are normalized before comparison:

- `~` is expanded to the user home directory.
- relative paths are resolved against the current working directory.
- directory paths match the discovered extension directory.
- executable paths match the discovered `kodelet-extension-xxx` executable.

If both `allow` and `deny` match an extension, `deny` wins.

Suggested CLI flags:

```bash
kodelet run --no-extensions "..."
kodelet extension list
kodelet extension inspect weather
kodelet extension reload
kodelet extension dev ./.kodelet/extensions/weather
```

## Runtime architecture

Add a new Go package:

```text
pkg/extensions/
  config.go
  discovery.go
  runtime.go
  registry.go
  dispatcher.go
  process.go
  protocol.go
  tool.go
  command.go
```

High-level architecture:

```text
╭──────────────╮
│ kodelet CLI  │
│ / serve /ACP │
╰──────┬───────╯
       │ startup
       ▼
╭────────────────────╮
│ Extension Runtime  │
│ - discovery        │
│ - supervisor       │
│ - registry         │
│ - dispatcher       │
╰──────┬─────────────╯
       │ stdio JSON-RPC
       ▼
╭────────────────────╮
│ Extension Process  │
│ weather            │
│                    │
│ registerTool(...)  │
│ on("tool.call")    │
│ on("agent.init")   │
╰────────────────────╯
```

Host-side runtime interface:

```go
type Runtime struct {
    registry   *Registry
    supervisor *Supervisor
    dispatcher *Dispatcher
}

func (r *Runtime) Tools() []tooltypes.Tool
func (r *Runtime) Commands() []Command
func (r *Runtime) DispatchEvent(ctx context.Context, event Event) (EventResult, error)
func (r *Runtime) Shutdown(ctx context.Context) error
```

An `ExtensionTool` implements the existing `tooltypes.Tool` interface so extension tools can join the normal tool list alongside built-ins.

## JSON-RPC protocol

Use JSON-RPC 2.0 over stdio with LSP-style `Content-Length` framing.

Rules:

- `stdout` is protocol only.
- `stderr` is logs.
- Interactive hosts may surface newline-delimited structured `warn` and `error`
  log entries as UI notifications; unstructured stderr and lower-severity logs
  remain diagnostics only.
- Requests use the effective timeout from config, SDK `timeoutInSec`, and runtime defaults. Extension commands may run without a timeout by default.
- Extensions can call back into the host for transient tool progress with `kodelet.tool.update`, live conversation forks with `kodelet.conversation.fork`, and UI interactions with `kodelet.ui.input`, `kodelet.ui.confirm`, `kodelet.ui.select`, and `kodelet.ui.notify`.
- Persistent interactive hosts can also advertise passive widgets and interactive surfaces. These calls are not scoped to the lifetime of the tool, command, or event request that created them.
- Reverse-RPC requests can include the originating host request ID as `parentId` while that request remains active. Kodelet also supplies an opaque `uiScopeId` in the extension call context; SDKs copy it to `scopeId` on every persistent UI request, frame, close, input, and resize message so detached UI remains bound to its originating conversation.
- Cancellation uses `$/cancelRequest`.
- If an extension hangs after cancellation, Kodelet kills and restarts it.
- The host supervises processes with exponential backoff.

### Initialization

Kodelet starts the extension executable, then sends:

```json
{
  "jsonrpc": "2.0",
  "id": 1,
  "method": "extension.initialize",
  "params": {
    "protocolVersion": "2026-05-30",
    "kodelet": {
      "version": "x.y.z"
    },
    "extension": {
      "id": "weather",
      "config": {},
      "cwd": "/home/user/project",
      "dataDir": "/home/user/.kodelet/extensions/data/weather"
    },
    "capabilities": {
      "tools": true,
      "toolUpdates": true,
      "commands": true,
      "conversations": {
        "fork": true
      },
      "runtime": {
        "backgroundTasks": true
      },
      "ui": {
        "input": true,
        "confirm": true,
        "select": true,
        "notify": true,
        "widgets": true,
        "surfaces": true,
        "transcript": true
      },
      "events": [
        "session.start",
        "resources.discover",
        "user.message",
        "agent.init",
        "agent.start",
        "turn.start",
        "tool.call",
        "tool.update",
        "tool.result",
        "turn.end",
        "agent.end",
        "agent.finished",
        "session.end"
      ]
    }
  }
}
```

The extension responds with registrations:

```json
{
  "jsonrpc": "2.0",
  "id": 1,
  "result": {
    "name": "weather",
    "version": "0.1.0",
    "tools": [
      {
        "name": "get_weather",
        "description": "Get the current weather for a location",
        "inputSchema": {
          "type": "object",
          "properties": {
            "location": { "type": "string" }
          },
          "required": ["location"]
        }
      }
    ],
    "commands": [],
    "subscriptions": [
      { "event": "tool.call", "priority": 0 },
      { "event": "tool.update", "priority": 0 },
      { "event": "tool.result", "priority": 0 },
      { "event": "agent.init", "priority": 0 }
    ]
  }
}
```

### Tool execution

When the LLM calls `get_weather`, Kodelet sends:

```json
{
  "jsonrpc": "2.0",
  "id": 42,
  "method": "extension.tool.execute",
  "params": {
    "name": "get_weather",
    "input": {
      "location": "London"
    },
    "context": {
      "sessionId": "sess_123",
      "conversationId": "conv_456",
      "cwd": "/home/user/project",
      "provider": "anthropic",
      "model": "claude-sonnet-4-6",
      "profile": "default",
      "recipeName": "",
      "invokedBy": "main"
    }
  }
}
```

The extension responds:

```json
{
  "jsonrpc": "2.0",
  "id": 42,
  "result": {
    "content": "Weather for London: 18°C, cloudy",
    "data": {
      "temperatureC": 18,
      "condition": "cloudy"
    }
  }
}
```

Kodelet maps this into a structured tool result with extension-specific metadata:

```go
ExtensionToolMetadata{
    ExtensionID: "weather",
    ToolName: "get_weather",
    Output: "Weather for London: 18°C, cloudy",
    Data: map[string]any{...},
}
```

### Generic extension-tool presentation

An extension may add advisory user-interface metadata under `data.presentation` without changing its model-facing `content`:

```json
{
  "content": "Started follow-up run run_456 for agent agt_123.",
  "data": {
    "presentation": {
      "summary": "Follow up parser-reviewer",
      "body": "Review the parser recovery path.",
      "format": "markdown"
    }
  }
}
```

`summary` is the complete compact tool label. It is required, normalized to one line, limited to 160 Unicode code points, and rejected when it contains control or invisible formatting characters. `body` is optional expanded content; when the field is omitted, renderers fall back to the ordinary extension output. `format` applies only to `body`, accepts `text` or `markdown`, and defaults to `text`. Markdown is rendered through the host's sanitized Markdown path.

Presentation metadata is untrusted and cannot control tool identity, success or failure, status, duration, provenance, or error visibility. Malformed presentations are removed at result ingestion and normal extension rendering is used instead. Bodies are UTF-8 safely truncated before streaming or persistence to the smaller of the configured extension output limit and the protocol's 100 KiB ceiling. If `data.taskRun` is also present, `presentation.summary` supplies the compact label while the richer task-run renderer retains ownership of progress and expanded result details.

### Live extension-tool updates

When initialization advertises `capabilities.toolUpdates: true`, a running tool handler may send a reverse-RPC request containing its latest accumulated result snapshot:

```json
{
  "jsonrpc": "2.0",
  "id": 7,
  "parentId": 42,
  "method": "kodelet.tool.update",
  "params": {
    "content": "Searching code - 2 actions running",
    "data": {
      "taskRun": {
        "version": 1,
        "revision": 8,
        "kind": "code_search",
        "status": "running",
        "phase": "working",
        "title": "Searching code",
        "detail": "2 actions running",
        "elapsedMs": 68000,
        "counts": { "succeeded": 10, "failed": 0, "running": 2 },
        "activities": []
      }
    }
  }
}
```

`parentId` identifies the active `extension.tool.execute` request, which is required when one extension process handles concurrent tool calls. Each update replaces the previous snapshot for that outer tool call; it is transient and is not sent to the model or persisted as the final result. The eventual `extension.tool.execute` response remains authoritative and should include the terminal `data.taskRun` snapshot when clients should retain the activity history.

`taskRun` is an optional generic rendering contract rather than an agent-specific protocol. SDK helpers named `TaskProgress` produce the bounded schema, can track activities directly, and can attach to a child Kodelet session as a convenience adapter.

Renderers accept at most 14 visible activities: up to 8 running, 3 recently completed, and 3 recently failed. SDK helpers retain full observed counters and report hidden entries through the `omittedSucceeded`, `omittedFailed`, and `omittedRunning` fields; labels and previews are length-bounded before publication.

### ACP agent sessions

Use the SDK `Client` for subagents and code search. ACP provides ordinary conversation admission, persistence, cancellation, and live streaming. Named forks preserve agent titles; `TaskProgress.attach(session)` tracks tool activity.

- Pass typed `ExecutionOptions` directly; ACP sends them to the daemon from any extension host. `profile` selects a configured or registered daemon profile, and `options.provider` must match it.
- Supply instructions through an inline `agent.init` hook with extensions enabled. Read prompt files in the extension process, not on the daemon.
- For read-only search, allowlist `file_read`, `grep_tool`, and `glob_tool`, enable filesystem search, and disable skills. The caller's presentation-only tool list is not inherited; runner policy still applies.
- Configure normal client authentication and server/runner targeting on the extension host. Provider credentials stay on the daemon. A runner token or background lease is not client authorization.
- Own session cancellation and cleanup; release background leases after work and client cleanup finish.

Scoped child RPCs, `ctx.children`, and `get_profile` remain removed. Existing history remains readable; legacy preset metadata is no longer enforced, and old run-scoped steering is not replayed. Runner-targeted credentials and general conversation-ownership changes remain phase two.

### Registered model profiles

TypeScript `ext.registerProfile(...)` and Python `ext.register_profile(...)` require `provider` and `model` and return the flat name unchanged. Names are 1–128-character ASCII slugs; `default` is an ordinary name, and conflicting configured or registered names are rejected. Profiles are scoped to the authenticated caller and runner. ACP clients target `ctx.runnerId` (Python: `ctx.runner_id`); workspace discovery registers installed extension profiles under the client's own identity before selecting one, so a child does not need the Web UI parent's credentials. Direct chat requests also discover missing registrations in their selected workspace. Session-only profiles still require registration under the selecting caller; they cannot be discovered from installed runner extensions.

Registration accepts ordinary profile JSON with native snake_case keys and built-in defaults, without inheriting model settings or requiring catalog entries. Credentials stay on the daemon; host/runner restrictions still apply. Resuming requires a matching live registration. `hidden: true` hides profiles from pickers without preventing selection. See the [SDK example](../skills/kodelet/references/sdk.md#registered-model-profiles).

Invalid configuration disables only the affected profile, with a diagnostic in server logs and an available UI notification. Selecting or reloading that active profile fails with its diagnostic; unrelated profiles remain usable. Identity and ownership conflicts still reject registration.

Daemon `profile:` and `profiles:` are optional, and the configured default may name an extension-only profile. New conversations prefer an explicit request selection, then the configured default, then the first visible, valid configured or registered profile alphabetically after target workspace extension discovery. Hidden profiles require explicit/default selection; an invalid selected/default name fails without fallback. No eligible profiles is a request error, not a startup requirement. Saved snapshots retain the resolved selection; adding or renaming profiles affects only automatic selection for new conversations.

### Workspace RPC for web plugins

Register human-facing workspace operations with [TypeScript `ext.registerRPC`](../sdk/typescript/README.md#runner-rpc-for-web-plugins) or [Go `extension.RegisterRPC`](../sdk/go/README.md#runner-rpc-for-web-plugins). They always run on the runner, in a dedicated stdio process, not on a daemon extension, in an inline session or as a model tool. They do not depend on a running chat. The [web plugin](web-plugins/README.md#call-a-runner-extension) supplies the UI and declares the exact installed extension ID, method names and contract version it needs.

Only when `extension.initialize` advertises `capabilities.workspaceRpc.version: 1` should an extension return `rpcMethods`, an array of `{name, version, inputSchema, outputSchema}`. No RPC-specific startup belongs in ordinary discovery. The runner validates the method, version and schemas. `extension.rpc.execute` takes `{name, version, input, context}` and returns one JSON value. The context includes the canonical `cwd`, `runnerId`, optional saved `conversationId`, `userId`, `roles` and `plugin`; trusted configuration comes from initialization. Honor `$/cancelRequest` and finish the original request promptly. No reverse calls, agent events, interactive UI or background leases are available in this mode.

See the [routing and lifetime design](workspace-panels-and-runner-rpc-design.md) and the [Files companion](web-plugins/files/extensions/files/kodelet-extension-files) for a standalone implementation. This is independent of project panel templates.

### Panel templates

TypeScript `ext.registerPanelTemplate(...)` and Go `ext.RegisterPanelTemplate(...)` offer a [panel](projects-and-panels-design.md#3-panels) to projects. `extension.initialize` returns them as `panelTemplates`: a `name`, `title` and `html`, with an optional `description`, `icon`, `sites` and `collections` (each a `name`, a `description` and a JSON `schema`, so that agents know the exact fields). The host checks them as it checks any panel, and skips an invalid one with a warning.

They are listed as `<extension-id>/<name>`. A user adds one in the Web UI, or an agent does when asked. The project keeps its own copy, so changing or removing the extension does not affect it. Panels are not trusted more because they come from an extension: they run in the same sandbox, and a user approves their sites.

Optional `sidebar`: `{title: "Open tasks", collection: "tasks", label: "title", where: {done: false}}`. Kodelet shows the first eight matches under the project, even offline. Use a 1–60 character title and a 1–80 character top-level field name for `label`. Missing or nonscalar labels fall back to the item ID. `where` uses `project_data_get` equality filters. Read a clicked ID with `await kodelet.linkedItem()`. The declaration follows panel versions, not data: HTML edits keep it, new templates replace it and restores recover it.

### Tool cards and composer buttons

See the [TypeScript](../sdk/typescript/README.md#web-ui-registrations) and [Go](../sdk/go/README.md#web-ui-registrations) examples. `extension.initialize` returns `toolCards` and `composerButtons`. Register at most one per tool or primary command owned by the extension. The runner ignores invalid declarations with diagnostics.

- **Buttons** submit or queue a command without touching the draft. Use the primary name without slash, arguments, aliases or reserved names (`rename`, `reload`). Titles take 1–40 characters. Optional icons: `check`, `play`, `sparkles`, `search`, `terminal` or `wand`. Buttons require live discovery.
- **Cards** are self-contained HTML up to 64 KiB. Each result saves its own `metadata.cardHtml` outside model output. Opening a saved result uses that snapshot, even offline. Ordinary output remains available.

The opaque card sandbox exposes `window.kodelet.result` (`tool`, `success` and optional `output`, `error`, `data`) and panel theme variables. Use `textContent` for untrusted values. Inline scripts, styles, data images and local fonts are allowed; project access, forms, popups and host actions are not. The host accepts only a bounded height. Don't include secrets.

### Extensions in the daemon

`InitializeResult.host` is `runner` (the default) or `daemon`. A runtime stops an extension that declares the other side. Daemon runtimes ([daemon.go](../pkg/extensions/daemon.go)) find installed extensions as a runner does, except a workspace's own, accept only tools and their cards, and send `extension.host: "daemon"` with reduced capabilities. These include `profiles.remote: true` only so that an extension with profiles can say it belongs to a runner; daemon extensions cannot register them. Their tool calls add `context.runnerId`, and may request `kodelet.conversations.query` with `{ sql, maxRows?, maxCellChars? }` under the call's `parentId`. See [control-plane tools](control-plane-tools-design.md#daemon-extensions).

### Live conversation forks

When initialization advertises `capabilities.conversations.fork: true`, an active tool handler may request `kodelet.conversation.fork` with optional params `{ "name": "Delegated task", "asChild": true }`. The request requires the originating `parentId` and returns `{ "conversationId": "..." }`. `asChild` defaults to false and requires `capabilities.conversations.hierarchy: true`.

SDK calls are `ctx.forkConversation({ name, asChild: true })` in TypeScript and `ctx.fork_conversation(name=name, as_child=True)` in Python. Omitting `name` preserves the source title.

Fork availability is invocation-scoped and requires a persistent live thread. Unavailable forks use `ConversationForkUnavailableError`; persistence failures remain ordinary host RPC errors.

### Conversation hierarchy

`metadata.parent_conversation_id` is the canonical parent link, independent of `conversation_fork`; summaries and detail responses expose `parentConversationId`. Child forks persist the invoking conversation as parent atomically. Ordinary forks strip inherited parent metadata. Resumes preserve the link; reassignment and self-parenting are rejected.

Fresh sessions use SDK `parentConversationId` / `parent_conversation_id`, carried by ACP `session/new` as `_meta.conversationHierarchy: { version: 1, parentConversationId: "..." }`, then by `POST /api/chat` as `parentConversationId`. The parent must exist. ACP advertises `_meta.conversationHierarchy: { version: 1 }` at initialization and rejects hierarchy metadata on `session/load`.

ACP checks the daemon's `/api/chat/settings` `conversationHierarchyVersion: 1` before accepting a child session. Runner registration returns `conversationHierarchy: true`; only negotiated runners advertise extension hierarchy support and forward fork `asChild`. Unsupported peers fail explicitly rather than silently creating an unlinked conversation.

### Runner-local browser connections

Installed extension tools can acquire the conversation's shared Chrome connection through `ctx.browser.acquire()` in the TypeScript SDK. Initialization advertises `capabilities.browser: { "version": 1 }` when the runner supports the protocol. This advertises support, not permission: the daemon must enable browser access and authorize the caller with terminal/admin access. The daemon supplies a trusted `run.open.browserEnabled` grant; absence means denied. Repository settings and extension tool-list patches cannot grant access. Inline SDK extensions do not advertise or receive this capability because their process may not share the runner's loopback network.

| Method | Parameters | Result |
|---|---|---|
| `kodelet.browser.acquire` | `{}` | `{ "leaseId": "...", "sessionId": "...", "cdpUrl": "ws://127.0.0.1:.../devtools/browser/...", "pageTargetId": "..." }` |
| `kodelet.browser.release` | `{ "leaseId": "..." }` | `{ "released": true }` |

Both requests require the originating active tool `parentId`. The runner derives conversation and canonical workspace from that invocation; acquire accepts no scope overrides. Release accepts only leases owned by that invocation and is idempotent. At most eight acquisitions are allowed per tool invocation, including released leases. The manager also bounds concurrent direct connection leases per browser.

```typescript
const connection = await ctx.browser.acquire();
let browser;
try {
  browser = await chromium.connectOverCDP(connection.cdpUrl, { noDefaults: true });
  // Match connection.pageTargetId using Target.getTargetInfo on each page's
  // CDP session. Do not assume contexts()[0].pages()[0] is the shared page.
  // The extension owns snapshots, locators, actions, waits, and any AI calls.
} finally {
  try {
    await browser?.close(); // Detach this connected Playwright client.
  } finally {
    await connection.release();
  }
}
```

The endpoint is browser-level CDP, not the Web UI's page-level relay. Browser traffic goes directly from the extension to runner-local Chrome; the control plane does not proxy automation commands. The lease prevents idle cleanup while the extension owns the connection. All leases are automatically released on tool completion, failure, cancellation, or extension disconnect. They cannot be retained with a background-task lease. Release does not stop Chrome or forcibly disconnect raw CDP clients; extensions must honor `ctx.signal`, disconnect their clients, and leave the shared page open for the human.

This API grants broad control of the conversation's isolated browser to trusted installed code, not a sandbox or per-action permission boundary. `pageTargetId` identifies the shared page but does not restrict CDP access to it. Extensions must not close the browser, interfere with the human's input, expose connection details in model-facing results, or claim that releasing a lease revokes a copied endpoint. Kodelet owns authorization, session discovery, and lifetime; the extension owns automation semantics, confirmation policy, and outcome reporting.

### Background extension work

`capabilities.runtime.backgroundTasks` tells an extension whether it may acquire a lifetime handle for work that continues after an individual tool request returns. Extensions must hide tools that require asynchronous continuation when this capability is unavailable.

Persistent local runtimes and runner-backed execution runtimes both advertise `backgroundTasks: true`; extensions do not need to know which lifetime mechanism the host uses. In a persistent local runtime, acquisition returns a no-op handle because the host-wide lifetime already covers asynchronous work. Runner execution is run-isolated by default: each conversation receives separate extension processes, and an ordinary run close ends those processes unless an explicit background lease retains them. A retained conversation may be idle while other conversations execute. Client attachment alone never retains an extension process.

Runner leases acquired during initialization or `session.start` are provisional: they reserve capacity but become background retention only after `run.open` successfully finishes environment discovery. A failed or canceled opening revokes its provisional leases and closes its resources. Extensions must tolerate this cleanup even after acquisition returned a handle; acquisition does not acknowledge a successful open. The runner allows at most 64 leases in total, including provisional leases, with descriptions limited to 1,024 bytes.

Reopening the same conversation with the same CWD, environment profile, and extension settings reattaches its retained runtime. `session.start` describes that runtime's initial session and is not replayed for each submission; per-run agent/tool events receive the current invocation context. A retained generation is not hot-reloaded, and attempts to change or disable its extension settings fail until its leases are released. After final release and run close, later submissions discover fresh processes, including executable replacements or removals. Releasing the final lease after no foreground run remains closes the retained resources immediately.

Losing the runner's connection to the daemon revokes its retained leases and closes the corresponding processes, including workers whose foreground run already completed. Reconnecting does not restore process or UI authority: a later execution starts fresh processes and may read existing extension-owned persistent storage. Detaching a UI client is different; it closes that client's interactive surfaces but does not cancel daemon-owned execution or its explicitly leased workers.

The TypeScript SDK exposes `await ctx.acquireBackgroundTask(description?)`; Python exposes `await ctx.acquire_background_task(description)`; Go exposes `tc.AcquireBackgroundTask(ctx, description)`. All return a lease whose `close()` method is idempotent and may be called after the originating handler has returned. Local hosts return a no-op lease. Runner hosts acquire through the active request and release through the persistent extension connection, so extensions should keep the lease until their worker and any final state/UI updates have completed.

| Method | Transport | Purpose |
|---|---|---|
| `kodelet.runtime.background.acquire` | Request with active `parentId` | Acquire a host lifetime handle from optional `{ "description": "..." }`; returns `{}` for an already-persistent host or `{ "leaseId": "..." }` when explicit retention is required. |
| `kodelet.runtime.background.release` | Persistent request | Release `{ "leaseId": "..." }`; returns `{ "released": true|false }`. |

This is a host resource-lifetime API, not a scheduler or domain-persistence API. Explicit run cancellation revokes its workers, and runner shutdown closes both active and retained resources. Closing or crashing an extension process releases that generation's leases. Shutdown allows at most five seconds for `session.end`, even when an extension disables ordinary event timeouts, then reaps its processes; it never restarts a crashed process just to dispatch `session.end`. Cleanup handlers are best-effort, not a durable commit hook.

Leases do not survive runner-process termination, and Kodelet does not own extension-specific task state. Persistent files beneath `extension.dataDir` outlive process release, reload, and executable removal; that extension-scoped directory is shared across concurrent conversation runtimes. Extensions must namespace conversation data, coordinate concurrent writers/workers themselves, and reconcile interrupted work on later initialization. A process lifetime handle does not provide persistence, locking, or exactly-once execution.

Command/capability discovery uses a disposable isolated runtime with `backgroundTasks: false` and no `session.start`/`session.end` events. Discovery closes its processes before returning and cannot retain background workers. Initializers must therefore respect the capability instead of starting unconditional persistent work. Request-scoped discovery restrictions such as disabling extensions or skills are applied before discovery and do not change the runner's default manifest cache.

### Steering child ACP sessions

Agent SDK sessions can queue additional guidance for the prompt currently running in that child session. Kodelet advertises the established ACP steering extension through top-level `InitializeResponse._meta.steering.supported` and handles `_session/steering` requests shaped as `{ "sessionId": "...", "prompt": [{ "type": "text", "text": "..." }], "_meta": { "steering": { "idleBehavior": "promptRequired" } } }`. TypeScript and Python expose this as `session.steer(message)`, and Go as `session.Steer(ctx, message)`; all require an active SDK run. The normal result is `{ "outcome": "injected" }`; if the turn ends during the request, Kodelet returns `{ "outcome": "promptRequired", "reason": "noRunningTurn" }` instead of silently starting a detached turn. Injection confirms admission to the conversation's steering queue, not model consumption; guidance not consumed before the current prompt ends remains available to a later run of the same conversation.

### Persistent widgets and interactive surfaces

The native Bubble Tea TUI advertises `capabilities.ui.transcript`, `capabilities.ui.widgets`, and `capabilities.ui.surfaces`. The browser Web UI advertises widgets only; one-shot CLI and ACP hosts advertise all three as unavailable. Runner-backed runtimes mirror the attached client's persistent UI capabilities, so a browser-backed runner proxies widgets but not transcript entries or interactive surfaces. Extension authors must treat every persistent UI capability as optional. The TypeScript, Python, and Go SDKs make transcript and widget helpers no-ops when unavailable and reject surface creation when surfaces are unavailable.

Daemon-backed native surfaces and transcript appends go only to the capable submitting client, with acknowledgements bounded to five seconds. Surface input and resize acknowledgements use an opaque route bound to the client owner, runner connection generation, extension process generation, conversation, and surface opening. Output frames remain visible across individual tool/command returns, but surfaces close on disconnect, cancellation, or execution completion. A retained worker must explicitly reopen its surface during a later execution; UI never acquires a worker lease or restores a surface transparently. Late acknowledgements, input, resize, and output from revoked owner epochs cannot recreate interactive UI. Each execution allows at most 32 open surfaces and 64 pending native requests; individual native requests are limited to 512 KiB.

Each new run refreshes retained processes via `kodelet.ui.capabilities` (`widgets`, `surfaces`, `transcript`), using its submitting client's capabilities. SDK overrides are RPC-client-local and leave initialization snapshots unchanged. UI cannot move between clients mid-run. Host cleanup sends `extension.ui.surface.closed` with `scopeId`, `id`, and the original `openSequence`, so delayed closure cannot dispose a replacement. These notifications neither restart extensions nor restore UI.

Use `surface.onClose(handler)` to stop recording, timers, or input waits after successful explicit close or host cleanup. It returns an unsubscribe function; callbacks run once, immediately if already closed. Failed closes remain retryable. Surface closure does not cancel the daemon execution.

The Web UI control plane keeps the latest widget frame in memory per conversation and streams `ui-widget` updates over the durable conversation stream, including after the parent turn emits `done`. A newly attached browser receives a `ui-widgets` snapshot before subsequent live updates. Runner-backed widgets may continue publishing while a background lease exists: after the parent run closes, the runner supplies the explicit conversation scope and validates it against runner affinity; if the conversation starts another run, later frames route through that attached run. Deleting the conversation removes its widgets; restarting the control plane also clears these presentation snapshots, so extensions that need recovery must rebuild them from extension-owned state during a later lifecycle event.

Every UI object is scoped to one extension process generation, an opaque `scopeId`, and an extension-chosen ID. Kodelet supplies the originating conversation as `context.uiScopeId`, and SDK helpers automatically copy it into every persistent UI message, including an explicit empty string for a host-global widget or surface; transcript appends require a conversation scope in the native TUI. The same extension may therefore reuse an object ID independently in multiple conversations. When a process fails or restarts, the host removes every widget and surface owned by the failed generation, restores focus to the next visible capturing surface, and rejects queued events from the old generation. Switching conversations hides scoped widgets, notifications, and surfaces from other conversations and prevents hidden surfaces from receiving keyboard or mouse input.

Persistent UI requests include the active host request as `parentId` when the operation starts inside a live tool, command, or event handler, and use the persistent parentless connection after that handler returns. An explicit `scopeId` is authoritative and remains on later frame, close, input, and resize messages. For compatibility with older SDKs that omitted `scopeId`, the host may recover scope from one unambiguous active request or one uniquely matching existing object, but it never chooses between concurrent candidates. SDK transports choose one route when an operation starts and never retry the same request on the parentless connection after cancellation or request completion, preventing duplicate UI mutations.

Extension-to-host methods:

| Method | Transport | Purpose |
|---|---|---|
| `kodelet.ui.transcript.append` | Request | Append a persistent informational entry that is neither a user nor assistant message. |
| `kodelet.ui.widget.set` | Request | Create or replace a passive widget and its placement. |
| `kodelet.ui.widget.frame` | Request or notification | Replace an existing widget frame. Notifications are intended for coalescible presentation updates. |
| `kodelet.ui.widget.remove` | Request | Remove a widget. |
| `kodelet.ui.surface.open` | Request | Create or replace an interactive overlay and its layout options. |
| `kodelet.ui.surface.frame` | Request or notification | Replace an existing surface frame. High-frequency renderers should use notifications. |
| `kodelet.ui.surface.close` | Request | Close a surface and release its place in the focus stack. |

Host-to-extension methods are parentless notifications:

| Method | Purpose |
|---|---|
| `extension.ui.surface.input` | Deliver `key`, `mouse`, `focus`, or `blur` input. Mouse coordinates are relative to the surface origin. |
| `extension.ui.surface.resize` | Report the surface's allocated terminal-cell width and height. |

A presentation frame is `{ "sequence": 1, "lines": [...] }`. Each line is either a plain string or `{ "spans": [{ "text": "...", "style": { ... } }] }`; supported style fields are `foreground`, `background`, `bold`, `dim`, `italic`, `underline`, `strikethrough`, and `reverse`. The TUI strips embedded ANSI/control sequences from extension text and accepts `#RRGGBB` colors; the Web UI renders safe named ANSI colors and hex colors. Multi-line widgets above or below the composer start folded in both UIs, with the first line as a clickable summary. Frame updates preserve the fold state. The TUI also supports `Ctrl+O` and mouse-wheel scrolling within ten visible rows per placement; the Web UI bounds scrolling to expanded content.

Widget and surface presentation sequences are positive and monotonically increasing for the lifetime of a scoped object ID in one process generation. For each surface, the SDK permits at most one transport write in flight and one replaceable latest pending frame. The host reads presentation notifications synchronously, rejects stale frames, and keeps only the newest pending frame per scoped object before the next Bubble Tea update, so a high-frequency renderer cannot build an unbounded presentation queue in either runtime. Input, focus, and resize notifications share a separate monotonically increasing per-surface event sequence; SDK handles discard stale host notifications. A surface ID remains owned until `close` is acknowledged; a failed close keeps the handle active so the extension can retry safely.

Surface width, height, maximum width, and maximum height accept either positive cell counts or percentage strings such as `"75%"`. Supported anchors are `topLeft`, `top`, `topRight`, `left`, `center`, `right`, `bottomLeft`, `bottom`, and `bottomRight`; offsets and per-edge margins are clamped to the terminal. Capturing surfaces form a last-opened focus stack. A `nonCapturing` surface remains visible and can receive hit-tested mouse events without taking keyboard focus.

## Event model

Use dot-separated event names.

| Event | When | Can block? | Can mutate? |
|---|---|---:|---:|
| `session.start` | Extension runtime starts | No | No |
| `resources.discover` | Before commands/tools/resources are finalized | No | Yes, resource registrations |
| `user.message` | User prompt received | Yes | Yes, message |
| `agent.init` | After normal system prompt is built, before first model request | No | Yes, system prompt / allowed tools |
| `agent.start` | Agent loop starts | No | No |
| `turn.start` | Before each model call | No | Maybe later |
| `tool.call` | Before a tool runs | Yes | Yes, tool input |
| `tool.update` | While a streaming tool runs, before delivery to clients | No | Yes, accumulated result snapshot |
| `tool.result` | After tool runs, before render/model ingestion | No | Yes, tool result |
| `turn.end` | After each completed iteration and its tool results, even without text | No | Yes, follow-up messages |
| `agent.end` | Agent loop completes and may continue | No | Yes, follow-up messages |
| `agent.finished` | Started run reaches a handled terminal exit | No | No |
| `session.end` | Kodelet shuts down extension runtime | No | No |

`turn.end` and `agent.end` accept structured `followUps` or legacy `followUpMessages`. Stable keys identify logical streams, not individual messages; repeated unkeyed follow-ups can continue indefinitely with `maxTurns: 0`. Checkpoint save failures intentionally stop before continuation. See [Extension events](MANUAL.md#extension-events) for visibility, revision deduplication, and validation.

`agent.finished` reports the final outcome once per started run after all continuations, before environment release. Handler results and errors do not affect the run. Resource reload does not emit it; abrupt process termination may prevent delivery.

The `agent.finished` payload contains `status` (`succeeded`, `failed`, or `canceled`), optional `reason` (`completed`, `error`, `canceled`, `deadline_exceeded`, or `turn_limit`), and optional `error` text. Turn limits count as success; deadline expiry counts as cancellation.

The process providing an extension tool is not called back for that tool's own `tool.update` event. Providers should sanitize or shape snapshots before calling `ctx.update`; excluding the producer avoids re-entering a serial extension process while its reverse-RPC update is awaiting acknowledgement. Other subscribed extensions still receive the update in priority order.

Breaking-change replacement mapping from the removed hook system:

| Removed hook | Extension event |
|---|---|
| `before_tool_call` | `tool.call` |
| `after_tool_call` | `tool.result` |
| `user_message_send` | `user.message` |
| `agent_stop` | `agent.end` |
| `turn_end` | `turn.end` |

Extensions that subscribe to `tool.result` for sanitization or policy enforcement should also subscribe to `tool.update` and apply the same policy to transient snapshots. For backward safety, Kodelet suppresses tool-output streaming when an extension has a `tool.result` subscription without a matching `tool.update` subscription. Once enabled, transient delivery fails closed: if any subscribed `tool.update` handler errors or returns invalid output, that snapshot is dropped.

### Event envelope

Every event gets a consistent envelope:

```typescript
interface ExtensionContext {
  sessionId: string;
  conversationId: string;
  cwd: string;
  provider: string;
  model: string;
  profile?: string;
  recipeName?: string;
  invokedBy: "main";
  turnNumber?: number;
}

interface EventEnvelope<Name extends EventName, Payload> {
  id: string;
  event: Name;
  context: ExtensionContext;
  payload: Payload;
}
```

Example `tool.call` payload:

```typescript
interface ToolCallEvent {
  tool: {
    name: string;
    callId: string;
    input: unknown;
  };
}
```

Handler result:

```typescript
type ToolCallResult =
  | void
  | {
      input?: unknown;
      block?: {
        reason: string;
      };
    };
```

The `agent.init` payload includes `systemPrompt` and `allowedTools`, an array containing the current tool allowlist after any earlier init handlers have patched it. An empty array means no tools are allowed. Older hosts may omit `allowedTools`.

Example `agent.init` result:

```typescript
interface AgentInitResult {
  systemPrompt?: {
    prepend?: string;
    append?: string;
    replace?: string;
  };
  tools?: {
    disable?: string[];
    enable?: string[];
  };
}
```

## Event dispatch semantics

For mutating/blocking events, run handlers sequentially in deterministic order:

1. Higher-priority handlers first.
2. Then discovery precedence.
3. Then registration order inside the extension.

For `tool.call`:

```text
original input
  │
  ▼
extension A handler
  │ maybe mutates input
  ▼
extension B handler
  │ maybe blocks
  ▼
tool executes with final input
```

For blocking events, use deny-fast semantics:

- The first block stops execution.
- Later handlers do not run.
- Kodelet returns a blocked tool result or blocked user message.

For observational events, Kodelet may eventually run handlers concurrently, but the initial implementation should use sequential execution for simpler state semantics.

## Extension commands and dynamic recipes

Extensions may register prompt-level commands that run before agent execution. A command can either handle the request directly or behave like a dynamic recipe by returning an agent prompt for Kodelet to run.

This makes `registerCommand` the extension-native replacement for executable/dynamic recipe behavior. Static Markdown recipes can continue to exist as the lightweight file-based template format, but extensions should not need a separate `registerRecipe` API unless a future use case requires it. Recipe-like commands should be discoverable and invokable wherever recipes are surfaced.

Direct-response command example:

```typescript
const OpenInput = z.object({
  path: z.string().optional(),
});

ext.registerCommand({
  name: "open",
  aliases: ["/open"],
  description: "Open the current project or a project-relative path in the configured editor",
  inputSchema: OpenInput,
  async execute(input, ctx) {
    const target = ctx.path.resolveWorkspacePath(input.path ?? ".");

    if (!(await ctx.fs.exists(target))) {
      return {
        action: "respond",
        response: `Cannot open ${ctx.path.relativeToWorkspace(target)} because it does not exist.`,
      };
    }

    const editor = ctx.env.get("EDITOR") ?? "code";
    await ctx.process.spawn(editor, [target], { detach: true });
    ctx.log.info(`Opened ${target} with ${editor}`);

    return {
      action: "respond",
      response: `Opened ${ctx.path.relativeToWorkspace(target)} in ${editor}.`,
    };
  },
});
```

Recipe-like command example:

```typescript
const ReviewInput = z.object({
  target: z.string().default("HEAD"),
  focus: z.string().optional(),
});

ext.registerCommand({
  name: "review",
  aliases: ["/review"],
  description: "Run an extension-provided code review recipe",
  inputSchema: ReviewInput,
  kind: "recipe",
  timeoutInSec: 1800,
  async execute(input, ctx) {
    return {
      action: "runAgent",
      recipeName: "review",
      prompt: [
        `Review ${input.target}.`,
        input.focus ? `Focus on: ${input.focus}.` : "Focus on correctness, simplicity, and tests.",
      ].join("\n"),
    };
  },
});
```

Flow:

```text
╭─────────────╮
│ User prompt │
╰──────┬──────╯
       ▼
╭─────────────────────╮
│ Extension commands  │
│ checked first       │
╰──────┬──────────────╯
       │ action: respond
       ▼
╭─────────────────────╮
│ Return response     │
│ without LLM         │
╰─────────────────────╯

If action: pass:
       │
       ▼
╭─────────────────────╮
│ user.message event  │
╰─────────────────────╯
```

Command result options:

```typescript
type CommandResult =
  | { action: "pass" }
  | { action: "respond"; response: string }
  | {
      action: "runAgent";
      prompt: string;
      recipeName?: string;
      display?: string;
    };
```

Result semantics:

- `action` is a discriminant that tells Kodelet what to do next.
- `{ action: "pass" }`: command did not match, failed validation, or intentionally declined to handle the prompt. Kodelet continues command routing and, if no command acts on it, continues normal prompt processing.
- `{ action: "respond", response }`: command consumed the prompt and handled it directly. `response` is displayed to the user in the terminal/web UI and is **not** appended to the conversation or fed into the LLM.
- `{ action: "runAgent", prompt, display? }`: command consumed the original prompt by producing a replacement agent prompt. Kodelet starts the normal agent flow using `prompt`; when `display` is provided, that text replaces the original slash command as the visible and persisted user message without changing the model input.

This distinction is important: direct command responses are UI output, while recipe-like command prompts are LLM input.

Command registration metadata:

```typescript
interface CommandRegistration<Input = unknown> {
  name: string;
  aliases?: string[];
  description: string;
  inputSchema?: ZodSchema<Input>;
  kind?: "command" | "recipe";
  execute(input: Input, ctx: CommandContext): Promise<CommandResult>;
}
```

Suggested `CommandContext` surface:

```typescript
interface CommandContext {
  sessionId: string;
  conversationId?: string;
  cwd: string;
  provider?: string;
  model?: string;
  profile?: string;
  recipeName?: string;

  // Original user text and parsed command details.
  input: {
    raw: string;
    commandName: string;
    args: string[];
    flags: Record<string, string | boolean | string[]>;
  };

  // Extension-specific persistent data directory.
  storage: {
    dataDir: string;
    readText(path: string): Promise<string | undefined>;
    writeText(path: string, content: string): Promise<void>;
    readJson<T = unknown>(path: string): Promise<T | undefined>;
    writeJson(path: string, value: unknown): Promise<void>;
  };

  // Workspace-safe helpers. Paths should be resolved/canonicalized by the SDK.
  path: {
    resolveWorkspacePath(path: string): string;
    relativeToWorkspace(path: string): string;
  };

  fs: {
    exists(path: string): Promise<boolean>;
    readText(path: string): Promise<string>;
    writeText(path: string, content: string): Promise<void>;
    list(path: string): Promise<Array<{ name: string; path: string; type: "file" | "dir" | "other" }>>;
  };

  process: {
    exec(command: string, args?: string[], opts?: { cwd?: string; timeoutMs?: number }): Promise<{
      stdout: string;
      stderr: string;
      exitCode: number;
    }>;
    spawn(command: string, args?: string[], opts?: { cwd?: string; detach?: boolean }): Promise<void>;
  };

  env: {
    get(name: string): string | undefined;
  };

  log: {
    debug(message: string, fields?: Record<string, unknown>): void;
    info(message: string, fields?: Record<string, unknown>): void;
    warn(message: string, fields?: Record<string, unknown>): void;
    error(message: string, fields?: Record<string, unknown>): void;
  };
}
```

The context should intentionally be narrower than arbitrary Node.js globals. Extension code still runs as a normal subprocess and can use its language runtime directly, but SDK-provided helpers give Kodelet a consistent place for path normalization, logging, timeout handling, future permissions, and tests.

When `kind: "recipe"` is set, Kodelet should:

- include the command in recipe discovery/listing surfaces;
- allow invocation through recipe-style UX, for example `kodelet run -r review` if the CLI keeps that interface;
- still allow direct command invocation, for example `/review target=main`;
- set `recipeName` in lifecycle context to the command/recipe name while the generated prompt runs.

This unifies recipes and commands without forcing all recipes to become extensions: Markdown recipes remain simple static templates, while extension commands cover dynamic recipes that need code, external APIs, state, or richer argument parsing.

## Extension shortcuts

Extensions may register direct native-TUI keyboard handlers independently from prompt commands:

```typescript
ext.registerShortcut("ctrl+alt+r", {
  description: "Refresh project context",
  async handler(ctx) {
    await ctx.ui.notify({ title: "Project context", message: `Refreshed ${ctx.cwd}` });
  },
});
```

The TypeScript contract is intentionally similar to Pi's shortcut API:

```typescript
interface ExtensionAPI {
  registerShortcut(
    shortcut: string,
    options: {
      description?: string;
      handler(ctx: ShortcutContext): Promise<ShortcutResult | void> | ShortcutResult | void;
    },
  ): void;
}

type ShortcutResult = { action: "submit"; message: string };
```

Shortcut registrations are returned from `extension.initialize` as `{ key, description? }` records and invoked through `extension.shortcut.execute`. With `capabilities.shortcuts.submit`, a handler may return `{ action: "submit", message }`; the SDK rejects this result when unsupported.

Shortcut names are normalized to lowercase with canonical modifier order. The initial ASCII-only grammar intentionally accepts only `ctrl+<ASCII letter>`, `alt+<ASCII letter-or-digit>`, `ctrl+alt+<ASCII letter>`, and unmodified `f1` through `f12`; `control` aliases `ctrl` and `option` aliases `alt`. `ctrl+i` and `ctrl+m`, including Ctrl+Alt variants, are rejected because the terminal input layer reports them as Tab and Enter. Shift, Command/Meta/Super, modified function keys, punctuation, spaces, non-ASCII characters, and navigation-key combinations are also rejected. The SDK fails unsupported registrations immediately, while the Go host skips invalid direct-protocol registrations with a diagnostic so only validated shortcuts are advertised. Duplicate shortcuts within one SDK extension fail registration. Across extensions, later discovery wins with a warning. The native TUI skips hard-reserved host keys, allows selected composer bindings to be overridden with a warning, and routes dialogs, pickers, history search, slash completion, and focused extension surfaces before registered shortcuts.

Shortcuts are native-TUI-only and execute on the selected runner. Discovery checks workspace policy and registrations, excluding capability-dependent tool catalogs; execution still uses the full pinned manifest. Upgrade daemon and standalone runners together when changing discovery digest semantics.

## Lifecycle overview

```mermaid
flowchart TD
    Start([kodelet starts])
    Discover[Discover extension executables]
    Initialize[Start subprocesses and initialize JSON-RPC]
    SessionStart[session.start]
    ResourcesDiscover[resources.discover]
    Prompt[User prompt]
    Commands{Extension command routing}
    DirectResponse[Display response without LLM]
    UserMessage[user.message\ncan block / mutate]
    AgentInit[agent.init\ncan patch system prompt / tool list]
    AgentStart[agent.start]
    TurnStart[turn.start]
    LLM[LLM call]
    ToolCalls{Tool calls?}
    ToolCall[tool.call\ncan block / mutate input]
    RunTool[Run tool]
    ToolUpdate[tool.update\ncan mutate snapshot]
    ToolResult[tool.result\ncan mutate result]
    MoreTurns{More tool turns?}
    TurnEnd[turn.end]
    AgentEnd[agent.end\ncan request follow-up prompts]

    Start --> Discover --> Initialize --> SessionStart --> ResourcesDiscover --> Prompt
    Prompt --> Commands
    Commands -- action: respond --> DirectResponse --> Prompt
    Commands -- action: pass --> UserMessage
    Commands -- action: runAgent / generated prompt --> UserMessage
    UserMessage --> AgentInit --> AgentStart --> TurnStart --> LLM --> ToolCalls
    ToolCalls -- yes, each tool --> ToolCall --> RunTool
    RunTool -- streaming snapshots --> ToolUpdate --> RunTool
    RunTool -- complete --> ToolResult --> MoreTurns
    MoreTurns -- yes --> TurnStart
    MoreTurns -- no --> TurnEnd
    ToolCalls -- no --> TurnEnd
    TurnEnd --> AgentEnd
    AgentEnd -- follow-up or next user prompt --> Prompt
```

## Security model

Long-running repo-local executables are sensitive. Recommended defaults:

1. Installed or downloaded extensions are considered trusted. There is no separate `trusted_extensions` database.
2. Users control extension loading through `extensions.enabled`, `extensions.allow`, and `extensions.deny` in global or repo-local config.
3. Extension processes inherit the Kodelet process environment. Users should install only trusted extensions and use normal process environment controls for secrets.
4. Local repositories can opt into or out of extensions using `./kodelet-config.yaml`.

## Failure and timeout policy

Per extension process:

- Startup failure: disable extension for the current Kodelet process and warn.
- Event timeout: cancel request, log a warning, and continue with the unmodified event payload/result.
- Tool timeout: return a tool error.
- Process crash:
  - mark in-flight tool calls as failed;
  - continue unmodified for in-flight events;
  - restart lazily on the next request with backoff.
- Repeated crashes: disable extension for the current Kodelet process.

## Migration plan

This change is intentionally breaking. Remove the existing hook and executable custom-tool systems as part of the extension implementation rather than maintaining compatibility adapters.

### Phase 1: Remove legacy primitives

Remove or disable:

- `pkg/hooks` and all direct hook trigger/executor wiring;
- `hooks/` plugin installation/listing support;
- executable custom tool discovery and invocation;
- `tools/` plugin installation/listing support for executable custom tools;
- `custom_tools` config support;
- `--no-hooks` and custom-tool-specific CLI commands/docs.

Replace user-facing documentation with extension documentation.

### Phase 2: Runtime skeleton

Add `pkg/extensions` with:

- config loading;
- extension discovery;
- process supervision;
- JSON-RPC client;
- registry for tools, commands, shortcuts, and subscriptions;
- unit tests with fake extension processes.

No agent integration is required in this phase.

### Phase 3: TypeScript SDK

Add a `kodelet` TypeScript SDK for authoring extensions.

Required SDK surface:

- `ExtensionAPI` type;
- `defineExtension(fn)` helper, if useful for better inference;
- `z` re-export from Zod for all-in-one imports;
- `registerTool(...)` with Zod-inferred input types;
- `registerCommand(...)` with Zod-inferred input types;
- `registerShortcut(...)` with a direct async handler;
- `on(event, handler)` with typed event payloads and typed handler results;
- `CommandContext`, `ShortcutContext`, `ToolContext`, and `EventContext` types;
- JSON-RPC stdio runner used by generated extension executables;
- Zod-to-JSON-Schema conversion for tool and command registrations;
- validation of command/tool inputs before invoking extension handlers;
- small test harness for extension authors to invoke tools, commands, shortcuts, and event handlers in-process.

Example SDK entry point:

```typescript
import { runExtension } from "kodelet/runtime";
import extension from "./dist/index.js";

runExtension(extension);
```

Generated executable wrapper:

```bash
#!/usr/bin/env bash
exec node ./dist/extension-runner.js
```

The SDK is part of the core implementation, not follow-up polish. Without it, the extension protocol is technically usable but the desired DSL experience is not delivered.

### Phase 4: Extension tools

Implement `ExtensionTool` as `tooltypes.Tool`.

Wire extension tools into state construction alongside existing built-in tools.

Add structured metadata and renderer fallback for `extension_tool`.

### Phase 5: Event dispatcher

Replace direct hook trigger calls around tool execution with extension event dispatch.

Current conceptual flow:

```go
blocked, reason, effectiveInput := trigger.TriggerBeforeToolCall(...)
result := tools.RunTool(...)
modified := trigger.TriggerAfterToolCall(...)
```

Target conceptual flow:

```go
callDecision := extensions.DispatchToolCall(...)
result := tools.RunTool(...)
result = extensions.DispatchToolResult(...)
```

Then wire:

- `user.message` where providers currently validate user messages;
- `turn.end` where turn completion currently triggers hooks;
- `agent.end` where follow-up messages are currently handled;
- `agent.init` around system prompt construction / first model request.

### Phase 6: Plugin installer support

Add plugin support for extension directories:

```text
plugins/
  org@repo/
    skills/
    recipes/
    extensions/
      weather/
        dist/index.js
        kodelet-extension-weather
```

Update plugin list/details output to show extensions.

## Recommended implementation defaults

1. One long-lived process per extension per Kodelet runtime.
   - CLI: lifetime of `kodelet run`.
   - `kodelet serve` / ACP: lifetime of server process or workspace runtime.
2. Serialize requests per extension by default.
   - Extensions can opt into concurrency later.
   - This protects simple stateful extensions from races.
3. Static registration during `initialize`; dynamic registration can happen later via `resources.discover`.
4. Raw tool names for new extension tools.
   - Example: `get_weather`.
   - Built-in tool names remain reserved.
5. Installed/downloaded extensions are trusted; loading is controlled by config allow/deny rules.
6. Do not keep legacy hook/custom-tool adapters. Remove the old systems and make extensions the only external extensibility primitive.

## Minimal useful milestone

The first implementation should aim for:

- `extensions` config.
- Discovery of:
  - `.kodelet/extensions/kodelet-extension-xxx`
  - `.kodelet/extensions/*/kodelet-extension-xxx`
  - equivalent global/plugin-root paths.
- Starting extension subprocesses.
- JSON-RPC initialization.
- TypeScript SDK with `ExtensionAPI`, `registerTool`, `registerCommand`, `registerShortcut`, event handlers, Zod re-export, Zod-to-JSON-Schema conversion, and stdio runner.
- Extension tool registration.
- Extension tool execution.
- `tool.call`, `tool.update`, and `tool.result` event dispatch.
- `--no-extensions`.
- Removal of the old hooks and executable custom-tool systems.

This milestone delivers the main product value quickly: stateful extension processes, DSL registration, custom tools replaced by extension tools, and structured tool lifecycle event handling.
