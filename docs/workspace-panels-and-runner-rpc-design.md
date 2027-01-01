# Workspace panels and runner RPC

## Status

Implemented, January 1, 2027. For a runnable example, see [Files](web-plugins/files/README.md). For the authoring contract, start with the [web plugin guide](web-plugins/README.md#add-a-workspace-panel).

## Decision

**Web plugins draw the UI, runner extensions do the work, and the daemon authorizes and routes each call.** Add two independent features: a web plugin can contribute a view to the workspace rail, and an approved web plugin can call named methods on an installed runner extension. A panel need not call a runner, and an existing chat control can use RPC without adding a panel.

The first consumer is **Files**. Open it beside a chat, expand a directory on the selected runner, preview a file and insert its path into the draft. This must work before the first message, during a turn and while the agent is idle. Browsing starts no model turn, invokes no agent tool and writes nothing to the transcript or project data.

```text
Browser                 Daemon                     Selected runner
Files (React)           active installation        workspace RPC host
  runner.call(...) ───► user + workspace checks ──► installed extension process
         ▲              generation-fenced RPC       files.list / files.read
         └────────────── bounded JSON result ◄───────────┘
```

Core knows how to place a component, resolve a workspace and deliver a JSON request. It knows nothing about directory entries, previews or the meaning of a method name.

## Why these boundaries?

The workspace lives on the runner, which may be on a different machine from the daemon. Reusing Kodelet's [runner connection](runner-design.md) and [extension subprocess protocol](extension-design.md) lets the handler run beside the workspace without giving the daemon direct access to the runner's filesystem.

| Alternative | Why not for Files? |
| --- | --- |
| [Project panel](projects-and-panels-design.md), including one from an extension template | The project saves a copy that works offline. Its sandbox can access project items, not the signed-in user's runner. Copying files into items would persist and share them. |
| Built-in Files view and filesystem endpoints | Every new kind of workspace browser would need another core feature. |
| Web plugin service | It runs on the daemon or an external server, not necessarily on the selected runner. Keep it for server-side data and logic. |
| Invoke an existing tool or slash command | Couples browsing to agent policy, hooks, history and run lifetime. A tool registration must never imply a browser-callable endpoint. |

Keep the project panel bridge, tool cards and agent SDK sessions separate. A plugin service can orchestrate runner calls only within a [workspace-bound request](#6-calling-the-runner-from-a-plugin-service). No runner-supplied JavaScript, generic shell endpoint, streaming, subscriptions or cross-runner calls.

## 1. Contributing a workspace panel

Extend the [web plugin API](../pkg/webui/frontend/src/plugins/api.ts) with an additive registration, not another replacement slot. The host still owns the rail, resizing, mobile overlay, focus and accessible buttons.

```tsx
export default function activate(api) {
  if (!api.registerWorkspacePanel || !api.useWorkspace) return;
  const { React } = api;

  function FilesPanel({ visible, insertText }) {
    const workspace = api.useWorkspace();
    if (!workspace?.runner) return null;
    return <Navigator workspace={workspace} visible={visible} onInsert={insertText} />;
  }

  api.registerWorkspacePanel({
    id: 'files',
    title: 'Files',
    icon: 'folder',
    component: FilesPanel,
    requiresRunner: true,
    keepMounted: true,
  });
}
```

- Register during activation. Validate an ID using the web plugin name rules, a short title, a host icon name and a React component. The host assigns `plugin:<installation-name>:<id>`, distinct from built-ins and `panel:<id>`. A duplicate or invalid registration rolls back that plugin's whole activation, as in the [loader](../pkg/webui/frontend/src/plugins/loader.ts).
- Show contributions after Terminal, Changes and Browser, before project panels, in plugin name and registration order. A render failure stays inside that view. Safe mode loads none. A missing view must not leave the [workspace rail](../pkg/webui/frontend/src/components/chat/ChatWorkspacePanel.tsx) stuck on an invalid selection.
- Mount on first open. Normally unmount on hide. With `keepMounted`, keep the view hidden and inert with `visible: false` while switching views or closing the rail. Pause work while hidden. This preserves scroll and expansion, not a runner process. Unmount on target change, sign-out or plugin removal.
- `insertText(text)` inserts literal text at the current composer's selection on user action. It neither replaces the rest of the draft nor submits it. Reject stale callbacks. File references are a plugin convention, not a new attachment type.

### A workspace is a snapshot

`api.useWorkspace()` is a React hook available in panels and existing slots. It returns `null` without a resolved target, otherwise a read-only snapshot with an opaque `key`, `runnerId`, display `cwd`, `conversationId` (null for a draft) and an optional bound `runner` client. Use a hook rather than a mutable global “current runner”: an old click must never be redirected to the chat just selected.

```ts
const result = await workspace.runner.call('files.list', { path: 'src' }, { signal });
const page = Listing.parse(result); // The plugin validates data before rendering it.
```

`call(method, input, { signal }?)` returns `Promise<unknown>`. A plugin can wrap it in its own typed client. It takes no extension ID, identity, CWD or target override. The browser host supplies the installation and target from the snapshot. A client held after its snapshot expires rejects new calls.

Build the key from the [chat workspace selection](../pkg/webui/frontend/src/features/chat/useChatWorkspace.ts), including the draft or saved conversation ID, runner ID and connection generation, directory and profile selection. Invalidate on draft promotion, identity or permission changes, and plugin revision changes too. Abort outstanding calls, discard late replies and remount before displaying another target. Two chats in the same directory still have different keys.

`requiresRunner` defaults to false. When true, require an RPC binding and show the view only for an authorized user and a connected runner advertising the transport. These are availability hints, not authorization. Do not start extensions to build the rail. If an eligible runner lacks the companion, the first call gives an actionable error in the panel. A disconnect clears runner data and offers reconnection, never a fallback to the daemon's filesystem.

## 2. Binding a web plugin to an extension

The web plugin declares the methods it needs, and the runner extension explicitly registers the methods it offers. **No additional runner configuration is required.** A call must pass three checks:

1. **Daemon:** An administrator approved the web plugin and its declared methods. The installation is still enabled and its digest matches.
2. **Runner:** The named extension is globally installed, allowed by existing extension policy and registered the requested method and version through `registerRPC`.
3. **User:** The caller has the `terminal` or `admin` role, even for reads.

**Web plugin manifest** (`web-plugins/files/plugin.json` in the example repository `acme/kodelet-files`):

```json
{
  "name": "files",
  "apiVersion": 1,
  "build": { "index": "index.tsx" },
  "runnerRpc": {
    "extension": "acme@kodelet-files/files",
    "version": 1,
    "methods": ["files.list", "files.read"]
  }
}
```

The binding is optional and names one extension in v1. Match the exact method name and positive integer contract version, not a package release. Method names follow [plugin service RPC](../pkg/controlplane/web_plugin_rpc.go) syntax; no wildcards, duplicates or reserved `rpc.` names. If the extension later adds `files.write`, this installation still cannot call it. Conversely, listing `files.read` in the manifest cannot expose a tool of that name.

Include the binding in the [installation digest](../pkg/webplugins/plugin.go), even without a service. Preserve existing digests when absent. Display the extension, version and methods at install time. Require explicit approval, an administrator bearer credential and authenticated web access (token or OIDC). A plugin that also has a service must satisfy the separate service requirements. The public plugin descriptor needs only a `runnerRpc` availability flag.

Resolve the exact [global plugin extension](../pkg/extensions/discovery.go) under the runner user's installed plugin root. Verify the canonical package and executable stay inside that installation. Never fall back to a workspace-local extension, `PATH`, a daemon extension or an SDK callback. A same-named executable in the repository must not shadow the installed one.

Apply the existing `extensions.enabled`, `extensions.allow` and `extensions.deny` rules before starting the process. Workspace policy can narrow access, but cannot redirect the executable or supply its configuration. To stop serving an extension on a runner, deny or uninstall it there.

### What the binding protects

Web plugins run unsandboxed in the same origin. An authorized user or another script on that page can make the same HTTP request without the panel. The name and digest identify an approved route, not the JavaScript that sent it. Design every method as a user-facing endpoint. Hiding a button, safe mode and client-side validation are not access controls.

The role check matters because a runner can access sensitive files and a draft can select another directory. Neither project membership nor an agent's tool permissions authorize these human operations.

## 3. Registering an RPC handler

Add `ext.registerRPC` in the TypeScript SDK and `RegisterRPC` in the Go SDK. These are separate from tools, commands and event handlers. For example, with plugin-owned input and output schemas:

```ts
ext.registerRPC({
  name: 'files.list',
  version: 1,
  inputSchema: ListRequest,
  outputSchema: Listing,
  async execute(input, ctx) {
    return listDirectory(ctx.cwd, input, ctx.signal);
  },
});
```

The dedicated runner host sends `capabilities.workspaceRpc: { version: 1 }` in `extension.initialize`. Only then does the SDK return `rpcMethods` entries with name, contract version, input and output JSON Schemas. Reject duplicate registrations, malformed schemas and a non-runner host. The transport version and the plugin's contract version evolve independently.

The runner dispatches `extension.rpc.execute` over existing framed stdio with `{ name, version, input, context }`. Validate input before invoking the handler and output before returning it. Keep the schemas on the runner; the browser does not download or execute a generated client. Return one JSON value, not a tool result. The SDK exposes cancellation and a narrow context: canonical CWD, runner ID, optional saved conversation ID, user ID, roles, plugin name and trusted extension config. No UI prompts, browser leases, background work, reverse host calls or agent lifecycle.

Ordinary extension initialization may still occur for agent discovery. Without the capability, omit RPC registrations and do not start RPC-specific work. Never add these methods to run manifests, prompts, code-mode catalogs or tool hooks. Conversely, the RPC host ignores non-RPC registrations.

## 4. One folder click, end to end

The browser SDK sends a same-origin JSON POST to a new route, separate from the existing service endpoint:

```http
POST /api/web-plugins/files/{digest}/runner-rpc
Content-Type: application/json

{
  "target": { "kind": "saved", "conversationId": "c1", "runnerId": "r1", "generation": 7 },
  "method": "files.list",
  "input": { "path": "src" }
}
```

1. **Daemon:** Apply the normal authentication, role, origin and CSRF checks. Validate a bounded, strict envelope. Resolve the enabled installation by name and digest, check the declared method and derive extension ID, version and principal on the server. Reject caller-supplied authority fields.
2. **Workspace:** Reuse [workspace target resolution](../pkg/controlplane/workspace_runner.go). For a saved chat, require its stored affinity, CWD and profiles; the supplied runner ID and generation are assertions only. A missing or deleted chat must not become a draft. For `kind: "draft"`, require the draft ID, selected runner and generation, and accept the selected CWD and profiles as in other workspace requests. Respect any reserved affinity. Reject a draft that has already become a saved chat. Never silently select the default runner.
3. **Transport:** Check the new `workspaceRpc` runner capability and expected generation. Use `runnerRegistry.CallRunner` on that connection with `workspace.extension.call`. Send only the resolved target, verified caller, installation name and digest, binding, method and input. Do not pass browser credentials. Never open a run.
4. **Runner:** Resolve the canonical working directory through the [execution instance provider](../pkg/runner/client/instance.go), enforce policy and acquire the dedicated process below. Verify the live registration and dispatch. An unsupported execution provider must refuse rather than read an unrelated host directory.
5. **Reply:** Return `{ "result": ... }` with `Cache-Control: private, no-store`. Reject a result for a retired installation or runner generation. The browser also checks its workspace key. Within one target, the plugin cancels superseded requests, e.g. when a second file is chosen before the first loads.

## 5. Lifetime, cancellation and failure

An agent's extension process may not exist, may be busy, or may be pinned to a run snapshot. **Never borrow it.** Starting all workspace extensions on every click would also be expensive and would run unrelated code.

- Lazily start only the bound extension, with a dedicated workspace instance and RPC-only initialization. Reuse it across clicks for the same connection generation, user, plugin digest, binding, draft or conversation, canonical CWD, effective configuration and worker. Share concurrent startup and serialize calls per process. Keep separate targets independent.
- Recheck policy and installation before dispatch, including after queuing. Retire the process when its executable, configuration or extension policy changes, on failure, disconnect or shutdown. A runner resource refresh invalidates affected RPC hosts independently of any pinned agent runtime. No background lease or durable panel session. Close the process and release its instance on every eviction or failed startup.
- Initial bounds: 60 seconds idle, 16 processes per runner, eight queued calls per process. Evict idle processes first, otherwise return `busy`. Limit each encoded request and response to 1 MiB including its envelope, and each call to 30 seconds including startup and queuing. Enforce limits at both transports; never truncate JSON.
- Propagate aborts via HTTP cancellation, runner `operation.cancel` and extension `$/cancelRequest`. Remove queued work; retire a process that does not stop promptly. On disable, replacement or uninstall, reject new calls, cancel in-flight requests and discard late replies. An idle remote process can expire normally. The page still needs a reload to unload old JavaScript.
- Never retry automatically. A lost response does not mean the handler did nothing. Return stable error codes: `invalid_input`, `forbidden`, `stale_target`, `unavailable`, `incompatible`, `busy`, `too_large`, `timeout`, `cancelled` or `failed`. Distinguish an offline runner, missing companion and version mismatch in safe recovery hints. No raw exception, stderr or stack trace in a response. Record method, installation, runner, duration and outcome, not payloads or file contents.

## 6. Calling the runner from a plugin service

Use `workspace.runner.call` for a direct operation. Use `workspace.service.call` when server-side logic needs to combine runner results with private state or external APIs. For example, a review service could read a file on the selected runner, join it with saved review comments and return only the matching comments. Files itself still needs no service.

```ts
// Browser: explicitly bind this service request to the current workspace.
const review = await workspace.service.call('review.load', { path }, { signal });

// Node service: the daemon supplies the capability, not the caller's input.
service.method('review.load', z.object({ path: z.string() }), async ({ path }, ctx) => {
  if (!ctx.runner) throw forbidden();
  const file = FilePreview.parse(await ctx.runner.call('files.read', { path }));
  return matchingComments(ctx.userId, file);
});
```

**Authority.** The same installation must have both an approved service and an approved `runnerRpc` binding. No extra manifest permissions. The host adds the selected `target` to the existing service POST, outside `params`. Ordinary `api.service.call` has no target and grants no runner access, even for this plugin. A project ID governs service storage, never runner selection.

The daemon checks the terminal or admin role and pins the resolved workspace, authenticated principal and installation digest for this request. Each nested call may supply only a method and JSON input. Check it against the same exact method list and live workspace as a direct call. Never redirect to another directory, profile or connection if the selection changes. The service receives neither browser credentials nor a daemon endpoint. The runner sees an ordinary workspace call, not an agent tool or a service identity. Approving both transports lets the service receive runner data; review its destination and retention accordingly.

**One exchange, no callback server.** The daemon advertises `params.context.runner: true` and `runnerConcurrency: 4` only on a bound request. For outer ID `abc`, the service issues requests with IDs `abc:1`, then `abc:2`, and so on. The daemon checks this sequence before dispatch and returns each result or error `-32000` with the corresponding ID. Responses may arrive out of order. The service must collect all outstanding responses before returning the original ID.

```jsonl
{"jsonrpc":"2.0","id":"abc:1","method":"rpc.runner.call","params":{"method":"files.read","input":{"path":"src/main.ts"}}}
{"jsonrpc":"2.0","id":"abc:1","result":{"text":"example"}}
{"jsonrpc":"2.0","id":"abc","result":{"comments":[]}}
```

With stdio these are successive lines on the existing pipes. The Node SDK queues independent calls beyond the advertised window (one if absent), filling a slot whenever a reply arrives. With HTTP the service returns one nested request or a JSON-RPC batch up to the window size as a 2xx response. The daemon validates the entire batch before dispatching concurrent calls, then POSTs the answer or array of answers to the **same configured endpoint** with the same service authentication. Authenticate every POST, resume by ID and expire abandoned state. There is no inbound daemon route, reusable token or retry of the original method.

**Concurrency.** Only nested operations overlap, not separate service invocations. The daemon assigns each concurrent operation a free worker number, preferring zero. On runners advertising `workspaceRpcWorkers`, a worker selects a separate reusable process in the existing bounded pool. This keeps non-reentrant companions safe and cancellation independent. Direct calls, sequential calls and older runners use worker zero. Neither the browser nor the service can select a worker. Await dependent operations in order; do not rely on process-local state across concurrent calls.

**Lifetime.** There is no total call limit. All operations share the original 30-second service deadline, including queue time. Each encoded message (including an entire HTTP batch) is bounded at 1 MiB. Cancellation, plugin retirement and workspace changes invalidate access; malformed requests or duplicate IDs fail closed. No future service invocation, background job or stored handle can reuse this request.

## 7. Shipping Files

One repository, two independently deployed artifacts:

```text
acme/kodelet-files/
├── web-plugins/files/
│   ├── plugin.json
│   └── index.tsx
└── extensions/files/
    └── kodelet-extension-files
```

Use the existing [plugin installer](../cmd/kodelet/plugin.go). On a single machine, `kodelet plugin add acme/kodelet-files@<ref> -g` can install the runner package globally and offer to build and upload the web plugin. On separate hosts, install the global companion on each runner, skipping web installation there, and approve the web bundle once on the daemon. The daemon neither builds nor pushes executables to runners. Removing one half does not uninstall the other. Upgrade incompatible versions together; fail visibly rather than guessing a compatible handler.

### First release

- Start at the selected workspace CWD. Show an expandable tree on desktop and a folder at a time on mobile. Support breadcrumbs, hidden files, refresh, copy path and insertion of a relative path into the composer. Keep selection and scroll local to the mounted view.
- **`files.list({ path, cursor?, hidden? })`** returns `{ entries: [{ name, kind }], nextCursor? }`. Use `.` for the root. Load on expansion, directories first, at most 200 entries per page. Bound scan work and encoded size. Distinguish an empty directory from an error. Refresh explicitly; no filesystem watcher.
- **`files.read({ path })`** returns a bounded text preview with a truncation flag, or a binary indicator. Read only regular files, cap text at 128 KiB on a UTF-8 boundary, render it as text, and never execute HTML. Keep preview and navigation inside one panel; no new tab framework required.
- Treat paths and cursors as untrusted. Reject absolute paths, traversal and NULs. Enforce containment when opening files, not just by checking strings before opening. Open relative to a directory handle with no-follow semantics at each component; show symlinks without traversing them. Reject devices, sockets and pipes. These are **Files** rules, not filesystem logic in the daemon. The extension is trusted native code, not an OS sandbox.

No writes, uploads, downloads, indexing, file mentions that expand into model context, or migration of Terminal, Changes and Browser in the first release.

## 8. Delivery and acceptance

| Step | What proves it works |
| --- | --- |
| Panel host | A UI-only plugin adds a keyboard-accessible view on desktop and mobile. Test ordering, activation rollback, render isolation, safe mode, hide/show and workspace changes. Existing slots and sandboxed project panels still work. |
| Runner and SDKs | A globally installed echo fixture works with default extension settings. Test TypeScript and Go registrations, policy changes while queued, unregistered methods, schema failures, cancellation, process reuse and cleanup. Workspace and `PATH` executables never start through RPC. No RPC method appears in an agent catalog. |
| Daemon and browser transport | Exercise a real remote runner, drafts, saved chats and a running turn. Test direct HTTP calls without the UI, denied roles, undeclared methods, stale digests, wrong generations, disconnects, timeouts, oversized replies and older peers. |
| Service orchestration | Exercise stdio and HTTP continuations, successive calls, missing authority, stale IDs, denied methods, target changes, cancellation and bounds. An ordinary service call must never inherit the previous caller's workspace. |
| Files reference plugin | Browse two runners with identical paths and different contents. Switch mid-read and verify no stale data appears. Test traversal, symlink swaps, special files, binary and large files, paging and permission failures. Confirm no new conversation, turn or project item is created by browsing. |

When implementing, update the web plugin guide, source export, SDK references and install help together. Run the [web plugin evals](../evals/web-plugins/README.md) before and after changing the public contract, guide or trial harness. Exercise the reference plugin with a disposable runner and fixture directory, never a developer's home directory.
