# Kodelet

## 0.11.1

Cancelling a [runner call](docs/web-plugins/README.md#call-a-runner-extension) from a web plugin no longer waits 150 ms for the extension to respond. The TypeScript and Go SDKs now confirm the cancellation as soon as the handler stops. Update the SDK in your extension to get this.

The [Files example](docs/web-plugins/files/README.md)'s runner companion now uses the TypeScript SDK, and needs Node.js 22+ and npm instead of Python. Existing Python installs keep working.

## 0.11.0

[Web plugins](docs/MANUAL.md#trusted-web-plugins) can now add [workspace panels](docs/web-plugins/README.md#add-a-workspace-panel) beside Terminal and Browser. With an administrator's approval, they can also [call an extension](docs/web-plugins/README.md#call-a-runner-extension) on the selected runner, directly or through the plugin's service. Try the [Files example](docs/web-plugins/files/README.md) to browse, search, and preview a runner's working directory.

`kodelet panel source` and `kodelet panel check` let you build and test [project panels](docs/MANUAL.md#panels) locally without publishing them. Panels can also opt into Kodelet's own layout and controls.

**Upgrade:** Update runners as well as the daemon to use runner calls. `kodelet-command-ui` replaces `kodelet-command-web-plugin`; the installer and Linux packages include it, but manual installs need to download it.

## 0.10.2

In [code mode](docs/MANUAL.md#tool-calls-as-code), Kodelet could appear frozen for minutes while `gpt-6.3-astra` filled a tool call with whitespace. To prevent this, GPT-5 and GPT-6 models on OpenAI and Codex now write scripts as plain JavaScript instead of JSON. Existing conversations resume as before.

Updated `golang.org/x/text` in the schedule extension to fix a high-severity security alert.

## 0.10.1

Administrators can install [web plugins](docs/MANUAL.md#trusted-web-plugins) from GitHub and turn them on or off in the sidebar. `--trust` now also approves the plugin’s service.

`kodelet web-plugin check` tests plugins in Chrome, and `kodelet web-plugin source` exports the guide and code for your version. Global plugins can now add [CLI commands](docs/MANUAL.md#cli-commands-from-plugins).

Fixed security issues in OpenTelemetry and Web UI development tools.

## 0.10.0

Added [projects](docs/MANUAL.md#projects), which group conversations and give new ones a default runner, folder, model profile, and runner profile. Manage them with `kodelet project` or in the Web UI, and start in one with `--project`. Agents in a project can keep [shared data](docs/MANUAL.md#project-data) and build sandboxed [panels](docs/MANUAL.md#panels), such as a task board, that open beside your chats.

Added [trusted web plugins](docs/MANUAL.md#trusted-web-plugins), which let administrators add themes, change chat controls, and connect optional services for everyone on a daemon. The TypeScript SDK adds `kodelet/web` for browsers and `kodelet/service` for plugin services.

Memory and schedules now [run in the server](docs/MANUAL.md#extensions-in-the-server) by default, so schedules no longer need a separate service. `/reload` restarts the server's extensions too.

The TUI adds a `copy` button when you hover over a message, and fast scrolling no longer delays input. The Web UI sidebar can load older chats, and switching chats quickly no longer lets a late response from the previous chat interfere.

**Upgrade:** Update the daemon and runners together; code mode is off while their versions differ. If you installed the schedule service or keep schedules on a separate runner, see the [schedule upgrade notes](extensions/schedule/README.md#upgrading-from-097-or-earlier).

## 0.9.7

macOS release binaries are now signed with a Developer ID certificate and notarized by Apple, so macOS no longer blocks browser downloads as unverified software. This covers `kodelet`, the MCP, schedule, and memory extensions, `kodelet-clipboard`, and the Apple silicon `kodelet-audio` helper.

The `kodelet pr` command and the built-in `github/pr` recipe have been removed; ask the agent instead, for example `kodelet run "create a draft pull request against main"`.

## 0.9.6

The TUI and Web UI now fold finished thoughts and tool calls between agent messages into one summary, such as `Used 5 tools · had 2 thoughts`, with line changes and any failed, blocked, cancelled, or unknown calls. Running steps and generated images stay visible, and steps you open stay open when the conversation reloads.

Fixed `bash` ignoring its timeout and cancellation when a background process kept the command's output open after the shell exited.

Fixed reloaded conversations showing agent text after the tool calls it introduced.

Updated `jsdom` to fix a high-severity `parse5` security issue in the Web UI development tools. Released builds were not affected.

## 0.9.5

Added `gemini-helium` with `minimal` thinking support and changed the default Google Gemini model from `gemini-3.8-flash` to `gemini-4-neon`. Built-in Google models without `minimal` fall back to `low` when `reasoning_effort: minimal` is requested; other models receive it unchanged.

Upgraded `google.golang.org/genai` from `v1.81.0` to `v1.85.0`.

## 0.9.4

Added `claude-opus-5-6` (now the Anthropic default in `kodelet setup`) and `claude-sonnet-5-6`, with an automatic retry when the API rejects earlier thinking.

## 0.9.3

OpenAI Go SDK v4.12.0 shrinks Kodelet by about 7% on Apple silicon. Vite 8.3.7 and updated `semver` packages fix security issues in the Web UI development tools.

## 0.9.2

Internal cleanup of `kodelet chat` and the Web UI, with no behavior changes. The TUI drops its unused local execution code, including the deprecated `tui.Config.Remote` field.

Anthropic, Google Gemini, and OpenAI (Chat Completions and Responses) now share one agent loop and common code for saving conversations and exporting transcripts. No configuration changes or conversation migrations are required.

## 0.9.1

Added [persistent reasoning](docs/MANUAL.md#persistent-reasoning) for `gpt-6.3-astra` on Codex: the model keeps working on a task and checking its results for up to 24 hours per message. Select `persistent` with `Ctrl+Y`, in the Web UI effort picker, or with `--reasoning-effort persistent`.

Added `gpt-6.3-astra` for OpenAI and Codex. Voice calls on OpenAI API profiles now default to `gpt-realtime-2.1`.

Added `clock_now` and `clock_sleep` so agents can check the time and wait up to 10 minutes without busy polling; steering ends a wait early. They are on by default for OpenAI; set [`clock_tools`](docs/MANUAL.md#clock-tools) to `on` to enable them for Anthropic and Google, or `off` to disable them. If you use a tool allowlist, add the clock tools you want.

The TUI and Web UI now show when a tool call was blocked, cancelled before it ran, or has an unknown outcome.

Fixed recipe and extension tool restrictions being applied inconsistently, and OpenAI Responses turns losing finished parallel tool results when another call was interrupted.

**Upgrade:** The clock tools require updated runners, and persistent reasoning requires an updated daemon.

## 0.9.0

Added **Start fresh chat** to the Web UI's sidebar **•••** and tab **▾** menus. It opens an empty chat with that conversation's runner, runner profile, [working directory](docs/MANUAL.md#workspace-bound-runners), model profile, model, and reasoning effort, ready to adjust before you select **Start**. Unlike **Copy**, it does not bring the transcript along. If the runner no longer exists, the new chat uses the default runner and leaves the directory blank.

Working directory suggestions now rank exact and prefix matches above substring and fuzzy ones, and list visible directories before hidden ones, so `kode` suggests `kodelet` before `.kodelet`. The list stays open and keeps its highlighted entry while you type instead of blanking until the next response, and the first Escape closes the list rather than the dialog.

Conversation menu items no longer wrap, and the tab menu drops the repeated title and breaks long paths between directories.

**Upgrade:** The new suggestion ranking requires updated runners.

## 0.8.42-beta

Added the [Google Gemini provider](docs/MANUAL.md#google-gemini) (`provider: google`) for the Gemini API, Vertex AI, and compatible gateways, with built-in pricing for `gemini-3.8-flash` (default), `gemini-4-hydrogen`, `gemini-4-neon`, and `gemini-4-carbon`. Other Gemini 3 and later models also work; Gemini 2.5 and earlier are not supported.

Supports `reasoning_effort` thinking levels (`low`, `medium`, `high`, plus `xhigh` on Neon and Hydrogen), thought summaries, parallel tool calls, image input (converting GIFs to PNG in `view_image`), and `google` provider support across the CLI, Web UI, extensions, and SDKs.

## 0.8.41-beta

Added the [memory extension](extensions/memory/README.md) so agents can recall past work from saved conversations, including tool output, errors, and history compacted out of context. `memory_search` returns ranked matches with excerpts and transcript positions, `memory_query` runs read-only SQL, and the opt-in `memory_recall` delegates broader questions to an agent that cites its sources. The standalone installer and Linux packages include the extension.

Added [`kodelet conversation query`](docs/MANUAL.md#conversation-management), TypeScript `queryConversations()`, and Go `QueryConversations` for read-only SQL over the same event log. The server stores full event content in a rebuildable `conversation-events.db` beside `storage.db`. Queries have time and output limits, and integers outside JavaScript's safe range are returned as decimal strings to preserve their exact values.

The Web UI shows memory query results as tables or transcript entries. Wide tables scroll without widening the conversation, and code mode provides typed results for memory tools.

Fixed saved OpenAI Responses history showing expanded recipe text instead of the slash command the user typed.

**Upgrade:** The memory extension and conversation queries require an updated daemon and CLI. The memory extension also needs `kodelet` on the runner's `PATH`.

## 0.8.40-beta

Reduced database writes for long conversations. SQLite now stores messages and tool results in separate rows and saves new or changed entries without rewriting the entire history. Existing conversations remain readable without manual conversion. Opening an individual tool result or checking a saved conversation name no longer requires loading the full transcript.

Reduced server memory use by no longer loading runner manifests at startup and releasing them from memory when runs finish. Background image cleanup now skips references already verified against the saved conversation.

Updated the Web UI to React Router 8.5.3 and refreshed related dependencies.

## 0.8.39-beta

OpenAI and Codex turns using the Responses API now recover from stalled streams and dropped connections. A response that sends nothing for 5 minutes is retried, and retries wait as long as the server's `Retry-After` asks. When WebSocket retries run out, the conversation switches to HTTPS instead of failing. Requests larger than the server's WebSocket message limit go over HTTPS directly. If your network drops mid-turn, Kodelet keeps retrying until the connection returns or you stop the turn. Tune this per profile with [`openai.stream_idle_timeout` and `openai.stream_max_retries`](docs/MANUAL.md#configure-codex).

When a Responses stream fails or is stopped, the server log now records its response ID, the last event received, and how long the stream had been silent.

Fixed `kodelet chat` notifications blanking the transcript to their left.

**Upgrade:** The top-level `retry` settings no longer apply to the Responses API, which now retries up to 5 times by default instead of 2. Set `openai.stream_max_retries` in the profile to change this.

## 0.8.38-beta

Added [`kodelet server install`](docs/MANUAL.md#local-background-server) to run the local server as a launchd agent on macOS or a systemd user service on Linux. The service starts at login, restarts after failures, and reads your login shell environment. Remove it with `kodelet server uninstall`.

The local server now defaults to `http://127.0.0.1:1428`. If that port is taken, set `serve.port` to another port, or to `0` to keep the previous behavior of picking a free port. Local clients can also reuse a foreground `kodelet serve --skip-auth` without a token.

Added [`kodelet-extension-schedule daemon install`](extensions/schedule/README.md#run-the-daemon) to install the scheduler as a user service on macOS or Linux. Scheduled runs use your login shell's environment by default; use `daemon env` to inspect it without exposing credential values. If you manage the daemon yourself, switch to `daemon run`; the bare `daemon` command still works but is deprecated.

Fixed the `kodelet chat` composer moving up and leaving blank rows below it after running `/stop` or `/sessions`.

## 0.8.37-beta

Added the [schedule extension](extensions/schedule/README.md) for running agent instructions on a recurring schedule. Ask an agent to set up, change, or remove schedules, and keep `kodelet-extension-schedule daemon` running to start them on time; each run appears as a new conversation. It is included in the standalone installer and Linux packages.

The Go and TypeScript SDKs can now check on a conversation and stop it without opening a session. `GetConversationStatus` (Go) and `getConversationStatus()` (TypeScript) return whether its latest turn is still running, has finished or failed, along with its reply and token usage. `StopConversation` and `stopConversation()` stop a running turn, which is useful for cleaning up work left behind by a crashed process. `SearchConversations` and `searchConversations()` search saved conversations like `kodelet conversation search`, and `GetConversation` and `getConversation()` read a transcript as Markdown or messages, so extensions no longer need to shell out to `kodelet conversation`.

Go and TypeScript extensions can now register tools and profiles based on their configuration, with `OnInitialize` and `onInitialize()`, and TypeScript handlers can read it as `ctx.config`. In the TypeScript SDK, `ExtensionHost.initialize()` and the test harness's `initialize()` now return promises, so tests need to `await` them.

## 0.8.36-beta

TUI clipboard paste now uses a separate `kodelet-clipboard` executable. The standalone installer and Linux RPM and deb packages include it; other installations can use the [matching helper release](clipboard/README.md#install).

Removed the macOS `Cmd+B` paste shortcut, which terminals such as iTerm2 never deliver to the TUI. Use `Ctrl+V`.

## 0.8.35-beta

Added [clipboard image paste](docs/MANUAL.md#terminal-chat-tui) to `kodelet chat` with a local runner: `Ctrl+V` (or `Cmd+B` on macOS) inserts the image's temporary path, or Finder files' original paths.

Raised the local `view_image` input limit from 5 MiB to 32 MiB before resizing.

## 0.8.34-beta

Added [inline image previews](docs/MANUAL.md#terminal-chat-tui) for tool results and replies in `kodelet chat` on Kitty, Ghostty, and iTerm2.

Made Markdown links in terminal chat replies clickable and resolved relative Kodelet image links against the connected server.

## 0.8.33-beta

Fixed avoidable Anthropic prompt cache misses by keeping tool schemas identical across requests, including during native context compaction.

Changed GitHub release automation to run GoReleaser jobs one at a time.

## 0.8.32-beta

Improved GPT-6.2 prompt caching on the OpenAI and Codex platforms by sending the system prompt as the leading developer message instead of top-level `instructions`, which the Responses API now appends after the input, outside the cached prefix, billing the system prompt as uncached input on every request. Other Responses API platforms still use `instructions`.

Fixed Responses API remote compaction to use the same processed system prompt as the next turn, including extension `agent.init` changes, so compaction requests share its cached prefix. Compaction also no longer counts the system prompt twice when trimming input to the context window.

## 0.8.31-beta

Added OpenAI GPT-6.2 Astra and Sol (`gpt-6.2-astra`, `gpt-6.2-sol`) on the OpenAI and Codex platforms, with standard and fast-tier pricing and automatic Responses API routing.

Enabled `original` image detail for `view_image` on GPT-6.2 Astra and Sol, GPT-6.1 Sol, GPT-6 Sol, and GPT-6 Luna.

Update Codex context windows: GPT-6.1 Sol is now 500K tokens and the GPT-5.6 family is now 272K tokens.

## 0.8.30-beta

Fixed Anthropic requests failing as conversations accumulate images by automatically fitting images from messages and tool results to request-specific dimension and base64 size limits, including during context compaction.

Improved image resizing to preserve compact paletted and grayscale formats, and retain GIF canvas size and transparency.

## 0.8.29-beta

Added Claude Fable 5.2 and Mythos 5.2 (`claude-fable-5-2`, `claude-mythos-5-2`) with `fable-52` and `mythos-52` sample aliases. They use always-on adaptive thinking, so `reasoning_effort: none` is rejected.

Added `browser.max_sessions` (default 32, was 4) and `terminal.max_sessions` (default 256, was 8) runner settings. Deleting a saved conversation now also stops its terminal and browser sessions on its runner.

Changed `file_write` to create missing parent directories.

Fixed remote `kodelet commit` disabling extensions. Updated the Anthropic SDK and OpenTelemetry, resolving Dependabot vulnerabilities.

**Breaking change:** Removed bash command restrictions: `allowed_commands`, `KODELET_ALLOWED_COMMANDS`, `--allowed-commands`, recipe `allowed_commands`, the SDK `allowedCommands` option, and the banned-command list (`cd` is now allowed). Existing `allowed_commands` config entries are ignored, not enforced.

**Upgrade:** Remove these settings and use `allowed_tools` to limit what an agent can call.

## 0.8.28-beta

Made daemon `profile:` and `profiles:` optional. Without a selection, new conversations use the first visible profile alphabetically, including extension-registered ones, so extension-only setups need no model configuration. See [profile selection](docs/MANUAL.md#default-profile-selection).

## 0.8.27-beta

Added reasoning-effort changes between conversation turns in the TUI (`Ctrl+Y`), Web UI, and resumed requests, including Web UI voice turns. Model and profile remain locked.

Fixed extension-profile tool-mode selection and active profile identity. Invalid profile settings now disable only the affected profile, with clear diagnostics, without blocking unrelated profiles.

## 0.8.26-beta

Improved built-in browser compatibility with sites that reject headless Chrome by using a desktop user agent matching the installed browser's major version and platform.

Fixed code-mode tool execution failures caused by manifest digest mismatches when browser access is not granted, including after resource reloads.

Fixed the Web UI composer remaining oversized after sending or clearing multiline text, and restored the compact layout when text fits on one line.

## 0.8.25-beta

Added a searchable Tools tab to About Kodelet in the TUI and Web UI, listing built-in tools, plugins, extensions, and skills for the selected workspace and profiles. The inventory shows descriptions, installation paths, global or local scope, disabled items, and extension startup failures without starting a model turn.

Added per-window Web UI conversation tabs above the transcript, with drag-to-reorder, running and attention indicators, a compact tab switcher, and `Alt/⌥+[` / `Alt/⌥+]` navigation. Tabs survive page reloads; closing a saved conversation's tab neither stops its run nor deletes its history.

Kept workspace panels open across conversation switches and retained unsaved chats' terminal and browser sessions until their draft tab closes. Fixed steering submissions clearing newer composer text or the wrong conversation's draft.

Moved Web UI chat events to one shared WebSocket per page, avoiding a separate HTTP stream for every running conversation. Reconnects reconcile missed turn outcomes and reload the shown conversation when idle; outcomes that cannot be confirmed are reported as errors rather than success. CLI, TUI, SDK, and ACP streaming remains unchanged.

Moved image artifact cleanup off server startup into a background pass, using incremental reads and bounded write transactions so cleanup no longer blocks opening storage.

Fixed Anthropic rejecting failed tool results containing images by replacing those images with text notices while retaining the error and other text output.

Fixed duplicate extension widget delivery to the approval-owning client during live voice handoffs.

**Upgrade:** Upgrade the daemon and Web UI together for the new chat event WebSocket; upgrade runners alongside clients to enable the Tools inventory.

## 0.8.24-beta

Improved SQLite concurrency with shared connections, parallel reads, and safer write transactions. Centralized database ownership and hardened startup and shutdown.

## 0.8.23-beta

Added a Context tab to About Kodelet in the TUI and Web UI, showing context-window utilization, estimated composition, code-mode status, and per-tool call counts and input/output token estimates, with color-coded usage bars.

Added live and persisted context breakdowns for Anthropic, OpenAI Chat Completions, and Responses API conversations, including Codex. Breakdowns describe the active model-visible context rather than cumulative billed usage and exclude archived history and opaque media or encrypted payloads. Thinking uses provider-reported counts when available, with a replayed-text fallback for Chat Completions; its retained context contribution remains an estimate.

Added a local `/about` command in the Web UI that opens About Kodelet without sending a model request, including during active runs and when workspace command discovery is unavailable.

## 0.8.22-beta

Added live refresh of trusted `extensions`, `skills`, and `context` settings for embedded and standalone runners, including through `/reload` and `reload_resources`. See [Reloading extensions](docs/MANUAL.md#reloading-extensions).

Preserved the last valid resource settings when trusted config becomes unreadable or invalid; explicit reload reports the error without replacing existing resources.

Fixed startup silently ignoring malformed or unreadable global config files.

Fixed `KODELET_EXTENSIONS_ENABLED=false` and other string-valued extension-disable settings not consistently enforcing restrictions.

## 0.8.21-beta

Added per-extension YAML settings under `extensions.config.<extension-id>`, delivered during initialization and refreshed on workspace resource reload.

Added structured extension `followUps` to `turn.end` and `agent.end`, with typed Go and TypeScript SDK support. Follow-ups accept `text`, optional `visibility`, and optional `key`/`revision` fields; existing `followUpMessages` remain supported. See [Extension events](docs/MANUAL.md#extension-events).

Changed `turn.end` to run after every completed model iteration and its tool results, including tool-only iterations, and allow follow-ups to continue the run. Follow-ups respect cancellation and turn limits; repeated unkeyed follow-ups can continue indefinitely with `--max-turns 0`. Runners without subscribers skip the extra turn-end round trip.

Added per-extension, per-conversation deduplication using stable keys and increasing positive revisions, preserved across turns and saved conversation resumes. With persistence enabled, accepted follow-ups are checkpointed before the next model request; a checkpoint save failure stops the run rather than continuing with unsaved input.

Attributed visible extension follow-ups in live and saved CLI, TUI, Web UI, and ACP transcripts. Visibility defaults to `visible`; `hidden` omits follow-ups from normal transcripts and `conversation show` text, Markdown, and JSON output while retaining them in model history, raw output, and conversation exports.

## 0.8.20-beta

Updated local and release builds of Kodelet and the native MCP extension to use Go's `-trimpath`, removing build-machine filesystem paths from the compiled binaries.

## 0.8.19-beta

Added a [Go SDK](sdk/go/README.md) for agent sessions and extensions, with streaming, steering, inferred schemas, and task progress. Requires Go 1.24+.

Moved the TypeScript SDK to `sdk/typescript/`; the npm package remains `kodelet`.

Enabled automatic discovery of `kodelet-extension-<name>` executables on the runner's PATH. Use trusted PATH directories or disable discovery with `extensions.discover_path: false`.

Replaced the npm MCP adapter with native `kodelet-extension-mcp`, bundled in RPM/DEB packages and standalone installs for use on runners. The bridge no longer requires Node.js; Node-based MCP servers still do.

**MCP migration:** Install the native extension, remove the old `~/.kodelet/plugins/kodelet@mcp` wrapper, and update MCP entries in extension allow/deny rules to the absolute executable path of `kodelet-extension-mcp`. Keep existing MCP configuration and OAuth credentials. Restart or reload sessions, then verify with `kodelet extension inspect mcp`. See the [MCP guide](skills/kodelet/references/mcp.md) for details and Homebrew installation.

## 0.8.18-beta

Improved Web UI terminal rendering by avoiding repeated redraws of unchanged scrollback while continuing to repaint on scrolling and new output.

Updated Storybook and its React/Vite integrations to 10.6.5 and refreshed frontend development dependencies, including a `glob` 14.0.3 override for the React docgen plugin.

## 0.8.17-beta

Added opt-in OpenTelemetry metrics for model calls, token usage, cost, and tool executions via `metrics.enabled`; see [Observability](docs/observability.md#enable-push-metrics).

Added unauthenticated `/healthz` and `/readyz` endpoints on the server port for liveness and readiness probes.

Added opt-in Go pprof profiling for `kodelet serve` and `kodelet runner start` on a separate listener, enabled with `debug.enabled` or `--debug-addr`; see [Health checks and profiling](docs/MANUAL.md#health-checks-and-profiling).

Updated `go-jose/v4` to 4.1.6 and the TypeScript SDK's transitive `@hono/node-server` dependency to 2.1.3, addressing four Dependabot alerts for denial of service, panics, and a static-path middleware bypass.

## 0.8.16-beta

Added GPT-6.1 Terra (`gpt-6.1-terra`) support for OpenAI and Codex.

Removed `openai.service_tier: flex` support.

Updated the Go toolchain and Docker build image to 1.27.3, incorporating TLS, HTTP, and X.509 security fixes, including rejection of certificate chains containing compromised eMudhra intermediate keys. Updated golangci-lint to 2.15.0 for toolchain compatibility.

**Upgrade:** Install the new binaries or rebuild and redeploy containers, then restart running instances to activate the security fixes. Updating the Go toolchain alone does not patch existing executables.

## 0.8.15-beta

Added a "Paste code" button to Web UI sign-in and runner enrollment forms, with validation and clear errors when clipboard access is blocked or the copied text is not an approval code. Pasting checks the code but does not automatically approve the request.

Fixed canceled SQLite queries leaving stale WAL snapshots that could cause subsequent writes to fail with `SQLITE_BUSY_SNAPSHOT`, by updating `modernc.org/sqlite` to v1.40.1.

Preserved SQLite settings, including busy timeouts and foreign-key enforcement, when the connection pool replaces a connection.

Changed `kodelet setup` to use `xhigh` rather than `max` reasoning effort for the generated Anthropic profile.

Fixed Web UI Vite configuration to resolve source paths using `import.meta.dirname` instead of the CommonJS-only `__dirname`.

## 0.8.14-beta

Added native context compaction for Copilot Responses API models, with summary fallback.

Replaced the Web UI's `date-fns` dependency with native date formatting.

## 0.8.12-beta

Added native Anthropic context compaction for supported models, falling back to summary compaction otherwise.

Stopped publishing the Intel macOS (`darwin-amd64`) `kodelet-audio` release binary; build it from source on Intel Macs. See [audio helper setup and platform requirements](audio/README.md).

Updated the TypeScript SDK's Zod dependency to 4.6.7 and transitive `body-parser` and `fast-uri` dependencies to 2.4.0 and 3.1.9, resolving Dependabot security alerts.

## 0.8.11-beta

Added TUI microphone dictation through `/voice` or `Ctrl+Alt+V`, with a microphone meter and transcription previews after 2.5 seconds of silence. Enter inserts the result at the original cursor without sending a message; Esc leaves the draft unchanged. Partial transcripts require explicit acceptance when recording limits or upload failures prevent a complete result.

Added TUI live voice conversations through `/talk` or `Ctrl+Alt+R`, with spoken replies and saved captions alongside agent output. Spoken requests can start or steer work using the conversation's profile and workspace. Use `/talk mute` or `Ctrl+Alt+M` to toggle the microphone, and `/talk stop` or `Ctrl+Alt+R` to end the call.

Added native `kodelet-audio` companion builds and CI checks for Linux and macOS on amd64 and arm64, with release binaries and SHA-256 checksums published through GitHub Actions and GoReleaser. TUI audio requires this optional helper on `PATH`, system Opus and GStreamer libraries, and the existing transcription or realtime configuration. See [audio helper setup and platform requirements](audio/README.md).

Fixed stale live captions overriding newer saved transcripts in the Web UI while preserving captions that arrive during a history refresh.

Updated the TypeScript SDK's transitive `ip-address` dependency to 10.7.4.

## 0.8.10-beta

Fixed frontend dependency audit vulnerabilities by updating Vitest and its UI and coverage packages to 4.1.12 and refreshing transitive dependencies.

Updated the TypeScript SDK's transitive Hono dependency to 4.13.13, resolving a Dependabot alert for a static-file middleware bypass vulnerability (CVE-2026-111757).

## 0.8.9-beta

Added live spoken progress updates for delegated work in Web UI voice conversations with OpenAI API and experimental Codex profiles. Updates arrive while the agent works, including when voice steers a task started by typing, with completion handling that avoids repeating results already delivered as progress or through another follow-up.

Broadened live voice delegation guidance to cover general-purpose tasks such as research, browsing, documents, and apps, not just coding. Follow-ups, corrections, and requests to do work next are relayed immediately with the user's constraints and requested order rather than merely acknowledged. Spoken responses favor concise summaries over reading detailed output aloud.

Fixed optional progress-update delivery failures ending otherwise usable voice calls. Slow progress delivery does not block agent execution, and queued updates are bounded so completion is not stuck behind a backlog; failure to deliver a final result still ends the call, with the agent's output preserved in the conversation.

Updated Vite to 8.3.4 and refreshed frontend dependencies.

## 0.8.8-beta

Added opt-in Web UI live voice conversations via the waveform button, `/talk`, or `Alt/⌥+Shift+R`, with voice selection, spoken replies, and saved captions. Spoken requests can start or steer coding work using the conversation's profile; work continues after hangup. `/voice` remains dictation.

Enable with `realtime.enabled: true` and `realtime.profile: <name>` using an OpenAI API or experimental Codex profile, then restart the server. See [live voice setup and requirements](docs/MANUAL.md#live-voice).

Grouped consecutive code-mode executions in the TUI and Web UI, with execution time, tool-call counts, failure summaries, and expandable script and tool details.

## 0.8.7-beta

Added opt-in Web UI microphone dictation through the microphone button, `/voice`, or `Alt/⌥+Shift+V`, with a live waveform and transcription previews after 2.5 seconds of silence. Done / Enter inserts the result into the composer without sending a message; Cancel / Esc leaves the draft unchanged. Dictation survives runner reconnects and warns before accepting an earlier preview when the final transcription fails.

Added server-side transcription using an OpenAI profile independently of the active chat profile. Enable it with `transcription.enabled: true` and `transcription.profile: <name>`, then restart the server. OpenAI API profiles default to `gpt-4o-mini-transcribe` and support a profile-level `transcription_model` override. Experimental Codex transcription uses server-side `kodelet codex login` credentials and requires omitting `transcription_model`; use an OpenAI API profile if ChatGPT denies access.

Dictation requires HTTPS or localhost and microphone permission, with recordings limited to ten minutes or 20 MiB, whichever comes first. Audio is uploaded automatically at pauses, retranscribing the whole recording so far; OpenAI API usage is billed separately from ChatGPT. Kodelet does not persist audio, but cancellation cannot retract an upload already received by the provider. TUI recording is not yet supported.

Improved Web UI performance in long conversations by avoiding full-history cloning during streaming, reusing unchanged message renders, and deferring collapsed tool and code-execution details until first opened while preserving nested fold choices.

Fixed discovered slash-command suggestions disappearing during active runs and keyboard focus escaping Web UI dialogs when Tab or Shift+Tab starts from the dialog container.

## 0.8.6-beta

Added the `agent.finished` extension lifecycle event and typed TypeScript SDK payloads, reporting the final status, reason, and optional error once per started run on a handled exit, after all continuations. It covers success, failure, cancellation, deadline expiry, and turn limits; turn limits count as success and deadline expiry counts as cancellation. Unlike `agent.end`, it cannot continue the run, and resource reload does not emit it. Abrupt process termination may prevent delivery.

Made `agent.finished` handlers independent of run cancellation, with a separate timeout capped at 30 seconds for each handler. Returned values and handler failures do not change the run outcome; sequential handlers can extend cleanup by up to 30 seconds each.

Fixed provider-side cancellation to mark remote runs as canceled even when the provider loop returns no error. Kept termination notifications consistent with recorded run failures and cleared stale errors when run closure explicitly overrides the status to success.

Added a conversation ID copy action to the Web UI workspace header for saved conversations.

Added an isolated self-test workflow for Kodelet development and improved acceptance-test daemon isolation and conversation coverage.

**Upgrade:** Upgrade runners alongside the daemon to receive `agent.finished` events with complete termination outcomes.

## 0.8.5-beta

Added `/reload` to runner-backed CLI, TUI, Web UI, and ACP conversations, refreshing installed extensions, tools, schemas, recipes, skills, context files, and workspace configuration without restarting Kodelet or starting a new conversation. Global configuration and model settings are not reloaded; compiled extensions must be rebuilt first.

Added the built-in `reload_resources` tool so agents can refresh resources after the current tool batch and continue the same run with updated tools and instructions. In-run reloads affect only the current conversation, with environment revision checks rejecting stale operations and extension events. The tool is not callable from code-mode scripts.

Blocked reloads while background workers are retained or SDK-attached extensions are present. In-run reload refusals preserve the previous resources and let the agent continue. Extensions that fail to start are skipped with a warning during `reload_resources`, allowing the agent to fix them and reload again; `/reload` reports startup failures as errors.

Added per-conversation Web UI queues for discovered slash commands submitted during an active run. Commands execute in order only after the preceding run succeeds, remain associated with their conversation when switching chats, and are discarded if the run fails, is cancelled, or completion cannot be confirmed. Other slash-prefixed text, including file paths, remains ordinary steering.

**Upgrade:** Upgrade runners alongside the daemon and clients to enable resource reloading.

## 0.8.4-beta

Added persistent Web UI terminal tabs scoped to the runner, conversation, and directory, with custom names, drag-to-reorder, pop-out synchronization, `Alt/⌥+1–8` tab selection, and `F2` renaming. Closing a tab confirms before stopping its shell and running processes, releases its session slot, and leaves other terminals and browsers untouched. Session-aware cleanup remains safe when a directory is removed, renamed, or replaced.

Added live terminal tab titles from the current directory, foreground command, and application-set titles, including shell prompt title handling for Fedora and Debian. Automatic program titles stay in memory rather than browser storage; saved tab state is pruned after 30 days of inactivity or beyond the 50 most recent workspaces.

Improved workspace terminal compatibility with bundled Ghostty terminfo, truecolor settings, and terminal metadata independent of the runner's launching terminal, falling back to `xterm-256color` when terminfo installation is unavailable.

Improved terminal-open error reporting and recovery: transient connection failures reconnect automatically, while session-limit and shell-start failures preserve the error and offer an explicit retry instead of reconnecting continuously.

Simplified Web UI workspace navigation into a persistent icon rail for terminals, changes, and browsers. Fixed `Tab` and `Shift+Tab` being intercepted by the workspace overlay instead of reaching terminal applications.

Made completed Web UI code-mode execution cards fold by default while preserving explicit user fold choices through streaming and completion.

**Upgrade:** Upgrade runners alongside the daemon and Web UI to support terminal tab scoping and cleanup.

## 0.8.3-beta

Added shared skill discovery from repository-local `.agents/skills/` and user-global `~/.agents/skills/`, with repository-local skills taking precedence and `.kodelet/skills/` overriding shared skills within each scope.

Added live nested tool output for code-mode executions in the TUI and Web UI, with consistent child status indicators and independent fold states preserved across progress updates and completion.

Added Web UI navigation shortcuts for the sidebar, terminal, conversation search, new chats, and message focus, plus a keyboard shortcuts dialog available from the sidebar or `Ctrl/⌘+/`.

## 0.8.2-beta

Added Claude Haiku 5.5 (`claude-haiku-5-5`) with adaptive thinking, `xhigh`/`max` reasoning effort, a 1M-token context window, and pricing including the long-context tier above 100K prompt tokens. Setting reasoning effort to `none` explicitly disables thinking. Added the `haiku-55` alias to the sample configuration and made Haiku 5.5 the weak model in setup-generated Anthropic profiles.

Updated the Anthropic Go SDK to v1.80.0, retaining support for Sonnet 4.5 model IDs.

Changed code-mode `bash` calls to return normal replies for nonzero exits and command timeouts rather than throwing. Scripts must check `reply.data.exitCode` and the new `reply.data.timedOut` flag; command timeouts return `exitCode: null` and `timedOut: true`, preserving partial output and a timeout notice in `reply.text` and saved full output. Cancellation, signal termination, and start failures still throw, and direct bash calls retain their existing error behavior.

## 0.8.1-beta

Added code-mode validation of successful structured tool replies against their declared `outputSchema`. Mismatches raise `invalid_output` without retrying the tool, with mismatch locations logged for tool authors; failed-tool diagnostics remain intact.

Streamlined code-mode tool signatures and shared runtime declarations, preserving input field names in abbreviated signatures. Added reply-field guidance for built-in tools only when code mode is active.

Simplified code-mode reply fields: `bash` output is in `reply.text`, with `exitCode` (null when unknown) and optional `fullOutputPath` in `reply.data`. Both `bash` and `file_read` use `reply.truncated` rather than duplicating it in structured data.

## 0.8.0-beta

Added opt-in code mode, letting the model call tools from sandboxed JavaScript scripts via `code_execute`. Enable it with `code_mode: on|only` or per run with `--code-mode`, the SDK `codeMode` option, or a profile's `code_mode`. Existing tool permissions and hooks still apply, and scripts appear as expandable cards in the TUI and Web UI. Extension tools can return `structuredContent` with an optional `outputSchema`, `group`, and `short` summary; MCP tools provide these automatically.

Improved Web UI transcript auto-scrolling and streamed Markdown rendering, keeping the view stable while responses stream in.

Fixed `file_read` reporting truncation based on file contents; truncation is now tracked explicitly.

## 0.7.4-beta

Enabled Web UI terminals, browsers, and Git diffs in a new chat's selected runner directory before sending the first message. Terminal and browser sessions keep their identity when the conversation is saved.

Scoped terminal sessions and pop-out windows to the runner, conversation, and canonical working directory, preventing separate conversations from sharing a shell even in the same directory. Pop-outs resolve saved workspace settings and handle draft directory aliases consistently.

Added runner-managed cleanup for abandoned draft terminals and browsers, including attached pop-outs. Draft sessions use a five-minute lease renewed by the owning chat page; runners reclaim expired sessions even when the UI or daemon is unreachable. Discarding a draft requests immediate cleanup, while saved conversations are exempt from draft expiry. Returning to an expired draft creates a fresh session identity without losing composer text or workspace selections.

Fixed Escape closing the Web UI terminal instead of remaining available to terminal applications.

Fixed high-severity `npm audit` alerts for `braces` (GHSA-vfj7-8cjw-p6xm) by upgrading the Web UI to Tailwind CSS 4 and daisyUI 5, which no longer depend on it. The interface looks the same in every palette.

## 0.7.3-beta

Added a welcome screen to the TUI and Web UI, configurable with `welcome_style` and `welcome_effect`.

## 0.7.2-beta

Added full-text search for saved conversations. The new `kodelet conversation search` command finds conversations by title, ID, workspace, and by what was said in them: user messages, agent replies, and the commands and files the agent worked with. Results are ranked with matching words highlighted, and support prefix matching, `"quoted phrases"`, `--cwd`, `--sort-by updated_at`, and `--json`. `conversation list --search`, the Web UI search, and the TUI picker use the same matching. Tool output is not searched. After upgrading, older conversations may take a short while to be indexed; results are flagged as incomplete until indexing finishes.

Added search to the TUI conversation picker (`/sessions` or `Ctrl+L`), including unsaved conversations in results.

Added GPT-6.1 Sol (`gpt-6.1-sol`) for the OpenAI and Codex presets, with Responses API routing, prompt-cache options, and standard, priority, and long-context pricing.

## 0.7.1-beta

Added Claude Sonnet 5.5 (`claude-sonnet-5-5`) with always-on adaptive thinking, `xhigh`/`max` reasoning effort, original-detail image viewing, a 1M-token context window, and pricing. Added the `sonnet-55` alias to the sample configuration and setup-generated Anthropic aliases.

Updated the Go toolchain to 1.27.1, golangci-lint to 2.13.2, and the Anthropic Go SDK to v1.76.0.

Fixed Dependabot security alerts by updating the SDK's transitive `ip-address` dependency to 10.7.2.

## 0.7.0-beta

Made concurrent runs across conversations standard for all runners, retaining one active run per conversation. Removed the `concurrentRuns` capability flag and "Parallel runs" About-dialog entry.

## 0.6.24-beta

Added an About Kodelet dialog to the Web UI, available from the sidebar account menu or directly from the sidebar when no account is shown. It shows the server version, build commit and date, runner details, and available workspace capabilities. `/api/status` now also reports `gitCommit` and `buildTime`.

Added an `/about` slash command to the TUI that shows the client's version, build commit, and build date alongside the connected server's address and build details, plus the selected runner's identity, version, status, and permission-aware workspace capabilities. Details scroll on smaller terminals while close and retry instructions remain visible.

Fixed blurry Web UI browser previews by rendering the shared headless Chrome session at 2x device scale and streaming full-resolution screencast frames, while keeping page layout and pointer input mapped to CSS pixels.

## 0.6.22-beta

Added automatic token refresh for `kodelet auth login` sign-ins, using one-hour rotating access tokens within a fixed 14-day session. Configure the lifetime with `serve.oidc.cli_session_duration` or `--oidc-cli-session-duration`; `serve.oidc.session_duration` now applies only to browser sessions. Existing saved sign-ins work until they expire but do not refresh.

## 0.6.21-beta

Added opt-in Anthropic native web search. Add `anthropic_web_search` to `allowed_tools` to enable up to five server-side searches per request. Searches appear as `web_search` tool calls, and cited sources are shown as links in live output, saved transcripts, and exports. ACP clients also receive the citation URLs, titles, and cited text under `_meta["kodelet/textData"]`. The tool follows runner and extension tool restrictions and is not supported with GitHub Copilot.

## 0.6.20-beta

Added Claude Opus 5.5 (`claude-opus-5-5`) with always-on adaptive thinking, `xhigh`/`max` reasoning effort, original-detail image viewing, a 1M-token context window, and pricing. Added the `opus-55` alias and made Opus 5.5 the default model in the sample configuration's `anthropic` profile. Updated Claude Sonnet 5 pricing.

Added GPT-6 Sol (`gpt-6-sol`) and GPT-6 Luna (`gpt-6-luna`) for the OpenAI and Codex presets, with Responses API routing, prompt-cache options, and standard, priority, and long-context pricing.

Changed `kodelet setup` to write full model IDs rather than aliases, and to select Claude Opus 5.5 for the generated `anthropic` profile.

Added runner-local browser leases for installed extensions. Tool handlers can call `ctx.browser.acquire()` in the TypeScript SDK to connect directly over CDP to the conversation's shared Chrome session, for example with Playwright. Access requires daemon browser authorization and is released automatically when the tool invocation ends. Inline SDK extensions cannot acquire browser connections.

Fixed Web UI typing latency in long conversations by excluding unused DaisyUI `:has()` selectors that caused Chromium to rescan the transcript on each composer edit.

Removed the repository's drawing-board extension.

Updated the Anthropic and OpenAI Go SDKs.

## 0.6.19-beta

**Breaking change:** Removed the built-in `read_conversation` tool. Conversation reading now requires a runner extension that registers the tool and is subject to runner `allowed_tools` policy and extension lifecycle hooks. Install and enable a conversation-reader extension to retain this capability; saved results from the former built-in tool remain readable.

Added streaming remote context compaction for native OpenAI and Codex Responses API conversations, with retries, WebSocket-to-HTTPS recovery, and summary-compaction fallback. Other compatible providers continue using summary compaction.

Preserved conversation transcripts across context compaction, keeping archived messages separate from active model input and retaining history across saves, resumes, forks, and text, JSON, and Markdown exports.

Added context-compaction markers to live and saved native TUI, Web UI, and ACP transcripts, with expandable summaries in both UIs when available. Added typed `context.compacted` events to the TypeScript SDK without mixing compaction notices into assistant response text.

Fixed conversation loading to stop on storage, decoding, provider-mismatch, and invalid compaction-history errors rather than silently continuing with incomplete state.

Fixed workspace discovery and direct chat to register installed extension profiles for the requesting caller, including ACP child sessions and recovery after runner reconnects, while preserving saved workspace and environment-profile settings.

Added terminal, changes, and browser shortcuts to the collapsed desktop workspace panel, with a narrower tool rail and more compact workspace header.

Fixed native TUI history rendering to preserve boundaries between complete assistant text blocks instead of joining them as streaming fragments.

## 0.6.18-beta

**Breaking changes:** The daemon now requires named model profiles with an explicit default selection and a `provider` and `model` in every profile. Top-level model settings and model-valued environment variables such as `KODELET_MODEL`, `KODELET_PROVIDER`, and `KODELET_REASONING_EFFORT` are rejected at startup. `default` is no longer a special fallback; it is an ordinary name for configured or extension-registered profiles. `KODELET_PROFILE`, provider credentials, and supported explicit CLI model overrides remain available.

**Upgrade:** Move model settings, including weak-model, token, reasoning, and model-specific provider options, under `profiles.<name>`; set `profile: <name>`, unset removed model environment variables, and restart the daemon. Shared settings such as extensions, skills, tracing, tools, aliases, and provider connections remain top-level. For fresh installations, `kodelet setup` creates named `openai` and `anthropic` profiles and selects `openai`. Clients and standalone runners do not require model profiles.

Added per-conversation model selection in the native TUI and Web UI. Use `Ctrl+T`, `/model`, or the clickable model label for a searchable TUI `profile/model` picker, or choose a model in the Web UI's new-chat settings. `/model <profile/model>` selects directly, while `/model <id>` uses the current profile. Selections leave configuration unchanged and lock after the first message.

Added profile-aware model choices from configured model lists, pricing catalogs, provider defaults, and compatible GitHub Copilot models, while preserving configured main and weak models and respecting custom endpoints.

Added a dedicated Web UI workspace header and streamlined composer labels around the selected profile, model, and reasoning effort. Made native TUI context usage more compact and removed default-profile labels in favor of the current selection across profile commands and pickers.

Added Web UI composer quick picks for `profile/model` and reasoning effort before a conversation starts, listing models across visible profiles like the TUI picker, with a gear button for the full settings dialog.

Fixed TUI model selection to preserve other CLI execution options and keep the selected model across retries and follow-up messages, including when `--model` was supplied at startup.

Preserved saved model settings when resuming conversations and preloaded model choices for `/new` without requiring the saved profile to remain configured or model discovery to succeed. Persisted OpenAI native-search and WebSocket settings in conversation snapshots, and kept removed profiles on the shared runner environment rather than applying the new default profile's environment.

Fixed configuration decoding to preserve literal dots in model aliases and pricing catalog keys.

## 0.6.17-beta

Added distributed OpenTelemetry tracing across clients, the daemon, and runners, with model and tool spans, privacy-preserving defaults, and opt-in content capture and internal RPC diagnostics.

Added `allowedTools` to extension `agent.init` events and the TypeScript SDK, exposing the current tool allowlist including patches from earlier init handlers. An empty list means no tools are allowed; older hosts may omit the field.

**Breaking change:** Removed built-in thread goals, including the `/goal` command, `get_goal` and `update_goal` tools, automatic goal continuation, and goal-specific transcript rendering.

## 0.6.16-beta

Added OIDC background server startup on loopback and wildcard listeners, including runner enrollment and deployments without an embedded runner. Same-host CLI, TUI, and ACP clients use a private loopback-only API credential while browsers continue to sign in through OIDC.

Made `kodelet server url` and server startup messages use the configured OIDC sign-in origin without exposing the local API credential in browser URLs.

Fixed explicit `serve --skip-auth` to override inherited authentication modes and tokens while still rejecting conflicting explicit authentication flags.

Added theme-aware reload controls for Web UI conversation load and connection errors, and surfaced failures to resume conversation streams.

Made skill loads appear as standalone Web UI activity rows with clear loading, success, and failure summaries, automatically expanding failed loads.

Improved daemon integration-test isolation across CLI, TUI, ACP, and runner scenarios.

## 0.6.15-beta

Added opt-in, per-conversation Chrome/Chromium browsers shared between users and agents, with a Web UI Browser tab for navigation, page interaction, console output, network requests, and element inspection.

Added a `browser` agent tool for opening sessions, navigating, evaluating JavaScript, taking screenshots, and stopping sessions, with dedicated action summaries and screenshot results in the Web UI and TUI.

Added host-level browser executable, idle timeout, and optional DevTools configuration through trusted YAML, environment variables, and CLI flags. Browser access requires server enablement and `terminal` or `admin` permissions.

Made the workspace panel resizable with saved width preferences, improved browser input mapping across panel sizes, and aligned command copy controls and exit status.

Fixed disappearing punctuation across Web UI text fields and editable content, extending the existing chat composer fix.

Streamlined `AGENTS.md` and the Kodelet skill entrypoint, keeping practical development guidance in an on-demand reference.

## 0.6.12-beta

Added system-aware Gruvbox light and dark themes plus Classic light, with an accessible appearance picker, saved preferences synchronized across tabs, and consistent colors across the Web UI and workspace terminal.

Added syntax highlighting and dedicated copy buttons to chat code blocks, with improved message copy controls for keyboard and touch users.

Added a Web App Manifest and home-screen icons, including an Apple touch icon, that load before authentication.

Kept the conversation sidebar up to date with background polling that preserves live activity and pending local conversations, pauses in hidden tabs, and backs off after failures.

Improved mobile composer layout, placeholder sizing, and narrow-screen context indicators, and fixed disappearing punctuation in Chrome.

Added keyboard-accessible, theme-aware new-chat dropdowns and dismissible stacked notifications that pause dismissal while hovered or focused, with clearer queued-message and extension widget styling.

Matched workspace terminal palettes to the selected theme, fixed colors after reopening the terminal, and clarified connection states. Removed duplicate command failure messages and kept busy indicators active with reduced motion enabled.

Added on-screen shortcut keys and touch scrolling to workspace and pop-out terminals, while preserving tap-to-type and pinch zoom.

Made locally viewed images persist as reusable artifacts, preserved artifact IDs alongside model-visible image content, and added clearer collapsible image results in the Web UI and TUI.

Made multi-line extension widgets start folded above and below the composer in both UIs, preserving the chosen fold state across updates.

## 0.6.11-beta

Added a shared lowercase Kodelet wordmark to the Web UI sidebar and authentication pages, plus an SVG favicon that loads before authentication.

Fixed authentication page grid sizing to keep content within the page width.

Refreshed the README with clearer onboarding, daemon-backed terminal and browser workflows, remote runners, and customization and documentation links.

## 0.6.10-beta

Refreshed the Web UI with a compact, TUI-inspired layout across chat messages, the composer, sidebar, conversation search, dialogs, and authentication screens, plus a consistent welcome message for empty chats.

Grouped consecutive commands and built-in tools into collapsible transcript activity summaries, with clearer completion and failure markers, grouped thoughts, and font-independent animated dot spinners while preserving separate extension tool presentations.

Added per-file transcript activity for reads, writes, edits, and patches, with expandable diffs, rename paths, addition/removal counts, and file operation errors.

Added ANSI colors and text styling to command output in the Web UI, including 256-color and truecolor support, while filtering non-styling terminal control sequences.

Made conversation footer statistics compact and expandable, with detailed runner status, environment profile, context usage, token counts, and cost.

Removed obsolete frontend components, utilities, styles, configuration, and unused dependencies.

Enabled comprehensive frontend Biome checks and consistent formatting, fixing accessibility, React hook dependencies, and unsafe Markdown rendering.

## 0.6.9-beta

Added parent conversation IDs across ACP, the TypeScript SDK, daemon, and runners, supporting fresh child sessions and child forks with nested grouping in the Web UI sidebar and native TUI conversation picker. Parent relationships persist across resumes and cancelled turns.

Fixed ACP settings and profile lookups to use the selected runner instead of falling back to the default runner.

Added persistent tool image attachments, including TypeScript SDK extension outputs, with runner uploads, authenticated image links, fork-safe conversation references, and cleanup of unreferenced images.

Added inline image previews, full-size viewing, and downloads in the Web UI, plus image links in the native TUI. Configure `serve --public-base-url` or `serve.public_base_url` to advertise image links behind a reverse proxy.

Allowed `view_image` to inspect persisted images by `artifactId`, with access scoped to the current conversation.

Fixed `read_conversation` to read central storage and extract relevant content with the daemon's weak model, without spawning CLI subprocesses or creating another saved conversation.

Preserved Web UI transcript text selection during streaming updates and runner polling.

## 0.6.3-beta

Made CLI, TUI, and ACP workflows daemon-backed, with automatic local server startup and `kodelet server` lifecycle commands.

Added durable turn tracking, execution checkpoints, scoped cancellation, and conversation moves between runners.

Separated daemon model profiles from runner environments, enforcing permission limits and per-conversation working directories.

Added SDK child agents, execution presets, and authenticated inline extension callbacks with local UI handlers.

Improved TUI startup, extension shortcuts and surfaces, runner-backed `Ctrl+R` history, and disconnect cleanup.

**Breaking changes:** All runs persist; `--no-save` is removed and `--follow` requires runner or directory scope. Replace `serve --cwd` with `--runner-workspace` and `--disable-control-plane-workspace` with `--embedded-runner=false`. SDK sessions use typed execution options instead of temporary configuration files.

**Upgrade:** Stop older processes, back up your Kodelet state directory, and upgrade clients, daemon, runners, and SDK together. Use `kodelet conversation move` to assign legacy history to a runner; never use older direct-write clients with the upgraded database.

## 0.5.47-beta

Added GPT-6 Astra support and made it the default for OpenAI and Codex, with platform-specific pricing, reasoning, prompt caching, and original-detail image support.

Added live control-plane conversation following to the native TUI, so turns started from the Web UI or another remote client stream into open sessions with reconnect and history reconciliation.

Made remote turn control explicit: `Ctrl+C` now detaches and exits without stopping server work, while `/stop` cancels the active turn; cancellation and queued steering state now stay consistent across clients.

Improved theme-aware syntax highlighting and hardened remote stream recovery with classified protocol errors and bounded history refresh retries.

Unified `file_write` output with the file-edit and apply-patch diff style in the Web UI and native TUI, including line numbers, addition/removal counts, and accurate overwrite diffs.

## 0.5.46-beta

Upgraded the native TUI to Charm v2, adding bracketed paste support that preserves multiline composer input and safely normalizes pasted text in search and conversation pickers.

Improved automatic light and dark theme selection using the terminal's reported background color, and normalized keyboard, mouse, and extension surface input handling across terminals.

## 0.5.45-beta

Added profile discovery from `KODELET_CONFIG_FILE` across the CLI, native TUI, and Web UI, with override scope labeling and correct global, repository, and override precedence in merge and isolated modes.

Improved profile commands to report the effective configuration source, show override-defined profiles, and prevent profile switches from writing to configuration files shadowed by an authoritative override.

## 0.5.44-beta

Added generic presentation metadata for extension tools, with custom compact summaries and optional text or Markdown details rendered consistently in the native TUI and Web UI through validated TypeScript SDK types.

Refined Web UI tool and transcript presentation with simpler web search and fetch details, clearer Markdown table borders, and stable compact working-directory grouping while conversations stream.

Updated vulnerable TypeScript SDK dependencies.

## 0.5.43-beta

Added per-conversation working directories for workspace runners in the Web UI and remote TUI, with runner-host path resolution, validation, persistence, and startup-workspace defaults while terminal and Git diff remain rooted at the runner workspace.

Added Claude Fable 5.1 support for Anthropic API and subscription requests, including adaptive and xhigh reasoning, original-detail image input, and token pricing.

Improved remote chat and control-plane reliability by preserving editable optimistic context until server confirmation, recognizing proxied `wss` connections as secure, and keeping long queued guidance aligned.

Updated Anthropic, gRPC, browserslist, and related dependencies.

## 0.5.42-beta

Added a multi-architecture control-plane container image for Linux amd64 and arm64, published to GitHub Container Registry from version tags with provenance and SBOM attestations.

## 0.5.41-beta

Added ACP session steering so active child-agent prompts can receive additional guidance through the TypeScript SDK without starting a detached turn.

Added persistent extension widgets to the Web UI, including conversation-scoped snapshots and live updates from local or runner-backed extensions.

Added background task leases so asynchronous extension work can retain runner-backed runtime resources after the originating turn finishes.

## 0.5.40-beta

Added admin-managed provider connections in the Web UI for Codex, Anthropic subscriptions, and GitHub Copilot, with device or OAuth login flows hosted by the control plane.

Added working-directory setup for new native TUI conversations through `/new [PATH]` and the conversation picker.

Allowed extension-created live conversation forks to set a name through the TypeScript and Python SDKs while preserving the source title when omitted.

Improved workspace runner lifecycle and run logging, and separated the reusable control plane from the embedded Web UI.

## 0.5.39-beta

Allowed native TUI extension shortcuts to submit conversation messages, enabling keybindings for existing extension commands while preserving drafts.

## 0.5.38-beta

Added extension-registered keyboard shortcuts for the native chat TUI through the TypeScript SDK's `registerShortcut(key, { description?, handler })` API, with validated terminal-representable key chords, active conversation context, conversation-scoped UI support, short-lived extension-discovery leases, conflict diagnostics, dynamic shortcut help, and SDK, runtime, and TUI coverage.

## 0.5.37-beta

Enabled extension tools running on workspace runners to create live conversation forks through the control plane, preserving runner affinity and the selected environment profile for child agents.

Preserved extension origin and control-plane targeting across forked and resumed local, ACP, and runner execution so nested agents receive the correct `invokedBy` context and reconnect to the same server.

Improved Web UI chat code block readability with tighter spacing and clearer code sizing.

## 0.5.36-beta

Added capability-gated Git diff and terminal workspace tools for remote Web UI conversations, proxied through the selected runner instead of the control-plane host.

Made runner terminals persist across side-panel closes, browser reconnects, and pop-out handoffs, with bounded output replay and safe cleanup when the runner shuts down.

Improved runner workspace targeting and availability handling so unsupported or offline controls stay hidden, stale results cannot cross conversations, and terminal access respects Web UI roles.

Simplified Web UI streaming indicators with reusable accessible spinners and lower rendering overhead.

Stopped command execution errors from dumping CLI usage or being reported twice, while runner startup interruptions no longer emit misleading extension warnings.

## 0.5.35-beta

Added an accessible Web UI conversation search dialog for finding saved chats by title, first message, ID, or workspace, with workspace filtering and paginated results.

Expanded conversation queries to match working directories, return workspace options, and report pagination accurately.

Made stored conversation forks preserve durable runner affinity while dropping parent goals and conversation-bound runner metadata, with atomic SQLite persistence and cleanup on fallback-store failures.

## 0.5.34-beta

Added live conversation forking for extension tools so child agents can inherit the active provider-native context without modifying the source conversation.

Recorded durable source, root, depth, mode, and extension-tool initiator metadata for live and stored conversation forks.

Made fork snapshots safe across Anthropic, OpenAI Chat Completions, and OpenAI Responses by removing unresolved trailing tool calls, preserving provider configuration, and resetting cumulative usage.

## 0.5.33-beta

Added generic OIDC authentication to `kodelet serve`, with verified email and domain allowlists plus `user`, `terminal`, `runner-admin`, and `admin` roles.

Added `kodelet auth login`, `logout`, and `status` for browser-assisted CLI, TUI, ACP, and runner-administration authentication using revocable per-server credentials.

Allowed listener and authentication settings through CLI flags or the trusted user-level `serve` configuration, while preventing repository configuration from redirecting control-plane access and protecting persisted tokens and OIDC client secrets with user-only files.

Added browser-approved `kodelet runner enroll` pairing with a separate revocable credential for each workspace.

Added `--disable-control-plane-workspace` so deployments can require workspace runners and hide unavailable local workspace controls.

Allowed authenticated users to discover runners for chat selection while reserving inspection, removal, and enrollment approval for runner administrators. Runner removal now preserves conversations and transcripts while clearing runner affinity, credentials, registration state, and run history.

Implemented OpenAI Responses API remote compaction across HTTP, streaming, and WebSocket continuations.

Added optional user-facing display text for extension-provided `runAgent` commands across local and remote clients.

## 0.5.30-beta

Added workspace-bound runners so a `kodelet serve` control plane can run the model loop against tools, context, skills, commands, and extensions hosted by a `kodelet runner start` process in another workspace, with stable runner identity, an exclusive per-workspace advisory lock, and durable conversation affinity.

Added `kodelet runner start`, `list`, `inspect`, and `remove`, a separate `--runner-auth-token` credential for runner registration, and runner selection from the Web UI **Environment** field.

Added remote execution to the terminal UI and ACP via `kodelet chat --server`, `--runner`, `--runner-profile`, and `kodelet acp --server`, including control-plane conversation browsing, resume, steering, cancellation, and relayed extension input requests.

Added runner-local `environment_profiles` configuration, a separate namespace from model profiles, for restricting tools, commands, and extensions on the runner host.

Supported concurrent runs per runner with per-run lifecycle, bounded cleanup, lost-run reconciliation, and manifest pinning so an in-flight run never sees a changed tool, skill, or command manifest.

Streamed future control-plane conversation turns to already-open Web UI sessions and surfaced live runner status and active run counts in chat context metadata.

## 0.5.27-beta

Removed the legacy `kodelet run --headless` JSON stream, its `--stream-deltas` and `--include-history` flags, the `kodelet conversation stream` command, and the CLI-backed Streamlit example; ACP, TypeScript SDK, TUI, and Web UI streaming remain supported.

Preserved the source working directory when forking conversations so forks continue in the correct workspace.

Removed the dormant hidden arcade games from the Web UI and updated Web UI and TypeScript SDK dependencies to resolve security alerts.

Added a workspace-bound runner design covering lifecycle, isolation, and tool execution boundaries.

Updated the bundled ripgrep binary to 15.2.0 while retaining fd 10.3.0.

## 0.5.24-beta

Added a collapsible per-file Web UI git diff viewer with cwd-relative paths, line statistics, robust rename, submodule, and combined-diff handling, and expand/collapse-all controls.

Improved OpenAI Responses API reliability by retrying structured server overload and slow-down failures with bounded jittered backoff across HTTP, SSE, and WebSocket transports.

Tightened extension and ACP shutdown by binding subprocesses to runtime lifetimes, cleaning up when hosts disconnect, and handling interrupt and termination signals.

Refined the Web UI chat sidebar, composer, stop action, and workspace diff panel styling across mobile and desktop layouts.

## 0.5.19-beta

Updated live TUI tool elapsed times in place without rebuilding the transcript, preserving smooth progress rendering and scroll position.

Improved the Web UI on mobile and constrained viewports with safe-area-aware layouts, more accessible controls and dialogs, and more resilient terminal pop-out handling.

Added an automatic multiline chat composer layout that rearranges controls as input grows while keeping short prompts compact.

## 0.5.17-beta

Added `/sessions`, its `Ctrl+L` shortcut, and `/new` to the native TUI, with searchable switching across saved and open conversations, status indicators for running, unread, and input-required sessions, and preserved drafts and scroll positions.

Enabled independent conversations to run concurrently in one TUI, with per-conversation steering, cancellation, queued slash-command follow-ups, and background completion or input notifications.

Scoped persistent extension transcript entries, widgets, surfaces, and notifications to their originating conversation with explicit durable UI scope IDs, isolated same-name objects across concurrent conversations, preserved other extension calls when one conversation is cancelled or times out, retained compatibility for unambiguous older SDK requests, prevented replay after request completion or cancellation, and kept failed surface closes retryable.

## 0.5.15-beta

Named persisted conversations deterministically from the first user message, replacing weak-model title generation with normalized, bounded names.

Added `/rename <name>` across terminal chat, ACP, and resumed or followed one-shot runs, persisting explicit names without invoking a model.

Preserved explicit conversation renames across subsequent saves and resumes so generated names cannot overwrite them.

## 0.5.14-beta

Made native TUI extension widgets foldable and mouse-wheel scrollable, with first-line summaries, click or `Ctrl+O` toggling, preserved fold state, and bounded ten-row viewports.

Reduced TUI rendering work by updating transcript spinner glyphs without rebuilding the transcript on every spinner tick.

Restored session-start extension widgets by delaying lifecycle startup until conversation context is available, while keeping slash-command discovery side-effect free.

## 0.5.12-beta

Rendered `file_edit` results as unified diffs in the TUI and Web UI, reusing the same diff view as `apply_patch` instead of the bespoke line-pair renderer, and surfaced failed edits with their error text.

Persisted a unified diff in file edit metadata so diffs are computed once server-side and stay consistent across renderers.

Rejected empty `old_text` in file edits at validation and execution time, and simplified occurrence detection to a single string scan with accurate line numbers.

Added a Biome configuration for the Web UI frontend.

Highlighted TUI bash commands with theme-aware non-purple accents and displayed live elapsed time using a muted `· 6s` suffix.

## 0.5.11-beta

Added persistent extension UI to the native TUI: informational transcript entries, passive widgets above or below the composer, and interactive overlay surfaces with anchors, percentage sizing, keyboard focus, and relative mouse input, exposed through the TypeScript SDK as `ctx.ui.appendTranscript`, `ctx.ui.setWidget`, and `ctx.ui.openSurface`, plus a drawing-board example extension.

Scoped every extension UI object to a process generation with exclusive surface IDs and bounded frame queues, so widgets and surfaces are removed and focus is restored automatically when an extension restarts or fails.

Reused persistent extension runtimes across TUI and Web UI sessions instead of creating one per request, and force-killed extension process groups before waiting on shutdown.

Added Claude Opus 5 support, including the `opus-5` alias, adaptive and `xhigh` thinking, and pricing.

Rendered bash tool calls in the TUI as shell transcripts with commands, output, elapsed time, and failure status instead of raw tool input JSON.

Executed OpenAI function calls in parallel while preserving tool ordering across the CLI, TUI, and Web UI.

Stripped empty Anthropic content blocks instead of dropping whole messages when resuming conversations, keeping the thinking signatures needed to replay a turn.

Upgraded the Web UI to React 19 and React Router v8, and patched Go and frontend dependency vulnerabilities.

## 0.5.3-beta

Streamed live tool output through headless mode, ACP, the TypeScript SDK, TUI, and Web UI, including bounded Bash snapshots and preserved full-output artifacts for truncated commands.

Added live extension tool progress with the `TaskProgress` helper for bounded activity tracking and nested Kodelet sessions.

Improved task activity rendering with clearer labels, previews, elapsed time, status icons, and cleaner Web UI expansion behavior.

Updated Go and SDK dependencies, including `brace-expansion` 5.0.7.

## 0.5.2-beta

Persisted steering messages in a SQLite-backed queue so guidance is durable and consistently available across the CLI, TUI, and Web UI.

Continued active Anthropic and OpenAI conversations when new steering arrives, allowing queued guidance to be incorporated before the agent stops.

Removed remaining subagent-specific LLM behavior.

Bound oversized `view_image` requests while preserving high-detail image input within safe limits.

## 0.5.1-beta 

Added automatic light/dark TUI themes, custom themes from `~/.kodelet/themes`, and a `/theme` picker with a ` (current)` marker.

## 0.5.0-beta

Added configurable OpenAI Responses API text verbosity with `low`, `medium`, and `high` values, including environment-variable support and persistence across resumed conversations.

Updated the Go toolchain baseline to 1.26.5 and ignored local `mcp.json` configuration files.

## 0.4.56-beta

Added conversation configuration snapshots and `allowed_reasoning_efforts`, preserving model and reasoning behavior across resumes while keeping credentials and live tool policy current; an empty allowlist exposes all provider-supported efforts in the TUI and Web UI.

Added a reasoning-effort picker beside the profile in `kodelet chat`, available before the first message through `Ctrl+Y` or mouse selection.

Added reasoning-effort selection to the Web UI new-chat settings, including profile-specific allowed options and locked effort display for existing conversations.

Optimized Web UI loading with lazy route and workspace chunks, Rolldown vendor splitting, and externalized `ghostty-web` WASM to eliminate oversized JavaScript bundles.

## 0.4.54-beta

Added GPT-5.6 Sol, Terra, and Luna support across OpenAI and Codex, including default aliasing, Responses API routing, prompt caching, and tier-aware pricing.

Reused persistent Responses API WebSocket connections across compatible chat turns with incremental continuation, reconnect recovery, and structured error handling.

Improved thread lifecycle cleanup across CLI, ACP, TUI, and Web UI, while accounting for cache-write and compaction usage in token cost reporting.

## 0.4.53-beta

Fixed `kodelet chat` terminal restoration when exiting during extension discovery, preventing invisible shell input after Ctrl+C.

Isolated extension stderr from the controlling TTY while preserving forwarded diagnostics, with PTY regression coverage for extension process startup and shutdown.

## 0.4.52-beta

Removed MCP and subagent built-in tool surfaces from the CLI, ACP, Web UI, docs, config samples, and tool renderer catalogs.

Added a TypeScript SDK MCP extension with config loading, installation helpers, OAuth registration, and tool-call retry support for reauthorization flows.

Improved extension runtime handling for concurrent reverse RPC callbacks, parent request IDs, raw JSON Schema tool inputs, workspace cwd propagation, environment expansion, and chat/run shutdown behavior.

## 0.4.51-beta

Removed  MCP code-execution mode, including generated TypeScript wrappers, standalone MCP RPC serving, and the `mcp generate` / `mcp serve` commands.

## 0.4.50-beta

Added shared structured diff rendering for `apply_patch`, including line numbers, theme-colored per-file add/remove counts, wrapped terminal output, and consistent CLI/TUI/Markdown presentation.

Improved Web UI apply-patch rendering with parsed unified diffs, move labels, failure details, and clearer empty-result messaging.

Fixed multi-file Web UI git diff parsing so subsequent file headers are not misclassified as added or removed lines.

## 0.4.49-beta

Added dynamic terminal tab titles in `kodelet chat`, including workspace labels, a running spinner, action-required flashing, and cleanup on exit.

Improved Web UI terminal handling by forwarding `ghostty-web` generated responses back to the PTY and keeping slow terminal clients from closing attachments.

Updated the embedded Web UI terminal renderer to the pinned `ghostty-web` 0.4.0-next.20.g1858a59 build.

Updated `golang.org/x/image` to v0.41.0 to resolve GHSA-q675-qj96-32m9 / CVE-2026-46599.

## 0.4.47-beta

Updated `golang.org/x/net` to v0.55.0 to resolve GHSA-5cv4-jp36-h3mw / CVE-2026-25680.

## 0.4.46-beta

Replaced the embedded Web UI terminal renderer with `ghostty-web`, including bundled WASM assets for the embedded frontend.

Added a Web UI terminal pop-out route so workspace terminals can open in a dedicated browser window for the current working directory.

Improved terminal interaction handling with better Escape-key behavior, mouse-wheel reporting for full-screen terminal apps, and refined terminal panel styling.

## 0.4.45-beta

Added Claude Sonnet 5 pricing metadata with family-based alias matching and updated Anthropic SDK support.

Moved the Web UI terminal and git diff from composer-launched modals into a right-side workspace tools panel with terminal/changes tabs and a compact toggle rail.

Improved the embedded Web UI terminal sizing so it refits to the side panel after layout, resize, replay, and font-load changes.

Refined chat sidebar resizing, collapsed-rail spacing, empty-state typography, and hidden scrollbars for a cleaner workspace layout.

Refined the Web UI chat composer dock spacing so the sticky footer relies on the inner content container for horizontal padding.

## 0.4.43-beta

Added persistent message history for `kodelet chat`, including Ctrl+R reverse search so previous sent messages can be found and reused from the terminal UI.

Updated Codex platform pricing metadata with standard and fast/priority service-tier rates, while keeping flat short-context pricing for the ChatGPT-backed Codex endpoint.

Improved Web UI streaming controls by preallocating new conversation IDs, enabling stop/steer controls immediately for locally running conversations, and keeping sidebar running state in sync.

## 0.4.42-beta

Removed the unused Electron desktop shell, including desktop-specific source, packaging tasks, release workflow stubs, and development documentation.

Updated the SDK's transitive `esbuild` dependency to 0.28.1 to address GHSA-g7r4-m6w7-qqqr.

## 0.4.41-beta

Improved `kodelet chat` editor shortcut feedback by showing themed in-app notifications when `$EDITOR`/`$VISUAL` is unavailable, Kodelet is running, or the editor launch/read fails.

Added severity-specific notification styling for info, warning, and error states in the terminal UI, with coverage for both bundled themes.

## 0.4.40-beta

Added `kodelet chat`, a native terminal chat TUI with streaming responses, conversation resume/follow support, selectable themes, and no-tools/no-extension startup options.

## 0.4.38-beta

Simplified extension subprocess handling by removing per-process environment overrides; extensions now inherit the Kodelet process environment directly, with docs and config samples updated to match.

Canonicalized workspace, image input, and git-root paths across MCP cache setup, steering image attachments, and Web UI git diff handling for more stable behavior with symlinks.

Updated the Web UI frontend toolchain to newer Vite, React plugin, Storybook, and esbuild releases, and refreshed Vite vendor chunk splitting for the newer dependency layout.

## 0.4.37-beta

Added challenge-discovered OAuth for remote HTTP/SSE MCP servers, including browser-based authorization, token caching/refresh, optional client/discovery hints, and RPC integration coverage.

Documented the new MCP OAuth configuration in the sample config, manual, and Kodelet skill reference.

## 0.4.35-beta 

Added `anthropic.adaptive_thinking` so custom Anthropic-compatible model IDs can opt into adaptive-thinking and `output_config.effort` request plumbing, with sample config, manual, skill docs, and regression coverage updated for the new setting.

Show running conversation status in sidebar and chat page.

Updated the Node.js/npm toolchain baseline to Node.js 24.16.0 LTS and npm 11.16.0 across mise, release CI, development docs, and JavaScript package metadata.

## 0.4.33-beta (2026-06-09)

Added Claude Fable 5 model support, including adaptive-thinking validation, xhigh reasoning effort handling, and pricing metadata.

Removed `file_read` from the default toolsets and cleaned up file-access tracking from tool state and persisted conversation records.

Renamed the filesystem search tool toggle to opt-in `enable_fs_search_tools` / `--enable-fs-search-tools`, with docs, config samples, ACP, and SDK tests updated for the new behavior.

## 0.4.32-beta (2026-06-05)

Added a TypeScript Agent SDK that can launch `kodelet acp` sessions from Node, stream assistant/tool events, resume conversations, and run with named or inline profiles.

Enabled SDK-provided in-process extensions for agent sessions through a temporary JSON-RPC bridge, including UI input, confirm, select, and notify handlers.

Added override config file support for SDK-launched sessions and included ACP tool names in tool-call updates for richer programmatic event handling.

## 0.4.30-beta (2026-05-30)

Introduced the unified extension runtime, replacing standalone hooks and executable custom tools with long-running JSON-RPC extensions that can register tools, slash commands, lifecycle event handlers, and follow-up messages.

Restored Anthropic prompt caching to use explicit cache-control breakpoints for Anthropic-compatible endpoints, marking the final tool definition, system block, and cacheable conversation block while clearing stale markers from earlier content.

Added extension UI input, confirm, select, notify to allow extra input/output during conversation

## 0.4.22-beta (2026-05-28)

Updated the recommended Anthropic setup and sample config to use Claude Opus 4.8, including refreshed SDK support, model aliases, thinking effort handling, and pricing metadata.

Improved Anthropic prompt caching to use top-level automatic cache control and account for 5-minute versus 1-hour cache write costs in usage reporting.

Keep goal context aligned with the persisted conversation history and avoid cache burst.

## 0.4.20-beta (2026-05-27)

Refined Web UI typography and slash-command card styling so compact labels use a softer mixed-case treatment and long goal cards wrap cleanly in the transcript.

`apply_patch` 'Add File' now allows regular-file overwrites and delete-then-add replacements while preserving directory safeguards.

## 0.4.18-beta (2026-05-23)

Hardened OpenAI Responses streaming with bounded retries for recoverable HTTP/WebSocket failures, better handshake diagnostics, and safer preservation of pending stream state across retry attempts.

Expanded regression coverage across CLI commands, auth, ACP sessions, managed binaries, MCP/runtime paths, tool rendering, conversations, usage, and Web UI server flows, with `mise run test` now enforcing an 80% Go coverage gate.

## 0.4.16-beta (2026-05-22)

Added persistent `/goal` support across CLI, ACP, and the Web UI so threads can carry an active objective through future turns, resume, and compaction, with goal state managed through new model-facing tools.

Refactored the Web UI chat workspace into focused composer, transcript, tool activity, context dialog, terminal, and arcade modal components, with Storybook stories and fixtures for isolated frontend development.

## 0.4.14-beta (2026-05-20)

Added recipe-backed slash commands to the Web UI composer, including cwd-scoped recipe discovery, autocomplete suggestions, and argument-driven usage hints/placeholders.

Refined conversation display metadata handling across Anthropic/OpenAI persistence paths and updated the frontend `ws` override to `8.20.1`.

## 0.4.12-beta (2026-05-17)

OpenAI-compatible providers that do not support the native Responses compact endpoint (such as Copilot) now use in-harness summary compactor instead of attempting the unsupported native path. Added regression coverage to confirm the correct compaction route is taken for Copilot threads.

## 0.4.11-beta (2026-05-15)

Added `anthropic.base_url` config field and `ANTHROPIC_BASE_URL` environment variable so the Anthropic API base URL can be overridden for proxies or custom endpoints. Explicit base URL overrides now take precedence over platform defaults.

## 0.4.10-beta (2026-05-12)

Refactored OpenAI web search action handling with centralized `webSearchActionDetails` helpers so URL, query, and pattern extraction is consistent across streaming, storage, and transcript rendering. Fixed `open_page` and `find_in_page` metadata preservation so web search calls survive conversation replay.

Added four new Web UI tool renderers: `read_conversation`, `code_execution`, `custom_tool`, and `mcp_tool`, with compact markdown layout, quiet detail grids, and safe circular-reference JSON formatting.

## 0.4.9-beta (2026-05-11)

Secured `kodelet serve` with generated or explicit Web UI access tokens, token login URLs, `--skip-auth`, and configurable CORS origins.

Updated desktop remote connections and terminal websocket origin checks so tokenized remote Web UI URLs work without persisting secrets, while local sidecars continue to launch unauthenticated.

Improved chat transcript Markdown rendering for links, lists, and long wrapping content.

## 0.4.8-beta (2026-05-11)

Added a configurable MCP code-execution RPC transport, keeping Unix sockets as the default while allowing an ephemeral localhost HTTP endpoint for environments where sockets are impractical.

## 0.4.7-beta (2026-05-10)

Extended `kodelet steer` with image support via the new `--image / -I` flag, allowing users to attach local images or remote URLs to steering messages across CLI and Web UI.

Added a PendingSteer UI in the Web UI transcript to display queued steering messages alongside pending images, and wired drag-and-drop image attachments into steering mode.

Refactored the steering store to persist and retrieve images alongside text content, and added regression coverage across CLI flag parsing, Web UI server endpoints, and LLM provider message construction.

## 0.4.6-beta (2026-05-09)

Refined the Web UI chat workspace with a calmer main surface, persistent composer dock, slimmer sidebar controls, refreshed collapsed-sidebar treatment, and icon-based composer actions backed by the new `lucide-react` dependency.

Improved transcript activity rows by replacing status dots with contextual icons for thinking, bash, apply_patch, and skill activity while preserving running/error state styling and concise tool summaries.

## 0.4.5-beta (2026-05-08)

Refined the Web UI chat transcript with grouped reasoning cards, an animated streaming indicator, and compact expandable tool activity summaries.

Improved bash, apply_patch, and skill tool renderers with cleaner details, command copy support, and focused patch change output.

Preserved multiple persisted thinking blocks in Web UI conversations and fixed OpenAI Responses streaming so pending reasoning is flushed before function calls.

## 0.4.4-beta (2026-05-08)

Fixed OpenAI Responses streaming so thinking blocks are closed before text output when no explicit done event is received - This is an edge case identified from the Fireworks responses API.

## 0.4.3-beta (2026-05-06)

Centralized automatic context compaction around the shared `compact_ratio` setting, with validation and CLI/config/env support across CLI, ACP, and Web UI flows.

Removed the manual `compact` recipe and recipe-declared built-in hook handlers, moving auto-compaction to an internal prompt while keeping external lifecycle hooks focused on observation and control.

## 0.4.2-beta (2026-05-05)

Improved the Web UI new-chat streaming flow so the browser URL is replaced as soon as the server emits the new conversation id, keeping the active stream and sidebar state attached to the started chat.

## 0.4.1-beta (2026-05-04)

Refined the chat empty state and message avatars with matching visual polish for the updated frontend treatment.

## 0.4.0-beta (2026-05-03)

Added WebSocket streaming support for the OpenAI Responses API, including explicit failure handling and clean stream shutdown on terminal events.

Updated OpenAI configuration for newer flagship and long-context models, with streamed usage pricing now keyed to the actual call model.

Removed the xAI platform preset and refreshed the related config, docs, and regression coverage around supported OpenAI-compatible platforms.

## 0.3.51-beta (2026-05-02)

Removed the built-in `todo_read` and `todo_write` tools, including the `--enable-todos`/`enable_todos` configuration path and the Web UI/ACP structured renderer plumbing for todo results.

Improved custom tool execution so agent-invoked tools receive conversation context environment variables and run from the effective working directory when available.

## 0.3.50-beta (2026-04-30)

Added `bash.timeout` so the bash tool's maximum requested timeout can be configured beyond the previous fixed 120-second limit, with validation and schema/help text reflecting the configured cap.

Added per-custom-tool runtime configuration for timeouts and environment-variable injection, plus an optional `<tool> config` command that lets custom tools expose default runtime settings.

Updated the sample config, manual, and built-in `kodelet` skill with the new bash and custom tool runtime configuration options.

## 0.3.49-beta (2026-04-28)

Improved the Web UI new-chat dialog with recent workspace shortcuts, cleaner directory labels, cwd-first focus, and a shorter Start action.

Hardened cwd autocomplete so pending suggestion requests are cancelled when dialogs close, conversations switch, or a recent workspace/manual path is applied.

Refined chat UI styling around setup buttons, recent workspace chips, responsive dialog layout, and the sticky composer footer.

Updated the embedded Web UI frontend's PostCSS dev dependency from `^8.4.35` to `^8.5.12`.

## 0.3.48-beta (2026-04-27)

Made `kodelet commit` faster and cleaner by defaulting to short commit messages, disabling conversation persistence unless `--save` is passed, and adding `--prefix` for ticket or issue identifiers.

Removed the older commit coauthor configuration and refreshed the commit documentation/skill guidance around the simplified flow.

Improved the Web UI transcript copy action so assistant message blocks can be copied independently without including neighboring messages or tool-call summaries.

Adjusted Web UI chat auto-scroll behaviour. The transcript now tracks whether the user is near the bottom, only calls scrollIntoView when that is true, and resets to follow-bottom when switching conversations.

## 0.3.47-beta (2026-04-23)

Added `openai.service_tier` support for OpenAI and Codex requests, including validation, persistence across resumed CLI/Web UI conversations, and a Codex-friendly `fast` alias that is sent upstream as `priority`.

Added `gpt-5.5` to the Codex platform model catalog and refreshed Codex docs/examples for newer `gpt-5.5`/`gpt-5.4` usage. Also ensured Codex platform profiles use the Codex system prompt even when model names do not include `codex`, and expanded original image detail support for newer GPT/Codex vision models.

## 0.3.46-beta (2026-04-22)

Added direct CLI support for discovered custom tools with `kodelet custom-tool list`, `describe`, and `invoke`, plus the short `kodelet cti` alias. Per-tool help and flags are now generated at runtime from each tool's `input_schema`, with `--input-json` available for nested or advanced payloads that do not map cleanly to flags.

Also sorted custom tool listings deterministically, exposed custom tool metadata/helpers needed by the new CLI flow, and added regression coverage for listing, describing, dynamic flag parsing, alias handling, and schema-derived help. Updated the manual and built-in `kodelet` skill to document direct invocation and the `KODELET_CUSTOM_TOOLS_TIMEOUT` environment-variable override for one-off runs.

## 0.3.45-beta (2026-04-20)

Removed the built-in `custom-tool` workflow recipe and the fragment-time injection of custom tool directory arguments. Custom tool scaffolding is now documented as a plugin-provided, model-invoked skill instead of a shipped `-r custom-tool` recipe.

Refreshed the manual, fragments docs, and built-in `kodelet` skill to point users at `kodelet plugin add` / `kodelet plugin show` for installing and discovering plugin-bundled skills and recipes, and updated regression tests to stop depending on the old `custom-tool` workflow name.

## 0.3.44-beta (2026-04-19)

Added an experimental Electron desktop shell under `desktop/` that can either launch a local `kodelet serve` sidecar for a selected workspace or connect directly to a remote `kodelet serve` base URL. The app persists the last workspace/remote target, keeps same-origin app navigation inside Electron, and includes helper tests for sidecar resolution, state persistence, remote URL normalization, and external-link handling.

Added desktop packaging support and release automation for macOS and Linux on amd64 and arm64, including the `electron-builder` config, checked-in application icons, GoReleaser-based sidecar staging, and a GitHub Actions workflow that uploads packaged desktop artifacts to GitHub tag releases.

## 0.3.43-beta (2026-04-19)

Added a new Web UI workspace terminal with PTY-backed shell sessions, websocket streaming, reconnect-friendly replay, and regression coverage across the backend and frontend.

Added a Git diff modal in the workspace UI so you can inspect and copy current working tree changes without leaving the browser.

Updated release/build packaging to target Linux and macOS artifacts only, removing the Windows cross-build/release path and refreshing the related development and release docs.

## 0.3.42-beta (2026-04-18)

Polished the Web UI chat sidebar with a broader visual refresh, clearer working-directory group labels, and improved hover/focus treatment for conversation navigation and actions.

## 0.3.41-beta (2026-04-18)

Updated the Go toolchain baseline to `1.26.2` across the module, local development tooling, and project docs, and pinned `golangci-lint` in `mise.toml` to `2.11.4` for more reproducible local setup.

## 0.3.40-beta (2026-04-18)

Added adaptive thinking support for newer Claude models (`claude-opus-4-7`, `claude-mythos-preview`, `claude-opus-4-6`, `claude-sonnet-4-6`) via the Anthropic `output_config.effort` field, driven by the existing `reasoning_effort` setting with levels `none|low|medium|high|xhigh|max` (`xhigh` is Opus 4.7 only, and `none` is rejected for Mythos preview). Non-adaptive Claude models continue to honor `thinking_budget_tokens`, and the `interleaved-thinking-2025-05-14` beta header is now only sent when the classic manual thinking config is active. Updated the sample config, manual, setup template, and built-in kodelet skill to document `reasoning_effort: max` for the premium Anthropic profile.

Fixed macOS path handling by adding `osutil.CanonicalizePath`, which rewrites `/private/var` → `/var` and `/private/tmp` → `/tmp`. The canonical path is now used for tool working directories, file-access and lock tracking, `apply_patch` resolution, and conversation `cwd` normalization, so references stay stable across macOS's symlinked tmp paths.

## 0.3.39-beta (2026-04-16)

Updated the recommended Anthropic profile and default model selection to use `claude-opus-4-7`, and refreshed Anthropic model metadata so default selection, thinking-model detection, and pricing/context-window handling align with the newer Sonnet 4.6 and Opus 4.7 family.

Made MCP integration tests self-contained by replacing the Docker-backed time/filesystem fixtures with in-process stdio test servers, improving reliability and removing the Docker dependency from these regression paths.

Fixed Web UI duration formatting for Go `time.Duration` values so nanosecond payloads now render correctly as sub-millisecond, millisecond, or second durations.

## 0.3.38-beta (2026-04-13)

Fixed Web UI prose rendering so inline backtick code wraps cleanly inside assistant and subagent responses without turning into block code styling.

Stopped duplicated plain-text tool output from appearing in persisted OpenAI Chat Completions transcripts by filtering raw `tool` role messages that are already represented through structured tool results.

## 0.3.37-beta (2026-04-12)

Added `conversation_summary_mode` across config, CLI, and docs so persisted conversation titles can use either weak-model summary generation (`llm`) or the first user message (`first_message`).

Improved conversation summary persistence so when LLM title generation fails or returns empty output, Kodelet now falls back to the first user message instead of storing a generic placeholder.

## 0.3.36-beta (2026-04-12)

Promoted GitHub Copilot to a first-class `platform: copilot` configuration for both OpenAI and Anthropic profiles, replacing the older `use_copilot` setup in the sample config, manual, and login guidance.

Added Copilot model catalog fetching/caching so OpenAI-compatible Copilot defaults can be discovered dynamically, including context windows and reasoning-model classification.

## 0.3.35-beta (2026-04-12)

Refactored Anthropic, Copilot, OpenAI, and Codex authentication to use request-time HTTP authorizers so refreshed tokens and headers are injected immediately before each outbound request. Added shared HTTP auth helpers and regression coverage around subscription, Copilot, Codex OAuth, and API-key flows. Also tightened Codex auth to require ChatGPT OAuth credentials instead of falling back to a plain OpenAI API key, and made Copilot credential writes atomic.

## 0.3.34-beta (2026-04-11)

Tightened tool registration so explicit `allowed_tools` filtering now also applies to discovered MCP and custom tools, preventing unlisted dynamic tools from being exposed later in setup. Made skill tool availability respect `--no-skills`, explicit tool allowlists, and subagent mode more consistently, and drop the `skill` tool entirely when no skills are discoverable.


## 0.3.33-beta (2026-04-11)

Made `kodelet run --no-tools` fully skip MCP, custom, skill, and subagent tool initialization so no tools are registered later in setup when tools are explicitly disabled.

Improved the Web UI new-chat directory autocomplete so clicking a suggestion keeps the dialog stable, suggestions stay anchored to the directory field, and `Tab` now accepts the active path suggestion.

## 0.3.32-beta (2026-04-10)

Replaced the legacy `image_recognition` tool with a new `view_image` tool for inspecting local filesystem images, including provider-aware image preprocessing, richer structured metadata, and updated ACP/Web UI rendering.

Removed the little-used Google/Gemini provider integration.

## 0.3.31-beta (2026-04-09)

Stream live cumulative token/cost usage snapshots from Anthropic, Google, OpenAI, and OpenAI Responses into the Web UI so compact chat metadata updates during active runs without requiring a reload.

Upgraded OpenTelemetry tracing dependencies to `v1.43.0` and refreshed compatible transitive Go modules to resolve the repo's open Dependabot security alerts for `go.opentelemetry.io/otel/sdk` and `go.opentelemetry.io/otel/exporters/otlp/otlptrace/otlptracehttp`.

Added support for plugin-bundled executable custom tools: `kodelet plugin` install/list/show now detects and reports plugin `tools/` alongside skills, recipes, and hooks, while custom tool discovery now loads tool executables from local/global plugin directories with documented precedence over duplicate names.

Increased the default custom tool execution timeout from `30s` to `120s` in config/docs to better accommodate slower external tools.

## 0.3.29-beta (2026-04-07)

Bumped the embedded Web UI frontend's Vite dev dependency from `^6.4.1` to `^6.4.2`.

## 0.3.28-beta (2026-04-05)

Polished the Web UI transcript by rendering tool calls as individual collapsible rows with concise summaries, friendlier native OpenAI web-search labels, and cleaner formatting for persisted thinking blocks.
Refined composer ergonomics with an expand/restore toggle for longer prompts, plus regression coverage for the updated transcript and chat-page interactions.
Aligned OpenAI Responses/Codex prompt caching with full-prefix replay, removed obsolete previous-response replay state, and fixed cached-token usage accounting so cache-read totals no longer jump backward.

## 0.3.27-beta (2026-04-04)

Added Web UI/server auto-compaction controls via `kodelet serve --compact-ratio` and `--disable-auto-compact`, and refreshed the chat sidebar to group recent conversations by working directory with expandable sections.
Fixed OpenAI Responses/Codex conversation replay so persisted assistant history is rebuilt correctly during resume/compaction, improving reliability for stored responses threads.
Simplified OpenAI config/docs around `openai.api_mode`, removed the legacy `patch_only` tool-mode alias, and dropped legacy Anthropic credential-file migration handling.

## 0.3.24-beta (2026-04-03)

Added native OpenAI Responses `web_search` support, enabled by default for supported OpenAI/Codex setups, with new config/CLI controls and renderer support across persisted conversations, CLI output, and the Web UI.
Removed the GitHub automation commands and assets for issue resolution, PR response, and GitHub Actions background-agent onboarding, simplifying the shipped CLI surface and related docs/templates.

## 0.3.22-beta (2026-04-01)

Bound conversations to a canonical working directory, persisting `cwd` in conversation records so resumed CLI and Web UI chats stay attached to the same workspace; added Web UI cwd picking/autocomplete plus `kodelet serve --cwd` defaults for new chats.
Updated `kodelet codex status` to fetch and display live ChatGPT-backed Codex usage windows and workspace credits when OAuth credentials are available, while still handling API-key-only setups cleanly.
Plumbed the resolved working directory through hook, sysprompt, MCP, and tool state handling so relative-path tools like `apply_patch`, `grep`, `glob`, and `bash` execute against the intended workspace more reliably.

## 0.3.21-beta (2026-03-31)

Updated conversation short-summary generation to build from rendered conversation markdown instead of plain role/content text, preserving tool context while excluding thinking blocks.
Collapsed completed Web UI thinking blocks by default while keeping active reasoning expanded until streaming finishes.

## 0.3.20-beta (2026-03-29)

Added `kodelet conversation show --format markdown` with structured markdown rendering for tool calls and results, plus truncation controls for verbose tool output.
Introduced the `read_conversation` tool so agents can extract goal-focused context from saved Kodelet conversations without loading the full transcript.
Limited bash tool output returned to the model to roughly 10k tokens, preserving head/tail context while reporting total output lines and clearly marking truncation for very large command results.

## 0.3.18-beta (2026-03-28)

Refined Web UI tool rendering by centralizing renderer registration and improving bash/apply_patch displays, including failed command output and inline patch diffs.

## 0.3.17-beta (2026-03-23)

Added first-class streamable HTTP MCP server support, while keeping deprecated SSE support and normalizing transport handling across config, ACP, and CLI flows.
Hardened MCP lifecycle management so CLI commands, web chat runs, and ACP sessions clean up session-scoped managers correctly without closing shared clients; authenticated HTTP shutdown now preserves request headers.
Expanded regression coverage for HTTP/SSE MCP mapping, streamable HTTP execution, auth-preserving shutdown, and ACP session MCP manager cloning and cleanup.

## 0.3.16-beta (2026-03-21)

Made OpenAI `gpt-5.4` and `gpt-5.4-mini` the default Kodelet models, switching the default provider to OpenAI and enabling the Responses API by default.
Defaulted the root config and recommended setup template to patch-only tool mode with filesystem search tools disabled, while preserving fuller tool access for hybrid, Anthropic, Google, and xAI profiles.

## 0.3.15-beta (2026-03-19)

Added `kodelet codex login --device-auth` so ChatGPT-backed Codex authentication now works on remote and headless machines without requiring the local browser redirect flow.
Codex OAuth credentials now refresh automatically before expiry for Codex/OpenAI Responses requests, while preserving persisted token metadata more reliably.
Documented the new Codex login flow in the manual and expanded regression coverage around token refresh and device authorization.

## 0.3.14-beta (2026-03-18)

Added OpenAI `gpt-5.4`, `gpt-5.4-mini`, and `gpt-5.4-nano` model metadata, promoted `gpt-5.4` defaults in setup/sample config, and expanded reasoning effort support to include `none`, `minimal`, and `xhigh`.
Enabled Anthropic Haiku 4.5 thinking-model support and refreshed Codex model listings/documentation to match the new defaults.
Hardened acceptance tests by preserving a minimal runtime environment so config-related behavior is exercised more reliably.

## 0.3.13-beta (2026-03-16)

Surfaced OpenAI reasoning content in persisted conversations and the Web UI, while skipping system messages in chat-completions history.

## 0.3.12-beta (2026-03-16)

Ensure release lint/test generate embedded Web UI assets first while preserving `node_modules` exclusion and avoiding misleading root-package test failures.

## 0.3.11-beta (2026-03-15)

Support deb and rpm package release

## 0.3.10.beta (2026-03-15)

Added resumable live chat in the web UI, plus sidebar actions to copy/delete conversations and immediate preview for newly started chats.

## 0.3.9.beta (2026-03-13)

Added in-flight conversation steering to the web UI — while the agent is streaming, a "Steer" button appears once a tool call begins, allowing users to inject guidance via the `steerConversation` API without interrupting the run. Also includes a "Stop" button to abort an active stream.
Fixed steering message injection order for Google and OpenAI Responses providers so pending steer messages are appended *after* the current user message (previously they could be processed too early).
Extracted `MaxMessageLength` constant in `pkg/steer` and referenced it from the CLI, and fixed the empty-state layout in `ChatTranscript` to fill the full viewport height.

## 0.3.8.beta (2026-03-13)

Bumped Anthropic SDK to v1.26.0 (expanding Claude Sonnet 4.5 and Opus 4.5 context windows to 1M tokens), upgraded Vitest to v4.1.0.

## 0.3.7.beta (2026-03-11)

Preserved conversation profile metadata across providers so resumed CLI and web conversations keep using the original profile, model, and provider-specific settings.
Added web UI profile selection for new chats, plus locked profile display for existing conversations and a chat settings API to expose available profiles.
Refactored config loading to support request-scoped profile resolution without mutating shared Viper state, with regression coverage for resume and web chat flows.

## 0.3.6.beta (2026-03-08)

Support chat through the web UI

## 0.3.3.beta (2026-03-06)

Fixed `kodelet acp` to respect profile-derived `disable_fs_search_tools` and `disable_subagent` settings, aligning ACP session tool availability with `kodelet run`.
Added regression tests covering ACP profile-aware config resolution.

## 0.3.2.beta (2026-03-06)

Replaced `apply_patch_enabled` with `tool_mode`, adding `tool_mode: patch_only` to represent apply-patch-only workflows and to disable `file_read`, `file_write`, and `file_edit` together.
Also provided options to disable `grep` and `glob` tools

## 0.3.1.beta (2026-03-05)

Isolated MCP code-generation caches per project under `~/.kodelet/mcp/cache/<project-hash>` and moved per-session sockets to short temp-dir paths, improving concurrent runs, ACP session/project-scoped MCP setup, and avoiding Unix socket path length issues.

## 0.3.0.beta (2026-03-05)

Added `gpt-5.4` to Codex defaults and corrected `gpt-5.3-codex-spark` to use a `128_000` token context window.
Upgraded `github.com/openai/openai-go/v3` from `v3.15.0` to `v3.25.0`.

## 0.2.35.beta (2026-03-05)

Made bash tool `timeout` parameter explicitly required in tool description and schema to prevent the LLM from omitting it.

## 0.2.34.beta (2026-03-04)

Removed `gopsutil` dependency and all its transitive dependencies (`purego`, `go-ole`, `plan9stats`, `perfstat`, `go-sysconf`, `numcpus`, `wmi`) from the module.

## 0.2.33.beta (2026-03-04)

Removed background process management: the `background` bash parameter, `view_background_processes` tool, and all related persistence/state/UI code have been removed.

## 0.2.32.beta (2026-03-04)

Made `apply_patch` opt-in so it is only available when `apply_patch_enabled: true` (including when `allowed_tools` explicitly lists it).

## 0.2.31.beta (2026-03-01)

Simplified and clarified tool descriptions for `web_fetch`, `image_recognition`, and `code_execution`, including clearer prompt-usage guidance and shorter, more actionable examples.

## 0.2.30.beta (2026-02-27)

### Features

- Added custom system prompt template support via `--sysprompt` and repeatable `--sysprompt-arg`, plus `sysprompt` / `sysprompt_args` configuration keys.
- Custom system prompt templates can now reuse built-in template sections and helper functions (`include`, `default`, `bash`) while accepting custom arguments through `.Args`.
- Refactored sysprompt templates from `templates/components/*` into modular `templates/sections/*` runtime sections.

## 0.2.27.beta (2026-02-26)

- Added first-class `apply_patch` tool support (backend + web UI rendering), including structured patch parsing and ACP bridge integration.

## 0.2.26.beta (2026-02-26)

- Conversation list/show and web UI now display OpenAI-compatible `platform` and `api_mode` metadata when available.

## 0.2.25.beta (2026-02-24)

- Added `openai.manual_cache` session-affinity support for Chat Completions and documented a Fireworks-compatible OpenAI profile example in `config.sample.yaml`.

## 0.2.24.beta (2026-02-20)

- Fixed Codex/OpenAI Responses auto-compact to use native `responses/compact` again (non-summary), with summary fallback only when compact actually fails.

## 0.2.23.beta (2026-02-19)

- OpenAI Responses now persists conversation state on each exchange (including error paths), with regression tests to prevent persistence regressions.
- Patched frontend high-severity transitive vulnerabilities by updating the lockfile to use `sucrase@3.35.1` (removing the vulnerable `glob`/`minimatch` chain).
- Todo tools are now disabled by default for the main agent, and can be explicitly re-enabled with `--enable-todos` (or `enable_todos: true`).
- Fixed `kodelet acp` bash error rendering to include captured command stderr/stdout in failed tool output.

## 0.2.22.beta (2026-02-17)

### Features

Added `Claude Sonnet 4.6`
 
## 0.2.21.beta (2026-02-14)

### Features

- **HTTPS-only image validation**: All LLM providers now reject plain HTTP image URLs for security

### Bug Fixes

- **Persistence cleanup on load**: Fixed orphaned trailing tool calls left in conversation history after loading persisted OpenAI/OpenAI Responses conversations
- **Google tool result lookup**: Structured tool results now resolve by call ID first (falling back to tool name), fixing incorrect rendering for repeated tool calls

### Internal Changes

- Centralized shared LLM logic (hook triggers, tool execution, auto-compact, image handling, utility prompts, context swap, background process restore) into `pkg/llm/base/`, removing duplicated code across all three providers
- Removed separate OpenAI system prompt template (`openai_system.tmpl`) — all providers now use the unified `system.tmpl`

## 0.2.20.beta (2026-02-13)

### Breaking Changes

**Codex preset system prompt behavior changed**: The Codex preset no longer uses a separate embedded Codex-specific system prompt. It now uses the standard OpenAI system prompt pipeline.

### Features

- **New Codex models**: Added `gpt-5.3-codex` and `gpt-5.3-codex-spark`
- **Updated default Codex model**: Default model changed from `gpt-5.1-codex-max` to `gpt-5.3-codex`
- **Codex status output refresh**: `kodelet codex status` now shows the latest Codex model list and ordering

### Bug Fixes

- **Web UI OpenAI Responses rendering**: Conversation view now correctly renders OpenAI Responses tool-call messages (including reasoning/tool-call flow)

### Internal Changes

- Removed legacy embedded Codex prompt assets and related prompt-loading/caching logic
- Simplified sysprompt renderer/provider branching around Codex preset handling
- Updated tests for Codex model/pricing coverage and OpenAI Responses web message conversion

## 0.2.19.beta (2026-02-12)

### Features

**`--disable-subagent` flag**: New flag to completely disable the subagent tool and remove all subagent-related guidance from the system prompt. Available on `run`, `acp`, and as a global persistent flag. Also configurable via `disable_subagent: true` in config.

```bash
kodelet run --disable-subagent "query"
```

### Internal Changes

- Disabled `todo_read`/`todo_write` tools for subagents to reduce unnecessary tool overhead
- Refactored ACP session `Manager` to use a `ManagerConfig` struct instead of positional parameters

## 0.2.18.beta (2026-02-07)

**Configurable max-turns limit**: Added `--max-turns` flag to control the maximum number of agentic interaction turns within a single message call. Set to `0` (now the default, previously `50`) for unlimited turns, or specify a positive integer to cap iterations. Available on both `run` and `acp` commands.

## 0.2.17.beta (2026-02-05)

### Features

- **Anthropic SDK v1.21.0**: Upgraded from v1.19.0, bringing support for new model identifiers
- **Claude Opus 4.6 support**: Added `claude-opus-4-6` as a new model with pricing, thinking model registration, and updated the `opus-46` alias (replaces `opus-45`)
- **Removed Claude 3.5 Haiku pricing**: The `claude-3-5-haiku` pricing entry and fallback lookup have been removed. Use `claude-haiku-4-5-20251001` instead.

## 0.2.16.beta (2026-02-04)

### Bug Fixes

- Fixed missing git SHA in version output by making build variables (VERSION, GIT_COMMIT, BUILD_TIME) overridable via environment variables

## 0.2.15.beta (2026-02-04)

### Features

**Subagent working directory support**: The subagent tool now accepts a `cwd` parameter to specify a working directory for the spawned subagent:

**Workflow profile support**: Workflow fragments can now specify a `profile` in their frontmatter, which overrides any `--profile` in `subagent_args`:

```yaml
---
name: Cheap Workflow
workflow: true
profile: cheap
---
```

## 0.2.14.beta (2026-02-04)

### Features

**Database management commands**: New `kodelet db` command for managing database migrations:

```bash
kodelet db status              # Show migration status with applied/pending indicators
kodelet db rollback            # Rollback the last migration (with confirmation)
kodelet db rollback --no-confirm  # Rollback without confirmation
```

**Streamlit ACP chatbot example**: Added a full-featured Streamlit chatbot at `skills/kodelet/examples/streamlit-acp/` demonstrating ACP integration with conversation history, thinking visualization, tool call inspection, and image support. Run directly with:

```bash
uv run https://raw.githubusercontent.com/jingkaihe/kodelet/refs/heads/main/skills/kodelet/examples/streamlit-acp/main.py
```

### Bug Fixes

- Fixed assistant message finalization checks to include tools in completion detection
- Increased ACP buffer limit from default to 50MB to handle large conversation histories

### Internal Changes

- **Unified database migrations**: Migrated to Rails-style timestamp versioning (YYYYMMDDHHmmss) with centralized migration runner in `pkg/db/`
- **ACP session storage**: Migrated from JSONL files to SQLite for improved reliability and thread safety
- **Migrations run at startup**: Database migrations now execute once at CLI startup instead of per-component initialization
- Added process cleanup helper for background process acceptance tests

## 0.2.12.beta (2026-02-03)

### Internal Changes

- Simplified Docker cross-build to use mise instead of nvm for consistent toolchain management
- Reduced Dockerfile complexity by ~60% (from 59 to 25 lines)
- Added `-s -w` ldflags to strip debug symbols, producing smaller release binaries
- Removed hardcoded NODE_VERSION/NPM_VERSION build args (now managed by mise.toml)

## 0.2.11.beta (2026-02-03)

### Features

**Plugin hooks support**: Hooks can now be distributed via the plugin system alongside skills and recipes:

```bash
kodelet plugin add user/repo   # Now installs skills, recipes, AND hooks
kodelet plugin list            # Shows hook counts per plugin
```

Plugin hooks are discovered from `<plugin>/hooks/` directories and prefixed with `org/repo/` (e.g., `jingkaihe/hooks/audit-logger`).

**Recipe-aware hooks**: All hook payloads now include `recipe_name` field, enabling hooks to filter or behave differently based on the active recipe:

```bash
# Hook payload now includes:
{
  "event": "turn_end",
  "recipe_name": "code-review",  // Present when invoked via -r flag
  ...
}
```

Hooks can check this field to act only for specific recipes (see `.kodelet/hooks/intro-logger` for an example).

### Internal Changes

- Hook discovery now scans four locations in precedence order: repo-local standalone → repo-local plugins → global standalone → global plugins
- Added `GetHookByName()` and `AllHooks()` methods to HookManager
- Condensed AGENTS.md documentation for improved readability
- Added ADR 029 documenting plugin hooks design

## 0.2.10.beta (2026-02-03)

### Breaking Changes

**`kodelet feedback` renamed to `kodelet steer`**: The feedback command has been renamed to better reflect its purpose of steering autonomous conversations:

```bash
# Old (no longer supported)
kodelet feedback --follow "focus on error handling"
kodelet feedback --conversation-id ID "message"

# New
kodelet steer --follow "focus on error handling"
kodelet steer --conversation-id ID "message"
```

`kodelet ralph` command removed: The ralph autonomous development loop has been removed. Use the `jingkaihe/skills` plugin instead.
Removed built-in `code/architect`, `code/explorer`, and `code/reviewer` recipes (now available as skills via `jingkaihe/skills` plugin).

## 0.2.9.beta (2026-02-03)

### Breaking Changes

**`kodelet skill` commands replaced by `kodelet plugin`**: The `kodelet skill add/list/remove` commands have been removed and replaced with a unified plugin system. Migrate your workflows:

```bash
# Old (no longer supported)
kodelet skill add user/repo
kodelet skill list
kodelet skill remove my-skill

# New
kodelet plugin add user/repo
kodelet plugin list
kodelet plugin remove user/repo
```

**Recipe directory moved**: Repo-local recipes have moved from `./recipes/` to `./.kodelet/recipes/`. Move your existing recipes to the new location.

### Features

**Unified plugin system**: A new `kodelet plugin` command manages both skills and recipes from GitHub repositories:

```bash
kodelet plugin add user/repo              # Install skills and recipes from repo
kodelet plugin add user/repo@v1.0.0       # Install specific version
kodelet plugin add user/repo -g           # Install globally
kodelet plugin list                       # List all installed plugins
kodelet plugin show user/repo             # Show plugin details
kodelet plugin remove user/repo           # Remove a plugin
```

Plugins use `org@repo` directory naming to avoid collisions. Skills and recipes from plugins are prefixed with `org/repo/` (e.g., `jingkaihe/skills/pdf`).

**JSON output for plugin commands**: Use `--json` flag for machine-readable output with skill/recipe descriptions:

```bash
kodelet plugin list --json
kodelet plugin show user/repo --json
```

### Internal Changes

- New `pkg/plugins` package for unified plugin discovery, installation, and removal
- Skills and recipes now support plugin-based discovery with proper precedence
- Removed `docs/mcp.md` and `docs/tools.md` documentation files

## 0.2.8.beta (2026-02-03)

### Features

**New code recipes**: Added three new built-in recipes for code analysis and review workflows:

- **`code/architect`** - Analyzes codebase patterns and designs architectural solutions with ADR-style implementation blueprints
- **`code/explorer`** - Explores and explains how a codebase works, creating guided learning journeys with file references
- **`code/reviewer`** - Performs comprehensive code reviews with configurable scope (staged, working directory, or branch comparison)

Usage examples:
```bash
kodelet run -r code/reviewer --arg scope=staged        # Review staged changes
kodelet run -r code/explorer --arg focus="auth flow"   # Understand authentication
kodelet run -r code/architect --arg focus="add caching" # Design a caching layer
```

## 0.2.7.beta (2026-02-02)

### Features

**ACP session persistence and replay**: ACP sessions are now persisted to JSONL files (`~/.kodelet/acp/sessions/`) and automatically replayed when a session is loaded. This enables IDE integrations to restore conversation history across restarts. Consecutive text chunks are merged during storage for efficient replay.

**Conversation cleanup integration**: Deleting a conversation via `kodelet conversation delete` now also removes the associated ACP session file if it exists.

### Internal Changes

- Improved error handling in ACP session storage

## 0.2.6.beta (2026-02-02)

### Breaking Changes

**Fragment metadata `defaults` replaced by `arguments`**: The `defaults` field in fragment/recipe YAML frontmatter has been replaced with a more expressive `arguments` structure. Existing recipes using `defaults` must be migrated:

```yaml
# Old format (no longer supported)
defaults:
  target: "main"
  draft: "false"

# New format
arguments:
  target:
    description: Target branch to merge into
    default: "main"
  draft:
    description: Whether to create as a draft pull request
    default: "false"
```

### Features

**Subagent workflow support**: The subagent tool can now execute workflows (recipes/fragments) directly, enabling the model to delegate specialized tasks like PR creation or issue resolution:

```json
{"workflow": "github/pr", "args": {"target": "develop", "draft": "true"}}
```

The `question` parameter is now optional when a workflow is specified.

**Structured fragment arguments**: Fragment/recipe metadata now supports argument descriptions and defaults in a structured format:

```yaml
arguments:
  target:
    description: Target branch to merge into
    default: "main"
```

The `kodelet recipe show` command now displays argument descriptions alongside defaults.

**`--no-workflows` flag**: Added flag to disable subagent workflows for security or debugging:

```bash
kodelet run --no-workflows "query"    # Disable workflows for run command
kodelet acp --no-workflows            # Disable workflows for ACP mode
```

## 0.2.5.beta (2026-02-01)

### Breaking Changes

**Subagent configuration simplified**: The nested `subagent:` configuration block has been replaced with a simpler `subagent_args` string. This is a breaking change - users with existing `subagent:` configs must migrate:

```yaml
# Old (no longer supported)
subagent:
  provider: openai
  model: gpt-4.1
  reasoning_effort: high

# New - create a profile and reference it
profiles:
  openai-subagent:
    provider: openai
    model: gpt-4.1
    reasoning_effort: high

subagent_args: "--profile openai-subagent"
```

Common patterns:
- `subagent_args: "--use-weak-model"` - Use weak model (same provider)
- `subagent_args: "--profile cheap"` - Use a different profile

### Features

**`--no-tools` flag**: New flag to disable all tools for simple query-response usage:

```bash
kodelet run --no-tools "What is the capital of France?"
```

### Internal Changes

- Subagent, image recognition, and web fetch tools now use shell-out pattern via `kodelet run --as-subagent` (ADR 027)
- Removed `NewSubAgent()` method from all LLM providers
- Removed separate subagent prompt template (`pkg/sysprompt/templates/subagent.tmpl`) - subagent now uses main system prompt with `isSubagent` feature flag
- Removed Docker build workflow and Dockerfile
- CI workflows now use PVC-based tool caching instead of mise cache

## 0.2.4.beta (2026-01-28)

* Remove default and constraint annotations from JSON schema for tool params
* Updated copyright year: Updated copyright year to 2026 in LICENSE and fixed formatting in README.md.

## 0.2.3.beta (2026-01-25)

### Features

**Grep tool output size controls**: The grep tool now prevents context overflow with three new safeguards:

- **Output size limit (50KB)**: Results are automatically truncated when total output exceeds 50KB
- **Line length limit (300 chars)**: Individual lines longer than 300 characters are truncated with `... [truncated]` indicator
- **Configurable `max_results` parameter**: Limit the number of files returned (1-100, default 100) to reduce output size when searching large codebases

## 0.2.2.beta (2026-01-25)

### Features

**Skill add `--force` flag**: Added `--force` (`-f`) flag to `kodelet skill add` command to overwrite existing skills during installation:

```bash
kodelet skill add orgname/skills --force  # Overwrite existing skills
```

Previously, attempting to install a skill that already exists would skip it with a warning. Now you can use `--force` to remove and reinstall skills, useful for updating skills to newer versions.

## 0.2.1.beta (2026-01-24)

### Features

**ACP auto-compact configuration**: Added CLI flags to control automatic context compaction in ACP sessions:

```bash
kodelet acp --compact-ratio 0.8          # Trigger compaction at 80% context usage (default)
kodelet acp --disable-auto-compact       # Disable auto-compaction entirely
```

**Streamlit chatbot example**: Added a new example at `skills/kodelet/examples/streamlit/` demonstrating how to build a chat interface using kodelet's CLI with real-time streaming. Features include conversation persistence, thinking visualization, and tool call inspection.

### Bug Fixes

**Web UI dark mode fix**: Fixed code blocks appearing black on Linux when system appearance is set to dark mode. The web UI now enforces light color scheme regardless of system preferences.

## 0.2.0.beta (2026-01-23)

### Features

**Partial message streaming in headless mode**: Added `--stream-deltas` flag that enables real-time token streaming in headless mode. Text and thinking content are now output as they're generated, enabling ChatGPT-style streaming experiences in third-party UIs:

```bash
kodelet run --headless --stream-deltas "explain recursion"
```

Delta events (`text-delta`, `thinking-delta`, `thinking-start`, `thinking-end`, `content-end`) are interleaved with complete message events, allowing clients to show progressive output while still receiving full content for persistence.

**Enhanced `conversation show` command**: The command now displays conversation metadata and usage statistics by default:

```bash
kodelet conversation show <id>              # Shows header + messages (new default)
kodelet conversation show <id> --no-header  # Messages only (previous behavior)
kodelet conversation show <id> --stats-only # Header/stats only, no messages
```

Output formats:
- `--format text` (default): Human-readable output with header and messages
- `--format json`: Structured JSON with id, provider, summary, timestamps, usage, and messages
- `--format raw`: Full `ConversationRecord` dump as JSON (includes rawMessages, toolResults, metadata)

**History-only streaming for conversations**: Added `--history-only` flag to `conversation stream` that outputs historical conversation data and exits immediately without live streaming:

```bash
kodelet conversation stream <id> --history-only  # Output history and exit
```

This is mutually exclusive with `--include-history` (which shows history then continues streaming).

## 0.1.50.beta (2026-01-23)

### Features

**Web UI visual refresh**: Redesigned conversation explorer with a refined visual language featuring custom color palette, editorial typography (Poppins headings, Lora body text), and subtle micro-interactions. Cards now feature gradient accent bars and refined shadows.

**Streamlined tool renderers**: Tool results now display with a compact, information-dense layout using new StatusBadge components. Long content (diffs, file contents, terminal output) is collapsed by default with "Show" buttons for on-demand expansion, reducing visual noise while preserving access to full details.

**Improved message styling**: User and assistant messages have distinct visual treatments with colored left borders and subtle gradient backgrounds for better conversation flow visualization.

## 0.1.49.beta (2026-01-23)

### Breaking Changes

**Removed `kodelet chat` command**: The interactive chat mode has been removed in favor of ACP (Agent Client Protocol) based interaction. Users should now use `toad acp 'kodelet acp'` for interactive sessions. The TUI implementation and all Charm library dependencies (Bubble Tea, Lipgloss, Bubbles) have been removed.

**Removed `/llms.txt` web endpoint**: The llms.txt content is no longer served as a web endpoint. This functionality has been migrated to the built-in kodelet skill.

### Features

**Built-in kodelet skill**: Migrated llms.txt documentation to a built-in skill at `skills/kodelet/SKILL.md`. The skill provides comprehensive CLI usage guide including commands, configuration, and workflows. The model will automatically discover and use this skill when users ask about kodelet features.

**Symlink support for skills**: Skills directories now properly support symbolic links. The skill discovery system follows symlinks to skill directories while gracefully handling broken symlinks and symlinks to files.

**Updated model configurations**: Added support for newer GPT models including `gpt-5.2-codex` and `gpt-5.1-codex-mini` in default configuration profiles. Updated OpenAI profile to use `use_responses_api: true` and `reasoning_effort: high`.

## 0.1.48.beta (2026-01-23)

### Internal Changes

**Simplified LLM usage logging**: Streamlined turn completion logs to include only essential fields (model, input/output tokens, total cost, max context window) and reduced decimal precision from 4 to 3 places for cleaner output.

## 0.1.47.beta (2026-01-22)

### Features

**ACP code block output**: Grep and glob tool results in ACP now render inside code blocks for better formatting preservation.
**ACP title generation improvements**: Tool titles now display full file paths instead of basenames and no longer truncate long commands.

### Internal Changes

**Go 1.25.6**: Upgraded Go from 1.25.1 to 1.25.6.
**npm 11.8.0**: Upgraded npm from 11.6.2 to 11.8.0.
**lodash 4.17.23**: Upgraded lodash from 4.17.21 to 4.17.23.

## 0.1.46.beta (2026-01-22)

**Removed `cache_every` configuration**: The `--cache-every` CLI flag and `cache_every` config option have been removed. Prompt caching for Anthropic now happens automatically on every exchange when enabled, eliminating the need for manual tuning.
**Simplified prompt caching**: Anthropic prompt caching now consistently caches the last content block before each API call, improving cache hit rates and reducing configuration complexity.

## 0.1.45.beta (2026-01-20)

### Breaking Changes

**Removed KODELET.md fallback**: Kodelet no longer automatically loads `KODELET.md` files. If you have existing `KODELET.md` files, rename them to `AGENTS.md`:

```bash
mv KODELET.md AGENTS.md
```

### Features

**Configurable context file patterns**: You can now configure which files are loaded as context for the agent. Configure via:
- CLI flag: `--context-patterns "AGENTS.md,README.md"`
- Config file: `context.patterns: ["AGENTS.md", "README.md"]`
- Environment variable: `KODELET_CONTEXT_PATTERNS="AGENTS.md,README.md"`

Files are searched in order; the first match wins per directory. Default remains `["AGENTS.md"]`.

## 0.1.44.beta (2026-01-16)

### Features

**Manual context compaction**: Added the `compact` recipe (and `/compact` slash command) to summarize and swap conversation history for long sessions.

**Recipe hook handlers**: Recipes can now declare `turn_end` hooks with built-in handlers like `swap_context` to mutate thread state after responses.

### Bug Fixes

**OpenAI reasoning stream sequencing**: Thinking blocks now close before text output in streaming chat completions.

**Result-only output cleanup**: Result-only mode no longer echoes the original user query.

**Responses compaction persistence**: Stored responses now keep compaction items so context resumes correctly.

## 0.1.43.beta (2026-01-15)

### Bug fixes

**Subagent usage aggregation**: Subagent current context window is not longer captured in parent thread usage statistics.

### Internal Changes

**Simplified subagent thread creation**: Refactored Anthropic and OpenAI providers to use the shared `base.NewThread` constructor for subagent creation, reducing code duplication.

## 0.1.42.beta (2026-01-14)

### Bug Fixes

**Thinking block termination**: Streaming output now ends thinking blocks separately from content across Anthropic/OpenAI/Responses streams to keep reasoning separators aligned.

### Internal Changes

**OpenAI reasoning summaries**: Responses threads now default to `auto` reasoning summaries.

## 0.1.41.beta (2026-01-11)

### Features

**Codex OAuth CLI**: New `kodelet codex login/logout/status` commands handle ChatGPT-backed Codex OAuth, start a local callback server, and store credentials in `~/.kodelet/codex-credentials.json` for use with `openai.preset: codex`.

**Codex preset for Responses API**: Added Codex preset that auto-uses the OpenAI Responses API, embeds the Codex system prompt, and sends required ChatGPT headers for GPT-5.x Codex models.

### Bug Fixes

**Reasoning stream completion**: Thinking blocks now end when reasoning summaries finish so streaming output stays aligned.

**Reasoning effort selection**: Weak models now downgrade to medium reasoning effort to avoid over-aggressive settings.


## 0.1.40.beta (2026-01-10)

### Breaking Changes

**Removed `thinking` tool**: The thinking tool, renderer, and metadata were removed from the default toolset. Workflows using `thinking` must migrate to other tools or rely on model-native reasoning.

### Features

**OpenAI Responses API (opt-in)**: New `openai.use_responses_api` config flag and `KODELET_OPENAI_USE_RESPONSES_API` env var enable the official Responses API with richer streaming events, `previous_response_id` multi-turn state, prompt caching controls, and conversation persistence. Added `openai-responses` profile and conversation streaming parser.

**New OpenAI model presets**: Added `gpt-5.2`, `gpt-5.2-pro`, and the `gpt-5.1-codex` family with pricing updates. Image inputs now support data URLs (including ACP) and local files for OpenAI requests.

**Improved OpenAI streaming and reasoning controls**: Dynamic model detection, config-driven reasoning effort, and a factory that routes between Chat Completions and Responses APIs for better streaming coverage.

### Bug Fixes

**Conversation stability**: Fixed OpenAI compaction flow and LLM summaries, improved handling of pending items and invalid `previous_response_id`, and enforced detailed reasoning summaries for dynamic models.

### Internal Changes

- Documented Responses API architecture in ADR 024.
- Updated PR recipe wording for initial tool calls.
- Added OpenAI thread factory, streamer parser, and extensive unit/integration coverage for Responses API paths.

## 0.1.37.beta (2026-01-09)

### Internal Changes

**Refactored Anthropic Tool Name Handling**: Simplified how tool names are transformed for Anthropic subscription accounts.

- Changed from `oc_` prefix to capitalization-based naming (e.g., `file_read` → `File_read`)
- Moved `ToAnthropicTools` from shared package to Anthropic-specific implementation
- Renamed `stripToolNamePrefix` to `normalizeToolName` for clarity
- Added `capitalizeToolName` and `decapitalizeToolName` helper functions
- Improved test coverage with mock tool implementation

## 0.1.36.beta (2026-01-08)

### Internal Changes

**Unified LLM Thread Base Package**: Refactored all LLM provider implementations to share common functionality through a new `pkg/llm/base` package.

- Created shared `Thread` struct with common fields (Config, State, Usage, ConversationID, ToolResults, etc.)
- All providers (Anthropic, OpenAI, Google) now embed `*base.Thread` using Go's struct composition pattern
- Shared methods: `GetState`, `SetState`, `GetConfig`, `GetUsage`, `EnablePersistence`, `ShouldAutoCompact`, `CreateMessageSpan`, `FinalizeMessageSpan`
- Shared constants: `MaxImageFileSize` (5MB), `MaxImageCount` (10)
- Reduces ~300 lines of duplicated code per provider
- Added comprehensive unit tests for the base package
- See ADR 023 for architectural decision details

## 0.1.35.beta (2026-01-08)

### Features

**Anthropic Rate Limit Usage Display**: New `kodelet anthropic accounts usage` command to monitor API rate limits

- View current rate limit utilization for 5-hour and 7-day windows
- Shows status (allowed/limited), utilization percentage, and reset time
- Supports JSON output with `--json` flag for scripting and automation
- Works with any configured account alias (defaults to current account)

```bash
kodelet anthropic accounts usage           # Show usage for default account
kodelet anthropic accounts usage work      # Show usage for specific account
kodelet anthropic accounts usage --json    # Output in JSON format
```

## 0.1.34.beta (2026-01-08)

### Features

**Multi-Account Anthropic Authentication**: Manage multiple Anthropic subscription accounts for different contexts (work, personal, etc.)

- **Account Aliases**: Login with `--alias` flag to name accounts (e.g., `kodelet anthropic login --alias work`)
- **Account Management**: New `kodelet anthropic accounts` commands for listing, switching, and removing accounts
  - `accounts list` - Display all accounts with status (valid, needs refresh, expired)
  - `accounts default [alias]` - Show or set the default account
  - `accounts remove <alias>` - Remove an account
  - `accounts rename <old> <new>` - Rename an account alias
- **Runtime Selection**: Use `--account` flag with `run` and `chat` commands to select which account to use
- **Automatic Migration**: Existing single-account credentials are automatically migrated to the new multi-account format

### Breaking Changes

**Anthropic Command Restructure**: Authentication commands moved under unified `anthropic` parent command

- `kodelet anthropic-login` → `kodelet anthropic login`
- `kodelet anthropic-logout` → `kodelet anthropic logout`

### Internal Changes

- Comprehensive unit test coverage for multi-account credential storage
- Refactored credential storage from single-account to multi-account JSON format

## 0.1.33.beta (2026-01-06)

### Features

**Ralph - Autonomous Development Loop**: New `kodelet ralph` command for autonomous feature implementation

- Iteratively implements features from a PRD (Product Requirements Document)
- Tracks progress between iterations in a dedicated progress file
- Makes git commits after each completed feature
- Runs type checking and tests to verify each feature
- Configurable iteration count, completion signal, and file paths
- Graceful cancellation support (Ctrl+C stops after current iteration)

**PRD Generation**: New `kodelet ralph init` command to bootstrap a PRD

- Analyzes repository structure and generates a PRD JSON file
- Supports extra instructions to guide PRD generation (e.g., `kodelet ralph init "check ./design.md"`)
- Prioritizes discussion and design docs over repository analysis
- Also available as standalone recipe: `kodelet run -r ralph-init`

See [docs/RALPH.md](docs/RALPH.md) for complete documentation.
## 0.1.32.beta (2026-01-05)

### Features

**grep_tool now supports searching individual files**: The `path` parameter can now be a file or a directory

- When a file path is provided, searches that specific file for the pattern
- When a directory path is provided, searches all files recursively (existing behavior)
- The `include` glob pattern only applies when searching directories

**Improved Tool Input Validation**: `grep_tool` and `glob_tool` now validate the `path` parameter

- `grep_tool`: validates path exists (file or directory)
- `glob_tool`: validates path is a directory (since globbing within a file doesn't make sense)
- Clear error messages for invalid paths caught early in validation phase

## 0.1.31.beta (2026-01-04)

### Features

**External Binary Management**: Kodelet now manages external binary dependencies (ripgrep, fd) automatically

- Binaries are downloaded from GitHub releases to `~/.kodelet/bin/`
- SHA256 checksum verification for security
- Automatic fallback to system-installed binaries if download fails (air-gapped/corporate networks)
- Runtime version detection replaces version files

**Enhanced grep_tool (ripgrep-powered)**:

- Migrated from pure Go regex to ripgrep for significantly improved search performance
- Added `ignore_case` option for case-insensitive search
- Added `fixed_strings` option to treat patterns as literal strings (useful for special characters)
- Added `surround_lines` parameter to show context lines around matches
- Match positions now exposed in structured results
- Respects `.gitignore` patterns by default

**Enhanced glob_tool (fd-powered)**:

- Replaced with fd-based implementation for faster file finding
- Added `ignore_gitignore` option (respects `.gitignore` by default)
- Hidden files/directories excluded by default for cleaner results

**Improved file_edit**:

- `replaceAll` operations no longer require prior file read, enabling declarative bulk replacements

**Graceful Process Termination**:

- Foreground bash commands now receive SIGTERM before SIGKILL on timeout
- 2-second grace period allows processes to flush buffers and cleanup
- Entire process group is terminated, including child processes

### Internal Changes

- Consolidated process group handling in `pkg/osutil` with platform-specific implementations
- Added comprehensive tests for process lifecycle management
- Updated frontend GrepRenderer to support context lines styling

## 0.1.29.beta (2026-01-01)

### Features

**Agent Client Protocol (ACP) Integration**: Added `kodelet acp` command for seamless IDE integration

- **IDE Embedding**: Run kodelet as a subprocess in ACP-compatible clients like Zed and JetBrains IDEs
- **JSON-RPC 2.0**: Communication over stdio with full session management, prompt handling, and streaming updates
- **Slash Commands**: Recipe/fragment invocation via slash commands (e.g., `/init`, `/custom-tool`) with argument support
- **Session Persistence**: ACP sessions integrate with existing conversation persistence for resumable workflows

**Data URL Image Support**: Added support for base64-encoded images across all LLM providers (Anthropic, OpenAI, Google)

**MCP Improvements**:
- `--no-mcp` flag to disable MCP tools for `run` and `chat` commands
- `mcp.enabled` config option to disable MCP globally
- Per-session MCP socket isolation for concurrent kodelet instances
- Configurable socket path override via `mcp.code_execution.socket_path`

### Breaking Changes

**Removed `kodelet watch` command**: The file watching feature has been removed. Use `kodelet acp` for IDE integration instead.
**Removed `--ide` flag**: The IDE integration mode flag has been replaced by the ACP protocol. Use `kodelet acp` for IDE integration.

**MCP Socket Path Change**: Socket path is now per-session (`mcp-{session-id}.sock`) to allow concurrent instances. Existing hardcoded socket paths in automation may need updates.

### Documentation

- Added comprehensive ACP documentation in `docs/ACP.md`
- Added ADR 022 documenting the ACP integration architecture

## 0.1.28.beta (2025-12-27)

### Features

**Skill Management Commands**: Added CLI commands for managing skills from GitHub repositories

- `kodelet skill add <repo>` - Install skills from GitHub (supports `@tag/branch` syntax and `--dir` for specific skills)
- `kodelet skill list` - List all installed skills with descriptions
- `kodelet skill remove <name>` - Remove installed skills
- Use `-g/--global` flag to manage global vs local skills

**Improved Code Execution Error Reporting**: Error output now includes stderr content for better debugging

### Breaking Changes

**Directory Structure Reorganization**: Several directories moved to consolidate state in home directory

- Custom tools local directory: `./kodelet-tools` → `./.kodelet/tools`
- Background process logs: `.kodelet/{PID}/out.log` → `~/.kodelet/bgpids/{PID}/out.log`
- Todo files: `.kodelet/kodelet-todos-*.json` → `~/.kodelet/todos/*.json`
- Web archives: `.kodelet/web-archives/` → `~/.kodelet/web-archives/`
- MCP socket: `.kodelet/mcp.sock` → `.kodelet/mcp/mcp.sock`

## 0.1.26.beta (2025-12-23)

### Features

**Weak Model Support**: Added `--use-weak-model` flag to `run` and `chat` commands

- Enables using a weaker/cheaper model for processing when full model capability isn't needed
- Available in both interactive chat and one-shot run modes

### Internal Changes

- Refactored chat function parameters into `ChatOpts` struct for cleaner API
- Consolidated TUI initialization with unified options pattern

## 0.1.25.beta (2025-12-23)

### Features

**Result-Only Output Mode**: Added `--result-only` flag to suppress intermediate output and usage statistics

- Only prints the final agent message when enabled
- Sets presenter to quiet mode and logger to error level
- Useful for scripting and programmatic use

### Documentation

- Updated CLI manual and LLM-friendly documentation with `--result-only` flag examples

## 0.1.24.beta (2025-12-18)

### Features

**Hook Disable Support**: Added ability to temporarily disable hooks by renaming with `.disable` suffix

- Hooks with filenames ending in `.disable` are skipped during discovery
- Allows quick enable/disable without deleting hook files

### Documentation

- Added comprehensive TypeScript interfaces for all hook payload structures
- Enhanced hook documentation with detailed examples and type definitions

### Internal Changes

- Hooks are now disabled during conversation summarization to prevent side effects
- Refactored context compacting to use `StringCollectorHandler` instead of extracting text from message history
- Simplified `ShortSummary` implementation using separate summary threads across all LLM providers (Anthropic, OpenAI, Google)

## 0.1.23.beta (2025-12-17)

### Features

**Agent Lifecycle Hooks**: Introduced extensibility mechanism for observing and controlling agent behavior

- **Hook Types**: Four hook types covering the agent lifecycle - `before_tool_call`, `after_tool_call`, `user_message_send`, and `agent_stop`
- **Security Controls**: Blocking hooks can prevent dangerous tool executions with deny-fast semantics
- **Input/Output Modification**: Hooks can modify tool inputs before execution and outputs after completion
- **Follow-up Messages**: `agent_stop` hooks can return follow-up messages to continue the conversation
- **Language-Agnostic**: Hooks are any executable files that implement a simple JSON-based protocol
- **Discovery Locations**: Hooks discovered from `.kodelet/hooks/` (repo-local) and `~/.kodelet/hooks/` (global)
- **CLI Flag**: `--no-hooks` flag to disable hooks for a session

### Internal Changes

- Hooks automatically disabled for `kodelet commit` and `kodelet pr` commands
- Added comprehensive hook documentation in `docs/HOOKS.md`
- Added ADR 021 documenting the hooks architecture

## 0.1.22.beta (2025-12-14)

### Features

**Agentic Skills System**: Introduced model-invoked capabilities that package domain expertise into discoverable units

- **Automatic Invocation**: Skills are automatically invoked by Kodelet when relevant to your task - no explicit user action required
- **Skill Discovery**: Skills are discovered from `.kodelet/skills/<name>/SKILL.md` in both repository-local and user-global directories
- **Configuration Options**: Control skills via `skills.enabled` and `skills.allowed` in config, or disable with `--no-skills` CLI flag
- **Supporting Files**: Skills can include reference docs, examples, scripts, and templates that Kodelet can read when needed
- **Web UI Support**: New SkillRenderer component displays loaded skills in the web interface

## 0.1.21.beta (2025-12-11)

### Features

**Parallel Tool Execution**: Tool calls are now executed concurrently for Anthropic Claude models

- **Faster Execution**: Multiple independent tool calls run in parallel, significantly reducing wait times
- **Real-time Results**: Tool results stream as they complete rather than waiting for all tools to finish
- **Improved Readability**: Tool use inputs are now pretty-printed with JSON formatting

### Bug Fixes

- **Concurrency Safety**: Added mutex protection for handler access during parallel tool execution
- **Output Visibility**: Fixed tool output display in parallel execution mode
- **Context Cancellation**: Proper cancellation handling prevents orphaned tool executions

## 0.1.20.beta (2025-12-11)

### Features

**OpenAI Streaming Support**: Added streaming support for OpenAI and compatible API responses

- **Live Output**: Text content now streams in real-time for OpenAI compatible models
- **Reasoning Support**: Streams reasoning content for models with extended thinking

## 0.1.19.beta (2025-12-10)

### Features

**Real-time Streaming**: Added streaming support for Anthropic Claude responses

- **Live Output**: Text and thinking content now streams in real-time as the LLM generates it
- **TUI Enhancement**: Interactive chat mode displays streaming responses character-by-character

## 0.1.18.beta (2025-11-24)

**Claude Opus 4.5 Support**: Added support for Anthropic's latest Claude Opus 4.5 model (`claude-opus-4-5-20251101`)

## 0.1.17.beta (2025-11-19)

Introduced mcp-as-code for the purpose of context preservation.

## 0.1.16.beta (2025-11-14)

### Internal Changes

**Prompt Example Simplification**: Streamlined ShortSummaryPrompt examples by removing intermediate analysis blocks for cleaner documentation


## 0.1.15.beta (2025-11-08)

### Features

**Improved PR Recipe**: Enhanced the built-in GitHub PR recipe with more reliable branch comparison

## 0.1.14.beta (2025-10-21)

### Internal Changes

**Frontend Build Tool Upgrade**: Updated Vite from v6.3.6 to v6.4.1 for improved build performance and security patches


## 0.1.12.beta (2025-10-18)

### Features

* Introduced [Haiku 4.5](https://www.anthropic.com/news/claude-haiku-4-5) from Anthropic and use it as the new 'weak' model with improved capabilities.

### Internal Changes

**Dependency Upgrades**: Updated key dependencies for improved stability and compatibility

- **Anthropic SDK**: Upgraded from v1.13.0 to v1.14.0 for latest API features and model support
- **npm**: Updated from 10.9.2 to 11.6.2 across Docker builds and development environment

## 0.1.11.beta (2025-10-11)

Improved `llms.txt` with better recipe system documentation

## 0.1.10.beta (2025-10-11)

### Features

**LLM-Friendly Documentation**: Added new `llms.txt` command for comprehensive LLM-optimized usage documentation

- **CLI Command**: `kodelet llms.txt` displays complete guide optimized for LLM consumption
- **Web Endpoint**: New `/llms.txt` endpoint serves documentation in markdown format with caching
- **Comprehensive Coverage**: Includes quick start, core usage modes, configuration, providers, advanced features, security, and troubleshooting
- **LLM Integration**: Designed for AI agents to quickly understand Kodelet's capabilities and usage patterns

### Bug Fixes

**OpenAI Configuration**: Updated default OpenAI model in setup configuration from `o3` to `gpt-5` for improved compatibility

## 0.1.9.beta (2025-10-07)

### Breaking Changes

**Command Rename**: The `kodelet init` command has been renamed to `kodelet setup` for better clarity

- **Migration**: Update scripts and documentation to use `kodelet setup` instead of `kodelet init`
- **Reason**: Avoids confusion with the new `init` recipe that bootstraps repository-specific AGENTS.md files

### Features

**Repository Initialization Recipe**: New built-in `init` recipe for bootstrapping workspace context. You can run `kodelet run -r init` to analyze your repository and create/enhance AGENTS.md

## 0.1.8.beta (2025-10-04)

### Features

**Fragment Default Values**: Added support for default values in fragments/recipes to reduce repetition

- **YAML Defaults**: Define default values in fragment frontmatter for common arguments
- **Template Defaults**: Use `{{default .variable "fallback"}}` function for optional values with inline fallbacks
- **Smart Merging**: User-provided arguments override defaults, maintaining backward compatibility

**Built-in Recipe Updates**: All built-in recipes now include sensible defaults (e.g., `github/pr` defaults to `target="main"` and `draft="false"`)

## 0.1.7.beta (2025-10-02)

### Internal Changes

**Code Quality and Documentation**: Major refactoring focused on code organization, documentation, and linting standards

- **Enhanced Linting**: Expanded `.golangci.yml` configuration with comprehensive linter suite including staticcheck, unparam, ineffassign, nilnil, and revive
- **Stricter Formatting**: Switched from `go fmt` to `gofumpt` for more consistent code formatting across the codebase

**Note**: This is a maintenance release with no user-facing changes. All changes are internal improvements to code quality and maintainability.

## 0.1.6.beta (2025-10-02)

### Features

**IDE Integration**: Deep IDE integration enabling bidirectional context sharing between Kodelet and your editor

- **Neovim Plugin Support**: Added `--ide` flag for `kodelet run` and `kodelet chat` commands to enable IDE integration mode with prominent conversation ID display
- **Context Sharing**: Automatic sharing of open files, code selections, and LSP diagnostics from IDE to Kodelet via file-based communication (`~/.kodelet/ide/context-{conversation_id}.json`)

**Usage Example**:
```bash
# Start Kodelet with IDE integration
kodelet chat --ide

# In Neovim, attach to the conversation
:KodeletAttach <conversation-id>
```

## 0.1.5.beta (2025-10-01)

### Features

**Enhanced Chat UI**:

- **Tokyo Night Theme**: Applied modern Tokyo Night color palette throughout the chat UI for better visual clarity and reduced eye strain
- **Version Banner**: Added version information to chat welcome screen for better visibility of current release
- **Model Info Display**: Status bar now shows active provider and model (e.g., "anthropic/claude-sonnet-4-5-20250929") for transparency
- **Improved Help Text**: Redesigned keyboard shortcuts and command help with better formatting and clearer organization

### Bug Fixes

- **Conversation ID Generation**: Fixed conversation ID generation logic to ensure unique IDs are created for all chat sessions
- **Log File Handling**: Corrected log file creation with proper octal permission notation (0o644, 0o755)

### Internal Changes

- **Code Organization**: Refactored TUI package into focused modules (`commands.go`, `messages.go`, `views.go`) for better maintainability
- **Test Coverage**: Added comprehensive test suites for command parsing, message formatting, and view rendering utilities
- **Code Cleanup**: Removed redundant code comments throughout TUI implementation

## 0.1.4.beta (2025-09-30)

### Features

**Enhanced Custom Tool Generation**: Improved custom tool creation with global and local scope support

- **Global Tools**: Added `--arg global=true` option to create tools available across all projects in `~/.kodelet/tools`
- **Recipe Rename**: Renamed `custom-tools` recipe to `custom-tool` (singular) for consistency

## 0.1.2.beta (2025-09-30)

### Features

**Conversation Fork Command**: Added ability to fork conversations for experimenting with different directions while preserving context

- **New Command**: `kodelet conversation fork [conversationID]` creates a copy of an existing conversation with reset usage statistics (tokens and costs)
- **Context Preservation**: Forked conversations retain all messages, tool results, file access history, and metadata from the source

**Enhanced Conversation Listing**: Improved `kodelet conversation list` output with usage and context information

- **Cost Display**: Shows total cost (input + output + caching) for each conversation in table format
- **Context Window Tracking**: Displays current/max context window usage (e.g., "50000/200000") to monitor conversation capacity
- **Cleaner Formatting**: Removed newlines from preview text to maintain clean table formatting

## 0.1.1.beta (2025-09-29)

### Features

**Claude Sonnet 4.5 Support**: Added support for Anthropic's latest Claude Sonnet 4.5 model (20250929) with enhanced capabilities

- **New Model Alias**: Added `sonnet-45` alias for `claude-sonnet-4-5-20250929` model
- **Updated Defaults**: Changed default model from Claude Sonnet 4 to Claude Sonnet 4.5 across all configurations and profiles
- **Pricing Integration**: Added pricing information for the new model with prompt caching support
- **Thinking Support**: Full support for extended thinking capabilities in Claude Sonnet 4.5

### Dependencies

- Upgraded `anthropic-sdk-go` from v1.7.0 to v1.13.0 for Claude Sonnet 4.5 support
- Upgraded `tidwall/match` from v1.1.1 to v1.2.0
- Moved `google.golang.org/genai` from indirect to direct dependency

### Internal Changes

- Updated all configuration samples, templates, and documentation to reference Claude Sonnet 4.5
- Updated GitHub Actions workflow templates with new default model
- Refreshed test suites to use Claude Sonnet 4.5 model identifier

## 0.1.0.beta (2025-09-26)

### Features

**Streamlined Multi-Provider Initialization**: Complete redesign of the `kodelet init` command with intelligent defaults and multi-provider support

- **Simplified Setup Process**: Replaced interactive wizard with automatic configuration using sensible defaults, eliminating complex user prompts
- **Multi-Provider Configuration**: Added comprehensive support for Anthropic Claude, OpenAI, Google GenAI, and xAI Grok models with provider-specific profiles
- **Configuration Profiles**: Pre-configured profiles (`default`, `hybrid`, `openai`, `premium`, `google`, `xai`) for different use cases and provider preferences
- **Intelligent API Key Detection**: Smart environment variable detection with clear messaging about API key requirements for each provider
- **Configuration Backup**: Added `--override` flag with automatic backup of existing configuration files to prevent accidental data loss
- **Enhanced Model Aliases**: Built-in model aliases (`sonnet-4`, `haiku-35`, `opus-41`, `gemini-pro`, `gemini-flash`) for easier model selection

## 0.0.100.alpha (2025-09-25)

### Features

**Enhanced Image Analysis**: Improved image analysis prompt structure and guidance for more accurate and actionable responses

## 0.0.99.alpha (2025-09-24)

### Features

**Google GenAI Integration**: Complete support for Google's Gemini and Vertex AI models as a third LLM provider option alongside Anthropic Claude and OpenAI
- **Dual Backend Support**: Seamless integration with both Gemini API (developer-focused) and Vertex AI (enterprise-grade) with automatic backend detection
- **Thinking Capability**: Native support for Google's thinking feature in compatible models (Gemini 2.5 Pro)
- **Tiered Pricing Model**: Intelligent cost calculation supporting Google's complex tiered pricing structure for accurate usage tracking
- **Model Selection**: Support for Gemini 2.5 Pro, Gemini 2.5 Flash, and Gemini 2.5 Flash Lite with appropriate default configurations
- **Thread Interface Compliance**: Full implementation of kodelet's Thread interface including conversation persistence, auto-compaction, and subagent creation


### CI/Build

- **GCP Integration**: Added Google Cloud Workload Identity authentication to test workflow

## 0.0.98.alpha (2025-09-23)

### Features

**Provider-Aware Prompt Rendering**: OpenAI provider now uses an embedded, OpenAI-optimized system and subagent prompt for better alignment and behavior.

### Dependencies

- Bumped `github.com/sashabaranov/go-openai` to v1.41.2.


### Internal Changes

- Removed redundant comments in sysprompt code and tests.
- Added provider selection tests for system/subagent prompt rendering.


## 0.0.97.alpha (2025-09-22)

### Internal Code Quality

**Precise Cost and Usage Reporting**: Enhanced cost calculation precision with standardized rounding to prevent floating-point inconsistencies

- **Improved Precision**: Added rounding function for cost and usage metrics to ensure consistent 4-decimal place precision across all financial calculations
- **Code Cleanup**: Removed unnecessary code comments throughout usage statistics package for improved maintainability
- **Enhanced Testing**: Updated test suite to validate precise rounding behavior for financial calculations

## 0.0.96.alpha (2025-09-18)

### Internal Code Quality

**Comprehensive Package Documentation**: Added standardized package-level documentation comments across all major packages for improved developer experience

- **Enhanced Linting**: Updated lint configuration to include staticcheck with comprehensive analysis including style and documentation rules
- **Code Quality Improvements**: Standardised variable naming conventions throughout the codebase

## 0.0.95.alpha (2025-09-16)

### Headless Mode

- **Headless Mode**: New `--headless` flag for `kodelet run` outputs structured JSON instead of console formatting, useful for automation and 3rd-party UI integration
- **Conversation Stream Command**: New `kodelet conversation stream` command enables streaming of both historical and live conversation updates with unified JSON format
- **Historical Streaming**: Use `--include-history` flag to replay existing conversation data before streaming new entries (similar to `tail -f`)

### Security Updates

**Frontend Security**: Updated Vite from 6.3.5 to 6.3.6 to address security vulnerabilities identified by Dependabot alerts


## 0.0.94.alpha (2025-09-05)

### Go Version Upgrade

* Updated Go runtime from 1.24.2 to 1.25.1
* Display the Go version in `kodelet version` command

## 0.0.93.alpha (2025-09-05)

### Hierarchical Context Discovery

**Hierarchical Context Discovery**: Improve context system enabling dynamic discovery and composition of context files from multiple sources

- **Multi-Source Context Discovery**: Automatically discovers context files from working directory, accessed file paths, and user home directory (`~/.kodelet/`)
- **Access-Based Context Intelligence**: Dynamically includes relevant context files based on actual file access patterns during conversation
- **Hierarchical Context Search**: Walks up directory tree to find nearest context files for accessed files, providing contextually relevant guidance

## 0.0.92.alpha (2025-09-04)

### Internal Changes

**Chat Interface Simplification**: Removed plain UI mode from chat command for streamlined user experience
**Code Cleanup**: Extensive removal of unnecessary code comments across CLI commands for improved code maintainability and readability

## 0.0.91.alpha (2025-09-04)

### Bug Fixes

**Commit Message Confirmation**: Fixed commit message editing workflow to properly use edited messages

### Conversation Enhancements

**Conversation List Default Limit**: Changed default limit for `kodelet conversation list` from 0 (unlimited) to 10 conversations for improved usability. Users can still set `--limit 0` to show all conversations.

## 0.0.90.alpha (2025-09-02)

### Custom Tools System

**Custom Tools System**: Revolutionary custom tool integration allowing users to extend Kodelet with executable tools written in any programming language

- **Universal Language Support**: Create custom tools using Python, Bash, or any executable language with simple two-command protocol (`description` and `run`)
- **Automatic Discovery**: Tools automatically discovered from global (`~/.kodelet/tools`) and local (`./kodelet-tools`) directories with local override support
- **JSON Protocol**: Simple JSON-based input/output protocol with schema validation and structured error handling
- **Built-in Tool Generator**: New `custom-tools` fragment recipe generates complete tool templates with best practices and proper structure

## 0.0.89.alpha (2025-09-01)

### Configuration Management Enhancement

**Configuration Profile System**: Added comprehensive profile system for streamlined model configuration switching and management

- **Profile Management Commands**: New `kodelet profile` command group with `current`, `list`, `show`, and `use` subcommands for easy profile management
- **Dynamic Profile Switching**: Switch between named configuration profiles instantly without manual config file editing (`kodelet profile use premium`)
- **Profile Override Support**: New `--profile` flag available on all commands for temporary profile override (`kodelet run --profile fast "query"`)
- **Hierarchical Configuration**: Profiles support both global (`~/.kodelet/config.yaml`) and repository (`kodelet-config.yaml`) scopes with intelligent merging
- **Built-in Default Profile**: Special "default" profile uses base configuration without any profile settings
- **Tabular Profile Display**: Enhanced `kodelet profile list` with clean tabular format showing profile scope and active status
- **Mix-and-Match Support**: Profiles can configure different providers for main agent and subagent (e.g., Claude for main, OpenAI o3 for reasoning tasks)
- **Comprehensive Documentation**: Added detailed Architecture Decision Record (ADR 017) documenting the profile system design and implementation

## 0.0.88.alpha (2025-09-01)

### Model Support Enhancement

**xAI Grok Preset Renaming**: Renamed Grok preset package to xai for improved branding consistency

**Updated xAI Grok Model Configurations**: Enhanced model support with latest xAI Grok configurations
- Added new `grok-code-fast-1` model optimized for code-related tasks
- Updated pricing information for improved cost accuracy and transparency

## 0.0.87.alpha (2025-08-29)

### Pull Request Workflow Enhancement

**Draft Pull Request Support**: Added `-d/--draft` flag to `kodelet pr` command for creating draft pull requests that are not ready for review

## 0.0.86.alpha (2025-08-27)

### Build System Modernization

**mise Migration**: Comprehensive migration from Make to mise for improved development workflow and tool management

**Unified Tool Management**: Replaced Makefile with `mise.toml` configuration that automatically manages Go, Node.js, npm, and development tool versions for consistent environments across all team members


## 0.0.85.alpha (2025-08-25)

### Version Information Enhancement

**Build Time Tracking**: Enhanced version information with build timestamp for improved debugging and binary identification

## 0.0.84.alpha (2025-08-20)

### Documentation Enhancement

**Context File Naming Consistency**: Renamed AGENT.md to AGENTS.md throughout the codebase for improved clarity and consistency

- **File Rename**: Updated context file name from `AGENT.md` to `AGENTS.md` to better reflect its purpose as agent context documentation
- **Comprehensive Updates**: Updated all references in documentation, constants, tests, and system prompts to use the new naming convention
- **Backward Compatibility**: Maintained existing fallback behavior where `KODELET.md` is used when `AGENTS.md` is not present


## 0.0.83.alpha (2025-08-18)

### Model Support Enhancement

**GPT-5 Model Series Support**: Added models and pricing support for the new GPT-5 model family

## 0.0.82.alpha (2025-08-16)

### Fragment Organization Enhancement

**Hierarchical Fragment System**: Enhanced fragment architecture with nested directory support for improved organization and discoverability

- **GitHub Fragment Reorganization**: Moved GitHub-related fragments (`issue-resolve`, `pr`, `pr-respond`) from root level to organized `github/` subdirectory for better categorization
- **Nested Directory Support**: Fragment system now supports hierarchical organization with subdirectory paths (e.g., `github/issue-resolve` instead of `issue-resolve`)
- **Improved Fragment ID Generation**: Enhanced path handling to support nested fragment references while maintaining backward compatibility
- **Automated Migration**: Built-in commands automatically updated to use new fragment paths without user intervention

## 0.0.81.alpha (2025-08-15)

### Fragment-Based Architecture Enhancement

**Built-in Recipe System**: Core commands now use unified fragment-based architecture with built-in recipes for improved consistency and maintainability

- **Fragment-Powered Commands**: Migrated `commit`, `pr`, and `issue-resolve` commands to use built-in fragment recipes, providing more consistent and template-driven workflows
- **Enhanced Template Support**: PR command now supports custom template files through fragment arguments while maintaining backward compatibility
- **Improved Error Handling**: Fragment bash command execution now returns actual command output instead of generic error messages, improving debugging experience

### Agent Context Files Enhancement

**AGENT.md Context File Migration**: Enhanced context file management with migration from KODELET.md to AGENT.md for improved project understanding

- **Context File Priority System**: Automatic detection with AGENT.md taking precedence over KODELET.md, providing clear migration path for existing projects
- **Enhanced Documentation**: Added extensive agent context files section to MANUAL.md with creation guidelines and usage examples

## 0.0.79.alpha (2025-08-06)

### File Search Performance Improvements

**Intelligent Directory Filtering**: Enhanced glob tool with smart high-volume directory exclusion for significantly improved performance

- **Performance Optimization**: Automatically excludes high-volume directories (`.git`, `node_modules`, `build`, `dist`, `.cache`, `vendor`, etc.) by default to prevent result flooding and improve search speed
- **Selective Access Control**: New `include_high_volume` parameter allows including excluded directories when specifically needed
- **Development-Friendly**: Preserves access to common development directories (`.github`, `.vscode`, etc.) while filtering out performance-heavy directories
- **Backward Compatibility**: Existing glob patterns work unchanged with improved performance characteristics
- **Comprehensive Coverage**: Supports major build systems and package managers (NPM, Python, Go, Rust, Terraform, etc.)


## 0.0.78.alpha (2025-08-06)

### Model Support Enhancement

**Claude Opus 4.1 Model Support**: Added support for the new Claude Opus 4.1 model.
**Anthropic SDK**: Updated `anthropic-sdk-go` from v1.4.0 to v1.7.0 for improved API compatibility and performance
**Remove Deprecated Opus 3 Model**: Removed Opus 3 model support from pricing and model mapping, as they will be deprecated by Anthropic.


## 0.0.77.alpha (2025-07-28)

**Browser Automation Removal**: Completely removed browser automation functionality from Kodelet in favour of Playwright MCP

## 0.0.76.alpha (2025-07-26)

### Recipe Management System

**New Recipe Command**: Added comprehensive `kodelet recipe` command for managing fragments/recipes with metadata support

- **Recipe Listing**: `kodelet recipe list` displays all available recipes with metadata including name, description, and optional file paths
- **Recipe Preview**: `kodelet recipe show <recipe>` renders recipe content with metadata display and template argument substitution
- **JSON Output Support**: `--json` flag for programmatic recipe information access
- **Metadata Integration**: YAML frontmatter support in recipe files for enhanced organization
  ```yaml
  ---
  name: Recipe Display Name
  description: Brief recipe description
  allowed_tools: ["bash", "file_read"]
  allowed_commands: ["git *", "echo *"]
  ---
  ```

### Allowed Tools for agent and subagents

* Added `allowed_tools` config for agents and subagents to restrict tool usage.
* Also allow `allowed_tools` and `allowed_commands` to be specified in the recipe metadata.

## 0.0.75.alpha (2025-07-25)

### Security

- **Dependency Updates**: Updated vulnerable dependencies to resolve Dependabot alerts
  - `golang.org/x/net`: Fixed XSS vulnerabilities and HTTP proxy bypass issues
  - `golang.org/x/oauth2`: Fixed input validation flaws
  - `github.com/go-viper/mapstructure/v2`: Fixed information leakage in logs

## 0.0.74.alpha (2025-07-24)

### Commit Command Enhancements

**Configurable Coauthor Attribution**: Added flexible coauthor configuration for commit messages

- **Global Configuration**: Control coauthor attribution through `config.yaml` settings
  ```yaml
  commit:
    coauthor:
      enabled: true                    # Enable/disable coauthor attribution (default: true)
      name: "Kodelet"                  # Coauthor name (default: "Kodelet")
      email: "noreply@kodelet.com"     # Coauthor email (default: "noreply@kodelet.com")
  ```
- **Per-Command Control**: New `--no-coauthor` flag to disable coauthor attribution for individual commits
- **Environment Variable Support**: Configure via `KODELET_COMMIT_COAUTHOR_*` environment variables
- **Backward Compatibility**: Existing behavior maintained with coauthor attribution enabled by default

## 0.0.73.alpha (2025-07-23)

### API Reliability Enhancements

**Configurable API Retry Mechanism**: Added comprehensive retry configuration for improved API call reliability

```yaml
# API Retry Configuration
retry:
  attempts: 3              # Maximum retry attempts (both providers)
  initial_delay: 1000      # Initial delay in ms (OpenAI only)
  max_delay: 10000         # Maximum delay in ms (OpenAI only)
  backoff_type: "exponential"  # Backoff strategy (OpenAI only)
```

## 0.0.72.alpha (2025-07-22)

### Fragments/Receipts System

- **Template-Based Prompt Management**: Added comprehensive fragments system for creating reusable prompt templates with variable substitution and bash command execution
- **Dynamic Content Generation**: Support for `{{bash "cmd" "arg1" "arg2"}}` syntax to execute shell commands and embed their output directly into prompts
- **Variable Substitution**: Use `{{.variable_name}}` syntax with `--arg key=value` parameter passing for customizable templates
- **Flexible Directory Structure**: Fragments discovered in `./recipes/` (repository-specific) and `~/.kodelet/recipes/` (user-global) with precedence support
- **CLI Integration**: New `-r` flag for fragment selection, `--arg` for parameter passing, and `--fragment-dirs` for custom fragment directories
- **Comprehensive Documentation**: Added detailed documentation in `docs/FRAGMENTS.md` with examples and best practices


## 0.0.71.alpha (2025-07-19)

### Tool System Improvements

- **Enhanced File Edit Tool**: Added support for replace-all functionality to efficiently update multiple occurrences of text patterns across files
- **Streamlined File Reading**: Improved file_read tool with line limits, truncation handling, and better navigation metadata for large files
- **Tool Simplification**: Removed redundant file_multi_edit and batch tools, consolidating functionality into core tools for better performance and maintainability
- **Enhanced Web UI**: Updated frontend components with improved file truncation display and navigation controls

## 0.0.70.alpha (2025-07-18)

### Cross-Provider Subagent Support

- **Provider Mix-and-Match**: Added support for using different LLM providers and models between main agent and subagents
  - Configure main agent with Claude while using GPT models for subagents for cost optimization
  - Mix providers based on task requirements (e.g., Claude for complex analysis, GPT for simple tasks)
  - Independent configuration of provider, model, max tokens, and provider-specific settings
- **Flexible Configuration**: New `subagent` configuration section in `config.yaml` with comprehensive options
  - Provider selection independent of main agent
  - Model-specific configurations for optimal performance
  - Provider-specific settings (reasoning_effort for OpenAI, thinking_budget for Anthropic)
  - Complete OpenAI configuration support for subagents when using different providers
- **Enhanced Testing**: Comprehensive test coverage for cross-provider functionality and improved CI security

## 0.0.69.alpha (2025-07-17)

### LLM Usage Logging Enhancements

- **Enhanced Usage Tracking**: Improved LLM usage logging with request-specific output token tracking for more granular cost analysis
- **Structured Logging**: Added comprehensive structured logging for LLM usage metrics with detailed diagnostics
- **Usage Logging Control**: Added option to disable usage logging for internal operations to reduce noise in weak model workflows
- **Testing Coverage**: Added comprehensive test suite for LLM usage logging functionality to ensure reliability

### OpenAI Provider Configuration

Allow custom OpenAI provider configuration via `openai.api_key_env_var` setting in `config.yaml` to specify which environment variable to use for OpenAI-compatible LLM providers. There are sane presets for popular providers:
* OpenAI: `OPENAI_API_KEY`
* xAI: `XAI_API_KEY`

## 0.0.68.alpha (2025-07-16)

### Feedback System

- **New Feedback Command**: Added `kodelet feedback` command for interactive conversation feedback during the middle of a kodelet run
  - Send feedback to specific conversations with `--conversation-id` flag
  - Use `--follow` flag to send feedback to most recent conversation

## 0.0.67.alpha (2025-07-15)

### Background Process Persistence

- **Conversation Storage Enhancement**: Added support for background processes in conversation persistence
  - Background processes now properly saved and restored across conversation sessions
  - Enhanced SQLite storage with background process metadata and state tracking
  - Improved conversation continuity for long-running tasks and background operations
- **Database Schema Updates**: Extended conversation models to include background process information
  - New migration system for seamless database schema upgrades
  - Enhanced process utilities for better background task management
  - Updated conversation types to support background process lifecycle

## 0.0.65.alpha (2025-07-14)

### GitHub Copilot Integration

- **Copilot Authentication**: Added `kodelet copilot-login` and `kodelet copilot-logout` commands for GitHub Copilot integration
  - OAuth-based authentication flow for accessing GitHub Copilot services
  - Seamless integration with OpenAI client for Copilot-powered requests
  - Streamlined login process with improved user experience
- **Provider Terminology**: Refactored terminology from "ModelType" to "Provider" throughout the codebase for clarity
  - Updated conversation management, database schema, and web UI to use consistent "Provider" naming
  - Enhanced provider filtering and breakdown in conversation and usage commands
- **Database Optimizations**: Improved SQL query performance with explicit column selection and schema cleanup

## 0.0.64.alpha (2025-07-12)

### OpenAI-Compatible Provider Support

- **Provider Presets**: Added configuration-based preset system for popular OpenAI-compatible providers
  - Built-in `xai` preset with complete xAI Grok model configuration including pricing and reasoning categorization
  - Configurable via `openai.preset` in configuration files for seamless provider switching
- **Custom Provider Configuration**: Enhanced OpenAI client to support custom base URLs and model configurations
  - `OPENAI_API_BASE` environment variable support for alternative API endpoints
  - Auto-population of non-reasoning models from pricing configuration to reduce duplication
- **Backward Compatibility**: Maintains full compatibility with existing OpenAI configurations while enabling third-party providers

## 0.0.63.alpha (2025-07-12)

### Model Aliases Support

- **Configuration-based Model Aliases**: Added support for custom model aliases in configuration files
  to allow memorable names for frequently used models (e.g., `claude-sonnet-4-20250514` -> `sonnet-4`, `claude-4-opus-20250514` -> `opus-4`).
- **Streaming Improvements**: Better error handling and conversation saving for streaming message responses

## 0.0.62.alpha (2025-07-11)

### Conversation management improvements

- **Improved default sorting**: Changed default conversation sort order to `updated_at` for better user experience
- **Code organization**: Simplified SQLite conversation store naming and removed unused management methods
- **Documentation**: Updated project structure documentation with current file counts

## 0.0.61.alpha (2025-07-11)

### Introduce `sqlite` as the default conversation store

We use the `modernc.org/sqlite` for the sqlite implementation, which is a pure Go SQLite implementation that ensures compatibility across different platforms without requiring any C dependencies. This replaces the previous `bbolt` based store as bolt does not native support multiple-process access.

## 0.0.60.alpha (2025-07-10)

### refactor: replace `t.Error` with `t.Fatal` in tests with testify `assert` and `require`.

### PR response improvements

Now kodelet can not only make commit based on the PR comment, but also doing code review and answer questions based on user's comment.

## 0.0.59.alpha (2025-07-09)

### refactor: replace fmt.Errorf with pkg/errors for consistent error wrapping


## 0.0.58.alpha (2025-07-08)

### Support boltdb as the conversation store

### Support conversation import and export feature for sharing and backup

Added `kodelet conversation import|export|edit` commands for importing, exporting and editing conversations. Here are some examples of how to use it:

```bash
kodelet conversation export <conversation-id> $PATH # export conversation to a local file
kodelet conversation export --gist <conversation-id> # export conversation to a private gist
kodelet conversation export --public-gist <conversation-id> # export conversation to a public gist
kodelet conversation import $PATH # import conversation from a local file
kodelet conversation import https://example.com/conversation.json # import conversation from a URL
kodelet conversation edit <conversation-id> # edit conversation in a text editor
```

## 0.0.57.alpha (2025-07-08)

### Subagent Tool Simplification

- **Removed Model Strength Parameter**: Simplified subagent tool interface by removing the `model_strength` parameter. Going forward subagent will use the default model for tasks.

### Automatic Compacting

Add context auto-compact support to allow kodelet to run for a long period of time without hitting the context window limit.

## 0.0.56.alpha (2025-07-06)

### Test Improvements

Generally improve ROI of the tests by either removing the low value tests or improving the test coverage.

### Conversation WebUI and API Improvements

* Drastically improve conversation loading performance in web UI by implementing in-memory caching and file watching.
* Fixed the pagination issue in web UI.

### Others

* Support auto-reload of the Web UI via `make dev-server` in the dev mode using [air](https://github.com/air-verse/air).

## 0.0.55.alpha (2025-07-06)

### Conversation Web UI

Provide Web UI for conversations

## 0.0.54.alpha (2025-07-04)

### Store Structured Tool Result in Conversation

- **Structured Tool Results**: Complete architectural overhaul replacing string-based tool results with structured metadata storage
  - **Rich Metadata**: Tool results now capture structured data (file paths, line numbers, execution context, etc.) instead of plain strings
  - **Type-Safe Storage**: All tool outputs stored with type-safe metadata structures for better data integrity
  - **Improved Conversation Persistence**: Enhanced conversation storage with structured tool result metadata
  - **CLI Renderer System**: New renderer architecture generates CLI output from structured data at display time
  - **Web UI Foundation**: Structured data provides foundation for upcoming web UI conversation viewer

## 0.0.53.alpha (2025-07-03)

### Conversation Enhancement
- **Tool Results Display**: Tool execution results now properly display in conversation history and persist across sessions for both Anthropic and OpenAI

### SDLC Improvements
- **Linting Integration**: Added golangci-lint with comprehensive rules, Makefile targets, and CI integration
- **Code Cleanup**: Removed unused code and enhanced test coverage

### Usage Analytics Enhancement
- **Time Range Filtering**: Fixed `kodelet usage` command to properly filter conversations by `--since` and `--until` flags

## 0.0.52.alpha (2025-07-02)

### Security & Web Tools Enhancement
- **Domain Filtering for Web Tools**: Added configurable domain filtering system for web_fetch and browser tools
  - **Security Control**: New `allowed_domains_file` configuration option to restrict web tool access to specific domains
  - **Flexible Patterns**: Support for exact domain matches and glob patterns (e.g., `*.github.com`, `api.*.com`)
  - **Auto-Refresh**: Domain list refreshes every 30 seconds for dynamic control
  - **Localhost Bypass**: Localhost and internal addresses are always allowed regardless of domain filter
  - **Graceful Defaults**: When no domain file is configured, all domains are allowed for backward compatibility

### Anthropic Thinking Enhancements
**Interleaved Thinking**: Added support for interleaved thinking for Anthropic models that support it

Extended thinking with tool use in Claude 4 models supports [interleaved thinking](https://docs.anthropic.com/en/docs/build-with-claude/extended-thinking#interleaved-thinking), which enables Claude to think between tool calls and make more sophisticated reasoning after receiving tool results.

## 0.0.51.alpha (2025-07-01)

### Web Fetch Tool Enhancement
- **Localhost HTTP Support**: Enhanced web_fetch tool to allow HTTP URLs for localhost and internal addresses (127.0.0.1, ::1, localhost, etc.) while maintaining HTTPS requirement for external domains

## 0.0.50.alpha (2025-06-30)

### Configuration Enhancements
- **Optimized Thread Management**: Subagent thread creation now reuses parent client and usage tracking for better resource efficiency
- **Configurable Anthropic Access**: Added support for configurable Anthropic API access mode to improve API interaction flexibility

## 0.0.49.alpha (2025-06-30)

### Usage Analytics Command
- **New `kodelet usage` Command**: Added comprehensive token usage and cost tracking functionality

## 0.0.48.alpha (2025-06-30)

### Enhanced CLI Output System
- **New Presenter Package**: Introduced dedicated presenter package for consistent CLI output with color support and context-aware formatting
- **Improved User Experience**: Better structured output with success/error/warning indicators and statistics reporting
- **Context-Aware Colors**: Automatic terminal detection with color override support

## 0.0.47.alpha (2025-06-21)

### Token Refresh Improvements
- Improved Anthropic token refresh logic to refresh 10 minutes before expiration instead of after expiration

### Web Fetch Tool Enhancements
- Allow web fetch tool to fetch files directly without prompt summarise. This is particularly useful for fetching source code where you just want to have the raw content.

## 0.0.46.alpha (2025-06-20)

### Anthropic Usage Enhancements
- System prompt includes official Anthropic branding when using subscription models

## 0.0.45.alpha (2025-06-20)

### Authentication & Model Access

**Anthropic OAuth Login**: Added `kodelet anthropic-login` command for accessing subscription-based models
- OAuth-based authentication flow with automatic browser opening
- Supports subscription models not available via standard API key
- Credentials saved to `~/.kodelet/anthropic-subscription.json`
- Cross-platform browser support (macOS, Linux, Windows)

## 0.0.44.alpha (2025-06-18)

### Security & Configuration

**Configurable Bash Commands**: Added `allowed_commands` configuration to restrict bash tool execution

## 0.0.43.alpha (2025-06-18)

### Browser Automation Tools

- **New Browser Tools**: Added `navigate`, `get_page`, `click`, `type`, `screenshot`, and `wait_for` tools

### Chat Experience

- **TUI Log Redirection**: Chat logs redirected to separate files for cleaner TUI interface

## 0.0.42.alpha (2025-06-15)

### Background Process Management

- **Background Process Execution**: Enhanced bash tool with background process support for long-running tasks
  - **Background Flag**: New `background=true` parameter runs commands in background with process tracking
  - **Process Monitoring**: Background processes write output to `.kodelet/{PID}/out.log` files
  - **Non-blocking Execution**: Bash tool returns immediately with PID and log file location for background tasks
- **View Background Processes Tool**: Added comprehensive background process management capabilities
  - **Process Tracking**: View all background processes with PID, status, start time, and command details
  - **Status Monitoring**: Track running/stopped status of background processes across sessions
  - **Log File Access**: Easy access to log file paths for debugging and monitoring background tasks

### Developer Experience Improvements

- **Enhanced File Reading**: Changed file_read tool line numbering from 0-indexed to 1-indexed for better readability and consistency with editors
- **Comprehensive Documentation**: Added detailed MCP language server tools documentation with code intelligence capabilities and best practices

## 0.0.41.alpha (2025-06-12)

### Message Cleanup

- **Orphaned Message Cleanup**: Added automatic cleanup for orphaned messages in both Anthropic and OpenAI threads
  - **Thread Integrity**: Ensures conversation threads maintain proper message structure and relationships
  - **Memory Optimization**: Removes orphaned messages that could accumulate during failed operations
  - **Cross-Provider Support**: Consistent cleanup behavior across both Anthropic and OpenAI implementations

## 0.0.40.alpha2 (2025-06-12)

### GitHub Actions Template System

- **New Template Rendering**: Added GitHub Actions workflow template system with Go templating support
  - **Template File Support**: New `pkg/github/templates.go` with embedded workflow templates

### PR Command Enhancements

- **MCP Tool Support**: Added support for MCP tools in the PR command

## 0.0.40.alpha1 (2025-06-11)

### MCP Configuration Enhancement

- **Environment Variable Interpolation**: Added support for environment variable interpolation in MCP server configuration
  - **Dollar Sign Syntax**: Use `$VAR_NAME` in MCP env configuration to reference environment variables
  - **Dynamic Configuration**: Enables secure handling of API keys and secrets in MCP server environments
  - **Backward Compatibility**: Existing configurations continue to work unchanged

## 0.0.40.alpha (2025-06-11)

### Issue Resolution Enhancements

- **Intelligent Type Detection**: Enhanced `kodelet issue-resolve` with automatic type detection and workflow selection
  - **Smart Analysis**: Automatically categorizes issues as bug fixes, feature requests, or documentation updates
  - **Workflow Optimization**: Tailors resolution approach based on detected issue type
  - **Improved Testing**: Expanded test coverage for issue type detection logic

## 0.0.39.alpha2 (2025-06-11)

**PR Respond Command**: Improved `kodelet pr-respond` to fetch PR basic info using `gh pr view --json title,author,body,comments`

So that we don't run into the issue of check status permission error.

## 0.0.39.alpha1 (2025-06-11)

Make sure the `kodelet gha-agent-onboard` update the dev env setup step before `git add` and `git commit`.

## 0.0.39.alpha (2025-06-11)

### GitHub Actions Background Agent

- **New `kodelet gha-agent-onboard` Command**: Added automated onboarding for GitHub Actions-based background agent
  - **One-Command Setup**: Automates GitHub app installation, secret configuration, and workflow creation
  - **Secure Integration**: Handles `ANTHROPIC_API_KEY` secret setup with validation
  - **Auto PR Creation**: Creates git branch, workflow file, and pull request automatically
  - **Branch Management**: Stores and restores original branch after onboarding
  - **URL Validation**: Comprehensive validation for GitHub app URLs

## 0.0.38.alpha (2025-06-09)

### End-to-End Testing Infrastructure

- **Comprehensive Acceptance Testing**: Added complete end-to-end testing suite to ensure reliability across different environments
  - **Docker-Based E2E Tests**: New `make e2e-test-docker` command runs tests in isolated container environment
  - **Core Functionality Tests**: Tests covering basic commands, conversation management, and file operations
  - **Conversation Tests**: Validation of chat persistence, resume functionality, and conversation lifecycle
  - **Version Compatibility**: Automated testing of version commands and update mechanisms
  - **GitHub Actions Integration**: Added `/e2e-test` comment trigger for PR testing with proper permissions

### Minor Improvements

**Updated Co-authorship Attribution**: Changed commit co-author email from `kodelet@tryopsmate.ai` to `noreply@kodelet.com`

## 0.0.37.alpha (2025-06-08)

### Issue Resolution Configuration Enhancement

- **Configurable Bot Mention**: Added `--bot-mention` flag to `resolve` and `issue-resolve` commands to customize bot mentions (defaults to `@kodelet`)

### PR Response Enhancement

- **Git Diff Context**: Enhanced `kodelet pr-respond` to include git diff in PR response data
  - **Better Code Context**: PR responses prompt now have access to actual code changes via `gh pr diff`, so that kodelet can make more informed responses by understanding what code was changed

## 0.0.36.alpha (2025-06-04)

### Conversation Continuity Enhancements

- **Follow Flag Implementation**: Added `--follow` / `-f` flag for seamless conversation continuation
  - **Run Command**: `kodelet run --follow "continue working"` resumes most recent conversation automatically
  - **Chat Command**: `kodelet chat --follow` enters interactive mode with most recent conversation loaded
  - **Smart Conflict Detection**: Prevents using `--follow` and `--resume` flags together with clear error messages
  - **Graceful Fallbacks**: When no conversations exist, starts new conversation with informative warning

## 0.0.35.alpha (2025-06-03)

### Enhanced PR Response System

- **Focused Comment Data Fetching**: Improved `kodelet pr-respond` with targeted comment analysis
  - **Smart Data Fetching**: When `--review-id` or `--issue-comment-id` is specified, fetches specific comment details and related discussions for focused responses
  - **Automatic @kodelet Detection**: When no comment-id provided, automatically finds latest @kodelet mention with contextual discussions
  - **Reduced Noise**: Removed redundant all-comments fetching, keeping only relevant focused sections
  - **Clean Repository Management**: Fixed accidental binary inclusion in commit history with proper cleanup

## 0.0.34.alpha (2025-06-02)

### Command Restructure

- **Renamed resolve command to issue-resolve**: Enhanced CLI clarity while maintaining full backward compatibility
  - Created dedicated `issue_resolve.go` file with complete implementation
  - Original `resolve` command acts as deprecated wrapper with migration notice
  - No breaking changes - existing scripts continue to work

### Configuration Enhancements

- **Layered Configuration System**: Implemented intelligent configuration merging with fallback behavior
  - **Global base**: Loads `~/.kodelet/config.yaml` as the foundation
  - **Repository override**: Merges `kodelet-config.yaml` on top, overriding only specified settings
  - **Minimal repo configs**: Only need to specify settings that differ from global defaults
  - **Automatic inheritance**: API keys, logging, and other global preferences are preserved
  - **Clear naming**: `kodelet-config.yaml` for repo-level, `config.yaml` for global only

```bash
# New recommended command
kodelet issue-resolve --issue-url https://github.com/owner/repo/issues/123

# Legacy command (still works, shows deprecation notice)
kodelet resolve --issue-url https://github.com/owner/repo/issues/123
```

## 0.0.33.alpha (2025-06-02)

### PR Comment Response System

- **New `kodelet pr-respond` Command**: Added intelligent PR comment response capability
  - **Focused Comment Handling**: Responds to specific PR comments with targeted code changes
  - **@kodelet Mention Detection**: Automatically finds latest @kodelet mentions when no comment ID specified
  - **Smart Comment Analysis**: Analyzes comment requests and implements precise changes without scope creep
  - **GitHub CLI Integration**: Uses `gh pr view` and comment APIs for seamless GitHub workflow integration
  - **Automatic Code Updates**: Makes targeted changes and commits them with `--no-confirm` flag
  - **Comment Reply System**: Responds to the original comment with summary of actions taken

### Enhanced GitHub Actions Integration

- **Comprehensive PR Review Support**: Updated `kodelet-background.yml` workflow for complete PR interaction
  - **Multi-Event Support**: Handles `pull_request_review_comment`, `pull_request_review`, and `issue_comment` events
  - **Context-Aware Processing**: Automatically detects whether comment is on PR or issue and routes appropriately
  - **Comment ID Tracking**: Passes specific comment IDs to `pr-respond` command for precise targeting
  - **Enhanced Error Handling**: Improved error reporting with detailed workflow logs and user-friendly messages
  - **Smart Event Routing**: Distinguishes between PR comments and issue comments for appropriate tool selection

### Logging Infrastructure Improvements

- **Configurable Log Format**: Added support for both JSON and text log formats
  - **New Configuration Options**: Added `log_format` config setting and corresponding environment variable
  - **Text Format Default**: Changed default from JSON to human-readable text format with full timestamps
  - **Backward Compatibility**: JSON format still available via configuration for structured logging needs
  - **Enhanced Readability**: Improved development experience with formatted text output

### Watch Mode Reliability

- **Improved Signal Handling**: Enhanced graceful shutdown in watch mode
  - **Context Management**: Better context propagation and cancellation handling
  - **Error Logging**: Fixed error logging in watch mode using `context.TODO()` when context is cancelled
  - **Signal Processing**: Improved handling of SIGINT and SIGTERM for clean shutdown

### Technical Improvements

- **Enhanced Prerequisites Validation**: All PR-related commands now validate git repository, GitHub CLI installation, and authentication
- **Robust Error Handling**: Comprehensive error checking with clear user guidance for missing dependencies
- **Configuration Management**: Added new configuration options with proper defaults and environment variable support
- **Code Quality**: Improved code organization and consistency across PR-related commands

### Usage Examples

```bash
# Respond to specific PR review comment
kodelet pr-respond --pr-url https://github.com/owner/repo/pull/123 --review-id 456789

# Respond to specific PR issue comment
kodelet pr-respond --pr-url https://github.com/owner/repo/pull/123 --issue-comment-id 789012

# Respond to latest @kodelet mention in PR
kodelet pr-respond --pr-url https://github.com/owner/repo/pull/123

# Configure text log format (default)
export KODELET_LOG_FORMAT="text"

# Configure JSON log format for structured logging
export KODELET_LOG_FORMAT="json"
```

## 0.0.32.alpha (2025-06-02)

### GitHub Issue Resolution

- **New `kodelet resolve` Command**: Added autonomous GitHub issue resolution capability
  - **Issue Analysis**: Automatically fetches and analyzes GitHub issues using `gh issue view`
  - **Smart Branch Creation**: Creates branches with naming pattern `kodelet/issue-{number}-{descriptive-name}`
  - **Autonomous Resolution**: Works through issue requirements step-by-step with todo tracking
  - **Automatic PR Creation**: Integrates with existing `kodelet pr` command to create pull requests
  - **Issue Commenting**: Automatically updates original issue with PR link and completion status
  - **Prerequisites Validation**: Ensures git repository, GitHub CLI installation, and authentication

### Enhanced Commit Command

- **Automatic Commit Generation**: Added `--no-confirm` flag for autonomous commit workflows
  - **Streamlined Automation**: Skip confirmation prompts when called from automated scripts
  - **Integration Ready**: Designed for use with `kodelet resolve` and CI/CD workflows
  - **Backward Compatibility**: Maintains existing confirmation behavior by default

### Documentation Improvements

- **Simplified KODELET.md**: Consolidated and streamlined key documentation sections
  - **Engineering Principles**: Added core development principles with linting, testing, and documentation requirements
  - **Streamlined Configuration**: Simplified configuration examples and removed redundant sections
  - **Focused Command Reference**: Concentrated on most commonly used commands and patterns
  - **Updated Architecture**: Refined LLM architecture documentation and logger usage examples

### Architecture Decision Record

- **ADR 013 Update**: Comprehensive revision of CLI background support approach
  - **Prompt-Based Orchestration**: Selected simpler prompt-based approach following `kodelet pr` pattern
  - **Implementation Strategy**: Detailed comparison of orchestration approaches with selected solution
  - **GitHub Actions Integration**: Defined workflow integration patterns for automated issue resolution

### Technical Improvements

- **MCP Tool Support**: Enhanced `kodelet resolve` with Model Context Protocol tool integration
- **Graceful Cancellation**: Added proper signal handling and context cancellation for long-running operations
- **Error Handling**: Comprehensive prerequisite validation with clear error messages and installation guidance
- **Test Coverage**: Added unit tests for issue resolution prompt generation and validation logic

### Usage Examples

```bash
# Resolve a GitHub issue autonomously
kodelet resolve --issue-url https://github.com/owner/repo/issues/123

# Create commits without confirmation (for automation)
kodelet commit --short --no-confirm

# Integration with existing PR workflow
kodelet pr  # Works seamlessly after kodelet resolve
```

### Integration Capabilities

- **GitHub Actions Ready**: Designed for automated issue resolution in CI/CD pipelines
- **Existing Tool Reuse**: Leverages all existing tools (grep, file operations, bash, etc.) through LLM orchestration
- **Conversation Persistence**: Maintains conversation history for debugging and analysis
- **Cost Tracking**: Provides detailed token usage and cost statistics for monitoring

## 0.0.31.alpha (2025-05-30)

### Conversation Context Management

- **Max-Turns Configuration**: Added configurable conversation turn limits to prevent excessive context growth
  - **CLI Flags**: New `--max-turns` flag for `chat` and `run` commands (default: 50 turns)
  - **Context Control**: Helps manage token usage and prevents runaway conversation loops
  - **Flexible Limits**: Set to 0 for unlimited turns, or negative values are treated as no limit

### LLM Caching Enhancements

- **Anthropic Message Caching**: Implemented configurable message caching for Anthropic threads
  - **Cache Configuration**: New `--cache-every` flag and `cache_every` config option (default: 10 interactions)
  - **Performance Optimization**: Reduces API costs by caching frequently accessed message history
  - **Anthropic-Specific**: Optimized for Anthropic's caching capabilities to improve response times

### Todo Management Improvements

- **Enhanced File Path Management**: Improved todo file organization and error handling
  - **Dedicated Directory**: Todo files now stored in `.kodelet/` directory for better organization
  - **Robust Error Handling**: Better error reporting when todo file paths cannot be determined
  - **Session-Based Storage**: Todo files remain session-specific with improved path resolution

### Technical Improvements

- **Debug Logging**: Added comprehensive debug logging for LLM turn limit checks and caching behavior
  - **Turn Tracking**: Better visibility into conversation turn counting for both Anthropic and OpenAI interactions
  - **Cache Debugging**: Detailed logging for message caching operations and decisions
- **Configuration Management**: Enhanced configuration handling for new caching and turn limit features
  - **Backward Compatibility**: All new features have sensible defaults and don't break existing configurations
  - **Provider-Specific**: Turn limits and caching options are intelligently applied based on LLM provider capabilities

### Bug Fixes

- **Todo Tool Reliability**: Fixed potential crashes when todo file paths cannot be determined
- **Configuration Loading**: Improved handling of missing or invalid configuration values for new features

## 0.0.30.alpha (2025-05-29)

### User Experience Improvements

- **Enhanced Tool Output Visibility**: Improved user-facing output for better transparency and debugging
  - **Bash Tool**: Command output and errors are now both shown to users, with errors appended after command output for better context
  - **Batch Tool**: All tool results are now displayed to users, including those that encounter errors, providing complete visibility into batch operations
  - **SubAgent Tool**: Simplified output handling to ensure consistent display of subagent results to users

## 0.0.29.alpha (2025-05-29)

### Major Architectural Improvements

- **Tool Result Interface Redesign**: Complete overhaul of tool execution and result handling
  - **Dual-Facing Results**: Implemented `ToolResult` interface with separate `UserFacing()` and `AssistantFacing()` methods for optimal output formatting
  - **Structured Tool Results**: Added dedicated result types for all tools (`GrepToolResult`, `FileMultiEditToolResult`, `GlobToolResult`, `SubAgentToolResult`, etc.)
  - **Enhanced Error Handling**: Improved error reporting and debugging capabilities across all tool operations
  - **Better User Experience**: User-facing results are optimized for readability while assistant-facing results provide structured data for LLM processing

### Context-Aware Logging Infrastructure

- **New Logger Package**: Implemented comprehensive context-aware structured logging using Logrus
  - **Context Propagation**: Automatic logger context propagation through `logger.G(ctx)` for consistent logging across the application
  - **Structured Fields**: Enhanced logging with contextual fields using `log.WithFields()` for better observability
  - **Configurable Log Levels**: Added support for configurable log levels across all application components

### Enhanced Tool Capabilities

- **File Multi-Edit Tool**: Enhanced with diff generation and detailed result reporting
  - Advanced result handling with before/after comparisons
  - Clear reporting of the number of replacements made
  - Improved validation to prevent unintended mass replacements

- **Grep Tool Improvements**: Enhanced search result handling and formatting
  - Structured result presentation with file paths, line numbers, and matched content
  - Better handling of large result sets with truncation notifications
  - Improved error reporting for invalid patterns or file access issues

- **Batch Tool Refinements**: Improved parallel tool execution with better result aggregation
  - Enhanced error handling for failed batch operations
  - Clearer result presentation for multiple tool executions
  - Better validation to prevent nested batch operations

### Technical Improvements

**Configuration Updates**: Enhanced logging configuration options
- Added log level configuration to sample config files
- Improved CLI flag handling for logging options
- Better integration with existing configuration management

### Developer Experience

- **Enhanced Documentation**: Updated KODELET.md with comprehensive logging usage examples
- **Improved Testing**: All tool result interfaces now have comprehensive test coverage
- **Better Error Messages**: More descriptive error messages throughout the application for easier debugging

## 0.0.28.alpha (2025-05-27)

### Major Refactoring

- **Command Configuration Redesign**: Comprehensive refactoring of CLI command flag handling and configuration management
  - **Type-Safe Configuration**: Introduced dedicated configuration structs for all commands (`CommitConfig`, `ConversationListConfig`, `ConversationDeleteConfig`, `ConversationShowConfig`, `PRConfig`, `RunConfig`, `UpdateConfig`, `WatchConfig`)
  - **Centralized Defaults**: Each command now has a `NewXConfig()` function that provides sensible default values
  - **Improved Flag Handling**: Replaced global variables with proper flag extraction functions that read values safely using Cobra's flag methods
  - **Enhanced Validation**: Added configuration validation with descriptive error messages for invalid inputs

### MCP Configuration Improvements

- **Robust Configuration Loading**: Improved MCP (Model Context Protocol) server configuration handling
  - **YAML-Based Loading**: Migrated from Viper's complex nested map handling to direct YAML parsing for better type safety
  - **Structured Configuration**: Enhanced `MCPConfig` and `MCPServerConfig` types with proper YAML tags
  - **Better Error Handling**: More descriptive error messages when MCP configuration fails to load
  - **Configuration File Safety**: Added proper file existence checks and graceful handling of missing config files

### Technical Improvements

- **Code Quality**: Eliminated global variables in CLI commands in favor of structured configuration patterns
- **Maintainability**: Each command now follows a consistent pattern: `NewXConfig()` → `getXConfigFromFlags()` → validation → execution
- **Type Safety**: Enhanced type safety across all command configurations with proper struct definitions
- **Testing Support**: Improved testability by removing global state dependencies

### Breaking Changes

- **Internal API Changes**: Command flag handling has been completely restructured (affects only internal APIs, not user-facing CLI)
- **Configuration Structure**: MCP configuration loading mechanism has changed (existing config files remain compatible)

### Dependencies

- **Added**: `gopkg.in/yaml.v2` for improved YAML configuration parsing
- **Updated**: Various dependency updates for better stability

### Bug Fixes

- **MCP Configuration**: Fixed issues with complex nested MCP server configurations not loading properly
- **Flag Validation**: Improved error handling for invalid command-line flag combinations
- **Configuration Loading**: Better handling of missing or malformed configuration files

## 0.0.26.alpha (2025-05-24)

### Major Features

- **Image Input Support**: Added comprehensive multimodal capabilities to Kodelet
  - **CLI Integration**: New `--image` flag supports multiple images per message via local files or HTTPS URLs
  - **Vision-Enabled Models**: Full support for Anthropic Claude models with vision capabilities
  - **Multiple Input Types**: Supports JPEG, PNG, GIF, and WebP formats with automatic validation
  - **Security First**: Only HTTPS URLs accepted for remote images, with 5MB file size limits
  - **Interactive Mode**: Added `/add-image` and `/remove-image` commands in chat mode
  - **Dual Provider Support**: Anthropic (full vision support) and OpenAI (graceful text-only fallback)

### New Tools

- **Image Recognition Tool**: Added dedicated `image_recognition` tool for vision-enabled AI analysis
  - Process images from local files or remote HTTPS URLs
  - Extract specific information from screenshots, diagrams, and mockups
  - Integrated with existing LLM workflow for seamless multimodal interactions
  - Support for architecture analysis, UI/UX feedback, and code review from screenshots

### Technical Improvements

- **Thread Interface Extension**: Updated `AddUserMessage` to support optional image inputs
  - Maintains backward compatibility with existing text-only workflows
  - Enhanced message options with `Images` field for multimodal content
- **Provider-Specific Implementation**:
  - **Anthropic**: Full vision support with base64 encoding and URL references
  - **OpenAI**: Graceful fallback with warning messages for unsupported vision features
- **Comprehensive Testing**: Added extensive test coverage for image processing and validation
- **Error Handling**: Robust validation for file formats, sizes, and accessibility

### Architecture Decision Record

- **ADR 011**: Documented complete design decisions for image input support
  - Security considerations and validation strategies
  - Multi-provider architecture approach
  - Implementation phases and future expansion plans

### Usage Examples

```bash
# Single image analysis
kodelet run --image /path/to/screenshot.png "What's wrong with this UI?"

# Multiple images comparison
kodelet run --image diagram.png --image https://example.com/mockup.jpg "Compare these designs"

# Architecture review
kodelet run --image ./architecture.png "Review this system architecture"
```

### Documentation Updates

- **Enhanced README**: Added vision capabilities to key features section
- **Updated KODELET.md**: Comprehensive documentation for image input usage
- **Security Guidelines**: Clear documentation of HTTPS-only policy and file size limits

## 0.0.25.alpha (2025-05-23)

### Major Updates

- **Claude Sonnet 4.0 Integration**: Upgraded default model from Claude 3.7 Sonnet to the new Claude Sonnet 4.0
  - Updated all configuration files, documentation, and code references
  - Changed default model constant from `ModelClaude3_7SonnetLatest` to `ModelClaudeSonnet4_0`
  - Enhanced performance and capabilities with the latest Claude model

- **Anthropic SDK Upgrade**: Major update to Anthropic SDK from v0.2.0-beta.3 to v1.2.0
  - **Breaking Changes**: Updated API interface to use stable SDK release
  - **Streaming Support**: Implemented streaming message responses for better user experience
  - **Improved Type Safety**: Updated all content block handling to use new API structure
  - **Enhanced Error Handling**: Better error reporting with streaming API
  - **Pricing Integration**: Added support for new Claude 4 Opus and Sonnet 4.0 pricing tiers

### Technical Improvements

- **Message Processing**: Refactored message handling to work with new SDK structure
  - Updated `OfRequestTextBlock` → `OfText`
  - Updated `OfRequestToolUseBlock` → `OfToolUse`
  - Updated `OfRequestToolResultBlock` → `OfToolResult`
  - Updated `OfRequestThinkingBlock` → `OfThinking`

- **Pricing Updates**: Added comprehensive pricing support for new Claude models
  - Claude Sonnet 4.0: $3/$15 per million tokens (input/output)
  - Claude 4 Opus: $15/$75 per million tokens (input/output)
  - Maintained backward compatibility with legacy model pricing

- **Configuration Updates**: Updated all default configurations across the codebase
  - Environment variable examples now use `claude-sonnet-4-0`
  - Sample configuration files updated with new model names
  - Command-line help text reflects new default models

### Documentation

- **Updated Examples**: All documentation examples now use Claude Sonnet 4.0 as the default
- **Migration Guide**: Configuration files and environment variables automatically use new model names
- **Pricing Documentation**: Updated cost calculations to reflect new model pricing

### Backward Compatibility

- Existing configurations will continue to work
- Legacy model names are still supported
- Automatic model detection and pricing fallback for unsupported models

## 0.0.24.alpha (2025-05-22)

### New Features
- **OpenAI LLM Integration**: Added provider support, model classification, pricing API integration, and pricing updates.
- **Dynamic Message Extraction**: Upgraded thread retrieval to extract structured messages and choose providers dynamically.

### Refactoring
- **Anthropic Deserialization**: Simplified ExtractMessages with a new DeserializeMessages function.
- **Message Modeling**: Modularized and centralized message model handling across TUI and core packages.

## 0.0.23.alpha (2025-05-21)

### New Features
- **Pull Request Command**: Added new `kodelet pr` command to generate AI-powered pull requests
  - Automatically analyzes git diffs to create meaningful PR titles and descriptions
  - Integrates with GitHub CLI for seamless PR creation
  - Supports custom PR templates via `--template-file` flag
  - Provides detailed analysis of changes for better PR quality

## 0.0.22.alpha (2025-05-20)

### Features
- **Conversation Management**: Improved conversation persistence and concurrency safety
- **Thread Context**: Added context cancellation and signal handling for graceful shutdown

### Refactoring
- Extracted tracing and message exchange logic into separate methods in Anthropic client

## 0.0.21.alpha (2025-05-20)

### New Features

- **MCP Integration**: Added support for the Model Context Protocol (MCP) which allows Kodelet to connect to external tools and services
  - New MCP server configuration options in `config.yaml`
  - Support for both stdio and SSE transport modes
  - Tool whitelisting for granular control over what tools are allowed to avoid prompt bloat.

- **File Access Tracking**: Added file last access tracking to conversation persistence
  - Improves context management for files accessed during conversations
  - Enables better persistence of file interactions

### Configuration

Added new configuration section for MCP in `config.yaml`:

```yaml
mcp:
  servers:
    fs:
      command: "npx"  # Command to execute for stdio server
      args: ["-y", "@modelcontextprotocol/server-filesystem", "/path/to/allowed/files"]
      tool_white_list: ["list_directory"]  # Optional tool white list
```

### Dependencies

- Added MCP Go client (`github.com/mark3labs/mcp-go v0.29.0`)
- Added `github.com/hashicorp/go-multierror v1.1.1` for error handling

### Improvements

- **Code Cleanup**: Removed unused code

## 0.0.19.alpha (2025-05-19)

### Improvements

- **Enhanced Grep Tool**:
  - Improved file pattern matching to support both base name and relative path matches
  - Files now match if either their relative path or base name matches the include pattern
  - Example: `*.go` will now match both `foo.go` and `pkg/foo/bar.go`

## 0.0.18.alpha (2025-05-19)

### New Features

- **Configurable Weak Model Tokens**: Added support for configuring maximum token output for weak models
  - Added `weak_model_max_tokens` configuration option (default: 8192)
  - Added `--weak-model-max-tokens` command line flag
  - Added corresponding environment variable `KODELET_WEAK_MODEL_MAX_TOKENS`
- **Enhanced Model Selection**: Improved model selection logic to use appropriate token limits based on model type

### Improvements

- **Configuration Wizard**: Updated initialization wizard to configure weak model token limits
- **Documentation Updates**: Enhanced configuration examples in KODELET.md and DEVELOPMENT.md

## 0.0.17.alpha (2025-05-19)

### New Features

- **Thinking Tokens Support**: Added support for handling Anthropic thinking events
  - Integrated with Anthropic API to capture model thinking process
  - Added thinking tokens configuration to Kodelet LLM configuration
- **Improved Conversation Management**: Completely redesigned conversation commands
  - Added dedicated `kodelet conversation` namespace for managing saved chats
  - Implemented advanced filtering and sorting options
  - Added multiple output formats (text, JSON, raw) for viewing conversations
  - Simplified resuming conversations in both chat and one-shot modes
- **Enhanced One-shot Experience**: Improved `run` command capabilities
  - Added support for piped input from other commands
  - Implemented conversation persistence for one-shot queries
  - Added ability to resume conversations with `--resume` flag

## 0.0.16.alpha (2025-05-18)

### New Features

- **File Multi-Edit Tool**: Added new `file_multi_edit` tool to support editing multiple occurrences of text in a file
  - Allows efficient modification of repeated patterns in large files
  - Provides clear reporting on number of replacements made
  - Includes validation to prevent unintended mass replacements

### Improvements

- **Enhanced Grep Tool**:
  - Upgraded pattern matching with doublestar library for more powerful glob support
  - Improved file path handling to use absolute paths by default
  - Better documentation with detailed examples for pattern parameter
- Fixed trailing newlines in multiple system prompt files
- Code formatting and style improvements

## 0.0.15.alpha (2025-05-17)

### New Features

- **Web Fetch Tool**: Added new `web_fetch` tool for retrieving and processing content from websites
  - Securely fetch content from HTTPS URLs with same-domain redirect protection
  - Convert HTML to Markdown for better readability in CLI context
  - Extract specific information using AI processing
  - Perfect for retrieving documentation, API specifications, and other web content

### Dependencies

- Added `github.com/JohannesKaufmann/html-to-markdown` for HTML to Markdown conversion

## 0.0.14.alpha (2025-05-16)

### New Features

- **Interactive Setup Wizard**: Added a new `kodelet init` command that provides an interactive setup experience for first-time users
  - Guides users through configuring their Anthropic API key
  - Automatically detects shell type (bash, zsh, fish) and offers to add the API key to the appropriate profile
  - Configures model preferences with sensible defaults
  - Creates the required configuration files and directories

### Improvements

- **Enhanced Installation Script**: Updated the `install.sh` script to:
  - Automatically detect shell type and add Kodelet to PATH
  - Launch the new init wizard after installation when no API key is detected
  - Provide better guidance for different shell environments

### Bug Fixes

- Fixed debug output in subagent prompt generation (removed unintended print statement)

### Dependencies

- Added `golang.org/x/term` package for secure password input
- Updated `golang.org/x/sys` from v0.32.0 to v0.33.0

## 0.0.12.alpha (2025-05-16)

### System Prompt Refactoring

- **Complete Template Overhaul**: Refactored system prompt generation with a modular, template-driven design
  - Implemented new renderer with embedded filesystem for template storage
  - Created component-based template system with reusable sections
  - Added support for conditional template rendering based on feature configuration
- **Improved Configuration**: Added PromptConfig system for fine-grained control of enabled features
- **Enhanced Testing**: Added comprehensive test suite for template rendering and system prompt generation
- **Code Organization**: Moved constant definitions to dedicated constants.go file

## 0.0.11.alpha (2025-05-16)

### Self-Update Command

- **New Command**: Added `kodelet update` for easy version management
  - Download and install the latest Kodelet version with a single command
  - Support for installing specific versions with `--version` flag
  - Auto-detection of platform (OS and architecture)
  - Automatic handling of permission requirements
- **Improved User Experience**: No need to manually download and install new versions
- **Version Management**: Updated README with instructions for updating

## 0.0.10.alpha (2025-05-16)

### Enhanced Subagent and Tool System

- **Improved Subagent Tool**: Completely redesigned subagent system prompt with better task delegation and consistent formatting
- **System Prompt Updates**: Modernized system prompts with consistent backtick formatting for tool references
- **New Glob Tool**: Added `glob_tool` for efficient file pattern matching with support for complex patterns
- **Enhanced Grep Tool**:
  - Added filtering to skip hidden files/directories
  - Implemented result sorting by modification time (newest first)
  - Added result truncation (100 files max) with clear notifications

### Bug Fixes

- Fixed file tracking in watch mode by properly setting file last accessed time

### Dependencies

- Added `github.com/bmatcuk/doublestar/v4 v4.8.1` for glob pattern matching support

## 0.0.9.alpha (2025-05-15)

### Package Structure Refactoring

- **Type Reorganization**: Moved types to more appropriate packages
  - Relocated LLM types from `pkg/llm/types` to `pkg/types/llm`
  - Moved tool interfaces from `pkg/tools` to `pkg/types/tools`
  - Integrated state management from `pkg/state` into `pkg/tools`
- **Improved Dependency Management**: Reduced circular dependencies and enhanced code modularity

### Batch Tool Implementation

- Added new `batch` tool for executing multiple independent tool calls in parallel
- Enhanced performance by reducing latency and context switching with parallel tool execution
- Implemented validation to prevent nested batch operations

### Other Improvements

- Enhanced error handling with `github.com/pkg/errors` for better error context and tracing
- Implemented more robust tool discovery and validation mechanisms
- Improved state management to support tool-specific configurations
- Code formatting and documentation updates

## 0.0.8.alpha1 (2025-05-14)

- Minior TUI message input fix

## 0.0.8.alpha (2025-05-14)

### SubAgent Tool Implementation

- Added new subagent tool functionality for delegating complex tasks
- Enhanced capabilities for semantic search and handling nuanced queries

### OpenTelemetry Tracing Implementation

- Added comprehensive OpenTelemetry tracing support for enhanced observability to support the subagent tool
- New `/pkg/telemetry` package with tracing initialization and helper functions
- Instrumented CLI commands, LLM interactions, and tool executions with tracing
- Added configuration options for enabling/disabling tracing and sampling strategies
- Created documentation in `docs/observability.md` explaining usage and configuration

### Thread Management Improvements

- Refactored thread architecture for better management of LLM interactions
- Improved token usage tracking and management
- Enhanced error handling and persistence functionality

### Chat UI Improvements

- Support multiline input with `Ctrl+S` to send the message

## 0.0.7.alpha (2025-05-13)

### Conversation Persistence

The main feature in this release is the addition of conversation persistence, allowing users to save, load, and manage chat conversations across sessions.

- **Conversation Management**: Save and load conversation history with persistent storage
- **Chat List Command**: Browse, filter, and sort saved conversations
- **Improved TUI**: Enhanced terminal UI with support for loading existing conversations
- **Weak Model Support**: Additional configuration options for message handling with less capable models

### Architectural Improvements

- Refactored LLM interfaces with better separation of concerns
- Enhanced token usage calculation and reporting
- Renamed legacy chat UI to "plain UI" with updated command structure

### Documentation

- Added detailed development guide at `docs/DEVELOPMENT.md`
- Created ADR for conversation persistence design decisions

## 0.0.6.alpha1 (2025-05-12)

- Added context window size tracking and cost calculation
- Separated the usage and cost stats into two lines in the TUI
- Bug fix: make sure that the watch command does not process binary files
- Nicer spinner for the TUI
## 0.0.6.alpha (2025-05-11)

- Added token usage and cost tracking for the LLM usage

## 0.0.5.alpha (2025-05-10)

- Added new LLM architecture with Thread abstraction that unifies all interactions with Claude API

## 0.0.4.alpha (2025-05-09)

- Added new `watch` command to monitor file changes and provide AI assistance, support for special `@kodelet` comments to trigger automatic code analysis and generation.
- Improved chat TUI with better text wrapping and no character limit
- Added `--short` flag to commit command for generating concise commit messages
- Fix the [cache control issue](https://github.com/anthropics/anthropic-sdk-go/issues/180) via explicitly setting `{"type": "ephemeral"}` for the system prompt.

## 0.0.3.alpha1 (2025-05-09)

- Reduce the log level of README.md and KODELET.md to `debug` to avoid cluttering the console output.

## 0.0.3.alpha (2025-05-09)

- Minor tweaks on the chat TUI (e.g. a rad ascii art and processing spinner)
- Added a new command `/help` to show the help message
- Added a new command `/clear` to clear the screen
- Added a new command `/bash` to execute the chat context

### Bug fixes

- Stream out the output from the llm whenever the it responds, instead of buffering it.
- Use `YYYY-MM-DD` in the system prompt instead of the time, so that we can have more efficient cache control for the purpose of cost optimisation.

## 0.0.2.alpha1

Initial release of the kodelet
