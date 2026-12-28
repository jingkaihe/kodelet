# Control-plane tools design

## Status

Implemented December 28, 2026, except [conversations without a runner](#next-conversations-without-a-runner). It builds on the [daemon-first](daemon-first-design.md), [runner](runner-design.md) and [code mode](codemode-design.md) designs. "Daemon" and "control plane" both mean `kodelet serve`.

## Why

The daemon owns conversations and the agent loop, but almost every tool had to go through the runner.

- **Scripts could call only runner tools.** Project data tools therefore ran on the runner and called back to the daemon that owns their data.
- **Each server-side feature found its own way back.** The memory extension started a `kodelet acp` process for every query, and schedules needed a separately installed service.
- **Nothing worked without a runner,** which rules out an always-available assistant.

So every tool now has one home, scripts run in the daemon, and the daemon can host extensions. The model sees one catalog and is never told where a tool runs:

```js
const diff = await tools.bash({ command: "git diff", description: "Read the diff", timeout: 30 }); // runner
const past = await tools.memory_search({ query: "retry logic" });                                  // daemon
```

Not goals: one conversation using several runners, extensions that run partly on each side, or containing a malicious daemon extension.

## Where a tool runs

**A tool runs where its state lives.** If it needs the workspace, the runner's network or a program on that machine, it is a runner tool. If it reads or changes what the daemon stores, it is a daemon tool. A tool that seems to need both is split into two.

| Runner | Daemon |
| --- | --- |
| `bash`, file, patch and search tools, `view_image`, `browser`, `web_fetch` | `code_execute`, `reload_resources` |
| `skill`, MCP and repository extensions | `project_data_*` |
| `panel_*`, which use workspace files or Chrome | `memory_*`, `schedule_*` |
| Agent and agent-message tools, until reviewed | |

[`ControlPlaneEnvironment`](../pkg/agentenv/control_plane.go) wraps the runner's environment and routes each call, whether it comes from the model or a script.

- **Tool list.** The daemon adds its tools to the runner's manifest when a run opens. The list is sorted and fixed for the run, which keeps prompt caches stable.
- **Settings.** Code mode is a runner setting, so the daemon runs `code_execute` only when the runner offers it. It offers its other tools itself, whatever the runner's version.
- **Permissions.** Request, recipe, `agent.init` and runner restrictions apply to daemon tools too. The conversation, project and runner come from the daemon, never from a tool's input.
- **Same name twice.** A daemon extension only adds tools. A runner whose own extension offers the same one keeps it, so a runner can opt out and older runners work as before. `reload_resources` is reserved, so a clash fails visibly.
- **Hooks.** The runner's `tool.call`, `tool.update` and `tool.result` hooks run around daemon tools through `lifecycle.dispatch`, so moving a tool never bypasses a policy. The manifest says whether anyone handles them, which saves the round trips when nobody does.

[Code mode, section 4](codemode-design.md#4-where-scripts-run) covers how scripts run.

## Daemon extensions

A daemon extension is an ordinary extension executable, with the same SDK and protocol, started by the daemon. The [manual](MANUAL.md#extensions-in-the-server) covers setup, and the [extension reference](../skills/kodelet/references/extensions.md#where-an-extension-runs) covers writing one. The code is in [daemon.go](../pkg/extensions/daemon.go) and [daemon_extensions.go](../pkg/controlplane/daemon_extensions.go).

**An extension runs in one place,** which its reply to `extension.initialize` declares:

```json
{ "name": "memory", "host": "daemon", "tools": [] }
```

- **`host` is `runner` or `daemon`,** and `runner` if left out. The other side stops the extension and says nothing. Something needed on both sides ships as two extensions.
- **The daemon finds installed extensions as a runner does,** in the user's extension and plugin folders and on `PATH`, and `extensions.allow` and `deny` apply. It skips a repository's own, because cloning one must not add an extension to every conversation.
- **The request says `host: daemon` too.** Each side must start an extension to read its answer. So extensions begin lasting work, such as a scheduler, only when they see it, and the MCP extension then starts no servers. Each daemon extension becomes available as soon as it answers, so a slow one delays no other.
- **A reload replaces them all at once,** once every new copy has answered, and changes nothing if one fails, because every conversation shares them. A tool finds the current copy when it is called, so a conversation in the middle of a run moves to it. The old copies stop when their calls finish.
- **Users can choose the host** if the extension reads a setting and answers accordingly, as memory and schedules do. Both prefer the daemon, and fall back to the runner when their settings need it. A lock on the schedule database lets only one scheduler run, so moving it never runs a schedule twice.

| | Runner extension | Daemon extension |
| --- | --- | --- |
| Lifetime | Tied to a workspace and its runs | One process for all conversations, restarted if it exits |
| Call context | The workspace's folder | The conversation, its runner, and its folder there, maybe on another machine |
| Can register | Anything | Only tools. Hooks would have to be ordered against the runner's |
| Background work | Through leases | Allowed |

**The API has one request,** `kodelet.conversations.query`, a read-only query on the conversation event log. It works only during a tool call. Schedules still start each run through `kodelet acp`: starting work that no user is asking for needs its own authorization, which belongs with the next step.

**A daemon extension is as trusted as the daemon.** It runs as the same user, so it could read credentials and every conversation. That is no more than the built-in runner already gives installed extensions, so installing one is enough.

## Compatibility

Runners are upgraded separately from the daemon. Scripts need both sides to support `scriptToolCalls`; otherwise code mode is off for that run and the model gets the tools directly, even in `only` mode.

A new runner leaves memory and schedules to the daemon, so with an older daemon they are unavailable unless their `host` is `runner`.

## Alternatives considered

- **Keep scripts on the runner and add stubs for daemon tools.** A conversation without a runner would still need scripts in the daemon, so there would be two hosts and two call paths. We had that briefly, for older runners, and removed it: it was most of the complexity.
- **Build memory and schedules into the daemon.** That does not help anyone else's tools.
- **Leave extensions on the runner and give them a daemon API.** The tools would still need a runner.
- **Reuse session extensions.** They need a runner, end with each run and cannot work in the background.

## Next: conversations without a runner

A conversation with daemon tools and code mode, but no `bash`, files, repository instructions or skills.

- It must be **requested explicitly**. A missing or offline runner stays an error elsewhere, so nobody silently loses their workspace tools.
- Workspace work goes to an agent started on a runner, which needs an API to start, follow and stop conversations. Schedules can then use it as well.
- An assistant built on this will read text from many conversations while being able to start agents, so it needs its own security design.

**Done when,** with every runner offline, a script can search memory, change project data and list schedules, and can start an agent once a runner returns.

Still open: whether agent tools should move to the daemon, after reviewing the subagent extension.
