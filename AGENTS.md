# Working on Kodelet

Kodelet is an agentic coding CLI: Go backend in `cmd/kodelet/` and `pkg/`, React/TypeScript UI in `pkg/webui/frontend/`.

Repositories share web plugins in `web-plugins/<name>/`; after approval, `plugin add` builds any that name source files (`pkg/webplugins/build.go`) and uploads them to the daemon, which never builds. Only explicitly installed daemon web plugins supply themes and components in signed-in chat. Cache palette values, never plugin CSS or code. Keep runner extensions limited to sandboxed result cards and host-drawn controls. See [the web plugin guide](docs/web-plugins/README.md), `pkg/webplugins/` for storage and `pkg/webui/frontend/src/plugins/api.ts` for the versioned contract.

`source.go` embeds what agents read. `kodelet web-plugin source` writes out the plugin guide and the code that it points to, and runners install `skills/kodelet` into `~/.kodelet/skills` when they start. If the guide points to a new path, or the skill has a new example, name it there and in the Dockerfiles and `.dockerignore`.

`kodelet web-plugin check` tries a plugin on a temporary server with a scripted model (`pkg/webplugins/trial`). The slot types, `plugins.css` classes and whatever else the guide says to rely on are a contract with installed plugins. The guide says only what the code can't: rules for a slot or an option go beside its type in `api.ts`. Before and after changing the guide, `check` or the plugin API, run the [web plugin evals](evals/web-plugins/README.md), which use model quota.

Workspace panels are web plugin views, not project panel templates. A panel or slot can use an approved `runnerRpc` binding to call an exact global extension on the selected runner. Only `workspace.service.call` delegates that binding to the same plugin's service for one request; ordinary service calls, agent tools and turns stay separate. See the [design](docs/workspace-panels-and-runner-rpc-design.md). Run `mise run files-test` for the [Files example](docs/web-plugins/files/README.md).

The single `kodelet-command-ui` companion serves `source` and `check` for both `web-plugin` and `panel`. Keep the latter on the same sandbox as `panel_check` in `pkg/panels`. The panel source export includes the embedded guide and runtime files from `source.go` and a runnable example in `cmd/kodelet-command-ui/panel-source/`.

The [panel authoring evals](evals/panels/README.md) cover project panels and extension templates. They share the trial runner in `evals/lib/` with the web plugin evals. After building, check the graders with `node --test evals/panels/grade.test.mjs` without model quota. Agent trials and visual judging use quota; extension submissions run as your OS user.

Optional web plugin services require a separate daemon opt-in, and an administrator install with a bearer credential and `--trust`. Keep identity and service resolution on the daemon, and plugin state in the service, not the core database. Keep Node-only `kodelet/service` out of the browser graph. Run `mise run jeeves-test` to build and test the [Jeeves example](docs/web-plugins/jeeves/) (Node 22.13+). After raising `VERSION.txt`, run `mise run jeeves-bump`; CI checks the pin.

SDKs live in `sdk/typescript/` and `sdk/go/`. Keep their wire types aligned with `pkg/extensions` and `pkg/acp`.

The [browser SDK](sdk/typescript/README.md#browser-sdk) (`kodelet/web`) and Node SDK share `host-core.ts` and `runtime-core.ts`. Keep the `sdk/typescript/src/web.ts` import graph browser-safe. The Web UI builds against that source via TypeScript, Vite and Vitest aliases; its chat transport and wire types live in `sdk/typescript/src/web/`. Test both the SDK and frontend when changing them. Only trusted browser code supplies live callbacks; the runner supplies data, not code.

Conversation `session` settings are immutable after creation. Keep instructions separate from transcript text, include only display metadata in summaries, and intersect saved tool restrictions with each turn's policy. Live SDK extensions are attached separately and are not persisted as executable code.

`sdk/go/`, `extensions/mcp/`, `extensions/schedule/`, and `extensions/memory/` are separate Go modules, excluded from root `./...` checks. Keep MCP dependencies out of the core and SDKs; see the [MCP guide](skills/kodelet/references/mcp.md). The [schedule extension](extensions/schedule/README.md) and [memory extension](extensions/memory/README.md) ship with releases like the MCP extension.

The daemon projects saved conversations into a separate read-only SQL event log (`pkg/conversations/eventlog`, `conversation-events.db` beside `storage.db`); `_conversation/query` and `kodelet conversation query` read it, and the memory extension exposes it to agents. Keep its schema in step with `eventlog.Schema` and the memory extension's tool descriptions; it is a cache, so bump `schemaVersion` or `ProjectionVersion` instead of writing migrations.

Every way of creating a conversation must record its project; children and forks inherit their source's. The project tools' descriptions and `ProjectInstructions` must never contain anything that changes, or they break the prompt cache.

TUI audio uses `audio/` (Rust) and `pkg/audio/` (Go IPC); see [audio/README.md](audio/README.md) for local build/test tasks.

The optional [clipboard helper](clipboard/README.md) is a separate Go module excluded from root `./...` checks. Keep native clipboard dependencies there, not in the TUI.

Opt-in code mode uses a QuickJS/WASM runtime and tool catalog in `pkg/codemode/`. Scripts run in the daemon (`pkg/agentenv/script_host.go`) and call runner tools through `tool.execute`. The embedded runtime's pins and licenses are in `pkg/codemode/runtime_wasm_provenance.md`. `mise run code-generation` installs its locked npm dependency and generates the gitignored WASM alongside the frontend; `mise run codemode-generation` generates only the runtime. No external JavaScript runtime is required by the compiled binary. See [the code-mode design](docs/codemode-design.md) for lifecycle and authorization boundaries.

Tools that belong to central state run in the daemon through `ControlPlaneEnvironment` (`pkg/agentenv/control_plane.go`), which wraps the runner's environment, routes calls by placement and applies the runner's tool hooks. Extensions that declare `host: daemon` run there too (`pkg/extensions/daemon.go`); it finds installed ones like a runner, but never a workspace's own. See the [control-plane tools design](docs/control-plane-tools-design.md).

## Conventions

- Use `github.com/pkg/errors` (`errors.Wrap`/`Wrapf`) rather than `fmt.Errorf` for stack traces.
- Use `pkg/logger` for diagnostics and `pkg/presenter` for user-facing CLI output.
- `db.Open` returns separate SQLite pools: use `Writer` for writes and transactions that read before writing (they begin `IMMEDIATE`), and `Reader` for reads, including read-only transactions. Reader connections reject writes, including `... RETURNING` statements. Inside a `Writer` transaction, pass the `tx` rather than calling `Writer` again, which would wait forever for its only connection.
- Open one `db.DB` per process where it starts (the control plane's `NewServer`) and pass it to stores and threads; they never open or close the database themselves. In tests, use `pkg/db/dbtest`.
- Write tests with testify assertions in Go and Vitest in the frontend.
- Prefer raw multiline strings for embedded scripts and configuration fixtures; split dense Go literals and calls across lines instead of packing multiple operations onto one line.
- Update documentation when changing the CLI interface.
- Keep Markdown prose paragraphs on one source line.
- Use sentence case in the Web UI; no all-caps copy or CSS `text-transform: uppercase` except codes and established acronyms.
- Support Linux/macOS on amd64/arm64 only unless explicitly asked otherwise.
- Do not add token environment or argv scrubbing: agents and tools share the trusted process environment, so selective scrubbing is not a security boundary.
- After editing `pkg/webui/frontend/src/assets/logo.svg`, run `mise run frontend-icons` and commit the PNGs in `pkg/webui/frontend/public/assets/`.

## Checks

Use `mise` tasks. For code changes, run the relevant lint and tests:

| Area | Lint | Tests |
| --- | --- | --- |
| Go | `mise run lint` | `mise run test` |
| Frontend | `mise run frontend-lint` | `mise run frontend-test` |
| TypeScript SDK | `mise run sdk-test` | `mise run sdk-test` |
| Go SDK | `mise run sdk-go-lint` | `mise run sdk-go-test` |
| MCP extension | `mise run mcp-lint` | `mise run mcp-test` |
| Schedule extension | `mise run schedule-lint` | `mise run schedule-test` |
| Memory extension | `mise run memory-lint` | `mise run memory-test` |
| Clipboard helper | `mise run clipboard-lint` | `mise run clipboard-test` |

`mise run sdk-acceptance` checks TypeScript and Go SDK process boundaries.

## Read as needed

- [Kodelet skill](skills/kodelet/SKILL.md): CLI usage, configuration, recipes, skills, extensions, and SDK references.
- [Manual](docs/MANUAL.md): full user-facing documentation.
