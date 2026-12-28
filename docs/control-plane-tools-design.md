# Control-plane tools and code mode design

## Status

Proposed, December 28, 2026. The [tool boundary](#1-tool-boundary), [code mode in the daemon](#2-code-mode-in-the-daemon), [project data tools](#3-project-data-tools), [daemon extensions](#4-daemon-extensions-with-memory) and [schedules](#5-schedules) are implemented. Conversations without a runner are not.

This builds on the [daemon-first](daemon-first-design.md), [runner](runner-design.md) and [code mode](codemode-design.md) designs. It replaces two earlier decisions: that scripts run on the runner ([code mode, section 4](codemode-design.md#4-execution-ownership)), and that project data tools run on the runner so that scripts can call them ([projects, "Where they run"](projects-and-panels-design.md#where-they-run)).

"Daemon" and "control plane" both mean `kodelet serve`.

## Summary

1. **Every tool has one home, decided by where its state lives.** Files, shells and browsers belong to the runner. Conversations, agents, schedules, memory and projects belong to the daemon.
2. **Scripts run in the daemon.** A script calls both kinds of tool the same way, and the daemon routes each call.
3. **The daemon can host extensions,** so a server-side tool does not have to be built into Kodelet.
4. **A conversation can run without a runner,** using only daemon tools.

The model sees one catalog and is never told where a tool runs:

```js
const diff = await tools.bash({ command: "git diff", description: "Read the diff", timeout: 30 }); // runner
const past = await tools.memory_search({ query: "retry logic" });                                  // daemon
```

## Why

The daemon already owns conversations and the agent loop, but almost every tool has to go through the runner, whatever it does.

- **The VM's location decides where tools go.** Scripts can call only runner tools, so the project data tools run on the runner and call back to the daemon that owns their data. With `code_mode: only`, a tool scripts cannot reach is hidden altogether unless it is model-only.
- **Each server-side feature finds its own way back.** Project tools use a `project.call` RPC. The [memory extension](../extensions/memory/README.md) starts a `kodelet acp` process for every query. The [schedule extension](../extensions/schedule/README.md) keeps its own database and needs a separately installed service.
- **Nothing works without a runner.** A conversation cannot start when its runner is offline, even if it only needs server state. That rules out an always-available assistant.
- **Placement exists in name only.** `ToolPlacementControlPlane` was defined in [environment.go](../pkg/agentenv/environment.go), but only `reload_resources` used it.

### Goals

- One rule for where a tool runs, enforced in code.
- Scripts and direct calls reach both kinds of tool with the same permissions, hooks and results.
- Server-side tools can ship as extensions.
- Adding a daemon tool needs no runner upgrade.
- Workspace files, commands and repository extensions stay on the runner.

### Non-goals

- The personal assistant itself. This is the groundwork for it.
- One script or conversation using several runners. An agent that needs another runner starts an agent there.
- Extensions that run partly on each side.
- Isolating users from each other, or containing a malicious daemon extension.
- Saved scripts, or scripts that resume after a restart.

## Architecture

```text
┌─ Daemon ─────────────────────────────────────────────────┐
│  agent loop ──▶ tool router ◀── code_execute (JS VM)     │
│                  │        │                              │
│                  │        └──▶ daemon tools              │
│                  │              built in: project data   │
│                  │              extensions: memory, ...  │
└──────────────────┼───────────────────────────────────────┘
                   │ tool.execute, one round trip
                   ▼
┌─ Runner (optional) ──────────────────────────────────────┐
│  hooks ──▶ bash, files, browser, MCP, repo extensions    │
└──────────────────────────────────────────────────────────┘
```

A model's direct call and a script's call enter the same router. There is one implementation of routing, permissions and hooks, not one for each.

## Tool boundary

**A tool runs where its state lives.** If it needs the workspace, the runner's network or a program on that machine, it is a runner tool. If it reads or changes what the daemon stores, it is a daemon tool. A tool that seems to need both is split into two.

| Tools | Home | Today |
| --- | --- | --- |
| `bash`, file, patch and search tools, `view_image`, `browser` | Runner | Runner |
| `web_fetch` | Runner, because it uses the runner's network | Runner, with a model call through the daemon |
| `skill`, MCP and repository extensions | Runner | Runner |
| `panel_get`, `panel_apply`, `panel_check` | Runner, because they use workspace files or Chrome | Runner |
| `project_data_*` | Daemon | Runner, calling the daemon |
| `memory_*` | Daemon | Runner, through `kodelet acp` |
| `schedule_*` | Daemon | Runner, plus a separate service |
| Agent and agent-message tools | Daemon, after a separate review | Runner, with SQLite state there |
| `reload_resources` | Daemon | Daemon |
| `code_execute` | Daemon | Runner |

### Building the tool list

The daemon gets the runner's manifest, as it does now, then adds its own tools and marks each with its placement. The combined list is sorted by name and fixed for the run, so it is as friendly to prompt caching as today's.

In code, a composite implementation of `agentenv.Environment` holds the daemon tools, the script host and an optional `RemoteEnvironment`. `ExecuteTool` chooses by placement; lifecycle events go to the runner when there is one. Provider loops keep using the same interface.

**Name conflicts** depend on who owns the name:

- **Built-in daemon tools** reserve their names through the existing `reservedToolNames`, so a runner tool with the same name fails visibly.
- **Daemon extension tools** win over runner tools with the same name, and Kodelet reports the hidden one. Failing here would break every runner that still has the memory extension installed.

### Permissions

The router applies one set of rules before any call: the host and request options, recipe and `agent.init` restrictions, and subagent tool lists. A runner still applies its own policy to its own tools and can only narrow what the daemon allows.

Each daemon tool call receives its conversation, project, signed-in user and tool-call ID from the daemon, never from the tool's input.

### Hooks

Runner extensions can inspect, change or block tool calls. **Moving a tool to the daemon must not silently bypass them.**

With a runner attached, the router sends `tool.call` and `tool.result` to the runner around each daemon tool, using the existing `lifecycle.dispatch`. `reload_resources` [already works this way](../pkg/agentenv/remote_reload.go).

- Scripts keep today's strict rule: if a hook fails, the call is blocked or its output withheld. `lifecycle.dispatch` has a field to ask for this.
- This costs two round trips, so the runner's manifest says whether any extension handles tool events. If none does, the daemon skips them. It also says whether partial output is safe to show, because an extension may change only final results.
- Hooks see daemon results, such as memory matches. That matches today, when those tools run on the runner.

Without a runner there are no hooks, so only the daemon's own rules apply.

## Code mode in the daemon

`code_execute` becomes a daemon tool. The language, catalog, limits, result format and UI stay as the [code mode design](codemode-design.md) describes. Only the host changes.

The change is contained: `pkg/codemode` does not depend on the runner, and `CodeExecutionContext` in [code_execute.go](../pkg/tools/code_execute.go) already takes the tool definitions and a function that performs a call. The daemon supplies a function that uses the router.

### What gets simpler

- **The ownership protocol goes away.** Today a runner registers every script call with `tool.child.begin` and `tool.child.end`, two round trips before a result is used. The daemon will already own the call, so a runner tool takes one round trip and a daemon tool none, apart from hooks.
- **Daemon calls have clearer outcomes.** A built-in daemon tool cannot be left uncertain by a lost runner connection.
- **Progress is local.** The runner no longer sends repeated snapshots of the whole script, only ordinary `tool.update` messages for its own tools.

### What it costs: data transfer

Intermediate results now cross the runner link. The [current design](codemode-design.md#data-locality-and-trade-offs) keeps them local, so this was the main argument against moving.

To check it, we measured one user's saved history: 5,508 scripts making 10,552 tool calls, in the 167 conversations updated in the 30 days before this design.

| | Median | 90th percentile | 99th percentile | Largest |
| --- | --- | --- | --- | --- |
| Tool calls per script | 1 | 3 | 11 | 54 |
| Result size per call | 2 KB | 19 KB | 155 KB | 498 KB |
| Results per script | 5 KB | 35 KB | 293 KB | 507 KB |
| Output chosen by the script | 2 KB | 19 KB | 43 KB | 45 KB |

Scripts read about three times what they returned: 104 MB against 35 MB in total. **That is small, and most of it crosses the link already,** because the runner sends these results for display.

These figures have limits:

- They are the saved display results, not the exact replies. They leave out structured data, which mostly affects MCP tools.
- 26 calls in 21 scripts exceeded the 512 KiB display limit and are not counted, so the largest scripts are understated.
- One user's work may not represent others'.

The same script was then run against both kinds of runner: 40 calls in sequence, 40 in parallel, and 20 that each print 40 KB. Each figure is one run on one machine.

| | Script on the runner | Script in the daemon |
| --- | --- | --- |
| 40 calls in sequence, local | 77 ms | 68 ms |
| 40 calls in sequence, 25 ms each way | 4,165 ms | 2,122 ms |
| 20 large results, local | 511 ms | 554 ms |
| 20 large results, 25 ms each way | 2,550 ms | 1,596 ms |
| Sent in total, local | 3.5 MB | 4.9 MB |
| Sent in total, 25 ms each way | 13.4 MB | 4.9 MB |

The first version sent 29 MB, because every command streamed partial output and repeated its text. Partial output is now sent at most every 100 ms, so quick calls send none, and text that the display details already contain is not sent again.

### Changes to the runner protocol

`tool.execute` drops what only scripts need, so a new negotiated capability, `scriptToolCalls`, adds:

- A request flag, set by the daemon, saying the call comes from a script. The runner then applies strict hooks, and `bash` reports exit codes and timeouts as results.
- The structured `data` in the result, under the same rules as today: at most 1 MiB, and cleared if a hook changed the result.
- The failure kind and outcome, which currently never leave the runner. Without them a script cannot tell "blocked" from "failed".

A reply stays within 2 MiB, which fits the link's 4 MiB message limit. Display details are added only if the message still fits; otherwise they are omitted and marked, as now. Structured data is used by the script and never saved to history.

### Limits and failures

| Situation | Result |
| --- | --- |
| Too many scripts at once | No limit; see below |
| Runner disconnects during a call | That call fails with an unknown outcome, and the run ends as it does today |
| Daemon extension crashes during a call | The call fails with an unknown outcome and is not retried |
| Daemon restarts | The script is lost, as today. Completed changes stay |
| User stops the run | The VM stops and every active call is cancelled |

**No limit on scripts.** An earlier version of this design made scripts wait for a free slot. That can deadlock: a script that starts an agent and waits for it holds a slot, while the agent's own scripts need one. Memory does not require a limit either. 256 MiB is a ceiling, not a reservation: 64 waiting scripts used about 160 MB in total, and about 1.3 GB when each held 10 MB of text. If a limit is ever needed, it must not count scripts that are waiting for a tool.

**Security.** The VM has no file, network, process or environment access, and gains none here. With an embedded runner it already runs inside the daemon process. With separate runners, model-written code newly runs, sandboxed, in the process that holds credentials. If that proves too great a risk, the same host interface allows moving the VM to a child process.

**Configuration.** `code_mode` keeps its meaning and stays a runner setting, so a workspace can still turn it off. Conversations without a runner use the daemon's setting.

### Taking over a runner's tool

The daemon runs `code_execute` and the project data tools itself when the runner offers them and supports `scriptToolCalls`. The runner still decides whether to offer them, so its policy applies, and an older runner simply keeps its own.

## Daemon extensions

Without these, every server-side tool would have to be built into Kodelet. A daemon extension is an ordinary extension executable with the same SDK and protocol, started by the daemon instead of a runner.

### Choosing where an extension runs

**An extension runs in one place.** Its reply to `extension.initialize` says which:

```json
{ "name": "memory", "host": "daemon", "tools": [] }
```

`host` is `runner` or `daemon`, and leaving it out means `runner`, so existing extensions are unchanged. Something needed on both sides ships as two extensions, which can share code. That avoids one package with two lifetimes, two sets of permissions and partial failures.

**Saying `daemon` does not grant access.** The daemon starts only the extensions its operator lists:

```yaml
serve:
  extensions: [memory, schedule]   # The default. Names, or absolute paths.
```

A name is looked up beside the `kodelet` executable, then on the daemon's own `PATH`. An embedded runner is still a runner: the role decides, not the process.

| Declares | Started by a runner | Started by the daemon |
| --- | --- | --- |
| `runner`, or nothing | Runs | Stopped |
| `daemon` | Stopped, without a warning | Runs, if it registers only tools |

A runner has to start an extension to read its answer, so it runs a daemon extension for a moment. The daemon therefore also says `host: daemon` in its request, and extensions start lasting work, such as a scheduler, only when they see it.

**An extension can let its user choose,** by reading a setting and answering accordingly. The protocol does not change. Memory and schedules do this with `extensions.config.<name>.host`:

- **Memory** defaults to `daemon`. A recall profile makes it default to `runner`, because daemon extensions cannot register profiles.
- **Schedules** default to `runner`, so an installed schedule service keeps working. Changing it moves no data, because both copies use the same database. A lock on that database lets only one scheduler run, so a schedule never runs twice.

**If both sides offer the same tool,** for example with an older runner that ignores `host`, the daemon's is used. The runner's is kept when scripts still run on that runner, because they can reach no other. A daemon extension never replaces a built-in tool.

### Differences from runner extensions

| | Runner extension | Daemon extension |
| --- | --- | --- |
| Found in | Repository, user and plugin folders, and `PATH` | Only the daemon's configured list |
| Lifetime | Tied to a workspace and its runs | One process, shared by all conversations |
| Call context | The workspace's folder | The conversation, its runner, and its folder there, which may be on another machine |
| Can provide | Tools, hooks, commands, UI, panel templates | Tools only, at first |
| Background work | Through leases | Allowed |

One process serves many conversations, so every call carries its own context, and extensions must not keep per-conversation state in globals. A crashed process restarts within seconds, even if no tool is called, because it may have background work. If it cannot start, its tools are missing and the daemon reports why, but conversations still work.

Hooks are left out at first because they would have to be ordered against the runner's own.

### Daemon API

Extensions need a supported way to use the daemon, or memory would still start `kodelet acp` inside it. The first version has one request, `kodelet.conversations.query`, which runs a read-only query on the conversation event log. It works only during a tool call and loses that authority when the call ends.

**Schedules still start each run through `kodelet acp`,** as their service does. That is one process per run rather than per query, and it keeps the run environment that schedules already support. Requests to start, follow and stop conversations would replace it, but they need a way to authorize work that no user is asking for at that moment. A runner-less assistant needs the same, so they are designed together.

### Trust

**A daemon extension is as trusted as the daemon.** It runs as the same operating system user, so it could read the conversation database and credentials directly. The API makes correct extensions simple; it does not contain hostile ones. Therefore:

- The daemon never searches a repository or a plugin folder, and starts only what `serve.extensions` lists.
- Agents and projects cannot add to that list. Only the operator's configuration can.
- With an embedded runner, repository extensions already run as the same user as the daemon. The list decides what gets the daemon's API and lifetime. It is not a sandbox.
- Results are treated as untrusted data, like any tool output.

### Why not reuse session extensions?

[Session extensions](extension-design.md#session-callback-attachments) already run outside the runner, with the daemon relaying messages to it. They are the wrong base here: they need a runner, end with each run, allow one attachment per conversation and cannot work in the background. Once scripts run in the daemon, passing daemon tools through the runner has no benefit.

## Conversations without a runner

The composite environment with no `RemoteEnvironment` gives a conversation that has daemon tools and code mode, but no `bash`, files, repository instructions or skills.

- It must be **requested explicitly**. A missing or offline runner stays an error for ordinary conversations, so nobody silently loses their workspace tools.
- It is saved with the conversation, and changing it later is not supported at first.
- Workspace work goes to an agent started on a runner.

An assistant would add instructions, skills and confirmation rules on top. It will read text from many conversations while being able to start agents, so it needs its own security design.

## Compatibility

Old and new versions will be mixed, because runners are upgraded separately.

| Daemon | Runner | Scripts run on |
| --- | --- | --- |
| New | New | Daemon |
| New | Old | Runner, as today, without daemon tools |
| Old | New | Runner, as today |

- The choice is made once, when a run opens, and never changes within a script.
- **Tools must not disappear during the change.** The daemon offers its project data tools only when scripts run there; otherwise the runner's versions stay. A run never has both.
- With an old runner, daemon extension tools are available as direct calls in `on` and `off` modes. In `only` mode they are unavailable, and the daemon says to upgrade the runner.
- The runner VM and the `tool.child.*` methods are removed after a deprecation period announced in the release notes.
- Saved script results keep their format, so older conversations display unchanged.

## Alternatives considered

- **Keep the VM on the runner and add stubs for daemon tools.** Smaller at first and keeps large results local. But a conversation without a runner still needs a VM in the daemon, so we would maintain two hosts and two call paths. The measurements do not justify that.
- **Choose the VM's location per script.** The model or router would have to predict which tools a script uses, and mixed scripts would still need both paths.
- **Build memory and schedules into the daemon.** Reasonable for memory, a thin layer over data the daemon owns. It does not help schedules' own state or anyone else's tools.
- **Leave extensions on the runner and only give them a daemon API.** This would remove the `kodelet acp` processes, but the tools would still need a runner.
- **Extensions that declare several hosts.** Kodelet would need a rule for which copy wins, and every author would have to test both. One host per extension needs neither.

## Workstreams

The order matters: moving a tool before scripts can reach it would hide it from anyone using `code_mode: only`.

### 1. Tool boundary

**Implemented** in [control_plane.go](../pkg/agentenv/control_plane.go). The runner is still required. The composite environment, the router, combined tool lists, one permission check, and hooks around daemon tools. `reload_resources` moves onto it as the only daemon tool.

**Done when** direct calls behave exactly as before, `reload_resources` has no special case in `RemoteEnvironment.ExecuteTool`, and a test daemon tool obeys every restriction and hook a runner tool does.

### 2. Code mode in the daemon

**Implemented** in [script_host.go](../pkg/agentenv/script_host.go) and, for the runner, [script_tool.go](../pkg/runner/client/script_tool.go). The daemon script host, `scriptToolCalls`, and use of the runner VM for old runners.

**Done when** the existing code mode tests pass against both hosts, one script uses a runner tool and a daemon tool, and transfer and script time have been measured on an embedded and a remote runner.

### 3. Project data tools

**Implemented.** Move the four `project_data_*` tools to the daemon. Panel tools keep `project.call`.

**Done when** they work in every code mode with a new runner, and still work with an old one.

### 4. Daemon extensions, with memory

**Implemented** in [daemon.go](../pkg/extensions/daemon.go) and [daemon_extensions.go](../pkg/controlplane/daemon_extensions.go). The `host` declaration, `serve.extensions`, process hosting, call context and the event log query.

**Done when** memory works with no memory extension on the runner, starts no `kodelet acp` process for a query, and an extension that only a repository has is never started by the daemon.

### 5. Schedules

**Implemented** in [host.go](../extensions/schedule/host.go), as a choice. The scheduler can run inside the daemon's copy of the extension instead of a separate service.

**Done when** existing schedules survive the change, none runs twice, and the separate schedule service can be uninstalled.

### 6. Conversations without a runner

**Done when** a conversation with every runner offline can search memory, change project data and list schedules from a script, and can start an agent once a runner returns.

Workstreams 1 to 3 are useful on their own. Stop there if daemon extensions are not wanted.

## Testing

- **Same behavior from both paths:** each permission, hook, failure and cancellation case, as a direct call and from a script, for both kinds of tool.
- **Mixed versions:** every row of the compatibility table, in all three code modes.
- **Hooks:** changed input, blocked calls, removed output and a failing hook around a daemon tool, including that removed structured data never reaches the script.
- **Size:** replies at the 1 MiB, 2 MiB and 4 MiB limits, including text that grows when encoded as JSON.
- **Interruptions:** a runner lost, an extension killed and the daemon stopped in the middle of a call.
- **Load:** many waiting scripts, checking daemon memory and that other conversations stay responsive.
- **Extension context:** simultaneous calls from two conversations never see each other's identity, and authority ends with the call.

## Open questions

1. **Should runner hooks see daemon tool calls?** Recommendation: yes, as described, so that moving a tool never weakens a policy. The cost is extra round trips for runners with tool hooks.
2. **Should agent tools move too?** Recommendation: yes, but review the subagent extension first. It keeps its state on the runner, and its source was not read for this design.
3. **Should schedules run in the daemon by default?** Recommendation: later, once daemon hosting has been used for a while. Until then the setting is there for those who want it.
