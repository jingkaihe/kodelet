# Working on Kodelet

Kodelet is an agentic coding CLI: Go backend in `cmd/kodelet/` and `pkg/`, React/TypeScript UI in `pkg/webui/frontend/`.

SDKs live in `sdk/typescript/` and `sdk/go/`. Keep their wire types aligned with `pkg/extensions` and `pkg/acp`.

`sdk/go/`, `extensions/mcp/`, `extensions/schedule/`, and `extensions/memory/` are separate Go modules, excluded from root `./...` checks. Keep MCP dependencies out of the core and SDKs; see the [MCP guide](skills/kodelet/references/mcp.md). The [schedule extension](extensions/schedule/README.md) and [memory extension](extensions/memory/README.md) ship with releases like the MCP extension.

The daemon projects saved conversations into a separate read-only SQL event log (`pkg/conversations/eventlog`, `conversation-events.db` beside `storage.db`); `_conversation/query` and `kodelet conversation query` read it, and the memory extension exposes it to agents. Keep its schema in step with `eventlog.Schema` and the memory extension's tool descriptions; it is a cache, so bump `schemaVersion` or `ProjectionVersion` instead of writing migrations.

Projects live in `pkg/projects`; routes and defaults for new conversations are in `pkg/controlplane/projects.go`. Membership is a separate table, not conversation metadata, which a running thread would overwrite. Any new way of creating a conversation must record it, and a child or fork inherits its source's.

Project data (`pkg/projects/data_store.go`) is changed only through `Store.changeData`, whose revision becomes the version of everything saved, and announced with `projectWatchers.publish`. The tools in `pkg/tools/project_data.go` run on the runner and forward to `HandleRunnerProjectRequest`, which takes the tool, project and author from the active tool call. Their descriptions and `ProjectInstructions` must never contain anything that changes, or they break the prompt cache.

Panels are untrusted pages. `pkg/panels` builds the sandboxed document and its policy; never add `allow-same-origin` there or in `ProjectPanelView.tsx`. `pkg/panels/bridge.js` runs in the panel and has two counterparts that must match it: `features/panels/panelHost.ts` in the Web UI and `pkg/panels/check.html` for `panel_check`. No agent tool may approve sites. Set `KODELET_BROWSER_TEST_EXECUTABLE` to an installed Chrome to run the panel tests that need one.

TUI audio uses `audio/` (Rust) and `pkg/audio/` (Go IPC); see [audio/README.md](audio/README.md) for local build/test tasks.

The optional [clipboard helper](clipboard/README.md) is a separate Go module excluded from root `./...` checks. Keep native clipboard dependencies there, not in the TUI.

Opt-in code mode uses a runner-local QuickJS/WASM runtime and tool catalog in `pkg/codemode/`, with shared execution and child ownership in `pkg/runner/`. The embedded runtime's pins and licenses are in `pkg/codemode/runtime_wasm_provenance.md`. `mise run code-generation` installs its locked npm dependency and generates the gitignored WASM alongside the frontend; `mise run codemode-generation` generates only the runtime. No external JavaScript runtime is required by the compiled binary. See [the code-mode design](docs/codemode-design.md) for lifecycle and authorization boundaries.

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
