# Kodelet User Manual

Kodelet is a lightweight agentic SWE Agent that runs as an interactive CLI tool in your terminal. It is capable of performing software engineering and production operating tasks.

## Table of Contents

- [Installation](#installation)
  - [Using Install Script](#using-install-script)
  - [Prerequisites](#prerequisites)
- [Updating](#updating)
- [Usage Modes](#usage-modes)
  - [Local background server](#local-background-server)
  - [One-shot Mode](#one-shot-mode)
  - [Terminal Chat TUI](#terminal-chat-tui)
  - [Interactive Chat Mode (ACP)](#interactive-chat-mode-acp)
  - [Web UI Server](#web-ui-server)
    - [Control-plane container](#control-plane-container)
  - [Workspace-bound Runners](#workspace-bound-runners)
  - [Git Integration](#git-integration)
  - [Image Input Support](#image-input-support)
  - [Conversation Continuation](#conversation-continuation)
  - [Context Compaction](#context-compaction)
  - [Conversation Management](#conversation-management)
  - [Projects](#projects)
- [Agent Context Files](#agent-context-files)
  - [Creating Context Files](#creating-context-files)
  - [Context File Priority](#context-file-priority)
  - [Best Practices](#best-practices)
- [Shell Completion](#shell-completion)
  - [Setup Instructions](#setup-instructions)
  - [Additional Options](#additional-options)
- [Configuration](#configuration)
  - [Environment Variables](#environment-variables)
  - [Configuration File](#configuration-file)
  - [Command Line Flags](#command-line-flags)
- [Configuration Profiles](#configuration-profiles)
  - [Profile Definition](#profile-definition)
  - [Profile Management Commands](#profile-management-commands)
  - [Profile Usage](#profile-usage)
  - [Profile Precedence and Merging](#profile-precedence-and-merging)
  - [Default Profile Selection](#default-profile-selection)
- [Observability](#observability)
- [Security Configuration](#security-configuration)
- [LLM Providers](#llm-providers)
  - [Anthropic Claude](#anthropic-claude)
  - [OpenAI](#openai)
- [Anthropic Multi-Account Authentication](#anthropic-multi-account-authentication)
  - [Logging In with Multiple Accounts](#logging-in-with-multiple-accounts)
  - [Managing Accounts](#managing-accounts)
  - [Using Accounts at Runtime](#using-accounts-at-runtime)
  - [Account Status](#account-status)
- [Extensions](#extensions)
  - [TypeScript Agent SDK](#typescript-agent-sdk)
  - [Creating TypeScript Extensions](#creating-typescript-extensions)
  - [Streaming Extension Tool Progress](#streaming-extension-tool-progress)
  - [Requesting User Input from Extensions](#requesting-user-input-from-extensions)
  - [Extension Discovery](#extension-discovery)
  - [Extension Commands and Dynamic Recipes](#extension-commands-and-dynamic-recipes)
  - [Extension Shortcuts](#extension-shortcuts)
  - [Extension Events](#extension-events)
  - [Extensions Configuration](#extensions-configuration)
- [Tool calls as code](#tool-calls-as-code)
- [Agentic Skills](#agentic-skills)
  - [How Skills Work](#how-skills-work)
  - [Creating Skills](#creating-skills)
  - [Skills Configuration](#skills-configuration)
  - [Disabling Skills](#disabling-skills)
- [Key Features](#key-features)
- [Security & Limitations](#security--limitations)
  - [Image Input Security](#image-input-security)
  - [General Security](#general-security)
- [Troubleshooting](#troubleshooting)
  - [Common Issues](#common-issues)

## Installation

### Using Install Script

```bash
curl -sSL https://raw.githubusercontent.com/jingkaihe/kodelet/main/install.sh | bash

# Force standalone binary install
curl -sSL https://raw.githubusercontent.com/jingkaihe/kodelet/main/install.sh | bash -s -- --binary
```

By default the install script uses package-based installation: Homebrew on macOS and `.deb`/`.rpm` packages on Linux. For downloads from GitHub Releases, it uses `gh` when signed in to github.com and falls back to `curl`.

### Prerequisites

Building Kodelet from source requires Go 1.27.5 or higher. You don't need Go to run a prebuilt binary.

## Usage Modes

`kodelet chat`, `kodelet run`, and `kodelet acp` automatically start or reuse a local background server. Provider credentials belong on the server. Select an existing server with `--server`, `KODELET_SERVER`, or the user configuration's `server` setting; explicit selections never fall back to a local server.

Before upgrading, stop older Kodelet processes and back up `~/.kodelet`. Use matching client and server releases, and do not let older clients write to the upgraded database. Existing history is preserved; [move legacy conversations to a runner](#conversation-management) before continuing them.

### Local background server

On a fresh daemon host, run `kodelet setup` first and configure the selected profile's credentials. Setup writes named profiles and the `profile: openai` selection; there is no built-in unnamed model configuration.

```bash
kodelet chat                    # start or reuse the local server, then open chat
kodelet run "inspect this repo" # use the same server from another terminal
kodelet server start            # explicitly start or reuse the local server
kodelet server status           # check server readiness
kodelet server url --open       # open the Web UI (omit --open to print the address)
kodelet server logs             # show recent logs
kodelet server stop             # refuse if agent runs are active
kodelet server restart          # apply configuration changes or a new version
kodelet server stop --force     # cancel active runs and stop
kodelet server install          # also start the server at login and after a crash
kodelet server uninstall        # undo install
kodelet serve                   # foreground operation for debugging/supervision
```

The server keeps running after clients exit. Stop and restart require `--force` while agent runs are active; stopping preserves conversation history. Clients also use a running `kodelet serve`; stop it with Ctrl+C, and read its logs in its own output.

An installed server picks up `PATH` and API keys from your login shell. On Linux, run `sudo loginctl enable-linger $USER` to start it at boot rather than at login.

Configure `serve` in `~/.kodelet/config.yaml`, then run `kodelet server restart` to apply changes. The server uses the environment it started with, not later shell changes. Stop it before switching `KODELET_CONFIG_FILE` or configuration mode. Independent deployments need separate `KODELET_BASE_PATH` directories.

Automatic startup requires loopback binding, token authentication, and an enabled built-in runner. The Web UI is at `http://127.0.0.1:1428` by default; set `serve.port` to use another port, or `0` for any free port. Startup fails if the port is taken, for example by another user's server. For public/OIDC or external-runner-only deployments, start `kodelet serve` explicitly and connect with `--server`. Saved OIDC sign-ins and OIDC-configured servers remain connect-only.

### One-shot Mode

Perfect for quick queries and automation:

```bash
# Basic one-shot query
kodelet run "your query"

# One-shot query with conversation persistence
kodelet run "your query"                     # saved automatically
kodelet run --resume CONVERSATION_ID "more"  # continue a conversation
kodelet run --cwd "$PWD" --follow "continue most recent"
kodelet run --cwd "$PWD" -f "quick follow-up" # short form
kodelet run --project webshop "your query"    # start in a project, with its defaults

# Output only the final result (suppresses intermediate output and usage stats)
kodelet run --result-only "what is 2+2"      # outputs just: 4

# Disable all tools (for simple query-response usage)
kodelet run --no-tools "what is the capital of France?"

# Enable filesystem search tools (glob_tool and grep_tool) instead of fd/rg via bash
kodelet run --enable-fs-search-tools "find references to SessionManager"

# Rename a persisted conversation without invoking the model
kodelet run --cwd "$PWD" --follow "/rename Migration cleanup"
kodelet run --resume CONVERSATION_ID "/rename Migration cleanup"
```

#### Daemon-backed execution

Use `--server` to run against an existing server:

```bash
# Select a connected runner by ID or name.
kodelet run --server https://kodelet.example --runner project-runner "inspect this repository"
printf '%s\n' 'Additional details' | kodelet run --server https://kodelet.example --runner project-runner --result-only "summarize"
kodelet run --server https://kodelet.example --resume CONVERSATION_ID "continue"
```

Authenticate with `kodelet auth login`, `KODELET_AUTH_TOKEN`, or `--auth-token`. Select `--runner` unless the daemon has a ready embedded runner.

`--cwd` selects a directory on the runner host. With the default local runner, new conversations use your current directory; other runners use their startup directory unless specified. Resuming keeps the original runner and directory. `--follow` requires `--runner` or `--cwd` to select the history to search.

Recipes and `--runner-profile` use the runner's files and environment, not the client's. Restart the runner to apply environment changes, including virtual environments.

All runs are saved, including `--result-only`; `--no-save` is no longer supported. Ctrl+C requests cancellation, but a network disconnect does not cancel work. Check `kodelet conversation turn <conversation-id> <turn-id>` before retrying an interrupted request.

### Conversation Names

Kodelet names persisted conversations deterministically from the first user message, folding whitespace and limiting the generated name to 100 characters. The generated name is stored with the conversation so later context compaction cannot change it. Use `/rename <name>` in the terminal chat, ACP, or Web UI to set an explicit name; for one-shot CLI usage, combine it with `--resume` or `--follow` as shown above. Renaming does not invoke an LLM.

### Terminal Chat TUI

Use `kodelet chat` to open the native terminal UI, starting the local daemon automatically when needed:

```bash
kodelet chat                         # start a new TUI conversation
kodelet chat --follow --runner RUNNER # continue the latest conversation in this runner's workspace
kodelet chat --resume CONVERSATION_ID  # resume a specific conversation
kodelet chat -r CONVERSATION_ID        # short form
kodelet chat --theme catppuccin-mocha   # force the bundled dark theme
kodelet chat --theme catppuccin-latte   # force the bundled light theme
kodelet chat --theme tokyo-night        # select another bundled theme
kodelet chat --profile openai --reasoning-effort high
kodelet chat --no-tools              # chat without tools
kodelet chat --no-extensions         # disable extensions
kodelet chat --server https://kodelet.example  # use control-plane conversations and execution
kodelet chat --server https://kodelet.example --resume CONVERSATION_ID
kodelet chat --runner RUNNER         # start a new conversation on a remote runner
kodelet chat --runner RUNNER --runner-profile workspace  # select runner-local environment configuration
kodelet chat --project webshop       # start new conversations in a project, with its defaults
```

Set a default control plane with `server` in user configuration or `KODELET_SERVER`; `--server` takes precedence. Repository configuration cannot set this value.

Use `--runner` to work on another runner. Resuming preserves the runner, directory, and profiles; `--follow` requires `--runner` or `--cwd`.

The TUI streams responses and persists conversations for later resume. Use `Ctrl+O` or click a detail header to show or hide thinking and tool details.

With the optional [clipboard helper](../clipboard/README.md) and a local runner, press `Ctrl+V` to insert an image’s temporary path or original file paths copied in Finder. Normal terminal text paste needs no helper.

Press `Ctrl+R` to search sent messages, then press it again to cycle matches. `Enter` copies a match into the composer; `Esc` restores your draft. History persists on the runner per Git worktree (or directory outside Git). Extensions can override this shortcut.

The default `auto` theme follows the terminal's light or dark appearance. Use `--theme` at startup or `/theme` in the TUI.

Customize the static welcome logo with `--welcome-style` and `--welcome-effect`; see [config.sample.yaml](../config.sample.yaml) for options and defaults.

Images are previewed inline in Kitty and Ghostty, using the Kitty graphics protocol, and in iTerm2, using its inline image protocol. Tool images such as `view_image` results appear wherever their links do, and a reply's markdown images of Kodelet image links are shown in place of the links, except within lists, quotes, and tables. The terminal is detected from its environment or, when that is unavailable as over SSH, from its reported name. Other terminals, tmux, and screen show only the links. Override detection with `--image-protocol` (`auto`, `kitty`, `iterm2`, or `none`), `KODELET_IMAGE_PROTOCOL`, or the `image_protocol` setting; for example, WezTerm supports `iterm2`.

Links in replies are terminal hyperlinks, and relative Kodelet image links point at the connected server. The TUI captures the mouse, so hold Shift with your terminal's link click to open one, for example Ctrl+Shift+click in Ghostty on Linux.

Hover over one of your messages or a reply and click `copy` at its top right to copy the whole message as its original Markdown. To copy part of a message, or tool output, hold your terminal's selection modifier while dragging (Shift in most terminals, Option in iTerm2). Copying uses `pbcopy` in local macOS sessions and the terminal's OSC 52 clipboard support otherwise, including over SSH; some terminals and tmux need that enabled, for example `set -g set-clipboard on` in tmux.

Before the first message, use `Ctrl+T`, `/model`, or click the model name to choose a `profile/model`; use `Ctrl+Y` for reasoning effort. Type to filter, use arrow keys to navigate, and press `Enter` to select or `Esc` to cancel. `/model <profile/model>` selects directly; `/model <id>` uses the current profile. Selection applies the profile and model only to this conversation, without editing configuration. The profile and model lock after the first message, but `Ctrl+Y` can still change the reasoning effort between turns; the new effort applies from the next turn.

While a turn is running, `Enter` queues steering. `/sessions`, `/new`, `/stop`, `/theme`, and `/about` run immediately; `/model` reports that the model is locked. Other slash commands are queued for the next turn. `Ctrl+C` exits without stopping the turn. Extension prompts appear only in the submitting client and are dismissed on disconnect, not restored on reconnect. Other clients can watch, steer, and stop.

Extension shortcuts use the selected runner. During a turn, only the client handling its extension prompts can invoke them; submitted messages queue like typed input.

Use `/sessions` or `Ctrl+L` to search and switch conversations, or `/new [PATH]` to start one. Drafts and scroll positions are preserved. Different conversations can run in parallel, and the picker highlights those waiting for extension input.

Use `/about` to show the TUI's version, build commit, and build date alongside the connected server's address, version, and build details; its **Tools** tab lists the built-in tools, plugins, extensions, and skills the workspace loads.

#### Reloading extensions

Use `/reload` to reload the runner's extensions and [the server's](#extensions-in-the-server), and refresh their tools and commands without restarting Kodelet or starting a new conversation. It is supported in runner-backed CLI, TUI, Web UI, and ACP sessions. Agents can use the built-in `reload_resources` tool to refresh the current conversation's resources between tool batches and continue the same run; retained background workers and SDK-attached extensions prevent reload. Extensions restart with a fresh initialization handshake. If an extension fails to start, `/reload` reports the error, while `reload_resources` continues the run without that extension and reports the error to the agent.

Embedded and standalone runners reread top-level `extensions`, `skills`, and `context` from runner-machine global/explicit config whenever they resolve an environment, including opening or reloading one, preserving merge/isolated semantics. Workspace YAML is also reread. If the trusted file later becomes unreadable or invalid, new environments keep the last valid settings and the runner logs a warning, while reload refuses with the error before replacing old resources. Other trusted settings, including model `profiles`, `environment_profiles`, explicit `serve.runner_settings`, and model and server/auth settings, require restarting their owning `serve` or runner process. Reload affects only this execution and preserves pinned permission ceilings.

#### Custom TUI themes

Place YAML theme files in `~/.kodelet/themes` with a `.theme` extension. The filename stem becomes the theme name, so `~/.kodelet/themes/forest.theme` is selected with `kodelet chat --theme forest`. Custom themes inherit from a bundled theme and only need to declare the colors they want to change; `base` defaults to `catppuccin-mocha`. Bundled theme names take precedence over files with the same name.

```yaml
# ~/.kodelet/themes/forest.theme
base: catppuccin-latte
dark: false
assistant: "#2f3e46"
user: "#2a9d8f"
diff_added: "#2a9d8f"
diff_removed: "#c1121f"
profile_colors:
  - "#2a9d8f"
  - "#457b9d"
  - "#e9c46a"
slash_command:
  command: "#457b9d"
ui:
  dialog_border: "#2f3e46"
  dialog_selected: "#dce5e5"
markdown:
  heading_primary: "#457b9d"
  code: "#2a9d8f"
  chroma_keyword: "#7b2cbf"
```

Theme colors must use `#rrggbb` notation. `user` colors the bar beside your messages; their panel is a shade of the terminal's own background. Supported top-level color keys are `user`, `assistant`, `muted`, `thought_header`, `thought_body`, `tool_header`, `tool_body`, `diff_added`, `diff_removed`, `steering`, `steering_error`, `input_border`, `input_label`, `input_placeholder`, `composer_label`, `composer_flow`, `composer_text`, `composer_cursor`, `profile_colors`, and `profile_selected`. Nested groups are `slash_command` (`selected`, `command`, `description`, `hint`, `error`), `history_search` (`label`, `query`, `error`), `ui` (`dialog_border`, `dialog_title`, `dialog_body`, `dialog_muted`, `dialog_selected`, `dialog_button`, `dialog_cancel`, `notification_border`, `notification_title`, `notification_body`, `notification_warning_border`, `notification_warning_title`, `notification_error_border`, `notification_error_title`), and `markdown` (`block_quote`, `heading`, `heading_primary`, `heading_muted`, `horizontal_rule`, `link`, `link_text`, `image`, `image_text`, `code`, `code_block`, and the `chroma_*` syntax-color fields demonstrated above). Unknown keys and invalid colors are rejected when the theme is selected.

### Interactive Chat Mode (ACP)

ACP connects compatible clients such as `toad` to a running Kodelet daemon:

```bash
toad acp 'kodelet acp'
kodelet acp --server https://kodelet.example --runner workstation
```

ACP uses the local server by default. For a remote server, authenticate with `kodelet auth login --server ...` or `--auth-token`, and use `--runner` to select its workspace.

Session directories belong to the runner. Resuming preserves the runner, directory, and profiles. For new sessions, `--runner-profile` selects environment settings and `--profile` selects model settings.

Closing the ACP client leaves work running; use its cancel action to stop the active prompt. ACP supports streaming, tool visualization, images, and multi-turn history.

### Web UI Server

Start the browser-based chat UI with:

```bash
kodelet serve
```

The sidebar groups chats by project or working directory. Open a chat's **•••** menu or right-click its title for actions. Choose **Load older chats** below the folders to include earlier conversations. The keyboard and info icons at the bottom open keyboard shortcuts and About. When signed in with OIDC, open the account menu there for the same options and to sign out.

#### Custom Web UI themes

Use **Choose theme** in the sidebar. The browser remembers your choice, and the terminal and project panels follow its palette. To add a theme, [register it with `theme()`](web-plugins/README.md#theme-options) in a trusted web plugin, install it and reload. Optional theme CSS applies only in chat while selected. Safe mode skips plugin themes without forgetting your choice.

#### Trusted web plugins

Use a [web plugin](web-plugins/README.md) to wrap or replace chat controls for **everyone on the daemon**. Its JavaScript can read chats and act as each signed-in user. For a single project, use a [panel](#panels). For tool cards or command buttons, use a [runner extension](extension-design.md#tool-cards-and-composer-buttons).

`kodelet web-plugin source` exports the guide and code for your version. Both `web-plugin` and [`panel`](#panels) use one companion executable, `kodelet-command-ui`, for `source` and `check`. The standalone installer and Linux packages include it. For a manual install, put it next to `kodelet` from the same release. Managing installed plugins doesn't need the companion.

Create the two-file [draft meter example](web-plugins/README.md#start-from-this). `check` tries it on a temporary server, using Chrome, and saves screenshots. Installing it needs an administrator:

```bash
kodelet web-plugin check ./draft-meter
kodelet web-plugin install ./draft-meter
kodelet web-plugin list
# Reload a chat and type to see the character count.
kodelet web-plugin disable draft-meter
kodelet web-plugin enable draft-meter
kodelet web-plugin uninstall draft-meter
```

Use `--server` to target another daemon. `install` shows what the plugin would run and asks first; without a terminal, it installs nothing unless given `--trust`. Reinstall the same name to update it; a disabled plugin stays disabled. Replacing one that came from somewhere else needs `--force`. Administrators can also turn installed plugins on and off under **Web plugins** at the bottom of the sidebar. If one fails on someone's page, that dialog and `list` show why, until the server restarts. Reload after changes: disabling or uninstalling doesn't unload JavaScript in open tabs. If the UI breaks, open `/?safe-mode=1` to skip plugins on that page, then turn off the one at fault. Saved chat instructions and permissions still apply.

To install [plugins shared on GitHub](web-plugins/README.md#share-plugins-on-github), use `kodelet plugin add owner/repo[@ref]`, which also installs the repository's skills, recipes and extensions, or `kodelet web-plugin install owner/repo[@ref]` for only its web plugins. Both ask before building or installing web plugins, unless given `--trust`. Without a terminal to ask on, `plugin add` skips them and installs the rest. Building them needs Bun, or Node.js with npm. `kodelet plugin remove owner/repo` offers to uninstall them too, keeping their services' data.

[Workspace panels](web-plugins/README.md#add-a-workspace-panel) such as [Files](web-plugins/files/README.md) appear beside Terminal and Browser. With [runner RPC](web-plugins/README.md#call-a-runner-extension), users with the `terminal` or `admin` role can call approved methods on an extension installed globally on the selected runner.

See the [TypeScript](../sdk/typescript/README.md#runner-rpc-for-web-plugins) or [Go](../sdk/go/README.md#runner-rpc-for-web-plugins) SDK to write an extension. Review it before [testing with `web-plugin check --extension`](web-plugins/README.md#try-both-parts-together): it runs **as your OS user**, not in a sandbox.

[Plugin services](web-plugins/README.md#add-a-plugin-service) are off by default. They can run commands **as the daemon OS user** or call an [external HTTP service](web-plugins/README.md#external-http-service). To opt in, add this to the trusted daemon configuration and restart with token or OIDC web authentication:

```yaml
serve:
  web_plugin_services:
    enabled: true
```

Review a plugin's service as well as its JavaScript: approving it covers both. Installing one needs an administrator bearer credential. Safe mode doesn't stop services; disabling or uninstalling the plugin blocks calls but keeps its data. Use `uninstall --purge` to also delete what a local service saved, permanently and for every user.

If you approve both a service and runner RPC, [workspace-bound requests](web-plugins/README.md#call-the-runner-from-a-service) can send **runner data to the service**, even if it runs externally.

#### Web UI authentication

By default, `kodelet serve` uses token authentication and generates separate browser/API and runner tokens when they are not supplied. A generated browser token is not printed for loopback servers; run `kodelet server url [--open]` to get the `?token=...` address, which stores the token in an HTTP-only cookie. Non-loopback servers still print it at startup. To use a stable browser/API token:

```bash
kodelet serve --auth-token "your-secret-token"
```

Explicit tokens may contain only letters, numbers, and URL-safe punctuation (`-._~`). Web authentication modes are `token`, `oidc`, and `none`; runner authentication modes are `token`, `enrollment`, and `none`.

To use OIDC, create a Web application with your identity provider, register a redirect URL ending in `/auth/oidc/callback`, and keep the client secret in an owner-only file:

```bash
kodelet serve \
  --web-auth-mode oidc \
  --oidc-issuer https://accounts.google.com \
  --oidc-client-id 'CLIENT_ID.apps.googleusercontent.com' \
  --oidc-client-secret-file "$HOME/.kodelet/google-oidc-client-secret" \
  --oidc-redirect-url https://kodelet.example/auth/oidc/callback \
  --oidc-allowed-domains example.com \
  --oidc-admin-emails admin@example.com \
  --runner-auth-mode enrollment
```

The same setup can be kept in trusted user configuration instead of repeated on every invocation:

```yaml
serve:
  host: "0.0.0.0"
  port: 8080
  embedded_runner: false
  web_auth_mode: "oidc"
  runner_auth_mode: "enrollment"
  # Optional static administrative token for automation or migration:
  # auth_token: "generate-a-long-random-token"
  cors_origins:
    - "https://app.example.com"
  oidc:
    issuer: "https://accounts.google.com"
    client_id: "CLIENT_ID.apps.googleusercontent.com"
    client_secret_file: "/run/secrets/kodelet-oidc"
    redirect_url: "https://kodelet.example/auth/oidc/callback"
    scopes: ["openid", "profile", "email"]
    allowed_domains: ["example.com"]
    admin_emails: ["admin@example.com"]
    terminal_emails: ["operator@example.com"]
    runner_admin_emails: ["runners@example.com"]
    session_duration: "12h"
    cli_session_duration: "336h" # 14 days
```

Store `serve` settings in `~/.kodelet/config.yaml` or a file explicitly selected with `KODELET_CONFIG_FILE`. Command-line flags take precedence, and repository-level `kodelet-config.yaml` cannot set this security-sensitive namespace. Files containing static tokens and the file referenced by `client_secret_file` must be owner-only. See [`config.sample.yaml`](../config.sample.yaml) for all settings.

Restrict sign-in with allowed emails or domains, or use `--oidc-allow-any-user`. All accepted identities receive the `user` role and can use chat and list runners. `terminal` grants server-host terminal access, `runner-admin` grants runner inspection, removal, and enrollment approval, and `admin` grants all roles. Runner enrollment requires at least one `runner-admin` or `admin` identity, unless a static administrative token is used.

Authenticate non-browser clients with:

```bash
kodelet auth login --server https://kodelet.example
kodelet auth status --server https://kodelet.example
kodelet auth logout --server https://kodelet.example
```

`login` prints a short code, opens the verification page when possible, and waits for approval. Enter the code, sign in, review the client details, and approve the request. Use `--no-browser` to suppress browser launch. `status` shows the stored identity, roles, and expiry, while `logout` revokes the sign-in and all its tokens. Remote commands use the per-server credential automatically; an explicit `--auth-token` takes precedence over `KODELET_AUTH_TOKEN`, which takes precedence over the stored login.

New CLI sign-ins use one-hour access tokens refreshed automatically before requests and a 14-day hard lifetime (`serve.oidc.cli_session_duration` or `--oidc-cli-session-duration`); rotation never extends the original deadline. Browser sessions remain 12 hours by default (`serve.oidc.session_duration`). Run `kodelet auth login` again after the CLI deadline or an interrupted refresh. Local-daemon and explicitly supplied tokens are unchanged.

OIDC authentication does not make the current server multi-tenant. Conversations, active chats, terminal sessions, and runner execution remain shared among authenticated users; roles protect sensitive capabilities but do not add per-user conversation ownership or isolation.

Same-origin Web UI requests do not require CORS. Browser requests from loopback origins are allowed by default for local development. To allow additional browser origins, pass `--cors-origins` with a comma-separated list:

```bash
kodelet serve --cors-origins https://app.example.com,https://admin.example.com
```

For trusted local-only use, disable both human and runner authentication with:

```bash
kodelet serve --skip-auth
```

Local clients such as `kodelet chat` then connect to it without a token.

#### Microphone dictation

Open dictation with the microphone button, `/voice`, or **Alt+Shift+V** (**Option+Shift+V** on macOS). After 2.5 seconds of silence, the whole recording so far is transcribed and the preview updates. **Done / Enter** inserts the result and returns focus to the composer; **Cancel / Esc** leaves your draft unchanged. Dictation never sends a message automatically. TUI recording is not yet supported.

Enable transcription in the server configuration using an existing OpenAI profile, independently of the chat profile, then restart the server:

```yaml
transcription:
  enabled: true
  profile: openai
```

- **OpenAI API:** the profile uses `provider: openai` and `openai.platform: openai`. Set its optional `transcription_model` (default: `gpt-4o-mini-transcribe`). The server uses `OPENAI_API_KEY` or `openai.api_key_env_var`; `OPENAI_API_BASE` overrides `openai.base_url`, as for chat. API usage is billed separately from ChatGPT.
- **Codex:** use `openai.platform: codex`, run `kodelet codex login` on the server, and omit `transcription_model`. This is experimental; ChatGPT selects the model. If access is denied (403), use an OpenAI API profile instead.

Requires HTTPS or localhost and microphone permission. Recording is limited to ten minutes or 20 MiB, whichever comes first. Audio is uploaded automatically at pauses; retranscribing the whole recording increases cost and latency. Kodelet does not persist audio, but cancellation cannot retract an upload already received by the provider. If the final update fails, review the warning before accepting the earlier preview.

#### Live voice

Use the waveform button, `/talk`, or **Alt+Shift+R** (**Option+Shift+R** on macOS) in the Web UI to speak with Kodelet and hear its replies. Choose a voice in **New chat**, or keep the server default. Starting a call in a new chat creates the conversation using your selected profile and workspace; no typed message is needed. Spoken requests can start or steer coding work using the conversation's selected profile, including Anthropic profiles. Spoken messages, coding responses, and tools share one transcript; delegated user instructions are not displayed twice. `/voice` remains dictation into your draft.

Enable live voice independently of the coding profile, then restart the server:

```yaml
realtime:
  enabled: true
  profile: openai
```

Use an OpenAI API profile (default model `gpt-realtime-2.1`, voice `marin`) or a Codex profile signed in on the server (experimental; default model `gpt-live-1-codex`, voice `cove`). Optional `realtime.model` and `realtime.voice` override those defaults. OpenAI API usage is billed separately from ChatGPT; Codex access depends on your account and may change.

Requires HTTPS or localhost, microphone permission, and a browser with WebRTC. Calls last up to 30 minutes. **Mute** pauses microphone input; **End** or navigating away ends the call without stopping coding work. Audio goes directly to the voice provider; Kodelet saves the transcript, not the audio.

#### Control-plane container

The container runs the control plane as unprivileged UID/GID `65532` and starts with the equivalent of:

```bash
kodelet serve --host=0.0.0.0 --embedded-runner=false
```

Binding to `0.0.0.0` is required for a container-published port to reach the server; it does not itself restart the container. Use your container runtime's restart policy for that behavior.

Run it with persistent control-plane state and stable authentication tokens:

```bash
docker volume create kodelet-data
docker run -d \
  --name kodelet-control-plane \
  --restart unless-stopped \
  --publish 8080:8080 \
  --mount type=volume,src=kodelet-data,dst=/home/nonroot/.kodelet \
  ghcr.io/jingkaihe/kodelet:VERSION \
  --auth-token=REPLACE_WITH_A_LONG_RANDOM_WEB_TOKEN \
  --runner-auth-token=REPLACE_WITH_A_DIFFERENT_LONG_RANDOM_RUNNER_TOKEN
```

Arguments after the image name are appended to the fixed `serve` entrypoint, so normal `serve` flags can configure the container. Persist `/home/nonroot/.kodelet` because it contains the SQLite conversation, runner, and authentication state. Explicit tokens also prevent credentials from changing on every restart; alternatively, configure OIDC and runner enrollment through a trusted configuration file whose ownership and permissions allow UID `65532` to read it.

Workspace execution belongs on separately deployed `kodelet runner start` processes. Put the control plane behind an HTTPS reverse proxy or ingress before connecting non-loopback clients or runners over an untrusted network.

#### Health checks and profiling

`GET /healthz` and `GET /readyz` are unauthenticated on the server port. `/healthz` reports liveness only; `/readyz` returns `503` once shutdown starts draining work. Neither reveals server details; use the authenticated `/api/status` for those.

```yaml
livenessProbe:
  httpGet:
    path: /healthz
    port: 8080
readinessProbe:
  httpGet:
    path: /readyz
    port: 8080
```

To profile `kodelet serve` or `kodelet runner start`, enable Go's [pprof](https://pkg.go.dev/net/http/pprof) endpoints on a separate, unauthenticated listener in `~/.kodelet/config.yaml`, or pass `--debug-addr` to override it for one process:

```yaml
debug:
  enabled: true
  addr: "127.0.0.1:6060" # default
```

```bash
go tool pprof 'http://127.0.0.1:6060/debug/pprof/profile?seconds=30'
go tool pprof http://127.0.0.1:6060/debug/pprof/heap
curl 'http://127.0.0.1:6060/debug/pprof/goroutine?debug=2'
```

A non-loopback address such as `0.0.0.0:6060` exposes the endpoints to the network. `/debug/pprof/cmdline` is disabled because flags can contain tokens.

### Workspace-bound Runners

A workspace-bound runner supplies tools, context, skills, commands, and extensions to `kodelet serve`. Its startup directory is the default workspace, but conversations may select another directory accessible on the runner host.

The server includes a built-in runner (also called the embedded runner) that provides file access and tools on the same machine. To use only separately managed runners:

```bash
kodelet serve --embedded-runner=false
```

To choose the embedded runner's startup workspace:

```bash
kodelet serve --runner-workspace=/path/to/workspaces
kodelet run --server=http://localhost:8080 --auth-token=WEB_TOKEN --cwd=/path/to/project "inspect this project"
```

The embedded runner starts and stops with the server. Its workspace defaults to your home directory for the managed background server, or the startup directory for foreground `serve`. `serve --cwd` is no longer supported; use `--runner-workspace` instead.

Configure `serve.embedded_runner`, `serve.runner_workspace`, and optional `serve.runner_settings` in `~/.kodelet/config.yaml` or `KODELET_CONFIG_FILE`. The built-in runner inherits environment settings from the daemon and selected model profile; use `runner_settings` only for overrides. Restart the server after changing these defaults.

Runner settings and environment profiles cannot relax daemon tool/command restrictions or re-enable daemon-disabled skills/extensions. Standalone runners use their own environment configuration, subject to the same daemon restrictions. See [Configuration Profiles](#configuration-profiles) for `--profile` and `--runner-profile`.

The old `--disable-control-plane-workspace` flag and `serve.disable_control_plane_workspace` setting are ignored. Replace them with `--embedded-runner=false` or `serve.embedded_runner: false`.

Check `kodelet runner list` and the server logs if a runner is unavailable. If another runner already uses the workspace, stop it or disable the built-in runner and select the existing one with `--runner`. Enrolled runners need a stable server endpoint across restarts.

The runner modes are:

- `token`: use a shared runner token;
- `enrollment`: use a browser-approved credential for each workspace;
- `none`: disable runner authentication for trusted local-only use.

For token mode, use separate browser/API and runner credentials:

```bash
kodelet serve \
  --auth-token web-secret \
  --runner-auth-token runner-secret
```

Missing token-mode credentials are generated automatically. Do not reuse the browser token as the runner token.

Enrollment mode uses a separate credential for each workspace:

```bash
kodelet serve --runner-auth-mode enrollment
```

Stop any runner currently using the workspace, then enroll it:

```bash
cd ~/src/kodelet
kodelet runner enroll \
  --server https://kodelet.example \
  --name kodelet-gpu
```

Approve the displayed code and runner details. Use `--no-browser` to suppress browser launch or `--replace` to replace an existing credential. `kodelet runner start` and server-backed ACP then use the stored credential automatically; do not supply a shared runner token in enrollment mode.

Start one runner from each workspace you want to expose:

```bash
cd ~/src/kodelet
kodelet runner start \
  --server http://localhost:8080 \
  --auth-token runner-secret \
  --name kodelet-gpu
```

Runner commands use `--server`, `KODELET_SERVER`, or the user-level `server` setting, then the discovered local endpoint or `http://127.0.0.1:1428`. They do not automatically start a server.

`--name` is optional mutable display metadata. The control plane assigns the stable opaque runner ID. Reconnecting from the same authenticated owner, stable local host instance, and canonical workspace path reuses that ID even if the local ID cache was removed. Hostname, process ID, workspace basename, and display name are diagnostic metadata rather than identity.

Runner startup takes an exclusive OS advisory file lock keyed only by the canonical workspace path, so two cooperating Kodelet runner processes cannot register the same mutable directory, including to different control planes. The lock is a registration-ownership and discovery mechanism, not a workspace mutation mutex: one connected runner can host any number of concurrent logical runs. The lock and local registration cache live outside the repository under the Kodelet state directory, normally `~/.kodelet/runners`. The `.lock` file records the PID, hostname, server, runner ID, display name, workspace, and start/stop timestamps for diagnostics and lets same-server `kodelet acp --server` reuse an existing runner, but the held kernel lock—not file existence or PID inspection—is authoritative. A stale file after a crash is expected and is overwritten after the next process successfully acquires the lock.

All users can list runners. Inspecting or removing a runner requires `runner-admin` or `admin`:

```bash
kodelet runner list --server https://kodelet.example
kodelet runner list --server https://kodelet.example --json
kodelet runner inspect kodelet-gpu --server https://kodelet.example
kodelet runner inspect runner_abc --server https://kodelet.example --json
```

Use `--auth-token` only to override the stored login with a static token.

A selector can be an exact runner ID, an unambiguous ID prefix, or an unambiguous display name. Ambiguous selectors fail and show the matching IDs, hostnames, and workspace paths. Inspection exposes the canonical workspace, hostname and stable host instance, PID, platform, Kodelet version, connection generation, manifest digest/change flag, active runs, last heartbeat, compatibility error, and local lock diagnostics when the inspected runner is local.

Offline registrations remain durable until explicitly removed. Stop the runner process before removing it:

```bash
kodelet runner remove kodelet-gpu --server https://kodelet.example
```

Removing a stopped runner deletes its registration, credentials, and run history, and clears its conversation affinities. Conversations and transcripts are preserved; use `conversation move` to assign another runner before resuming. `--no-confirm` skips the removal prompt and is required with `--json`.

Runner states are `connecting`, `idle`, `busy`, `error`, `offline`, and `incompatible`. Idle and busy compatible runners both accept new runs, because every runner supports concurrent runs across different conversations. A manifest-change flag means the connected runner detected changed context, skills, tools, commands, extensions, or relevant configuration; the changed manifest is pinned independently by the next run and never mutates an already active run.

In the Web UI, choose a runner from **Environment**. **Runner profile** and **Working directory** are optional. Relative paths and `~` resolve on the runner host; a blank directory uses its startup workspace. Suggestions and slash commands follow the selected runner, profile, and directory. To start an empty chat with an existing conversation's runner, runner profile, directory, model profile, model, and reasoning effort, choose **Start fresh chat** from its sidebar **•••** menu or its tab's **▾** menu, then adjust the settings and select **Start**. Unlike **Copy**, it does not copy the transcript.

These buttons send terminal input, not browser shortcuts or clipboard commands. Their effect depends on the running shell or application: **Ctrl+C** commonly interrupts a command, **Ctrl+D** sends end-of-input and can exit a shell at an empty prompt, and **Ctrl+Z** can suspend a foreground job. Keys are unavailable while connecting, restoring the session, disconnected, or after the shell exits; when a pop-out owns the terminal, use its key bar instead.

Swipe vertically inside the terminal to scroll: drag down to read older output and up to return toward the prompt. In full-screen terminal applications, swipes send scroll input to the application instead. Swiping does not open the software keyboard; tap the terminal to type. Two-finger pinch zoom remains available, and the key rows scroll horizontally independently of the terminal output.

#### Runner browser

The **Browser** tab shares a conversation browser between you and the agent. It requires `terminal` or `admin` access and Chrome/Chromium installed on the runner.

Set `browser` on the runner host and `serve` on the server in `~/.kodelet/config.yaml` (or `KODELET_CONFIG_FILE`):

```yaml
browser:
  executable: /opt/chrome/chrome # Installed Chrome/Chromium; empty disables launching.
  idle_timeout: 15m             # Stop disconnected, unused sessions after this duration.
  devtools_dir: ""              # Optional compiled DevTools frontend containing inspector.html.

serve:
  browser_enabled: true         # Allow browser UI and agent tools on enabled runners.
```

These are host settings, not repository/profile overrides. Restart the affected runner or server after changing them. For a built-in runner, you can also use flags:

```bash
kodelet serve --browser-enabled --browser-executable /opt/chrome/chrome
```

For a standalone runner, pass `--browser-executable` to `kodelet runner start` and enable `--browser-enabled` on the server. Both commands accept `--browser-idle-timeout` and `--browser-devtools-dir`.

#### Remote terminal chat

The terminal UI can start a new remote conversation with:

```bash
kodelet auth login --server https://kodelet.example
kodelet chat \
  --runner kodelet-gpu \
  --runner-profile workspace \
  --cwd ../another-project \
  --server https://kodelet.example
```

`--runner` selects the workspace for new conversations and filters the picker; resuming keeps the saved runner. `--no-tools`, `--no-extensions`, and `--no-skills` restrict the selected environment.

TUI and Web UI clients can follow the same conversation live. Open it with `--resume`, scoped `--follow`, or `/sessions`.

Across hosts, runner and remote TUI connections require HTTPS/WSS; plain HTTP is accepted only for loopback servers. The runner uses its process's host permissions and is not a sandbox. A conversation may select a directory outside the startup workspace when that directory is accessible to the runner user. Concurrent runs share host files, processes, network, and ports.

Runner cancellation and resource cleanup are bounded and scoped to the affected run. If an operation or run-private resource does not stop within the cleanup deadline, that close reports an error and the control plane records the affected run as lost, releases its active lease, and keeps unrelated runs and the shared connection available. The same conversation may start another run immediately; because the direct-host runner intentionally shares files, processes, and ports, any real conflict left by incomplete cleanup is surfaced by that later run rather than preemptively blocking it. A control-plane `run.open` transport failure is reconciled with `run.close`; if cleanup cannot be confirmed, only that opening run is recorded as lost.

### Git Integration

Generate meaningful commit messages using AI:

```bash
kodelet commit
kodelet commit --server https://kodelet.example --runner workstation --cwd '~/project'
```

This command analyzes your staged changes (`git diff --cached`) and uses AI to generate a meaningful commit message following conventional commits format. You must stage your changes using `git add` before running this command.

Options:
- `--no-sign`: Omit the Signed-off-by trailer; Git's signing configuration is unchanged
- `--template` or `-t`: Use a template for the commit message
- `--short`: Generate a short commit message (enabled by default)
- `--prefix`: Prefix the generated commit message, such as `TICKET-123`
- `--no-confirm`: Skip confirmation prompt

Commits use the runner's staged changes; review and edit the message in your terminal. Large diffs may be summarized, but all staged changes are committed. If staging or HEAD changes during review, start again. After a connection failure, check Git history before retrying. The conversation is saved automatically.

### Image Input Support

Kodelet supports image inputs for vision-enabled models (currently Anthropic Claude models only). You can provide images through local file paths or HTTPS URLs.

```bash
# Single image analysis
kodelet run --image /path/to/screenshot.png "What's wrong with this UI?"

# Multiple images (local and remote)
kodelet run --image ./diagram.png --image https://example.com/mockup.jpg "Compare these designs"

# Architecture diagram analysis
kodelet run --image ./architecture.png "Review this system architecture and suggest improvements"

# Steer a running conversation with image context
kodelet steer --server https://kodelet.example --conversation-id CONVERSATION_ID --image ./screenshot.png "Use this screenshot as context"
```

Steering uses the daemon and uploads client image attachments. `--follow` requires `--runner` or `--cwd`; failed requests are not automatically retried.

**Supported Features:**
- **Local Images**: JPEG, PNG, GIF, and WebP formats; Gemini does not accept GIF, so the Google provider skips GIF attachments and tells the model why, and `view_image` sends a GIF's first frame as PNG
- **Remote Images**: HTTPS URLs only (for security)
- **Multiple Images**: Up to 10 images per message
- **Size Limits**: Maximum 5MB per image file
- **Steering**: `kodelet steer --image/-I` supports text + images; image-only steering is not supported.
- **Provider Support**: Anthropic Claude and Google Gemini models (OpenAI support planned)

### Conversation Continuation

Continue previous conversations seamlessly:

```bash
# Continue the most recent conversation in this directory
kodelet run --cwd "$PWD" --follow "continue working on the feature"
kodelet run --cwd "$PWD" -f "what's the status?"

# Continue a specific conversation by ID
kodelet run --resume CONVERSATION_ID "more questions"
```

**Note**: `--follow` and `--resume` cannot be combined. `--follow` requires `--runner` or `--cwd` and fails if no matching history exists.

### Context Compaction

As conversations grow longer, they may approach the context window limit. Kodelet automatically compacts context when utilization exceeds a configured threshold (default 80%). Compaction generates a comprehensive summary of the conversation history and replaces the active context with that summary, preserving essential details while reducing token usage.

```bash
# Set the daemon's threshold at startup
kodelet serve --compact-ratio 0.9
```

Auto-compaction uses the daemon's `compact_ratio` setting, which must be greater than `0.0` and less than or equal to `1.0`. Configure it on the daemon or a daemon model profile, not on an individual client invocation. Manual context compaction recipes are no longer supported.

### Conversation Management

Manage your conversation history:

```bash
# List conversations
kodelet conversation list
kodelet conversation list --search "term" --sort-by "updated" --sort-order "desc"
kodelet conversation list --start 2026-05-01 --end 2026-05-19 --limit 20 --offset 20 --json

# Search what was said in past conversations
kodelet conversation search database migration
kodelet conversation search '"release notes"' --cwd /srv/workspace

# Query past conversations with read-only SQL
kodelet conversation query "SELECT id, title FROM conversations ORDER BY updated_at DESC LIMIT 5"

# View conversation details
kodelet conversation show <conversation-id>
kodelet conversation show <conversation-id> --format [text|markdown|json|raw]

# Delete conversations
kodelet conversation delete <conversation-id>
kodelet conversation delete --no-confirm <conversation-id>

# Fork a conversation with a fresh usage tally
kodelet conversation fork [conversation-id]

# Rename a conversation without invoking the model
kodelet run --resume <conversation-id> "/rename New conversation name"
```

`conversation search` finds past conversations by title, conversation ID, or workspace, and by what happened in them: your messages, the agent's replies, and the commands and files it worked with. The best matches are listed first with the matching words highlighted; tool output isn't searched. Words also match longer words that start with them, so `deploy` finds "deployment", and `"quoted text"` matches an exact phrase; all words must appear in the same message. Use `--cwd` to search one workspace, `--sort-by updated_at` to show the newest first, and `--json` for scripts. `conversation list --search`, the Web UI search, and `/sessions` use the same matching. After upgrading, older conversations can take a short while to appear in results.

`conversation query` runs one read-only SQL query over every saved conversation's events, including tool output; `--help` lists the tables. The server keeps this log in `conversation-events.db` beside `storage.db` and rebuilds it if deleted. Agents query it through the [memory extension](../extensions/memory/README.md).

`conversation fork` copies the specified conversation, or the most recent conversation when no ID is provided, into a new conversation with the same transcript and execution context; it resets cumulative usage. Extension state keyed by conversation ID is not copied.

Conversation commands use the server's history, even when the runner is offline, and authenticate like `run`.

```bash
kodelet conversation list --runner <runner-id> --cwd /srv/workspace
kodelet conversation export <conversation-id> ./conversation.json
kodelet conversation turn <conversation-id> <turn-id>
```

History filters use the exact runner ID and its saved directory. Forking without a conversation ID requires `--runner` or `--cwd`. Exports are saved on your client. Remote `import` and `edit` are not supported.

`conversation show` omits hidden extension follow-ups from text, Markdown, and JSON output. Visible follow-ups use an `Extension: <id>` label in text; JSON messages use `role: "extension"` with the same attribution prefixed to `content`. `--format raw` and `conversation export` preserve the full record, including hidden follow-ups and their metadata.

Move a conversation to a registered runner, optionally changing its destination directory:

```bash
kodelet conversation move <conversation-id> <runner-id>[:<cwd>] [--no-confirm]
kodelet conversation move conv-123 runner-b
kodelet conversation move conv-123 'runner-b:/srv/my project' --no-confirm
```

Omitting `:<cwd>` keeps the saved directory. Only the first colon separates runner and path; quote paths containing spaces. An empty directory after `:` is rejected. The command shows source and destination before confirmation; `--no-confirm` skips the prompt.

Moves support legacy history and offline runners, preserving history, usage, model settings, and the environment profile. No files are copied and destination readiness is not checked. Finish or stop active work before moving; verify the destination before resuming.

### Projects

A project groups conversations and supplies defaults for new ones: a runner, a folder, a model profile, and a runner profile. You can change any of them when you start a conversation.

```bash
kodelet project create webshop                           # uses your current directory
kodelet project create webshop --include-conversations   # also add the folder's existing conversations
kodelet project list
kodelet project update webshop --name shop --cwd /srv/shop
kodelet project delete shop                              # keeps its conversations

kodelet run --project webshop "fix the basket total"
kodelet chat --project webshop
```

`--runner`, `--cwd`, `--profile`, and `--runner-profile` override the project's defaults. `--project` applies only to new conversations, so it cannot be combined with `--resume` or `--follow`.

In the Web UI, use the **+** beside **Projects** to create one, a project's menu to manage it, and a chat's menu to move the chat into it. All signed-in users share projects.

#### Project data

Agents in a project can keep shared data, such as tasks or decisions, that later chats find by themselves. Just ask: "keep a task list for this project".

Choose **Project data** in the project's menu to see the data, undo a change, or restore an earlier value, for up to 30 days. Deleting the project deletes its data and panels for good.

#### Panels

A panel is a web page that shows and changes the project's data, such as a board, a chart or a timeline. Ask for one in a chat ("make a board of our tasks"), or choose the **+** below the panel icons, or **Add a panel** in the project's menu, to pick a template from your extensions or an HTML file. With a [runner browser](#runner-browser), agents also try a panel before they publish it.

Panels appear as icons beside every chat in the project, and each can open on a page of its own. A panel's settings rename, reorder or delete it, or bring back an earlier version.

For HTML files and extension templates, the guide returned by `panel_get` shows how to opt into Kodelet's layout and controls with `<main class="kodelet-panel">`. To compare the result with a sample chat, ask the agent to use `panel_check` with `beside_chat: true`. The preview doesn't read your conversations.

A template can list items under the project in the sidebar. Click an item to open the panel, even when the runner is offline. Use `item` in `panel_check` to try opening an HTML file at a specific item.

To build a panel locally, run `kodelet panel source` and open the printed folder's README. It includes the guide, the sandbox's actual styles and bridge, a working template, sample items and a test script. Use `kodelet web-plugin source` instead for a workspace panel that follows the selected runner rather than a project.

```sh
cd "$(kodelet panel source)"
kodelet panel check reviews/panel.html --width 360 --beside-chat --dark
kodelet panel check reviews/panel.html --fixture data.json --width 920
# Review the extension before running it. This example needs Node.js.
kodelet panel check --extension ./reviews --template reviews --fixture data.json --item proof --script approve.js
```

`kodelet panel check` runs the same sandbox as `panel_check` in Chrome or Chromium without signing in, installing or publishing anything. It prints JSON including a screenshot path. Use `--out` to choose the screenshot folder. The script runs inside the panel as an async function body. Its return value, simulated changes, errors and blocked requests appear in the report; errors and blocks fail the check. By default no external hosts are allowed. Review a host before allowing it with `--site cdn.example.org` (repeatable).

**Only pass trusted code to `--extension`: the launcher runs as you, not in the HTML sandbox.** Give a self-contained executable named `kodelet-extension-<name>` or a folder with one such launcher and its files. Kodelet discovers its templates, adds the selected one to a disposable project and reports the new collections and filtered sidebar. Specify `--template` when there are several choices. The fixture is a JSON object mapping collection names to arrays of items, for example `{"reviews":[{"id":"proof","data":{"title":"Proofread","status":"pending"}}]}`. A linked `--item` must appear in the sidebar when the template has one. Kodelet also checks the simulated changes against the temporary project's schemas and reports the updated sidebar. It discards the project afterwards.

[Runner extensions](extension-design.md#tool-cards-and-composer-buttons) can show a saved card above **Tool output** or add a composer button. A button runs a command on the connected runner without sending your draft or attachments.

Panels run in a sandbox, without access to your account, chats or files. If one needs a website, for example to load a chart library, Kodelet asks you first: allow a site only if you would let it see the project's data. The sandbox cannot guarantee that a hostile panel never sends project data out, so do not keep passwords or other secrets there.

### Database Management

Manage the kodelet database and migrations:

```bash
# Show migration status
kodelet db status

# Rollback the last migration (with confirmation prompt)
kodelet db rollback

# Rollback without confirmation (use with caution)
kodelet db rollback --no-confirm
```

## Agent Context Files

Agent context files provide project-specific information to Kodelet, enabling it to better understand your codebase, conventions, and workflows. These files are automatically loaded and made available to the AI assistant when working in your project directory.

### Creating Context Files

To bootstrap the context file simply use the following command:

```bash
cat <<EOF | kodelet run
Please analyse this repository and create an AGENTS.md file that will serve as context for future Kodelet sessions. Include:

1. **Project Overview** - Brief description of what this project does
2. **Project Structure** - Key directories and their purposes
3. **Tech Stack** - Languages, frameworks, and major dependencies
4. **Engineering Principles** - Code style, testing approach, and development workflow
5. **Key Commands** - Common commands for building, testing, linting, running, and deploying
6. **Configuration** - Environment variables, config files, and setup requirements
7. **Testing** - How to run tests and testing conventions
8. **Error Handling** - Project-specific error handling patterns
9. **Development Workflow** - How to contribute, PR process, and release process

Focus on information that would be repeatedly useful for an AI assistant working on this codebase. Include specific commands, file paths, and conventions that are unique to this project.
EOF
```

Make sure that you sanity check the generated `AGENTS.md` file, and update it as necessary. The context file often have great influnce on quality of the results produced by Kodelet. It is recommended to create a context file for each project you work on, and keep it up to date as the project evolves.

### Context File Priority

Kodelet automatically detects and loads matching context files from the current working directory and the global `~/.kodelet` directory.

You can configure custom context file patterns via:
- CLI flag: `--context-patterns "AGENTS.md,README.md"`
- Config file: `context.patterns: ["AGENTS.md", "README.md"]`
- Environment variable: `KODELET_CONTEXT_PATTERNS="AGENTS.md,README.md"`

Files are searched in order; the first match wins per directory.

**Migration from KODELET.md:**

If you have an existing `KODELET.md` file from an older version of Kodelet, rename it to `AGENTS.md`:

```bash
mv KODELET.md AGENTS.md
```

### Best Practices

**What to include in your context file:**

1. **Project Overview** - Brief description of what this project does
2. **Project Structure** - Key directories and their purposes
3. **Tech Stack** - Languages, frameworks, and major dependencies
4. **Engineering Principles** - Code style, testing approach, and development workflow
5. **Key Commands** - Common commands for building, testing, linting, running, and deploying
6. **Configuration** - Environment variables, config files, and setup requirements
7. **Testing** - How to run tests and testing conventions
8. **Error Handling** - Project-specific error handling patterns
9. **Development Workflow** - How to contribute, PR process, and release process

**Keep it up to date:**

- Update context files when architecture changes
- Add new commands as they become part of regular workflow
- Include lessons learned and common pitfalls
- Review and refresh content during major project milestones

**Note**: Context files are loaded automatically - no special commands needed. Kodelet will inform you which context file is being used when debug logging is enabled (`KODELET_LOG_LEVEL=debug`).

## Shell Completion

Kodelet provides shell completion support for bash, zsh, and fish. This enables tab completion for commands and flags, making the CLI experience more efficient.

### Setup Instructions

**Bash:**

To load completions for every new session, add the following to your `~/.bashrc`:
```bash
echo 'source <(kodelet completion bash)' >> ~/.bashrc
```

**Zsh:**

If shell completion is not already enabled in your environment, you will need to enable it first:
```bash
echo "autoload -U compinit; compinit" >> ~/.zshrc
```

To load completions for every new session, add the following to your `~/.zshrc`:
```bash
echo 'source <(kodelet completion zsh)' >> ~/.zshrc
```

**Fish:**

To load completions for every new session:
```bash
kodelet completion fish > ~/.config/fish/completions/kodelet.fish
```

### Additional Options

All completion commands support these additional flags:
- `--no-descriptions`: Disable completion descriptions for a cleaner experience

Example:
```bash
echo 'source <(kodelet completion bash --no-descriptions)' >> ~/.bashrc
```

After setting up completion, you will need to start a new shell session for the changes to take effect.

## Configuration

Configure models and credentials on the daemon, workspace tools on the runner, and connection/display settings on the client. Client configuration does not change server defaults. Each process uses this precedence (highest to lowest):

1. Command line flags
2. Environment variables
3. Configuration file
4. Defaults

### Environment Variables

Kodelet settings use the `KODELET_` prefix; provider keys keep their provider-specific names. Set environment variables before starting the daemon or runner that uses them:

Model-valued environment variables such as `KODELET_PROVIDER`, `KODELET_MODEL`, `KODELET_WEAK_MODEL`, `KODELET_MAX_TOKENS`, `KODELET_REASONING_EFFORT`, and `KODELET_OPENAI_API_MODE` have been removed and are rejected at daemon startup. Define those values inside named profiles instead. `KODELET_PROFILE` remains supported to select a configured profile, as do provider credential variables such as `OPENAI_API_KEY`, `ANTHROPIC_API_KEY`, `GEMINI_API_KEY` and `GOOGLE_CLOUD_PROJECT`.

```bash
# Logging configuration
export KODELET_LOG_LEVEL="info"  # panic, fatal, error, warn, info, debug, trace

# Provider credentials stay on the daemon host.
export ANTHROPIC_API_KEY="sk-ant-api..."
export OPENAI_API_KEY="sk-..."
export GEMINI_API_KEY="..."                # Gemini API
export GOOGLE_CLOUD_PROJECT="my-project"    # Vertex AI, with Application Default Credentials

# Model configuration is defined under profiles, not top-level model variables.
export KODELET_PROFILE="anthropic"  # Select a configured named profile

# Default Kodelet server
export KODELET_SERVER="https://kodelet.example"
```

### Configuration File

Configuration files are loaded in this order:

1. **Defaults**: Built-in default values
2. **Global Config**: `config.yaml` in `$HOME/.kodelet/` directory
3. **Explicit Config**: `KODELET_CONFIG_FILE`, when supplied

`KODELET_CONFIG_FILE_MODE=isolated` skips the global file, but runners still apply repository settings. Trusted top-level `extensions`, `skills`, and `context` are reread as described under [Reloading extensions](#reloading-extensions); other defaults require restarting the responsible daemon or runner. A missing global file is ignored, but a global or explicit file that cannot be read or parsed stops Kodelet with an error.

```yaml
# Global config (~/.kodelet/config.yaml)
server: "https://kodelet.example"
log_level: "info"
profile: "anthropic"
profiles:
  anthropic:
    provider: "anthropic"
    model: "claude-sonnet-4-6"
    max_tokens: 8192
```

`--server` overrides `KODELET_SERVER`, which overrides the user-level `server` setting. Without an explicit server, clients use the local endpoint; only `chat`, `run`, and `acp` start it automatically. See [Local background server](#local-background-server).

Configure `kodelet serve` with flags or the trusted user-level `serve` namespace. Repository configuration cannot set `serve`; command-line flags take precedence, and static token or OIDC secret files must be owner-only. See [Web UI Server](#web-ui-server) and [`config.sample.yaml`](../config.sample.yaml).

**Repository-level Configuration**

Runners read `kodelet-config.yaml` from the selected working directory. It must be a regular file of at most 1 MiB. It can configure workspace resources and narrow permissions, but cannot relax host restrictions, change daemon models, credentials, or endpoints, or define profiles. Changes apply to later runs, not active ones. Workspace RPC checks the current extension policy on each call.

```yaml
# Repository config (kodelet-config.yaml)
extensions:
  enabled: false
```

Example `config.yaml`:

```yaml
# Logging configuration
log_level: "info"  # panic, fatal, error, warn, info, debug, trace

# Required default selection and independent model definitions
profile: "anthropic"
profiles:
  anthropic:
    provider: "anthropic"
    model: "claude-sonnet-4-6"
    max_tokens: 8192
    weak_model: "claude-haiku-5-5"
    weak_model_max_tokens: 8192
  openai:
    provider: "openai"
    model: "gpt-4.1"
    max_tokens: 8192
    weak_model: "gpt-4.1-mini"
    weak_model_max_tokens: 4096
    reasoning_effort: "medium"
    allowed_reasoning_efforts: ["low", "medium", "high"]

# Shared settings are retained for every profile.
extensions:
  enabled: true
tracing:
  enabled: false

bash:
  # Maximum execution timeout for bash tool calls (default: 120s)
  timeout: 120s

# Tool behavior configuration
# Tool interaction mode
# - full: standard tool access
# - patch: use apply_patch plus search/navigation tools instead of direct file reads/writes
tool_mode: full

```

MCP servers are configured outside Kodelet's core `config.yaml`. The native `kodelet-extension-mcp` executable reads `./mcp.json` and `~/.kodelet/mcp.json` and is discovered on the runner's PATH. RPM/DEB packages and the standalone installer include it; Node.js is needed only for MCP servers that themselves use Node. See the [MCP guide](../skills/kodelet/references/mcp.md) for installation, migration from the former npm plugin, `mcp.json` examples, remote HTTP/SSE, OAuth, and tool filtering.

### Command Line Flags

Override configuration for specific commands:

```bash
# Log level example
kodelet run --log-level debug "query"

# Anthropic example
kodelet run --provider "anthropic" --model "claude-opus-4-1-20250805" --max-tokens 4096 --weak-model-max-tokens 2048 "query"

# OpenAI example
kodelet run --provider "openai" --model "gpt-4.1" --max-tokens 4096 --reasoning-effort "high" "query"

# Enable filesystem search tools (`glob_tool` and `grep_tool`)
kodelet run --enable-fs-search-tools "query"

# Use runner-owned prompt/resources configured in an environment profile
kodelet run --runner-profile project "query"

# Profile override for single command
kodelet run --profile anthropic "explain this architecture"
```

## Configuration Profiles

Kodelet includes a comprehensive profile system that allows you to define and switch between named configurations for different use cases. This eliminates the need to manually edit configuration files when experimenting with different model setups.

### Profile Definition

Define model profiles under `profiles` in the daemon's `~/.kodelet/config.yaml` or `KODELET_CONFIG_FILE`, not repository configuration. Named profiles are the only model configuration mechanism. The `profile: <name>` selector is optional, and every profile must explicitly define `provider` and `model`. Top-level model settings are configuration errors. A selected name absent from daemon configuration is checked after workspace extension discovery, not at startup. Clients and standalone runners do not need model profiles.

```yaml
# Default selection for new conversations
profile: "anthropic"

# Shared configuration remains outside profiles.
extensions:
  enabled: true
tracing:
  enabled: false

# Profile definitions
profiles:
  anthropic:
    provider: "anthropic"
    model: "opus-56" # alias to "claude-opus-5-6"
    weak_model: "sonnet-46" # alias to "claude-sonnet-4-6"
    max_tokens: 64000
    weak_model_max_tokens: 8192
    reasoning_effort: "max"
    allowed_reasoning_efforts: ["medium", "high", "xhigh", "max"]
    # On adaptive Claude models, reasoning_effort controls adaptive thinking.
    # Opus 5.6 requires adaptive thinking; reasoning_effort: none is unsupported.
    # thinking_budget_tokens applies only to models using manual thinking.
    # For non-standard model IDs supporting adaptive thinking:
    # anthropic:
    #   adaptive_thinking: true

  openai:
    provider: "openai"
    model: "gpt-4.1"
    weak_model: "gpt-4.1-mini"
    max_tokens: 16000
    reasoning_effort: "medium"
    allowed_reasoning_efforts: ["low", "medium", "high"]
    tool_mode: "patch"
    enable_fs_search_tools: false
    openai:
      platform: copilot

# Model aliases work across all profiles
aliases:
    fable-5: claude-fable-5
    haiku-45: claude-haiku-4-5-20251001
    haiku-55: claude-haiku-5-5
    opus-48: claude-opus-4-8
    opus-5: claude-opus-5
    opus-55: claude-opus-5-5
    opus-56: claude-opus-5-6
    sonnet-46: claude-sonnet-4-6
    sonnet-55: claude-sonnet-5-5
    sonnet-56: claude-sonnet-5-6
```

`allowed_reasoning_efforts` defines the ordered reasoning-effort choices available in the TUI and Web UI, both for new conversations and when switching effort between turns of an existing one. When omitted or empty, the available efforts depend on the provider, model and platform. An existing conversation can always keep its current effort, even if the list no longer includes it.

Set `hidden: true` to omit a profile from pickers and automatic selection without preventing explicit selection or use as the configured default.

Define workspace presets under `environment_profiles` in the daemon configuration for its built-in runner, or in a standalone runner's configuration. They select tools and resources independently of model profiles and cannot relax daemon restrictions:

```yaml
environment_profiles:
  workspace:
    allowed_tools: [bash, apply_patch, file_read]
    extensions:
      allow: [acp-subagent]
```

Select one with `--runner-profile workspace` or the Web UI's **Runner profile** field; add `--runner RUNNER` to choose another runner. Omit `--runner-profile` or use `default` for no named workspace preset.

### Profile Management Commands

Inspect the selected server's profiles:

```bash
kodelet profile current
kodelet profile list
kodelet profile show anthropic
kodelet run --profile anthropic "explain this architecture"
```

To change the default, run these commands **on the daemon host**, then restart the server:

```bash
kodelet profile --local show anthropic
kodelet profile --local use anthropic -g
```

`--local` works with configuration files on the current machine, not a remote server; `-g` selects the user configuration. If using `KODELET_CONFIG_FILE`, edit that file directly.

### Profile Usage

**Temporary profile override for single commands:**
```bash
# Use a specific profile for a single command without changing config
kodelet run --profile anthropic "explain this architecture"
kodelet commit --profile anthropic
kodelet run --profile openai "what does this function do?"
```

**Daemon-host environment default (before starting the daemon):**
```bash
export KODELET_PROFILE="anthropic"
kodelet serve
```

### Profile Precedence and Merging

- `--profile NAME` selects a model profile available on the daemon; unknown names fail for new conversations.
- Omitting `--profile` uses the daemon's configured `profile:` selection, including a daemon-host `KODELET_PROFILE` or `serve --profile` override.
- With neither, select the first visible, valid profile alphabetically after workspace discovery.
- Invalid selections fail without fallback. No available profile is a request error, not a startup error.
- Provider/model, weak-model settings, token limits, reasoning settings, and model-specific provider options belong only inside profiles. Optional model fields use built-in field defaults, not top-level settings or another profile.
- Shared top-level settings, including extensions, skills, tracing, tools, aliases, and connection/authentication settings, remain available. Supported profile overrides deep-merge nested maps; scalar and list values replace inherited values. Omitted shared fields are retained.
- Existing daemon/runner ownership and process-startup behavior remain unchanged. Selecting a profile does not dynamically reconfigure tracing or other process-level services.
- Restart the server after changing profile definitions or its default selection.

Existing conversations keep their saved model configuration, even when the configured default changes or their profile is removed. A removed profile uses the shared environment, not the newly selected default profile's environment.

### Default Profile Selection

“Default” describes which named profile is selected implicitly; it is not a separate model configuration. Pickers display plain profile names and indicate the current selection without a default label. Choosing another profile for one conversation does not change the daemon's default.

`kodelet setup` writes named `openai` and `anthropic` profiles using full model IDs without aliases and sets `profile: openai`. The default selector is optional; set it to keep the choice stable when profiles are added or renamed.

**Extension-based profiles:** Extensions can [register model profiles](extension-design.md#registered-model-profiles) on the selected runner without editing daemon configuration. They follow the same selection rules and can be named by `profile:` without a matching YAML definition. To use only extension-provided profiles, omit both `profile:` and `profiles:`; Kodelet discovers the workspace's profiles and selects the first visible, valid one alphabetically. Provider credentials remain on the daemon.

## Observability

Kodelet supports distributed OpenTelemetry tracing across clients, the daemon, and workspace runners. Configure `tracing.enabled: true` or `KODELET_TRACING_ENABLED=true` on each process and set `OTEL_EXPORTER_OTLP_ENDPOINT` to an OTLP/HTTP collector. Restart existing daemons and runners to apply changes. `--tracing-enabled` affects only the process receiving the flag.

Push-based OpenTelemetry metrics are independently opt-in with `metrics.enabled: true`, `KODELET_METRICS_ENABLED=true`, or `--metrics-enabled`. Enable them on the daemon for model call counts, latency, tokens, estimated cost, and tool execution counts and latency (including code-mode children). Runners report tool measurements over their existing control-plane connection and do not need metrics configuration or backend connectivity. Metrics use OTLP/HTTP with cumulative temporality by default; `OTEL_EXPORTER_OTLP_METRICS_ENDPOINT` can target a Collector or Prometheus's OTLP receiver. Export is periodic with a bounded final shutdown flush, independent of trace sampling. See [Observability](observability.md#enable-push-metrics) for configuration, instrument definitions, and Prometheus examples.

Prompt and tool content is excluded by default. `tracing.capture_content: true`, `KODELET_TRACING_CAPTURE_CONTENT=true`, or `--tracing-capture-content` opts that process into sensitive content capture. See [Observability](observability.md) for sampling, trace structure, exporter configuration, and content-capture scope.

Routine lifecycle and UI-cleanup RPC spans are hidden by default; actual extension handlers and failures remain visible. Set `tracing.internal_rpc_spans: true` or `--tracing-internal-rpc-spans` on each participating process to restore transport-level diagnostics.

For liveness and readiness probes and opt-in Go profiling with `--debug-addr`, see [Health checks and profiling](#health-checks-and-profiling).

## Security Configuration

### Bash Tool Timeout

The `bash.timeout` configuration option controls the maximum timeout the agent can request for a bash command. It defaults to `120s` and accepts Go-style duration strings such as `120s`, `2m`, or `5m`.

Configuration file:
```yaml
bash:
  timeout: 5m
```

Environment variable:
```bash
export KODELET_BASH_TIMEOUT=5m
```

### Bash Output Streaming and Truncation

The built-in `bash` tool merges stdout and stderr, emits accumulated snapshots at most every 100 milliseconds, and flushes the latest snapshot before the final tool result. Output sent to the model and live renderers is bounded to the same approximate 10,000-token budget used for normal bash results, preserving the beginning and end with a truncation marker.

When output exceeds that budget, Kodelet writes the complete byte stream to a local temporary file and includes `truncation` plus `fullOutputPath` in the final structured bash metadata. The path is a local best-effort artifact retained for the current host; clients should use the bounded `output` field for portable conversation rendering and should not assume that a persisted path remains available on another machine or after temporary-file cleanup.

## LLM Providers

### Anthropic Claude

Kodelet supports various Anthropic Claude models:
- `claude-opus-5-6` (Opus 5.6, 1M-token context window, recommended default for coding and agentic work; available through the sample configuration's `opus-56` alias)
- `claude-sonnet-5-6` (Sonnet 5.6, 1M-token context window, available through the sample configuration's `sonnet-56` alias)
- `claude-opus-5-5` (Opus 5.5, available through the sample configuration's `opus-55` alias)
- `claude-sonnet-5-5` (Sonnet 5.5, 1M-token context window, available through the sample configuration's `sonnet-55` alias)
- `claude-haiku-5-5` (Haiku 5.5, 1M-token context window, recommended for lightweight tasks and the weak model in `kodelet setup`; available through the sample configuration's `haiku-55` alias)
- `claude-opus-5` (Opus 5, available through the retained `opus-5` alias)
- `claude-fable-5-2`
- `claude-mythos-5-2`
- `claude-fable-5`
- `claude-sonnet-4-6`
- `claude-haiku-4-5-20251001`
- `claude-opus-4-5-20251101`
- `claude-opus-4-1-20250805`

Features:
- Vision capabilities for image analysis
- Message caching for improved performance
- Thinking mode for complex reasoning

Opus 5.6, Sonnet 5.6, Fable 5.2 and Mythos 5.2 use always-on adaptive thinking with `reasoning_effort: low|medium|high|xhigh|max`; `none` is rejected, and `thinking_budget_tokens` is ignored. All four support original-detail image input. Kodelet always sends an explicit effort, so Sonnet 5.6's lower API default (`medium` rather than `high`) does not change its behaviour.

On Opus 5.6 and Sonnet 5.6, each thinking summary arrives in one piece once that reasoning finishes rather than streaming. Opus 5.6 requires 30-day data retention unless your organization is eligible for zero data retention; otherwise the API rejects requests with a 400 error.

Opus 5.6, Sonnet 5.6, Fable 5.2 and Mythos 5.2 bind each thinking block to the system prompt, tools and messages before it. If those change afterwards, such as when a conversation resumes on a later date or after a resource reload, the API may accept the earlier thinking or reject the request as bound to a different conversation, depending on how you access it. On that error, Kodelet retries once with the `thinking-binding-controls-2026-08-01` beta and `prefix_mismatch_behavior: drop_block`, and keeps that setting for later requests in the same session. Dropped thinking can increase output tokens.

### OpenAI

Kodelet supports OpenAI models including:
- `gpt-6.3-astra` (GPT-6.3 Astra, most capable model for complex coding and professional work)
- `gpt-6.2-astra` (GPT-6.2 Astra, previous-generation Astra)
- `gpt-6.2-sol` (GPT-6.2 Sol, fast go-to model for coding and everyday work)
- `gpt-6.1-terra` (GPT-6.1 Terra, available on OpenAI and Codex)
- `gpt-6.1-sol` (GPT-6.1 Sol, previous-generation Sol)
- `gpt-6-astra` (GPT-6 Astra, previous-generation Astra and the default model)
- `gpt-6-sol` (GPT-6 Sol, coding and agentic workflows)
- `gpt-6-luna` (GPT-6 Luna, efficient high-volume tasks)
- `gpt-5.6-sol` (GPT-5.6 Sol)
- `gpt-5.6-terra` (GPT-5.6 Terra)
- `gpt-5.6-luna` (GPT-5.6 Luna)
- `gpt-5.5`, `gpt-5.4`, `gpt-5.4-mini`

Features:
- Reasoning effort control (OpenAI: none, minimal, low, medium, high, xhigh, max; [persistent](#persistent-reasoning) on GPT-6.3 Astra via Codex only)
- Configurable Responses API text verbosity (low, medium, high)
- Function calling capabilities
- Vision support (planned)

Configure OpenAI Responses API text verbosity under the model profile's provider block. Kodelet omits the field unless it is explicitly configured, so the upstream default applies (`medium` on OpenAI). Chat Completions requests do not send this setting:

```yaml
profiles:
  openai:
    provider: openai
    model: gpt-6-astra
    openai:
      api_mode: responses
      text_verbosity: low
```

### Google Gemini

Kodelet uses the Google Gen AI SDK for the Gemini API and Vertex AI with `provider: google`. These models have built-in pricing, per million tokens, and a 1,048,576-token context window:

| Model | Use | Input / cached / output | Thinking levels |
| --- | --- | --- | --- |
| `gemini-3.8-flash` | Fast and lowest cost | $0.75 / $0.075 / $3.75 until 31 December 2026, then $1.50 / $0.15 / $7.50 | low, medium, high |
| `gemini-helium` | Fast everyday coding, subagents and high-volume work; succeeds Hydrogen | $1.50 / $0.075 / $7.50 | minimal, low, medium, high, xhigh |
| `gemini-4-hydrogen` | Efficient everyday coding and agentic work | $1.50 / $0.075 / $7.50 | low, medium, high, xhigh |
| `gemini-4-neon` | Default; frontier coding and agentic work | $3 / $0.15 / $15 | low, medium, high, xhigh |
| `gemini-4-carbon` | Strongest reasoning | $4 / $0.20 / $20 | low, medium, high |

Other Gemini 3 and later models work too, and report zero cost unless `google.pricing` configures them. Gemini 2.5 and earlier models are not supported: they reject the `thinkingLevel` setting that Kodelet sends with every request.

```yaml
profiles:
  gemini:
    provider: google
    model: gemini-3.8-flash
    google:
      platform: vertex
      project: my-gcp-project
      location: global
  neon:
    provider: google
    model: gemini-4-neon
    weak_model: gemini-helium
    reasoning_effort: high
    tool_mode: full
    google:
      platform: gemini
```

A profile without `tool_mode` inherits the top-level setting, which defaults to `patch`. Set `tool_mode: full` on the profile, as `neon` does, to give Gemini the direct file tools instead of `apply_patch`. The filesystem search tools (`glob_tool` and `grep_tool`) stay disabled unless `enable_fs_search_tools: true` is set.

`google.platform` is `gemini` for the Gemini API or `vertex` for Vertex AI. When it is omitted, a configured `google.project` or `google.location`, or `GOOGLE_GENAI_USE_VERTEXAI=true`, selects Vertex AI; otherwise Kodelet uses the Gemini API. A conversation keeps the platform it started with, because Gemini thought signatures are only valid on the platform that issued them.

Credentials stay on the daemon host:

- **Gemini API:** `GEMINI_API_KEY` or `GOOGLE_API_KEY`, or the variable named by `google.api_key_env_var`.
- **Vertex AI:** Application Default Credentials, such as `gcloud auth application-default login` or a service account, with `google.project` or `GOOGLE_CLOUD_PROJECT`. `google.location` defaults to `GOOGLE_CLOUD_LOCATION` and then `global`, where all the models above are available. Setting `google.api_key_env_var` on Vertex AI uses express mode, which cannot be combined with a project or location.

To use a gateway, proxy or other third-party endpoint that serves the Gemini API or Vertex AI wire format, set `google.base_url`, plus `google.api_key_env_var` for its key and optionally `google.api_version`. A Vertex AI endpoint without a project receives requests without Google credentials, so the proxy can authenticate them. `GOOGLE_GEMINI_BASE_URL` and `GOOGLE_VERTEX_BASE_URL` also override the endpoint. With a custom endpoint, model selection lists only the profile's models and `google.pricing` entries. The endpoint must return thought signatures unchanged, or Gemini rejects later tool calls.

```yaml
profiles:
  gateway:
    provider: google
    model: gemini-4-neon
    google:
      platform: gemini
      base_url: https://gateway.example.com/google
      api_key_env_var: GATEWAY_API_KEY
      pricing:
        gemini-4-neon:
          input: 0.000003
          cached_input: 0.00000015
          output: 0.000015
          context_window: 1048576
```

Features:
- Thinking levels through `reasoning_effort: minimal|low|medium|high|xhigh` (default `medium`). The effort picker offers only the levels the profile's model accepts. Among the models above, those without `minimal` use `low` instead, and those without `xhigh` use `high`; other models receive the level unchanged. `none` and `max` are rejected, and `thinking_budget_tokens` is ignored.
- Thought summaries stream as thinking. Thought signatures are saved with the conversation and returned with every request, as Gemini requires for function calling.
- Parallel function calls, image results from tools such as `view_image`, and image input.
- Implicit context caching, reported as cached input.

Kodelet does not send `max_tokens` to Gemini, because Gemini counts thinking against the output limit; the model's own output limit applies.

## OpenAI Codex Authentication

Use ChatGPT-backed authentication with `openai.platform: codex`. Login and status require administrator access to the selected server (`--server` or `KODELET_SERVER`); authenticate with `kodelet auth login`, `--auth-token`, or `KODELET_AUTH_TOKEN`.

### Login

```bash
# Device sign-in; credentials stay on the daemon
kodelet codex login

# Print the URL without opening a browser
kodelet codex login --device-auth --no-browser
```

Login uses device authentication and saves credentials on the server. For GitHub Copilot, use `kodelet copilot-login` with the same server options.

### Check Status

```bash
kodelet codex status
```

Shows connection status, account, expiry, plan, and available usage limits and credits.

To log out of Codex or Copilot, stop the server, run `kodelet codex logout --local` or `kodelet copilot-logout --local` on its host, then restart it. `--local` cannot be combined with `--server` or `--auth-token`.

### Configure Codex

Define this named model profile in the daemon-host configuration and restart `serve`.

```yaml
profile: codex
profiles:
  codex:
    provider: openai
    model: gpt-6-astra
    openai:
      platform: codex
      api_mode: responses
      service_tier: fast
      websocket_mode: true
```

`openai.service_tier` is optional. Kodelet accepts OpenAI's native values `auto`, `default`, `priority`, and `scale`, plus Codex's user-facing `fast` alias. When you set `fast`, Kodelet sends `service_tier: priority` to the upstream API. Kodelet does not support `flex`.

`openai.websocket_mode` controls the Responses API WebSocket transport. It
defaults to `true` for supported OpenAI and Codex Responses API endpoints to
reduce end-to-end latency. Sequential Responses requests reuse one connection;
interactive chat sessions retain that connection across compatible conversation
turns. After a successful response, Kodelet continues with `previous_response_id`
and sends only new input items when the request is a compatible extension of the
previous one.

Kodelet still sends `store: false` and retains complete local conversation state.
If the socket closes, reaches its server-enforced lifetime, or its connection-local
response state is unavailable, Kodelet reconnects and retries with the complete
local input context. Only one response is in flight on each socket.

If a response stops arriving, Kodelet retries it automatically and switches the conversation to HTTP if WebSocket keeps failing. If your network drops, it keeps retrying until the connection returns or you stop the turn. The top-level `retry` settings don't apply here; tune it in the profile instead:

```yaml
profiles:
  codex:
    openai:
      stream_idle_timeout: 2m # retry after this long without output (default: 5m)
      stream_max_retries: 5 # retries before giving up (default: 5)
```

When a response fails or you stop it, the server log records its response ID and the last event received, which helps when reporting a problem.

You can force HTTP streaming inside the profile:

```yaml
profiles:
  codex:
    provider: openai
    model: gpt-6-astra
    openai:
      platform: codex
      api_mode: responses
      websocket_mode: false
```

### Persistent reasoning

Use persistent reasoning for a task with a clear finish line, such as migrating a codebase until its tests pass. Select `persistent` with `Ctrl+Y` in the TUI, in the Web UI effort picker, or with `--reasoning-effort persistent`. It requires `gpt-6.3-astra` with a Codex subscription login and the Responses API; it is not available with API keys or Chat Completions.

If the profile sets `allowed_reasoning_efforts`, include `persistent` to offer it:

```yaml
profiles:
  codex:
    provider: openai
    model: gpt-6.3-astra
    reasoning_effort: xhigh
    allowed_reasoning_efforts: [medium, high, xhigh, max, persistent]
    openai:
      platform: codex
      api_mode: responses
```

```bash
kodelet run --profile codex --reasoning-effort persistent --max-turns 20 "Fix the failing tests and verify the fix"
```

The model checks its work, tries another approach when something fails and keeps going within the scope you asked for, for **up to 24 hours** per message. It stops sooner when the task is done or it needs your input. You can still steer or stop it, ask for a shorter time limit in your message, or cap the run with `--max-turns`. Long runs can use significantly more of your quota.

If the 24 hours run out, Kodelet tells you, and you can send another message to continue. Resumed and forked conversations stay in persistent mode, but an interrupted task does not restart on its own.

## OpenAI Native Web Search

When you use the OpenAI Responses API with the OpenAI platform or Codex subscription authentication, Kodelet can expose OpenAI's native `web_search` tool in addition to the existing `web_fetch` tool.

- `web_search` is for open-ended discovery and current information.
- `web_fetch` is still available for deterministic fetching/extraction from a known URL.

After a native OpenAI search starts, answer text is delivered in complete blocks so its URL citations can accompany it without duplicate text. ACP clients receive the original block text and native citations in `_meta["kodelet/textData"]` as `{ text, citations: [{ url, title? }] }`, separate from the display text with rendered source links. OpenAI URL annotations do not contain source excerpts, so these citations omit `cited_text`; Anthropic search citations may include it. Responses that do not use native search retain ordinary text streaming.

Native OpenAI search is enabled by default and can be controlled with:

```bash
kodelet run --enable-openai-search "what changed in postgres 18 this week?"
```

Or inside a model profile:

```yaml
profiles:
  openai:
    provider: openai
    model: gpt-6-astra
    openai:
      api_mode: responses
      enable_search: true
```

Kodelet only enables this built-in tool when all of the following are true:

- provider is `openai`
- API mode resolves to `responses`
- platform resolves to `openai` or `codex`
- GitHub Copilot mode is not being used
- for the `openai` platform, no custom non-OpenAI base URL is configured

## Anthropic Multi-Account Authentication

Manage Anthropic subscription accounts on the selected server. These commands require administrator access and accept `--server`/`KODELET_SERVER` and `--auth-token`/`KODELET_AUTH_TOKEN`.

### Logging In with Multiple Accounts

```bash
# Login with an alias
kodelet anthropic login --alias work

# Login without alias (uses email prefix as alias)
kodelet anthropic login
```

Credentials are saved on the server; the first account becomes the default. Use `--no-browser` to skip browser launch.

### Managing Accounts

**List all accounts:**
```bash
kodelet anthropic accounts list
```

Output shows all logged-in accounts with their status:
```
ALIAS      EMAIL                    STATUS
*work      user@company.com         valid
personal   user@personal.com        needs refresh
```

The asterisk (*) indicates the default account.

**Set default account:**
```bash
# Show current default
kodelet anthropic accounts default

# Set a new default
kodelet anthropic accounts default personal
```

**Remove an account:**
```bash
kodelet anthropic accounts remove work
kodelet anthropic accounts rename personal home
kodelet anthropic accounts usage home --json
kodelet anthropic logout  # Confirm removal of all daemon Anthropic accounts
```

Removing the default selects another available account. Finish or cancel sign-in before changing accounts. Logout removes saved accounts but does not revoke provider tokens or stop running conversations.

### Using Accounts at Runtime

Use a daemon model profile configured with the desired `account`; client `--account` overrides are not supported.

```bash
# Use a specific account for one-shot queries
kodelet run --profile work "analyze this code"
kodelet run --profile personal "help with my side project"
```

Omitted account settings inherit the daemon configuration.

### Account Status

The `kodelet anthropic accounts list` command shows token status:
- **valid**: Saved token has not expired; this does not test provider authorization
- **needs refresh**: Token will be refreshed on next use
- **expired**: Token has expired and needs re-authentication

If a token is expired, run `kodelet anthropic login --alias <alias>` to re-authenticate.

## Extensions

Extensions are Kodelet's unified external extensibility primitive. They replace the old executable custom-tool and lifecycle-hook systems with one long-running subprocess that can register model tools, prompt commands, dynamic recipes, native TUI shortcuts, and lifecycle event handlers.

Extensions communicate with Kodelet over stdio JSON-RPC using `Content-Length` framing. `stdout` is reserved for protocol messages and `stderr` is used for logs.

The standalone installer and Linux RPM and deb packages include three extensions: `kodelet-extension-mcp` for [MCP servers](../skills/kodelet/references/mcp.md); `kodelet-extension-schedule`, which runs agent instructions on recurring cron schedules (see the [schedule extension guide](../extensions/schedule/README.md)); and `kodelet-extension-memory`, which lets agents search past conversations (see the [memory extension guide](../extensions/memory/README.md)).

### Extensions in the server

An extension normally runs beside a workspace, on the runner. One that needs only Kodelet's own data can run in the server instead: once, for every conversation. [Memory](../extensions/memory/README.md#where-it-runs) and [schedules](../extensions/schedule/README.md#where-it-runs) do so by default.

Install such an extension like any other. The server looks in `~/.kodelet/extensions`, installed plugins and `PATH`, but not in a repository. It starts them when it starts. After installing, changing or removing one, run `/reload` in any conversation.

- **About Kodelet → Tools** marks those that run there with `server`.
- **The `extensions` settings** in the server's configuration apply to them too. For example, `deny` turns one off.
- **`/reload` restarts all of them,** for every conversation. Calls in progress finish on the old copies. If one fails to start, `/reload` reports it and all the old copies stay.
- **Install only what you trust.** These extensions run as the server's user, which can read its credentials and every conversation.
- **With separate runners,** install these extensions where the server runs. A runner that sets `host: runner` for one keeps its own copy.

### TypeScript Agent SDK

The `kodelet` TypeScript package lets Node.js applications create, resume, and stream agent sessions using your configured Kodelet daemon and runner.

```typescript
import { Client } from "kodelet";

const client = new Client();
const session = await client.createSession();
const response = await session.runAndWait({ message: "what is the meaning of life" });

console.log(response.content);
await client.close();
```

Select a named daemon profile with `profile: "my-profile"`, stream output with `session.on("assistant.message_delta", ...)`, or add inline tools with `extensions: [extension]`. Inline callbacks run in your application process. When resuming, supply the same extensions in the same order.

See the [SDK guide](../sdk/typescript/README.md) for setup and compatibility requirements, or try the [runnable inline-extension example](../sdk/typescript/examples/inline-extension-session.ts).

### Creating TypeScript Extensions

The TypeScript SDK is exposed as `kodelet` and re-exports Zod as `z` so extension authors can define schemas and handlers from one package:

```typescript
import { z, defineExtension } from "kodelet";

const WeatherInput = z.object({
  location: z.string().describe("Location to fetch weather for"),
});

export default defineExtension((ext) => {
  ext.setMetadata({ name: "weather", version: "0.1.0" });

  ext.registerTool({
    name: "get_weather",
    description: "Get the current weather for a location",
    inputSchema: WeatherInput,
    timeoutInSec: 600,
    async execute(input, ctx) {
      ctx.log.info(`Fetching weather for ${input.location}`);
      return {
        content: `Weather for ${input.location}: 18°C, cloudy`,
        data: { location: input.location, temperatureC: 18 },
      };
    },
  });

  ext.on("tool.call", { timeoutInSec: 5 }, async (event) => {
    if (event.tool.name === "bash" && JSON.stringify(event.tool.input).includes("rm -rf /")) {
      return { block: { reason: "Refusing dangerous shell command" } };
    }
  });
});
```

`registerTool` also accepts a raw JSON Schema object as `inputSchema`. Raw schemas are sent to the model unchanged and their inputs are passed directly to `execute`; the handler or upstream server is responsible for validation. Zod schemas retain inferred handler input types and Zod parsing behavior.

To give [code-mode](#tool-calls-as-code) scripts structured results, return `structuredContent` and optionally describe it with an `outputSchema` (raw JSON Schema). MCP tools provide both automatically. An optional `short` sets the one-line summary shown in code mode's tool listing; it defaults to the first sentence of `description`.

A typical extension directory contains a package, compiled JavaScript, and an executable wrapper:

```text
.kodelet/extensions/weather/
  package.json
  src/index.ts
  dist/index.js
  kodelet-extension-weather
```

Example wrapper:

```bash
#!/usr/bin/env bash
exec kodelet-extension-node ./dist/index.js
```

### Go SDK

The [Go SDK](../sdk/go/README.md) provides daemon-backed agent sessions, inline extensions, and standalone extensions with schemas inferred from Go types. Standalone extensions compile to a single `kodelet-extension-<name>` executable; no wrapper is needed.

### Streaming Extension Tool Progress

Long-running extension tools can publish an accumulated snapshot with `ctx.update(content, data)`. Kodelet replaces the previous snapshot for that tool call in the TUI, Web UI, ACP, and TypeScript SDK; the tool handler's eventual return value remains the authoritative result sent to the model and stored in the conversation.

For bounded multi-activity progress, use `TaskProgress` (TypeScript/Python) or `taskprogress` (Go). These helpers publish `data.taskRun` snapshots for direct activities or a child session's tool lifecycle.

```typescript
import { TaskProgress } from "kodelet";

const progress = new TaskProgress(ctx, {
  kind: "download",
  task: "Fetch release artifacts",
  cwd: ctx.cwd,
  runningTitle: "Downloading",
  completedTitle: "Downloaded",
  failedTitle: "Download failed",
  respondingDetail: "writing manifest",
});

await progress.start();
progress.startActivity("artifact-1", {
  kind: "download",
  label: "Download artifact.tar.zst",
  detail: "downloading artifact.tar.zst",
});
progress.finishActivity("artifact-1", { success: true });

const taskRun = await progress.finish({ success: true });
return { content: "Downloaded release artifacts.", data: { taskRun } };
```

For a nested Kodelet session, call `progress.attach(session)` before `session.runAndWait(...)`; `finish(...)` detaches those listeners automatically. Updates are capability-gated and become a no-op on older hosts that do not advertise live extension-tool updates.

Cancellation is scoped to the active extension request. Python async handlers receive `asyncio.CancelledError`; TypeScript handlers can observe `ctx.signal`. After cancellation or a bridge disconnect, late reverse-RPC calls such as `ctx.update(...)` are rejected and cannot be attributed to a later tool call.

### Requesting User Input from Extensions

Tool, command, and event handlers can ask the active Kodelet UI for user-facing prompts with `ctx.ui.input(...)`, `ctx.ui.confirm(...)`, `ctx.ui.select(...)`, and `ctx.ui.notify(...)`. Kodelet routes prompts to the interactive CLI terminal or the attached Web UI session. In result-only runs, or when no interactive UI is attached, the SDK resolves inputs/selects as `undefined` and confirmations as `false`.

```typescript
ext.registerTool({
  name: "ask_user_question",
  description: "Ask the user to choose between concrete options",
  inputSchema: z.object({
    question: z.string(),
    options: z.array(z.string()).min(2).max(5),
  }),
  async execute(input, ctx) {
    const choices = input.options.map((option, index) => `${index + 1}. ${option}`).join("\n");
    const answer = await ctx.ui.input({
      title: input.question,
      helpText: `${choices}\n\nType the number of your choice`,
      submitButtonText: "Select",
      required: true,
    });

    if (!answer) {
      return "User dismissed the question without choosing.";
    }

    const index = parseInt(answer.trim(), 10) - 1;
    if (index >= 0 && index < input.options.length) {
      return `User selected option ${index + 1}: ${input.options[index]}`;
    }
    return `User responded with: ${answer}`;
  },
});
```

Input prompts support `title`, `helpText`, `message`, `placeholder`, `defaultValue`, custom submit/cancel labels, `required`, and `secret` for password-style Web UI input. Extension authors should treat a missing return value as dismissal or unavailable UI and continue gracefully.

Other UI helpers use separate host RPC methods and separate Web UI stream events, so clients can handle each concern independently:

| SDK helper | Host RPC method | Web UI stream event | Result |
|---|---|---|---|
| `ctx.ui.input(request)` | `kodelet.ui.input` | `ui-input-request` with `ui_input` | `string \| undefined` |
| `ctx.ui.confirm(request)` | `kodelet.ui.confirm` | `ui-confirm-request` with `ui_confirm` | `boolean` |
| `ctx.ui.select(request)` | `kodelet.ui.select` | `ui-select-request` with `ui_select` | `string \| undefined` |
| `ctx.ui.notify(messageOrRequest)` | `kodelet.ui.notify` | `ui-notification` with `ui_notify` | `void` |

Examples:

```typescript
const confirmed = await ctx.ui.confirm({
  title: `Allow ${event.tool.name}?`,
  message: "A tool call incoming",
  confirmButtonText: "Allow",
});

const choice = await ctx.ui.select({
  title: "What is your favourite food?",
  message: "Choose what you like.",
  options: ["Pasta", "Pizza", "Focaccia"],
});

await ctx.ui.notify({
  title: "Kitchen sink",
  message: `Kitchen sink session.start for ${event.conversation_id}.`,
});
```

### Persistent TUI Widgets and Interactive Surfaces

The native `kodelet chat` TUI supports persistent extension transcript entries, passive widgets, and interactive surfaces. Conversation-scoped UI follows the active conversation. The Web UI supports passive widgets only; ACP and one-shot CLI hosts do not support persistent extension UI. These APIs are capability-gated: transcript and widget calls are ignored when unavailable, while opening an unsupported interactive surface returns an error.

Informational transcript entries are persistent within the active TUI session and render as distinct non-user, non-assistant entries. They are useful for durable extension status and copyable file paths.

```typescript
await ctx.ui.appendTranscript({
  title: "Drawing saved",
  message: "./drawing.png",
});
```

Multi-line widgets above or below the composer start folded in both the TUI and Web UI. Click the summary to toggle details; updates preserve your choice. The TUI also supports `Ctrl+O` and mouse-wheel scrolling. Pass `undefined` to `setWidget` to remove a widget.

```typescript
await ctx.ui.setWidget(
  "build-status",
  [
    "Build",
    { spans: [{ text: " ready", style: { foreground: "#00ff00", bold: true } }] },
  ],
  { placement: "aboveComposer" },
);

await ctx.ui.setWidget("build-status", ["Build complete"], { placement: "belowComposer" });
await ctx.ui.setWidget("build-status", undefined);
```

Interactive surfaces are terminal-cell overlays with fixed or percentage sizing, nine anchors, offsets, margins, keyboard focus, and relative mouse coordinates. The returned handle receives host input/resize notifications and sends replace-in-place frame snapshots. Surface handles remain valid after the opening handler returns. The SDK allows only one opening, active, or closing surface handle per ID within a conversation, while the same extension may reuse that ID in another conversation. Await `surface.close()` before reusing an ID; if the close request fails, the handle remains owned and can retry the close.

```typescript
const surface = await ctx.ui.openSurface({
  id: "demo",
  initialLines: ["Loading…"],
  width: "75%",
  height: "80%",
  maxWidth: "95%",
  maxHeight: "95%",
  anchor: "center",
  margin: { top: 1, right: 1, bottom: 1, left: 1 },
});

surface.onResize(({ width, height }) => {
  surface.update([`Allocated ${width}×${height}`]);
});

surface.onInput((event) => {
  if (event.kind === "key" && event.key === "q") {
    void surface.close();
  }
});
```

Frames use positive monotonically increasing sequence numbers internally. The SDK keeps at most one surface frame in flight and one replaceable latest pending frame, waits for transport writes, and the host independently keeps only the latest frame pending for each object before the next Bubble Tea update. Host input and resize notifications carry their own ordered sequence. ANSI/control sequences in extension text are stripped; terminal styles use explicit fields such as `foreground`, `background`, `bold`, and `underline`, with colors expressed as `#RRGGBB`. When an extension process exits or its transport fails, Kodelet automatically removes all widgets and surfaces owned by that process generation and restores the previous surface focus.

### Extension Discovery

Kodelet discovers executable files named `kodelet-extension-*` in these locations, in precedence order:

1. `./.kodelet/extensions`
2. `./.kodelet/plugins/<org@repo>/extensions`
3. `~/.kodelet/extensions`
4. `~/.kodelet/plugins/<org@repo>/extensions`

Within each extension root, Kodelet loads either direct or nested executables:

```text
<extension-root>/kodelet-extension-xxx
<extension-root>/*/kodelet-extension-xxx
```

The executable filename must be `kodelet-extension-xxx`. Kodelet derives the extension ID/name as `xxx` for a direct executable, or as the parent directory name for a nested executable. Plugin extension IDs are addressed as `org@repo/extension`. Standalone extensions are matched by directory or executable path in allow/deny config.

Kodelet also loads extensions from absolute directories in the selected runner's `PATH` by default; set `extensions.discover_path: false` to opt out. Existing extension roots take priority; otherwise, the first matching executable wins. Executable symlinks are supported. Empty or relative PATH entries, missing or unreadable directories, subdirectories, empty extension names, and the SDK launcher `kodelet-extension-node` are excluded.

PATH extensions must implement Kodelet's extension protocol and may start as soon as the runtime loads. Use trusted runners, restrict discovery with `allow` using absolute executable or directory paths, or disable PATH discovery. Allow/deny filtering never falls back to a shadowed PATH executable. Inspection reports these extensions with source `path` and the filename suffix as their ID. Like other direct extensions, they start in the directory containing the discovered executable; the workspace is supplied through initialization and `KODELET_EXTENSION_WORKSPACE_CWD`.

Inspect installed extensions on the selected runner without starting them:

```bash
kodelet extension list
kodelet extension list --json
kodelet extension inspect weather
kodelet extension inspect org@repo/weather --json
```

Use `--runner` and `--cwd` to select the workspace, and `--profile`/`--runner-profile` for its settings. Output describes installed files on the runner, not live registrations. Directory defaults follow [one-shot execution](#daemon-backed-execution).

### Extension Commands and Dynamic Recipes

Extensions can register prompt-level commands. Commands are checked before the LLM sees a user prompt. A command result controls what Kodelet does next:

| Action | Meaning | LLM input? |
|---|---|---:|
| `pass` | Decline handling and continue normal routing | No |
| `respond` | Display a direct terminal/Web UI response | No |
| `runAgent` | Replace the prompt and run the normal agent flow | Yes |

Direct-response example:

```typescript
const OpenInput = z.object({ path: z.string().optional() });

ext.registerCommand({
  name: "open",
  aliases: ["/open"],
  description: "Open a project-relative path in the configured editor",
  inputSchema: OpenInput,
  timeoutInSec: 60,
  async execute(input, ctx) {
    const target = ctx.path.resolveWorkspacePath(input.path ?? ".");
    if (!(await ctx.fs.exists(target))) {
      return { action: "respond", response: `Cannot open ${ctx.path.relativeToWorkspace(target)}.` };
    }

    const editor = ctx.env.get("EDITOR") ?? "code";
    await ctx.process.spawn(editor, [target], { detach: true });
    return { action: "respond", response: `Opened ${ctx.path.relativeToWorkspace(target)} in ${editor}.` };
  },
});
```

Recipe-like command example:

```typescript
ext.registerCommand({
  name: "review",
  aliases: ["/review"],
  description: "Run an extension-provided code review recipe",
  kind: "recipe",
  inputSchema: z.object({ target: z.string().default("HEAD") }),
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

Invoke recipes with `kodelet run -r review --arg target=main` or slash commands such as `/review target=main`. Inspect recipes through the selected runner:

```bash
kodelet recipe list --show-path
kodelet recipe show review --arg target=main
```

These commands require a running server and compatible runner, with the same server, workspace, and profile flags as `run`. `recipe list` starts extensions to discover dynamic recipes; `recipe show` renders only file-backed templates and executes their command substitutions on the runner.

`runAgent` commands may set `display` to control the persisted user-facing text while `prompt` remains the model input.

### Extension Shortcuts

Extensions can register direct keyboard shortcut handlers for the native `kodelet chat` TUI:

```typescript
ext.registerShortcut("ctrl+alt+r", {
  description: "Refresh project context",
  async handler(ctx) {
    await ctx.ui.notify({
      title: "Project context",
      message: `Refreshed context for ${ctx.cwd}`,
    });
  },
});
```

`registerShortcut` invokes the handler directly with a `ShortcutContext`. A handler may return `{ action: "submit", message }` to submit a message such as `/dictate`; this requires `capabilities.shortcuts.submit` and preserves the composer draft. Effective shortcuts appear in the TUI's `?` dialog.

Shortcut identifiers are case-insensitive ASCII single key chords. The initial supported forms are `ctrl+<ASCII letter>`, `alt+<ASCII letter-or-digit>`, `ctrl+alt+<ASCII letter>`, and an unmodified function key from `f1` through `f12`. `control` normalizes to `ctrl`, `option` normalizes to `alt`, and modifier order does not matter. `ctrl+i` and `ctrl+m`, including their Ctrl+Alt forms, are rejected because terminals report those control codes as Tab and Enter. Shift, Command/Meta/Super, modified function keys, punctuation, spaces, non-ASCII characters, and navigation-key combinations are not currently supported. Alt and function-key delivery can still depend on terminal or operating-system configuration.

The TypeScript SDK rejects unsupported shortcut identifiers during registration, and the host validates registrations again for extensions that implement the JSON-RPC protocol directly. Invalid registrations are not advertised in the TUI shortcuts dialog.

The native TUI reserves `ctrl+c`, `ctrl+d`, `ctrl+l`, and `ctrl+j`; conflicting registrations are skipped with a warning. An extension shortcut may override other built-in composer bindings such as `ctrl+r`, also with a warning. If multiple extensions register the same normalized shortcut, the later-loaded extension wins and Kodelet reports the conflict. A shortcut does not run while a dialog, picker, slash-command completion list, history search, or capturing extension surface owns keyboard focus.

Extension shortcuts are currently available only in local native `kodelet chat` sessions. They are not advertised to the Web UI, ACP clients, or remote runner-backed TUI sessions.

### Extension Events

Extensions subscribe to dot-separated lifecycle events with `ext.on(...)`. Mutating/blocking events run sequentially by priority, then discovery order, then registration order. The first blocking handler stops the operation.

| Event | When | Can block? | Can mutate? |
|---|---|---:|---:|
| `session.start` | Extension runtime starts | No | No |
| `resources.discover` | Extension resources are finalized | No | Resource registrations |
| `user.message` | User prompt received | Yes | Message |
| `agent.init` | System prompt built before first model request | No | System prompt / tool list |
| `agent.start` | Agent loop starts | No | No |
| `turn.start` | Before a model turn | No | No |
| `tool.call` | Before a tool runs | Yes | Tool input |
| `tool.update` | While a streaming tool runs | No | Accumulated tool result snapshot |
| `tool.result` | After a tool runs | No | Tool result |
| `turn.end` | After each completed iteration, including tool-only iterations and their results | No | Follow-up messages |
| `agent.end` | Agent loop completes and may continue | No | Follow-up messages |
| `agent.finished` | Started run reaches a handled terminal exit | No | No |
| `session.end` | Extension runtime shuts down | No | No |

`turn.end` and `agent.end` handlers can return `followUpMessages: ["text"]` or structured `followUps: [{text, visibility?, key?, revision?}]` to continue the loop, subject to cancellation and turn limits. Visibility defaults to `visible`; `hidden` keeps input in model/raw history but omits it from normal transcripts. The host records the originating extension. Follow-ups do not modify the system prompt or wake idle conversations.

Use one stable `key` per logical notification stream, not per message, with positive, increasing `revision` values to suppress duplicates and older notifications across turns and resumes. Per-extension/key watermarks advance only when a message is appended and are not evicted. Repeated unkeyed follow-ups can continue indefinitely with `maxTurns: 0` (`--max-turns 0`); there is no extra follow-up loop cap.

With persistence enabled, a follow-up checkpoint save failure intentionally stops the run before continuation. Validation checks nonblank text and supplied keys, valid visibility, and nonnegative revisions (positive revisions require a key), without follow-up-specific text-size, count, or key-length caps.

`agent.finished` reports the final outcome once per started run, including failure and cancellation. It is notification-only: handler results and errors do not affect the run. Each `agent.finished` handler is capped at 30 seconds, even when `timeoutInSec` is larger or disables timeouts. Abrupt process termination may prevent delivery.

The payload contains `status` (`succeeded`, `failed`, or `canceled`), optional `reason` (`completed`, `error`, `canceled`, `deadline_exceeded`, or `turn_limit`), and optional `error` text. Turn limits count as success; deadline expiry counts as cancellation.

Migration map from removed hooks:

| Removed hook | Extension event |
|---|---|
| `before_tool_call` | `tool.call` |
| `after_tool_call` | `tool.result` |
| `user_message_send` | `user.message` |
| `agent_stop` | `agent.end` |
| `turn_end` | `turn.end` |

### Extensions Configuration

Configure extensions in `~/.kodelet/config.yaml` or repository-level `kodelet-config.yaml`:

```yaml
extensions:
  enabled: true
  global_dir: ~/.kodelet/extensions
  local_dir: ./.kodelet/extensions
  discover_path: true # Set false to skip extensions on the runner's PATH
  max_output_size: 102400

  allow:
    - org@repo/security
    - ./.kodelet/extensions/weather

  deny:
    - org@repo/experimental
    - /absolute/path/to/kodelet-extension-experimental

  tools:
    get_weather:
      enabled: true

  config:
    org@repo/weather:
      units: celsius
```

`extensions.config.<discovered-id>` holds an extension's YAML settings; plugins use the full `org@repo/name` ID. Kodelet sends this mapping as `extension.config` in the JSON-RPC initialization request (default `{}`). Strings, booleans, numbers, lists and nested mappings are supported; keys follow Viper's case-insensitive, lowercase convention. Extensions validate their own settings. Resource reload rereads workspace YAML and trusted top-level resource sections; see [Reloading extensions](#reloading-extensions) for boundaries.

Extension subprocesses inherit Kodelet's environment. Start Kodelet with any environment variables required by extension tools.

Timeouts are controlled by SDK-declared `timeoutInSec`. Extension events use SDK `timeoutInSec` or the built-in `30s` default, extension tools use SDK `timeoutInSec` or the built-in `10m` default, and extension commands use SDK `timeoutInSec` or no timeout.

Use `kodelet run --no-extensions "query"` or `extensions.enabled: false` to disable extension loading.

## Tool calls as code

Code mode lets the model write short JavaScript scripts that call tools, run independent calls in parallel, and keep only the results it needs. This saves context when working with many extension or MCP tools, or with large tool outputs.

Enable it in the runner's configuration, the workspace's `kodelet-config.yaml`, or an environment profile:

```yaml
code_mode: on
```

| Mode | Behavior |
| --- | --- |
| `off` (default) | Ordinary tool calls only. |
| `on` | Adds the `code_execute` tool alongside ordinary tools. |
| `only` | Uses scripts for all tools except those the model must call directly, such as `skill` and `clock_sleep`. |

Scripts run in a sandbox and can use only the tools the agent is already allowed to use; existing permissions and hooks still apply. A session whose tool allowlist leaves out `code_execute`, such as a narrowly scoped subagent profile, runs with code mode off and uses its allowed tools directly. In `only` mode, provider-native web search is unavailable; use `on` if you need it. Upgrade the daemon and runners together: with mismatched versions, code mode is off and the agent calls its tools directly.

To choose a mode for a single run, pass `--code-mode off|on|only` to `kodelet run` or `kodelet acp`, set `codeMode` in SDK session options, or set `code_mode` in an extension-registered profile.

Each code-mode invocation has a 15-minute total wall-clock limit, including time spent awaiting tools. Individual tools retain their own timeouts, and earlier parent deadlines or cancellation still stop the script and its child calls.

## Agentic Skills

Agentic Skills are model-invoked capabilities that package domain expertise into discoverable units. Unlike fragments/recipes (which require explicit user invocation), skills are automatically invoked by Kodelet when it determines they are relevant to your task.

### How Skills Work

1. **Discovery**: At startup, Kodelet discovers skills from configured directories
2. **Description**: Each skill has a name and description that help Kodelet decide when to use it
3. **Invocation**: When a task matches a skill's domain, Kodelet automatically invokes it
4. **Context Loading**: The skill's instructions become available to guide Kodelet's work

### Creating Skills

Skills are directories containing a `SKILL.md` file with YAML frontmatter:

**Directory Structure:**
```
~/.kodelet/skills/my-skill/
├── SKILL.md          (required)
├── references/       (optional detailed docs)
│   └── api.md
├── examples/         (optional samples)
│   └── sample.txt
└── scripts/
    └── helper.py     (optional)
```

**SKILL.md Format:**
```markdown
---
name: my-skill
description: Brief description of what this skill does and when to use it
---

# My Skill

## Instructions
Step-by-step guidance for the agent...

## References
Read `references/api.md` only for API-specific tasks.
```

Keep `SKILL.md` compact. Supporting files are available from the skill directory and can be inspected on demand, which avoids loading rarely needed details into context every time the skill is invoked.

**Skill Locations:**
- `./.kodelet/skills/<skill_name>/` - Repository-local (higher precedence)
- `./.agents/skills/<skill_name>/` - Repository-local shared skills
- `~/.kodelet/skills/<skill_name>/` - User-global
- `~/.agents/skills/<skill_name>/` - User-global shared skills

Repository-local skills take precedence over user-global skills with the same name. Within each scope, `.kodelet/skills` takes precedence over `.agents/skills`. Shared skills use the same `SKILL.md` format. Repository-local paths are resolved relative to the selected workspace directory, without scanning ancestor directories.

### Skills Configuration

Configure skills in `config.yaml` or `kodelet-config.yaml`:

```yaml
skills:
  # Enable/disable skills globally (default: true)
  enabled: true

  # Allowlist of skill names (empty = all discovered skills enabled)
  allowed:
    - pdf
    - xlsx
    - kubernetes
```

### Managing Skills

Kodelet provides commands to manage skills from GitHub repositories:

```bash
# Install all skills and recipes from a GitHub repository
kodelet plugin add orgname/skills

# Install to the global plugin directory
kodelet plugin add orgname/skills -g

# List installed plugins and the skills they provide
kodelet plugin list

# Show details for one installed plugin
kodelet plugin show orgname/skills
```

Plugins can also provide [web plugins](#trusted-web-plugins) under `web-plugins/` and extension executables under `extensions/`. Use the normal plugin commands to install and inspect extensions:

```bash
kodelet plugin add orgname/extensions
kodelet plugin list
kodelet plugin show orgname/extensions
```

Extension-provided tools, commands, dynamic recipes, and native TUI shortcuts are loaded through the extension runtime when extensions are enabled.

### CLI commands from plugins

A repository can put an executable file in `commands/deploy` (or `commands/kodelet-command-deploy`) to provide `kodelet deploy`. This is a local program, not a chat slash command. It runs with your permissions, so only install commands from repositories you trust.

```bash
kodelet plugin add owner/tools -g
kodelet plugin show owner/tools
kodelet deploy --help
kodelet plugin remove owner/tools -g
```

For development, put an executable directly in `~/.kodelet/plugins/<package>/commands/`. Use a lowercase letter first, then lowercase letters, digits, hyphens or underscores. No manifest or restart is needed. Kodelet discovers commands by filename without running them; it ignores workspace-local plugins for CLI commands and doesn't search `PATH`. Built-ins and aliases always win, and Kodelet refuses to choose between two plugins providing the same command.

The executable receives everything after the command name unchanged, including `--help`. It inherits the working directory, standard streams and environment, with `KODELET_EXECUTABLE` pointing to the invoking CLI and `KODELET_CLI_VERSION` giving its version. To send a prompt that starts with a command name, use `kodelet run "deploy the app"` explicitly.

### Disabling Skills

To run without skills for a single session:

```bash
kodelet run --no-skills "your query"
```

### Enabling Filesystem Search Tools

The built-in filesystem search tools (`glob_tool` and `grep_tool`) are disabled by default; the system prompt instructs the agent to use `fd` and `rg` via the `bash` tool for filesystem search tasks instead. To enable them:

```bash
kodelet run --enable-fs-search-tools "your query"
```

This can also be set via configuration file (`enable_fs_search_tools: true`) or environment variable (`KODELET_ENABLE_FS_SEARCH_TOOLS=true`).

### Clock Tools

`clock_now` returns the current UTC time, and `clock_sleep` waits up to 10 minutes without busy polling; steering ends a wait early. Choose when the agent gets them in the runner's configuration (for the built-in runner, the daemon's configuration or a model profile), the workspace's `kodelet-config.yaml`, or an environment profile:

```yaml
clock_tools: auto # auto (default), on, or off
```

`auto` enables both tools for OpenAI and disables them for Anthropic and Google. `on` enables them for every provider, and `off` disables them. A tool allowlist can leave them out but cannot add them when `clock_tools` disables them. This can also be set with the `KODELET_CLOCK_TOOLS` environment variable.

### Context Compaction Ratio

Kodelet automatically compacts conversation context when context-window utilization reaches the configured ratio:

```bash
kodelet --compact-ratio 0.9 run "your query"
```

This can also be set via configuration file (`compact_ratio: 0.9`) or environment variable (`KODELET_COMPACT_RATIO=0.9`). The default is `0.8`; values must be greater than `0.0` and less than or equal to `1.0`.

### Custom System Prompt Template

You can provide a custom system prompt template via CLI or configuration:

```bash
kodelet run --sysprompt ./sysprompt.tmpl "your query"
```

```yaml
sysprompt: "~/.kodelet/sysprompt.tmpl"
sysprompt_args:
  project: "kodelet"
  env: "dev"
```

Custom templates use Go template syntax, can access `.Args.<key>`, and can reuse built-in sections:

```gotemplate
You are a focused coding assistant.

Project: {{default .Args.project "unknown"}}
Branch: {{bash "git" "branch" "--show-current"}}

{{include "templates/sections/behavior.tmpl" .}}
{{include "templates/sections/tooling.tmpl" .}}
{{include "templates/sections/context_runtime.tmpl" .}}
```

If loading or parsing a custom template fails, Kodelet logs a warning and falls back to the default system prompt.

For detailed skill creation guide, see [docs/SKILLS.md](SKILLS.md).

## Key Features

- **Intelligent Engineering Assistant**: Automates software engineering tasks and production operations with agentic capabilities.
- **Interactive Architecture Design**: Collaboratively design and refine system architectures through natural dialogue.
- **Continuous Code Intelligence**: Analyzes, understands, and improves your codebase while answering technical questions in context.
- **Agent Context Files**: Automatic loading of project-specific context from `AGENTS.md` files for enhanced project understanding.
- **Extensions**: Extend Kodelet with long-running tools, prompt commands, dynamic recipes, native TUI shortcuts, and lifecycle event handlers over stdio JSON-RPC.
- **Vision Capabilities**: Support for image inputs including screenshots, diagrams, and mockups (Anthropic Claude and Google Gemini models).
- **Multiple LLM Providers**: Supports Anthropic Claude, OpenAI and Google Gemini models, giving you flexibility in choosing the best model for your needs.

## Security & Limitations

### Image Input Security
- Only HTTPS URLs are accepted for remote images (no HTTP)
- Local `view_image` inputs, including pasted images, are limited to 32 MiB and 40 million pixels before resizing; the 5 MiB limit for `--image` is unchanged.
- Maximum 10 images per message
- Supported formats: JPEG, PNG, GIF, WebP only

### General Security
- API keys are stored in environment variables or configuration files
- No sensitive data is logged by default
- All external connections use secure protocols

## Troubleshooting

### Common Issues

1. **API Key Not Found**
   - Ensure your API key is set in environment variables or configuration file
   - Check that the variable name matches the expected format (e.g., `ANTHROPIC_API_KEY`, `OPENAI_API_KEY`)

2. **Model Not Available**
   - Verify the model name is correct and available for your API key
   - Check if you have access to the specific model in your account

3. **Configuration Not Loading**
   - Ensure the configuration file is in the correct location
   - Verify YAML syntax is correct
   - Check file permissions

4. **Vision Features Not Working**
   - Ensure you're using an Anthropic Claude model
   - Check image format and size limitations
   - Verify image URLs are accessible (HTTPS only)

5. **Context Files Not Loading**
   - Ensure the context file (`AGENTS.md`) is in the current working directory
   - Verify file permissions are readable
   - Use `KODELET_LOG_LEVEL=debug` to see which context file is being loaded
   - Check file syntax if content seems to be ignored

For more help, check the project repository: https://github.com/jingkaihe/kodelet
