# Tool calls as code

## Status and decision

Implemented as an opt-in feature: QuickJS/WASM execution in the daemon, async catalog discovery, shared direct/nested tool execution, machine results, parent-only renderers, explicit image/artifact emission, and `off`/`on`/`only` advertisement. Saved scripts and non-image artifacts remain deferred. This design combines short JavaScript orchestration snippets with an in-memory tool catalog exposed through `catalog.list`, `catalog.search`, and `catalog.describe`. It does not introduce a second implementation of any tool or a generated filesystem catalog.

The opt-in `code_execute` tool runs each script in a fresh JavaScript VM. Its tool calls go through the same path as the model's own, on the same pinned run. The model sees only the selected output; the UI also gets bounded progress and child details. In `on` mode keep ordinary tools directly available alongside code execution; in `only` mode advertise just `code_execute` and model-only tools such as `skill`, with core, extension, and MCP tools discovered through the authorized catalog.

The model writes ordinary JavaScript, passes plain objects, receives predictable JSON results, and explicitly chooses what to return. No imports, generated client classes, package installation, or persistent interpreter state are required.

Scripts originally ran on the runner. They moved to the daemon on December 28, 2026, so that they can call [control-plane tools](control-plane-tools-design.md). The implementation is in `pkg/codemode`, `pkg/tools/code_execute.go` and `pkg/agentenv/script_host.go`.

## 1. Model-facing interface

The only new execution tool is:

```ts
code_execute({ code: string }): CodeExecutionResult
```

On supported OpenAI Responses models, `code_execute` takes raw JavaScript as a custom text tool and Kodelet wraps it in `{code}` before validation and execution.

`code` is the body of an async JavaScript function, not a complete script or module. Kodelet supplies the function wrapper, so `await` and `return` work in the submitted body without relying on nonstandard top-level-return syntax. For example, the submitted body `return await catalog.list();` executes as the equivalent of:

```js
(async function () {
  return await catalog.list();
})()
```

The harness waits for this function's returned promise and emits its resolved value, or reports its rejection. Preserve submitted-source line numbers in errors by accounting for the wrapper. TypeScript declarations describe the API, but executable input is JavaScript, not TypeScript.

The runtime API (`catalog`, `tools`, `emit`, `ToolReply`, `ArtifactRef`, and `ToolError`) is declared once, in TypeScript, as `codemode.RuntimeDeclaration` in `pkg/codemode/declaration.go`. The `code_execute` description embeds it verbatim, so the model and this document share one contract instead of hand-maintained copies.

Only `code_execute` is a new model-facing tool. `catalog.*` and `tools[name]` are host-backed APIs exposed inside its VM, not additional provider tool declarations or an `operation` variant of the execution tool. Kodelet can reuse the underlying catalog service for other interfaces without running JavaScript.

Names are the exact registered tool names, not lossy conversions to JavaScript identifiers. `tools.bash(...)` works for identifier-safe names; `tools["a-tool-name"](...)` always works. A catalog entry can group a tool by its recorded extension or MCP server without changing its identity. The runtime must not infer server identity by splitting a flattened tool name.

Example, assuming discovery has advertised a tool named `search_issues` with an `items` result:

```js
const replies = await Promise.all(
  ["repo-a", "repo-b"].map(repo =>
    tools.search_issues({ repo, state: "open" })
  )
);

return replies.flatMap(reply => {
  if (reply.data === null) throw new Error("Expected structured issue data");
  return reply.data.items.map(issue => ({
    id: issue.id,
    title: issue.title,
  }));
});
```

The model sees the selected IDs and titles, not both complete search results. `emit` appends an explicitly selected JSON output; a non-undefined return value appends the final JSON output. `console.log` is an alias for text emission, not a hidden diagnostic channel. Selected strings reach the model as plain text; other values reach it as compact JSON. All three share an output budget. Output is serialized immediately, rather than retaining mutable VM objects. Await values before emitting them: `emit(await catalog.list())`, not `emit(catalog.list())`. The serializer rejects unresolved promises rather than silently emitting `{}`; returning a promise is supported because the async wrapper waits for it before final serialization. `emit.image` and `emit.artifact` are distinct synchronous host-backed operations: arbitrary returned JSON is never interpreted as a media instruction.

The model-facing budget is 40,000 bytes across the invocation, plus a bounded truncation notice, measured as decoded UTF-8 for strings and displayed JSON text for other values. JSON transport escaping does not consume the string display budget. Excess output is not an execution failure: preserve earlier emissions, retain a UTF-8-safe beginning and end of the overflowing text, insert a visible code-mode truncation notice, and omit subsequent output without accumulating notices. Oversized structured values become labeled text previews rather than partially parsed or recursively trimmed JSON. Media descriptors share the budget and are omitted with a notice if they do not fit; their authorization and emission-count limits still apply. Each serialized return or emission separately has a hard 2 MiB bridge limit with an actionable error. No output-limit path retries tools.

A script with no explicit output still returns a short execution summary. This avoids an apparently empty tool response after successful side effects. Arbitrary expressions and intermediate tool replies are never automatically printed.

There is no implicit retry. A script is orchestration, not a transaction: completed writes remain completed if a later step fails.

## 2. Schemas and discovery

Separate three concepts:

1. **Registered:** present in the pinned environment manifest.
2. **Callable:** authorized for this invocation after execution options, active command restrictions, and `agent.init` filtering.
3. **Advertised:** included in the model's direct tool declarations.

Code mode changes advertisement, never authorization. Its callable catalog is the authorized set minus `code_execute` itself and any explicitly unsupported tools. Tools without a host-executable implementation, including provider-owned capabilities, are not automatically callable through JavaScript.

At invocation start, the control plane snapshots the effective callable set, including its thread-owned `agent.init` restriction, and supplies it as host-only metadata of the parent call. The script host intersects that set with the pinned manifest and current policy; it must never broaden it. The runner still applies its own policy to its own tools. Discovery only lists the resulting set, and dispatch checks membership before every child call while the environment continues to enforce its own policies. An empty allowlist remains empty, rather than meaning unrestricted. Missing required authorization metadata is an error, not a fallback to the full manifest. Neither script input nor tool-input hooks can edit this host-owned authorization context.

Add optional output schemas to tool definitions, extension registration, SDK types, and runner manifests. The schema describes `ToolReply.data`, not display metadata or the entire envelope. JSON Schema descriptions document structured fields; a tool's optional code-mode description covers any special text, attachment, or failure behavior. Runners append it to the manifest description only when code mode is negotiated, so sessions without code mode do not carry it, and the wire shape stays unchanged for legacy decoders. Missing output schemas produce `unknown`, never fabricated return types. `catalog.describe` returns only the tool's callable declaration; the shared reply, artifact, and error types it uses are declared once in the `code_execute` description, so describing several tools does not repeat them. Declarations always retain the possibility of `data: null`, including policy-modified results. The model must read the description before composing code that depends on unfamiliar return fields; discovery within an already-written script does not retroactively teach it the schema.

Generate declarations from the same manifest records used by execution. `anyOf` and `oneOf` of representable members render as unions such as `string | null`. Other unsupported JSON Schema constructs degrade conservatively to `unknown`; the original JSON Schema remains available in `catalog.describe`. Descriptions are tool data, not trusted instructions.

The bootstrap description of `code_execute` includes the runtime API, output/error rules, limits, how to page through discovery results, and a discovery example. In `only` mode, where no script-callable tool is declared directly, the control plane appends a compact index of the turn's callable set. It is built from the same definitions as the host-owned callable set, so the index and authorization cannot disagree. Built-in tools (no group) come first, then groups in name order, one line per tool: a TypeScript-style signature with input fields, allowed values, `= default` values, and, when the tool declares an output schema, a `ToolReply<T>` return type, then a one-line summary. Object keys are written like input fields: bare identifiers, quoted otherwise. Return types include nested fields, arrays, primitives, optionality, and nullable members; signatures abbreviated for space explicitly point to `catalog.describe(name)`. The summary is the tool's `Short()` for built-in tools or the optional extension `short`, falling back to the first sentence of its description. The index is capped at 8 KiB, about 2,000 tokens. Built-in tools always get full lines, and every other tool is at least named. The remaining budget is shared round robin: each group in turn upgrades its cheapest remaining tool to a full line, and a group whose next line does not fit drops out, so every group is represented before any group is complete. Tools left over are listed by name with a `catalog.describe` hint. If even the names do not fit, the largest groups are reduced to a count with a `catalog.list({group})` hint. It is deterministic, so it changes only when the callable set does and stays prompt-cache friendly. `catalog.list` and `catalog.search` return the same one-line summary, so a tool never appears with two different summaries, and `catalog.describe` remains the single source of full rules, field descriptions, constraints, and schemas. In `on` mode every callable tool is already declared directly, so no index is appended. Typical discovery calls are:

```js
return await catalog.list({ limit: 20 });
```

```js
return await catalog.search("open pull requests", { group: "mcp/github" });
```

```js
return await catalog.describe("the_exact_name_returned_by_search");
```

The three discovery operations have distinct roles:

| Operation | Purpose | Result |
| --- | --- | --- |
| `list` | Browse without knowing names or search terms | A page of exact tool names, short descriptions, and recorded groups |
| `search` | Find tools by intent or name | A ranked page of the same compact summaries |
| `describe` | Learn how to call one tool | Exact name, full description, input schema, optional output schema, generated declaration, and any author-supplied examples or behavioral notes |

All catalog methods return promises so scripts can submit independent discovery requests together:

```js
const [pullRequests, checks] = await Promise.all([
  catalog.search("open pull requests", { group: "mcp/github", limit: 5 }),
  catalog.search("failed checks", { group: "mcp/github", limit: 5 }),
]);
return { pullRequests, checks };
```

Search and description can also share one execution without a separate batch API:

```js
const matches = await catalog.search("open pull requests", { limit: 3 });
return await Promise.all(matches.tools.map(tool => catalog.describe(tool.name)));
```

The promise contract supports concurrent outstanding requests; it does not promise parallel CPU execution or a latency improvement for short in-memory lookups. Initially process catalog work in small bounded batches on the host without dedicating a goroutine to every lookup. The same API permits a bounded worker implementation later if measurements justify it. Catalog requests do not consume child-tool execution slots, but they do consume bounded host-request capacity and the invocation's time/output budgets.

Use an optional exact `group` filter for both listing and search, based on recorded provenance. Listing uses stable name order, and search uses stable tie-breaking. Both are paginated with host-capped page sizes and explicit continuation cursors, rather than dumping every schema into context. Cursors are bound to the effective catalog, operation, normalized query, filters, and ranking version, not a VM instance, so the model can continue browsing in a subsequent `code_execute` invocation while that catalog remains unchanged. Reject stale cursors after catalog changes.

Implement search as deterministic, in-process weighted BM25 over pre-tokenized authorized tool records. Index names/titles, recorded groups, descriptions, and bounded input-property names/descriptions; do not index serialized schema boilerplate or large enum lists. Normalize case and split identifier punctuation, underscores, and camel-case boundaries while retaining exact registered names. Give exact name matches first priority, then start with field weights of 5 for name/title, 2 for group, 2 for description, and 1 for input-property text, with `k1 = 1.2` and `b = 0.75`. These are proposed starting parameters to evaluate, not correctness requirements.

Precompute token/document statistics per effective catalog and initially score its matching records directly in Go; add an inverted index only if measured latency warrants it. Allow partial term matches, filter before returning candidates, and break score ties by registered name. Return only matching candidates, not unrelated padding, and do not present lexical scores as confidence probabilities. Start without embeddings, fuzzy matching, an external search service, or a hidden model call. Evaluate natural-language and synonym-heavy queries against actual tools; improve supplied metadata or add semantic retrieval only when demonstrated misses justify it. `list` remains the complete fallback when search cannot find a capability.

All three operations run locally against the same authorized manifest snapshot used by the child dispatcher. They do not require filesystem permissions, execute tools, or contact the runner. The model must explicitly return or emit resolved discovery results to see them; they are not automatically injected into context. Looking up an unauthorized name must not reveal its schema. The model learns returned schemas only after the execution response; calling `describe` does not teach it how to write the remainder of an already-submitted script.

Do not generate catalog directories, declaration files, or importable wrappers. `describe` renders declarations on demand, so files would duplicate the discovery API while adding paths, cache invalidation, and filesystem-access concerns. An export for human editor integration can be considered if a concrete need arises; it is not part of the planned agent workflow. Saved executable scripts are a separate reuse feature, not a discovery requirement.

Keep the initial advertisement configuration small:

| Mode | Direct model declarations | Script-callable tools |
| --- | --- | --- |
| `off` | Existing behavior | None |
| `on` | Existing tools plus `code_execute` | Authorized host tools except model-only tools |
| `only` | `code_execute` and model-only tools | Same authorized host tools, including core tools |

Keep `off` as the default. Any value other than `off`, `on`, or `only` is rejected with a configuration error rather than silently changing semantics. Do not implement `only` by changing `AllowedTools`: the full permitted manifest remains the source for discovery, child authorization, and `agent.init` policy, while only the provider-facing declarations are reduced.

`only` advertises `code_execute` plus any permitted model-only tools. A run whose own allowlist or policy excludes `code_execute`, such as a subagent profile limited to search tools, runs with code mode off and declares its allowed tools directly: its configuration already states which tools it should use, and hiding them behind a parent it cannot call would leave it with none. The runner settles this effective mode once at run open (`Config.EffectiveCodeMode`), and the manifest carries the result. A `codeMode` execution option, the `--code-mode` flag, or an extension profile's explicit `code_mode` overrides the configured mode for one run; the daemon's own configured `code_mode` never travels to the runner. Per-turn `agent.init` tool lists that drop `code_execute` keep the strict rule, with no fallback to other direct tools; a turn left with no declared tools logs a warning once per conversation. A model-only tool (`tooltypes.ModelOnlyTool`) requires control to return to the model. For example, `skill` delivers instructions only through the direct tool result. A direct `clock_sleep` lets the model read pending steering before choosing its next action, rather than resuming a script written before the user intervened. Model-only tools are therefore declared directly in every mode, excluded from the catalog and callable set, and rejected if a callable set names them. The `skill` description also carries the skills index, which keeps skills discoverable in `only` mode. The manifest carries the flag only when code mode is negotiated, preserving the legacy wire shape. Explicit no-tools requests still advertise no tools. With a daemon or runner too old to serve scripts from the daemon, code mode is off and the model gets the tools directly. Provider-native web search is suppressed in `only` because it is not callable through the catalog; use `on` when native search is needed. Both provider adapters and state-based advertisement must follow these rules.

## 3. Machine results and errors

Use one success envelope rather than returning an object for one tool, text for another, and a generated class for a third. The extra `.data` access is a small cost for predictability.

Add an optional canonical JSON `Data` field to `StructuredToolResult`, carried through its custom serialization and runner-side extension result hooks. Only scripts receive it: the runner clears it from the results of direct calls, and conversation history never retains it. Large integers stay exact on the way. Keep presentation metadata separate. Expose this to extension authors as an optional `structuredContent` result alongside their existing text and presentation data; preserve MCP `structuredContent` and `outputSchema` through that contract. Structured content whose JSON exceeds 1 MiB, or that is not valid JSON, is omitted at ingress with a visible text notice and a truncated flag, so text plus data still fit a 2 MiB child reply. Do not rename the existing extension `data` field, which already carries presentation and other metadata.

Initially provide documented machine results for `bash`, file reading, and MCP tools that supply structured content. Other tools remain usable with `data: null`, their effective text, and attachments. Do not silently JSON-parse arbitrary text or parse CLI renderings to manufacture a result. A script can explicitly parse text when a tool's documented contract warrants it.

Built-in results avoid duplicate content: bash returns combined stdout/stderr only in `text`, with `data` containing a nullable `exitCode`, a `timedOut` boolean, and optional `fullOutputPath`. Echoed command arguments and working directory remain in UI metadata. File reading returns canonical `data.lines` and empty `text` when data is present, falling back to effective text when policy removes it. Truncation for both tools appears only at the envelope level. Extension/MCP text is never discarded just because structured content exists; their content can be complementary. All four envelope fields are present, including empty text and attachment arrays.

For bash calls inside code mode, nonzero exits and command timeouts return normal tool replies, not exceptions. Scripts must inspect `reply.data.exitCode` and `reply.data.timedOut` to determine command success; a command timeout returns `exitCode: null` and `timedOut: true`. Combined output, including partial output before a timeout, remains in `reply.text` without needing a catch block. Command timeouts append `[Command timed out after N seconds. Output above may be partial.]` to captured output before truncation and spill finalization, preserving the notice in both bounded text and saved full output. Like the existing inline truncation marker, this keeps text-only replies understandable without the structured flags. This avoids losing diagnostics behind an uncaught exception and rerunning commands with side effects to recover them. Parent cancellation or deadline expiry, signal termination, failures to start, and policy failures still throw with available diagnostics in `error.result`. Ordinary direct bash calls retain their existing nonzero-exit and timeout error behavior.

Validate non-null effective machine output against the registered output schema after JSON serialization and child-size checks, before resolving the JavaScript promise. Validate only successful replies: a failed call's partial result passes through unvalidated with its original kind, outcome, message, text, and attachments, because its diagnostics matter more than its shape, and `ToolError.result.data` is declared `unknown`. Missing schemas and null data remain allowed. Invalid schemas and mismatched outputs produce sanitized `invalid_output` errors without the rejected payload or any automatic retry. For tool authors, the host logs a warning with the schema compiler's diagnosis or the instance and keyword locations of each mismatch, never instance values. Schema compilation is local: bundled schema dialects and local references are allowed, but no external file/network resource loading. Discovery and validation use the same pinned definitions.

Construct `ToolReply` only from the effective post-policy result. In particular, never read the original `ToolExecution.Result` to recover data that a hook removed or replaced. For compatibility, v1 clears machine `Data` whenever a legacy result hook modifies a child result, before producing the final normalized result. This is deliberately conservative: a hook written to redact display output must not accidentally leave a new machine-readable copy accessible. Explicit machine-data replacement by upgraded hooks can be introduced later with an unambiguous protocol contract.

Code-mode parents and children fail closed when a `tool.call` or `tool.result` hook fails: a failed call hook prevents execution, and a failed result hook withholds the output without implying rollback. Ordinary direct calls retain their existing hook-failure behavior. Execution failure provenance is host-owned, separate from hook-editable metadata, so an RPC timeout cannot be relabeled as a completed operation by a display replacement.

Tool failures reject with a serializable `ToolError`, declared in `codemode.RuntimeDeclaration`; a script that returns the error keeps its fields.

Only report `not_started` when the host knows dispatch did not begin. A returned tool error means the invocation completed, not that it had no side effects. A lost connection, timeout, or cancellation after dispatch can have an unknown outcome. Preserve useful sanitized error details, including in `Promise.allSettled` output, rather than serializing errors to `{}`.

A caught child error does not automatically fail the script, but it remains visible in the final child-call summary. An uncaught exception or unhandled rejection fails the parent; when several rejections are unhandled, the earliest is reported. Before formatting a failure, the bridge stops accepting host requests and output, because formatting can run guest code. The diagnostic is bounded and contains only the message, kind, tool, call ID, outcome, and a trimmed stack, never the child's reply, which remains available to scripts that catch the error. Invalid or oversized child output is an output error after execution; never rerun the tool to obtain a smaller result.

Failure output follows the same explicit-selection rule as successful output. For diagnostics, catch the error and emit `e.result?.text ?? e.message`, then rethrow if the parent should fail. The bootstrap description must advertise this optional effective reply so the model does not rerun a failed command merely to recover its output.

## 4. Where scripts run

```text
Daemon   agent loop ──▶ ExecuteTool ◀── script (JS VM)
                          │      └──▶ daemon tools
                          ▼ tool.execute, one round trip
Runner                  hooks ──▶ bash, files, browser, MCP, extensions
```

A script's call goes through `ControlPlaneEnvironment.ExecuteTool`, exactly like the model's own. Permissions, hooks, model helpers, artifacts and conversation forks therefore need nothing specific to scripts. The call only carries a `script` flag, which has these effects:

- Hooks are strict: if one fails, the call is blocked or its output withheld.
- `bash` reports exit codes and timeouts as results.
- The result keeps machine data and omits the text prepared for the model. The daemon builds the reply from it.

The parent and every child pass through `tool.call` and `tool.result` once. A script cannot call `code_execute`.

**Results cross the runner link.** This was the main argument for running scripts on the runner. One user's history of 5,508 scripts, over 30 days, showed that it costs little: the median call returned 2 KB and the 99th percentile 155 KB, and scripts read about three times what they returned. The runner already sent most of this for display. Live output repeats what a command has printed so far, so a command that prints a lot at once costs about 2.5 times its output. In return, a call takes one round trip instead of the two that child registration needed.

**No limit on concurrent scripts.** A script that starts an agent and waits for it would hold a slot that the agent's own scripts need. Memory does not require a limit either: 64 waiting scripts used about 160 MB, although each may use up to 256 MiB. If one is ever needed, it must not count scripts that are waiting for a tool.

**Security.** The VM has no file, network, process or environment access, but model-written code does run, sandboxed, in the process that holds credentials. If that proves too great a risk, the same host interface allows moving the VM to a child process.

| Situation | Result |
| --- | --- |
| The runner disconnects during a call | The call fails with an unknown outcome, and the run ends |
| A daemon extension crashes during a call | The call fails with an unknown outcome and is not retried |
| The daemon restarts | The script is lost. Completed changes stay |
| The user stops the run | The VM stops and every active call is cancelled |

## 5. Runtime, limits, and lifecycle

The implementation uses QuickJS compiled to WebAssembly, embedded in the Kodelet binary and hosted with wazero. The package pin, digest, provenance, and upstream licenses are recorded in `pkg/codemode/runtime_wasm_provenance.md`. Code generation installs the locked npm package and checksum-verifies its WASM before embedding it; the generated binary is gitignored. Node/npm are build-time generation dependencies, as for the frontend, but neither Node nor a C toolchain is required at runtime. The adapter provides async host calls, pending-job execution, hard context interruption, bounded memory, and no ambient filesystem/network/process access. It mounts no working directory and supplies no inherited environment or host streams to WASI. It does supply the host wall clock, monotonic clock, and a cryptographic random source, so `Date`, `performance.now()`, and `Math.random()` behave normally rather than returning wazero's fixed defaults.

A fresh VM is created per invocation; immutable compiled runtime code may be reused. One goroutine owns the VM. Child tool workers return JSON completions over a channel; they never enter the VM concurrently. No Node, Python, imports, `fetch`, environment access, timers, or persistent globals are exposed. This constrains the orchestration runtime, not the tools: an authorized `bash` call retains its existing host powers.

### In-process host bridge

JavaScript communicates with Go through host functions exposed by the QuickJS/WASM adapter. This is an in-process bridge, not HTTP, stdin/stdout, a Node server, or direct MCP transport. Keep it distinct from the authenticated runner/control-plane protocol.

The adapter provides an asynchronous request/completion mechanism for both `tools[name](input)` and `catalog.*`. The following illustrates the boundary; the implementation uses QuickJS host-function value marshalling and a private prelude settlement closure, rather than exposing these literal functions to user code:

```text
WASM → Go: submit(request_id, json_pointer, json_length) → admission_status
Go → WASM: settle(request_id, success, json_pointer, json_length)
```

A request identifies an operation and JSON arguments, for example:

```json
{"operation":"tool.call","name":"bash","input":{"command":"git status --short"}}
```

```json
{"operation":"catalog.search","query":"open pull requests","options":{"limit":5}}
```

The VM prelude allocates an invocation-local request ID, stores its promise resolvers, and submits the request. Request IDs correlate replies only; the host independently allocates actual child tool-call IDs and owns run identity, parent identity, permissions, and central capability context. Treat bridge input as untrusted: validate the operation, JSON shape, sizes, and request uniqueness. Direct access to a low-level bridge function must not bypass the same host checks.

Exchange JSON bytes through bounded WASM memory buffers using offsets and lengths, not shared Go/JavaScript objects or host pointers. The host copies submitted bytes before returning from the import so asynchronous work never retains borrowed guest memory. Only the VM owner allocates/writes guest response buffers, invokes settlement, and releases adapter allocations. Define buffer ownership and cleanup explicitly in the binding; do not pass VM values or memory views to tool workers.

### Request and completion lifecycle

1. A JavaScript API wrapper creates and returns a promise. Its host submission only copies, validates, and admits bounded work; it never waits for a tool or a full queue while inside the WASM import. Admission failure rejects the promise without leaking a pending resolver.
2. The host routes tool requests through authorization and the environment. Catalog requests use the local catalog service. Both inherit the invocation deadline and cancellation.
3. Tool workers send owned, serialized completions through a bounded Go channel. Catalog work queues the same completion form. Neither path re-enters QuickJS from a worker or while the submit import is still on the VM stack.
4. The VM owner settles the matching promise exactly once. Tools resolve with the post-policy `ToolReply` or reject with `ToolError`; catalog methods resolve directly with their page/description or reject with a serializable discovery error. A catalog error has no invented child-call identity.
5. The owner runs pending JavaScript jobs so `await` continuations resume. Completions may arrive out of submission order and are matched by request ID. `Promise.all` remains the script's way to combine independent requests, not a host-side batch tool.
6. The parent response is serialized only after the async wrapper and accepted host work have settled according to the completion/cancellation rules below. Late completions after cancellation are discarded without accessing a closed VM; their host-side cleanup still runs.

The owner loop alternates bounded batches of JavaScript jobs, catalog work, and host completions, checking cancellation between batches. When no JavaScript is runnable it waits for completions or cancellation rather than busy-spinning. Reserve completion capacity when admitting requests, bound total pending requests, and keep producers cancellation-aware so saturation cannot deadlock cleanup. A CPU loop inside one job must also be interruptible: checking only between jobs is insufficient. The runtime spike must prove interruption during WASM execution as well as an endless microtask chain.

### Limits and termination

Host-enforced limits:

| Resource | Initial bound |
| --- | --- |
| Script wall time, including awaited tools | 15 minutes, also bounded by parent cancellation |
| VM memory | 256 MiB of linear memory; the QuickJS heap is limited to 192 MiB (3/4), leaving headroom for marshalling and the WASM stack |
| Submitted async function body | 128 KiB |
| Child calls per invocation, including queued calls | 128 |
| Simultaneously dispatched child calls | 8 |
| Catalog requests per invocation | 256 |
| Outstanding bridge requests, including queued and completed-but-unsettled work | 256 |
| Selected model-facing output and media descriptors | 40,000 bytes plus truncation notices, excluding separately stored image bytes; excess output is visibly truncated |
| Serialized return or emission crossing the bridge | 2 MiB per value, independent of the display budget |
| Explicit media emissions | 8 items, including repeated IDs |
| JSON payload admitted to the VM per child | 2 MiB |
| Final UI-only child details per invocation | 512 KiB aggregate; oversized details explicitly omitted |

Selected output also has a 1,024-emission bound, including outputs omitted after truncation, and queued request/response payloads have separate 18 MiB retained-byte budgets. The response budget holds one 2 MiB response per tool worker plus one reserved for the catalog worker. Tool and catalog workers reserve from separate pools, so completed-but-unconsumed tool responses can never starve discovery. Exceeding these hard bounds is an explicit error, not an automatic spill/retry. Existing tool-owned artifact handling still applies.

These are host policy, not script-controlled escape hatches. Also bound host-side result queues, aggregate retained payloads, and script input size; VM memory limits alone do not bound Go allocations. Use normal artifact storage for retained overflow when allowed, and report truncation/overflow explicitly rather than silently dropping selected output. Existing tool-level truncation remains visible through the reply contract.

`Promise.all` may submit independent work concurrently; the bridge queues calls beyond active worker capacity up to its admission limits, then rejects excess submissions explicitly. Catalog work shares the bounded bridge but not the child-tool semaphore. Do not hold a parent-occupied execution semaphore while waiting for child slots. There is no automatic serialization of conflicting writes: dependent effects must be explicitly awaited by the script.

After the script body settles, reject new host submissions and settle all already accepted catalog requests and children before finalizing, within the invocation deadline. On failure or cancellation, stop new work, cancel outstanding requests, interrupt the VM, and perform bounded cleanup. Release pending resolvers/buffers and never deliver late results into a closed VM. Report unresolved tool outcomes as unknown rather than claiming external work was rolled back or definitely stopped. There is no detached/background script execution and no recursive `code_execute`.

Bind the VM and every child operation to both the parent invocation context and the existing runner run lease. On parent cancellation, runner disconnect, or lease expiry, stop admission and cancel active work. Never resume a script or replay side effects.

## 6. TUI, Web UI, and streamed tools

Use one normal top-level tool card. Do not emit top-level `tool_use`, `tool_update`, or `tool_result` chat events for children.

When the parent is streaming, child updates pass through the ordinary tool-update policy before reaching it; they never travel as independent child chat events.

The script host emits bounded, accumulated progress snapshots under the parent's tool-call ID through the parent's normal update hooks and transport, for example `3/8 completed · 2 running · 1 failed`. Limit updates to roughly ten per second. Progress metadata includes bounded effective child inputs and structured display results from any tool supporting streamed updates, including extensions, allowing the TUI and Web UI to show live output without waiting for the parent to finish. Interactive permission or extension UI requests are not output snapshots and must continue through their existing channels.

Persist `CodeExecutionMetadata` containing execution status, duration, selected outputs, and child summaries: call ID, tool name, status, duration, and error kind. Progress and final snapshots retain bounded effective child inputs and structured display results for nested UI rendering, never in the model-facing reply. Exclude duplicate machine data and unselected attachments; omit inputs when update or result hooks modify output to avoid bypassing display redaction. The aggregate detail budget is 512 KiB; calls beyond the budget retain their summaries with an explicit omission flag. Replacing a child's progress snapshot replaces its budget usage rather than accumulating it. A caught failure is still shown even when the parent succeeds.

Persist ordered typed `items`: `{type: "json", value}`, `{type: "image", artifactId, detail?}`, or `{type: "artifact", artifactId}`. The old untyped `outputs` field remains readable for existing histories but never acquires media semantics. Selected descriptors are deduplicated in the parent's attachments while repeated emissions keep their positions. Normal conversation save, reload, and fork behavior preserves these parent-owned references without retaining every intermediate child attachment.

Example expanded card:

```text
▾ Code execution                               1.4s · 2 tool calls
    ▸ Code                                     JavaScript and selected output
    ▸ Command                                  completed
    ▸ Edit file: src/example.ts                (+3 -1)
```

The TUI and Web UI nest a Code foldout containing JavaScript and its selected output, followed by child tool foldouts reusing ordinary tool renderers. Each child streams through its normal renderer, with live output visible only while that child's row is expanded. Bash rows also show each command's effective description. Separate child rows preserve independent fold choices across progress and final snapshots, including parallel calls. Patch file rows appear directly under the parent without a separate Apply patch wrapper. TUI fold choices are local presentation state on the parent tool call; mouse hit regions identify each nested child or file, and `Ctrl+O` expands or collapses all details. Older histories without retained child details remain readable but cannot reconstruct those results. No new nested event protocol is needed; live results and reloaded history use the same persisted metadata. Only the parent's explicit output, a concise execution summary, and uncaught errors enter the model-facing result.

### Explicit image and artifact output

`emit.image(ref, options?)` selects image pixels for the model; `emit.artifact(ref)` retains an image artifact for the user/history without sending pixels. Both accept an exact artifact ID string or an attachment descriptor containing `artifactId`, returned by an effective child reply in this invocation. Descriptor fields supplied by JavaScript cannot override the host's stored attachment. Plain `return`, `emit(value)`, and console output stay JSON/text, even if the value is an exact ID or an object shaped like an image. The current artifact store is image-only; PDF, ZIP, and other generic files remain a separate extension of this contract.

```javascript
const image = await tools.view_image({path: "/tmp/chart.png"});
emit({caption: "Quarterly revenue"});
emit.image(image.attachments[0]);
// Instead use emit.artifact(image.attachments[0]) to retain it without pixels.
```

An existing conversation artifact must first enter the invocation through an authorized child, for example `tools.view_image({artifactId})`. Image emission additionally requires `view_image` in the host-owned callable set and current restrictions. The optional `detail: "original"` belongs to the emission and is validated against the active model, just as for direct `view_image`; omission uses the normal resized behavior. Paths, URLs, and inline base64 are not image references. Emission performs local validation only, not a hidden tool call; the producing child and parent retain their ordinary call/result hooks. Policies that control which generated images may be exposed can redact the child's attachments or the parent's explicit items.

The host bridge, not a JSON field chosen by the script, determines an item's type. Before appending it, the VM owner validates structure, output budgets, and membership in the inventory of post-hook, successfully ingested child attachments. These checks are synchronous and do not perform I/O or re-enter the VM from a worker. Partial effective error replies can contribute attachments; rejected or redacted replies cannot. Eight media emissions include duplicates and omitted selections, while image bytes are excluded from the 40,000-byte model-facing output budget. Earlier valid emissions survive a later script failure; this does not imply rollback.

After parent result hooks, intersect media items with the original authorized selections and retained attachment IDs. Hooks can remove emissions but cannot manufacture references, upgrade retention to pixels, change image detail, or duplicate an authorized emission. Reconstruct model content from this effective snapshot, never the pre-hook result. Streamed snapshots do not carry media, and update hooks cannot inject it.

Binary data stays outside QuickJS. MCP image content is converted by the SDK to a transient inline image attachment, then decoded and uploaded through the ordinary bounded runner artifact channel after child result hooks. Local-path image attachments use that same channel. Raw bytes/base64 are stripped from the effective reply; JavaScript receives only persisted descriptors. The control plane rechecks conversation ownership and materializes only explicitly selected image items using the normal image sizing/provider path. If one selected image cannot be materialized, only that image is replaced by a notice; the summary, other outputs, and other images remain, because child side effects have already happened. Provider adapters likewise say when a named image could not be delivered rather than silently dropping it. Text and image selections preserve emission order. Artifact-only items keep IDs and authenticated links, never pixels. The parent card distinguishes viewed images from retained artifacts, using the same metadata for live results and history.

## 7. Reusable scripts without a persistent interpreter

Do not add `store`, `load`, automatic global persistence, package management, or module imports in v1. The exact snippet is already in the parent tool input and conversation history.

After the inline path is stable, add a mutually exclusive `script_path` input for executing a saved JavaScript body. Resolve and read it on the runner using the same file-access policy and hooks as an ordinary file read; execute those bytes in a fresh VM. Record the resolved path and content digest, and preserve the executed source or an immutable source artifact, so later edits cannot change what history claims ran. Saving a reusable script remains an ordinary file-write tool call.

Reusable source files are optional and independent of tool discovery, which remains entirely through `catalog.list/search/describe`. They do not require a generated filesystem catalog, runtime wrappers, or ambient filesystem access inside JavaScript.
