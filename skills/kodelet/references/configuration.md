# Kodelet configuration

Configure provider/model settings on the daemon, workspace/tool settings on the runner, and endpoint/display settings on the client. Trusted process settings load defaults, `~/.kodelet/config.yaml`, then an explicit `KODELET_CONFIG_FILE`; supported environment variables and flags override them. `KODELET_CONFIG_FILE_MODE=isolated` omits the global file. Client model configuration is not uploaded.

Runners independently resolve defaults → execution-CWD `kodelet-config.yaml` → trusted environment profile → permitted request restrictions. Repository settings cannot configure daemon credentials/models/endpoints, introduce trusted environment profiles, or widen host permissions. Isolated process configuration does not bypass repository policy. Workspace edits affect later runs; owner defaults require restart. See `config.sample.yaml` for the complete schema.

## Control-plane server

Configure a default `kodelet serve` control plane once for terminal chat, ACP, and runner commands in `~/.kodelet/config.yaml` or a file explicitly selected with `KODELET_CONFIG_FILE`:

```yaml
server: https://kodelet.example
```

All ordinary commands use the daemon, including `run`, chat, and ACP. Endpoint precedence is `--server`, then `KODELET_SERVER`, trusted client configuration, then `http://127.0.0.1:1428`. An unavailable daemon fails explicitly without local execution fallback. Repository settings cannot redirect clients.

The listener and authentication policy of the control plane can be configured either with explicit `kodelet serve` flags or with a top-level `serve` block in `~/.kodelet/config.yaml` or an explicitly selected `KODELET_CONFIG_FILE`. Repository-level `kodelet-config.yaml` cannot set `serve`, preventing a checked-out project from changing listener addresses, tokens, OIDC issuer/client settings, role allowlists, or runner enrollment policy. Explicit CLI flags override the corresponding trusted YAML values; serve and OIDC policy is not read from `KODELET_SERVE_*` environment variables. Web modes are `token`, `oidc`, and `none`; runner modes are `token`, `enrollment`, and `none`.

```yaml
serve:
  embedded_runner: false
  web_auth_mode: oidc
  runner_auth_mode: enrollment
  oidc:
    issuer: https://accounts.google.com
    client_id: CLIENT_ID.apps.googleusercontent.com
    client_secret_file: /run/secrets/kodelet-oidc
    redirect_url: https://kodelet.example/auth/oidc/callback
    allowed_domains: [example.com]
    admin_emails: [admin@example.com]
    runner_admin_emails: [runners@example.com]
```

`serve` enables an embedded runner by default; set `serve.embedded_runner: false` or pass `--embedded-runner=false` for external runners only. Workspace execution, discovery, Git and terminals always use runners. Use `serve.runner_workspace` instead of the removed `serve.cwd`; provider requests, history and runner coordination remain daemon-owned.

[Web plugin services](web-plugins.md#add-persistence-only-when-needed) are disabled by default. Set `serve.web_plugin_services.enabled: true` to allow separately approved services. External endpoints and token files belong under `serve.web_plugin_services.http`, keyed by plugin name.

The OIDC client secret is read from a regular, non-empty, user-only referenced file, not accepted directly as a YAML value or secret-valued CLI flag. On Unix, trusted configuration containing `serve.auth_token` or `serve.runner_auth_token` must likewise be inaccessible to group and other users, such as mode `0600`; configured token values are not echoed at startup. An unreadable or malformed explicitly selected configuration file and an invalid `KODELET_CONFIG_FILE_MODE` fail closed.

In OIDC mode, browser users authenticate through server-side sessions. Non-browser clients run `kodelet auth login --server https://kodelet.example`, approve the request in an OIDC-authenticated browser, and store the resulting Kodelet-issued credential in user-only state keyed by canonical server URL. `kodelet chat --server`, `kodelet acp --server`, and runner-administration commands discover it automatically. Explicit `--auth-token` values override `KODELET_AUTH_TOKEN`, which overrides stored login state; static tokens remain administrative migration or automation credentials, and pure OIDC mode does not generate one automatically.

Saved CLI sign-ins automatically refresh one-hour access tokens without extending the original 14-day hard deadline (`serve.oidc.cli_session_duration`, default `336h`, or `--oidc-cli-session-duration`). Browser sessions use `serve.oidc.session_duration` (default `12h`); local-daemon and explicit tokens do not use refresh.

Runner enrollment state is also outside project configuration. Run `kodelet runner enroll --server https://kodelet.example` from the workspace; Kodelet stores the pending enrollment, opaque access token, private key, credential identifier, and stable registration in user-only runner state. `kodelet runner start` loads that DPoP credential automatically when no explicit runner token is supplied. ACP uses client authentication, never runner credentials. Runner tokens apply only in token mode; remove token overrides when using enrollment mode.

## Terminal chat display

New `kodelet chat` conversations open with a static wordmark by default (`none`). Opt into `beams` or `matrix` startup animation, which any key press skips, with `--welcome-effect`, then `KODELET_WELCOME_EFFECT`, then `welcome_effect` in trusted client configuration:

```yaml
welcome_effect: none
```

## Provider setup

### Anthropic Claude

```bash
# OAuth-style login flow, no API key env var needed
kodelet anthropic-login

# Or use an API key
export ANTHROPIC_API_KEY="sk-ant-api..."

kodelet run --profile anthropic "query"
```

Common model aliases in examples include `sonnet-46`, `haiku-45`, `opus-48`, and `opus-5`. Check current config/source for the latest alias mapping.

### OpenAI

```bash
export OPENAI_API_KEY="sk-..."
kodelet run --profile openai "query"
```

OpenAI supports reasoning effort values such as `none`, `minimal`, `low`, `medium`, `high`, `xhigh` and `max` when supported by the selected model/API mode.

Only `gpt-6.3-astra` on `openai.platform: codex` with the Responses API supports `--reasoning-effort persistent`. Add `persistent` to an explicit `allowed_reasoning_efforts` list to offer it without changing the default. Kodelet saves standing guidance, per-turn deadlines and UTC reminders as hidden developer messages. Switching to an ordinary effort appends a deactivation notice instead of rewriting history. Each user turn has a fixed 24-hour ceiling. Long tasks can use more quota; use `--max-turns` to bound exchanges. Resuming preserves the selection, not an in-flight task.

OpenAI text verbosity applies to the Responses API. Kodelet omits the field unless it is explicitly configured, so the upstream default applies (`medium` on OpenAI). Chat Completions requests do not send this setting. Set `openai.text_verbosity` to `low`, `medium`, or `high` inside the model profile:

```yaml
profiles:
  openai:
    provider: openai
    model: gpt-6-astra
    openai:
      api_mode: responses
      text_verbosity: high
```

### Google Gemini

`provider: google` uses the Google Gen AI SDK for the Gemini API (`google.platform: gemini`) and Vertex AI (`google.platform: vertex`). The Gemini API reads `GEMINI_API_KEY` or `GOOGLE_API_KEY`. Vertex AI uses Application Default Credentials with `google.project` or `GOOGLE_CLOUD_PROJECT`, and `google.location` defaults to `GOOGLE_CLOUD_LOCATION` and then `global`. Without an explicit platform, a project or location selects Vertex AI.

```bash
gcloud auth application-default login
kodelet run --profile gemini "query"
```

```yaml
profiles:
  gemini:
    provider: google
    model: gemini-3.8-flash
    google:
      platform: vertex
      project: my-gcp-project
      location: global
```

Built-in pricing covers `gemini-4-neon` (the default), `gemini-3.8-flash`, `gemini-helium`, `gemini-4-hydrogen` and `gemini-4-carbon`. Reasoning effort maps to Gemini thinking levels `minimal`, `low`, `medium`, `high` and `xhigh`. Of these, only Helium has `minimal`, which uses `low` on the others; Carbon and 3.8 Flash stop at `high`, so `xhigh` uses `high` there. The effort picker hides levels the profile's model lacks. `none` and `max` are rejected. Other Gemini 3 and later models work; Gemini 2.5 and earlier reject thinking levels and are not supported. Third-party endpoints that serve either wire format use `google.base_url`, `google.api_key_env_var`, an optional `google.api_version`, and `google.pricing` for cost reporting; they must return thought signatures unchanged.

## Example config

```yaml
aliases:
  gpt-6: gpt-6-astra
  haiku-45: claude-haiku-4-5-20251001
  opus-48: claude-opus-4-8
  opus-5: claude-opus-5
  sonnet-46: claude-sonnet-4-6

profile: anthropic

# Shared settings remain top-level and are retained for every profile.
extensions:
  enabled: true
tracing:
  enabled: false

profiles:
  anthropic:
    provider: anthropic
    model: sonnet-46
    weak_model: haiku-45
    max_tokens: 16000
    reasoning_effort: medium
    allowed_reasoning_efforts: [low, medium, high]
    # Optional: force adaptive-thinking plumbing for custom Anthropic model IDs.
    # anthropic:
    #   adaptive_thinking: true

  openai:
    provider: openai
    model: gpt-6-astra
    weak_model: gpt-5
    reasoning_effort: medium
    allowed_reasoning_efforts: [low, medium, high]
    tool_mode: patch
    enable_fs_search_tools: false

  codex:
    provider: openai
    model: gpt-6-astra
    weak_model: gpt-5.6-luna
    reasoning_effort: xhigh
    allowed_reasoning_efforts: [low, medium, high, xhigh, max]
    tool_mode: patch
    enable_fs_search_tools: false
    openai:
      platform: codex
      api_mode: responses

  neon:
    provider: google
    model: gemini-4-neon
    weak_model: gemini-helium
    reasoning_effort: high
    allowed_reasoning_efforts: [low, medium, high, xhigh]
    google:
      platform: vertex
      project: my-gcp-project
      location: global

```

Named profiles are the only model configuration mechanism. The daemon accepts an optional `profile: <name>` to select its default and requires an explicit `provider` and `model` in every profile. Omitting `--profile` selects that configured name; an explicit name selects that profile. With neither, Kodelet selects the first visible, valid profile alphabetically after workspace discovery. Invalid selections fail without fallback; no available profile is a request error, not a startup error. There is no unnamed model fallback or reserved `default` model profile; `default` works only if a profile with that name is defined.

Model-valued environment variables such as `KODELET_MODEL`, `KODELET_PROVIDER`, `KODELET_WEAK_MODEL`, `KODELET_MAX_TOKENS`, `KODELET_REASONING_EFFORT`, and `KODELET_OPENAI_API_MODE` are removed and rejected at daemon startup. Define their values inside profiles. `KODELET_PROFILE` remains supported, along with provider credential variables and supported explicit CLI model overrides.

Model fields, including weak-model settings, token limits, reasoning settings, and model-specific provider options, belong inside profiles, not at the top level. Optional model fields use built-in field defaults. Shared non-model settings such as extensions, skills, tracing, tools, aliases, and connection/authentication settings remain top-level. Supported profile overrides deep-merge nested maps, replace scalar and list values, and preserve omitted shared fields. This does not change daemon/runner ownership or make process-startup settings dynamically switchable.

Pickers display plain profile names and indicate the current selection without a default label. Changing `profile:` does not change an explicitly selected profile's model settings. Restart the daemon after changing its configuration; existing conversations retain their saved model configuration. `kodelet setup` generates named `openai` and `anthropic` profiles and selects `openai`.

`allowed_reasoning_efforts` defines the ordered reasoning-effort choices available in the TUI and Web UI, both for new conversations and when switching effort between turns of an existing one. When omitted or empty, all efforts supported by the configured provider, model and platform are available. An existing conversation can always keep its current effort, even if the list no longer includes it.

Profile definitions support `hidden: true` to omit them from normal pickers and automatic selection without preventing explicit selection or use as the configured default.

**Extension-based profiles:** Extensions can [register self-contained profiles](sdk.md#registered-model-profiles) using ordinary configuration keys and built-in defaults, without editing daemon configuration. These follow the same selection rules and can be named by `profile:` without a matching YAML definition. Extension-only setups can omit both `profile:` and `profiles:` and use the automatic selection from the selected runner/workspace. Credentials remain on the daemon.

## Skills config

```yaml
skills:
  enabled: true
  allowed:
    - pdf
    - xlsx
```

Disable for one run:

```bash
kodelet run --no-skills "query"
kodelet acp --no-skills
```

## Extension config

See `references/extensions.md` for the full extension model. Minimal config:

```yaml
extensions:
  enabled: true
  global_dir: ~/.kodelet/extensions
  local_dir: ./.kodelet/extensions
  max_output_size: 102400
```

Disable for one run:

```bash
kodelet run --no-extensions "query"
kodelet acp --no-extensions
```

## Command and tool restrictions

Set the maximum timeout the bash tool can request. Default is `120s`:

```yaml
bash:
  timeout: 5m
```

Or:

```bash
export KODELET_BASH_TIMEOUT=5m
```

Restrict model tools for a run:

```bash
kodelet run --allowed-tools "file_read,grep_tool,bash" "analyze code"
```

Choose when the agent gets `clock_now` and `clock_sleep`. `auto` enables both for OpenAI and disables them for Anthropic and Google; `on` and `off` apply to every provider. Set it with the other runner settings or `KODELET_CLOCK_TOOLS`. An allowlist can omit the clock tools but cannot add them when `clock_tools` disables them:

```yaml
clock_tools: auto # auto (default), on, or off
```

## Code mode

Code mode lets the model call tools from JavaScript scripts through the `code_execute` tool. Set it in the runner's configuration, the workspace's `kodelet-config.yaml`, or an environment profile:

```yaml
code_mode: on # off (default), on, or only
```

- `on` adds `code_execute` alongside ordinary tools; `only` advertises `code_execute` and permitted model-only tools such as `skill` and `clock_sleep`.
- When `clock_tools` enables them, scripts can call `clock_now`, but only the model can call `clock_sleep`. Steering interrupts the wait.
- Scripts can call only tools the agent is already allowed to use, and hooks still apply. A run whose tool allowlist leaves out `code_execute` runs with code mode off and uses its allowed tools directly.
- `only` disables provider-native web search. If an extension's `agent.init` tool list removes `code_execute` for a turn, `only` still hides script-callable tools and warns if no tools remain visible.
- Override the mode for one run with `kodelet run --code-mode off|on|only` (also `kodelet acp`), the SDK `codeMode` session option, or `code_mode` in an extension-registered profile.
- Upgrade the daemon and runners together: with mismatched versions, code mode is off and the agent calls its tools directly. Limits and behavior are described in the manual's "Tool calls as code" section.
