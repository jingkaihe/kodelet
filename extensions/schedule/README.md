# Schedule extension

`kodelet-extension-schedule` runs agent instructions on recurring schedules. Each run starts a new agent conversation, so you can open, resume, or fork it like any other conversation.

One executable has two modes that share a SQLite store:

- With no arguments, Kodelet starts it as an extension that gives the agent tools to manage the schedules of the current workspace. In the Kodelet server it also starts due runs.
- `kodelet-extension-schedule daemon` starts due runs without the server's help, as a [separate service](#run-the-daemon).

Either one starts runs through `kodelet acp`. The tools call it the task scheduler.

## Where it runs

It runs in the Kodelet server, which needs no setup: schedules fire while the server is running. The server starts it unless you remove `schedule` from [`serve.extensions`](../../docs/MANUAL.md#extensions-in-the-server).

It runs on runners instead, and needs the separate service, if:

- `auto_approve` is `false`, because the server's extensions cannot ask you anything;
- `profiles` [defines a profile](#model-profiles), because they cannot register one either;
- you choose it:

```yaml
extensions:
  config:
    schedule:
      host: runner   # Default: daemon, except as above.
```

### Upgrading from 0.9.7 or earlier

- **If you installed the service,** nothing is lost and no schedule runs twice. Both use the same database, if they share a `KODELET_BASE_PATH`. The service keeps starting runs, and the server takes over once you run `kodelet-extension-schedule daemon uninstall`.
- **If you have schedules on a separate runner,** they are in that machine's database. Set `host: runner` there to keep managing them; that runner then uses its own copy. Otherwise its service still starts them, but agents see the server's schedules.

## Install

The standalone installer (`install.sh --binary`) and Kodelet's Linux RPM and deb packages install `kodelet-extension-schedule` alongside `kodelet`. For other installation methods, download `kodelet-extension-schedule-<os>-<arch>` from the matching [Kodelet release](https://github.com/jingkaihe/kodelet/releases) (`linux` or `darwin`; `amd64` or `arm64`), verify its SHA-256 against the release's `checksums.txt`, and install it as `kodelet-extension-schedule` on your `PATH`. The same executable serves as the extension and the `kodelet-extension-schedule daemon` command.

To build and install from a checkout:

```bash
mise run schedule-install
```

This builds `bin/kodelet-extension-schedule` and installs it in `~/.local/bin`; set `SCHEDULE_INSTALL_DIR` to install elsewhere. It replaces the file by renaming, so a running daemon is unaffected until you restart it with `kodelet-extension-schedule daemon restart`.

Kodelet discovers extensions on the runner's `PATH` unless `extensions.discover_path` is `false`, so the directory must be on `PATH` where the Kodelet server starts; restart the local server with `kodelet server restart` if it started before `~/.local/bin` was on its `PATH`. A copy in an [extension root](../../skills/kodelet/references/extensions.md#discovery) such as `~/.kodelet/extensions` takes precedence over `PATH`. To turn the extension off, add its absolute path, such as `/usr/bin/kodelet-extension-schedule`, to `extensions.deny`. Kodelet discovers the extension in new sessions; use `/reload` in a running conversation.

## Tools

| Tool | Purpose |
| --- | --- |
| `schedule_list` | List this workspace's schedules with their next and latest runs |
| `schedule_create` | Create a schedule |
| `schedule_update` | Change a schedule by ID; omitted fields keep their values |
| `schedule_delete` | Delete a schedule and its run history |
| `schedule_history` | List recent runs, newest first; filter by `scheduleId` or `status`, and set `limit` (1 to 50, default 10) |
| `schedule_run_details` | Show a run's instruction, timing, stats, and final output |

A schedule has a `name` (unique in its workspace), a `schedule`, an `instruction` for each run, a `cwd`, and an `enabled` flag. The agent cannot choose where or how a schedule runs:

- The workspace is the runner hosting the conversation that creates the schedule. Tools only see and change schedules of that runner.
- `cwd` defaults to the conversation's directory and must stay inside it, including after following symlinks.
- The model profile is the conversation's profile, including profiles provided by extensions. Updates never change it; to use another profile, recreate the schedule from a conversation using that profile. Kodelet resolves the profile again on the schedule's runner and directory at the start of every run.

Each run records the instruction, directory, and profile it used, when it was due, started, and finished, its outcome, its conversation, the agent's final message (up to 32 KiB), and stats: tool calls by tool, failed tool calls, and context compactions. Editing a schedule does not change the record of earlier runs.

Results show users Markdown, such as a table of runs or a run's final output, while the agent reads plain text. In [code mode](../../docs/codemode-design.md), each tool declares a one-line summary and an output schema, so scripts can read typed results from `reply.data`:

| Tool | `reply.data` |
| --- | --- |
| `schedule_list` | `{schedules, daemon}`; check `daemon.state` to see whether schedules will fire |
| `schedule_create`, `schedule_update` | `{schedule, upcomingRuns, daemon}` |
| `schedule_delete` | `{id, name}` |
| `schedule_history` | `{runs}`, each with its outcome, `durationSeconds`, and `stats` |
| `schedule_run_details` | `{run}`, adding `instruction`, `cwd`, `profile`, and `output` |

By default, the tools create, update, and delete schedules without asking, including in `kodelet run` and in scheduled runs. An agent with a shell could already schedule work with cron or systemd; these tools keep that work visible in `schedule_list`, recorded in its run history, and bounded by the daemon's run timeout and concurrency limit.

To require approval, set `auto_approve: false` in the schedule config file (see [settings](#run-the-daemon)) and `/reload`, or set `KODELET_SCHEDULE_AUTO_APPROVE=false` in the environment where the Kodelet server starts and restart the server. Changes then need the user's approval in an interactive client; without one, for example in `kodelet run` or a scheduled run, the tools refuse. The extension reads this only from its own settings, not from Kodelet's `extensions.config`, so a repository's `kodelet-config.yaml` cannot turn approval off.

### Model profiles

A schedule's runs use the model profile of the conversation that created it. To let agents choose a profile instead, list profiles under the extension's entry in Kodelet's `extensions.config`:

```yaml
# ~/.kodelet/config.yaml
extensions:
  config:
    schedule:
      profiles:
        smart: Everyday checks and summaries
        deep:
          description: Suitable for deep engineering work
          provider: anthropic
          model: claude-opus-4-8
          reasoning_effort: high
```

A name with only a description, like `smart`, refers to a profile Kodelet already has, such as one under `profiles` in its config. An entry with `provider` and `model` defines a new profile, which accepts the same settings as Kodelet's profiles. The extension registers it as `schedule-<name>`, such as `schedule-deep`, so it never clashes with Kodelet's own profiles; agents can use either name. Defined profiles are hidden from the model pickers unless they set `hidden: false`. They cannot set `base_url` or `api_key_env_var`, because a repository's `kodelet-config.yaml` can also set `extensions.config`; define profiles with custom endpoints or credentials in Kodelet's own `profiles` instead.

`schedule_create` and `schedule_update` then take an optional `profile`, and their descriptions list each profile with its description. Without one, a new schedule uses the conversation's profile and an update keeps the schedule's. Run `/reload` after changing the list. A run whose profile no longer exists fails with the server's error.

### Schedule syntax

Schedules use five-field cron expressions (`minute hour day-of-month month day-of-week`) or descriptors such as `@hourly`, `@daily`, `@weekly`, and `@every 6h`. Prefix `CRON_TZ=<IANA zone>` to pick a timezone, for example `CRON_TZ=Europe/London 0 9 * * 1-5`; otherwise the host's local time applies. Schedules may fire at most once a minute.

## Run the daemon

You need this only when the extension [runs on a runner](#where-it-runs). Install the daemon as a service that starts at login and restarts if it fails:

```bash
kodelet-extension-schedule daemon install
```

On macOS this writes a launchd agent, `~/Library/LaunchAgents/dev.kodelet.schedule.plist`; on Linux, a systemd user service, `~/.config/systemd/user/kodelet-schedule.service`. Running `install` again updates the service and restarts it, for example after you upgrade the executable. On Linux, user services run only while you are logged in unless lingering is on; `install` prints the `loginctl enable-linger` command when it is off.

| Command | Purpose |
| --- | --- |
| `daemon install` | Write the service, enable it, and start the daemon |
| `daemon status` | Show the service, the daemon's heartbeat, and where runs get their environment |
| `daemon start`, `daemon stop`, `daemon restart` | Control the service; `stop` lasts until the next login or `start` |
| `daemon logs` | Show recent logs: `logs/schedule-daemon.log` under `$KODELET_BASE_PATH` on macOS, the user journal on Linux |
| `daemon env` | Show the environment runs get, hiding values other than `PATH` |
| `daemon uninstall` | Stop the service and remove it |
| `daemon run` | Run the daemon in the foreground, for another supervisor |

The service runs `daemon run` with only the settings that choose the database and config files: `KODELET_BASE_PATH`, `KODELET_CONFIG_FILE`, `KODELET_CONFIG_FILE_MODE`, `KODELET_SCHEDULE_CONFIG`, and `KODELET_SCHEDULE_DB` from the environment where you run `install`, or its `--config` and `--db` flags. It never holds `PATH` or credentials; see [environment](#environment). Each non-default `KODELET_BASE_PATH` gets its own service. `daemon` without a command still runs the daemon in the foreground, for service definitions written for earlier versions, but is deprecated.

Stopping or restarting the service stops only the daemon. A local Kodelet server that the daemon started, and the conversations running there, keep going.

The daemon checks for due schedules, starts each run with `kodelet acp --runner <workspace>` in the schedule's directory and profile, and records its conversation and outcome. It reaches the server the same way the `kodelet` CLI does, so a local server starts automatically, and remote servers need `server` configuration and `kodelet auth login`.

| Flag | Setting | Default | Purpose |
| --- | --- | --- | --- |
| `--db` | `db` | see [storage](#storage) | Schedule database |
| `--server` | `server` | CLI configuration | Kodelet server URL |
| `--kodelet` | `kodelet` | `kodelet` | `kodelet` executable used for runs; a name is looked up on the login shell's `PATH` |
| `--poll-interval` | `poll_interval` | `30s` | How often to check for due schedules |
| `--concurrency` | `concurrency` | `10` | Maximum number of runs at once |
| `--run-timeout` | `run_timeout` | `1h` | Stop runs that take longer; `0` disables |
| `--misfire-grace` | `misfire_grace` | `1h` | Skip runs missed by more than this |

Each setting can also come from a `KODELET_SCHEDULE_<SETTING>` environment variable, such as `KODELET_SCHEDULE_POLL_INTERVAL=1m`, or from a YAML config file. Flags take precedence over environment variables, which take precedence over the config file. The config file is `schedule/config.yaml` under `$KODELET_BASE_PATH` (default `~/.kodelet`) when it exists, or the file named by `--config` or `KODELET_SCHEDULE_CONFIG`. Write durations as strings such as `90s` or `2h`:

```yaml
poll_interval: 1m
concurrency: 1
run_timeout: 30m
```

The extension reads the same `db` setting, so a database configured in the config file applies to both.

Each occurrence runs at most once:

- A run missed while the daemon was stopped or the host slept still starts if it is within `--misfire-grace`. Older runs are recorded as skipped, and the schedule continues from the current time without catching up.
- If a schedule's previous run is still going, the new occurrence is skipped.
- At the concurrency limit, due runs wait for a free slot.
- A run belongs to its conversation on the server, so it keeps going if the daemon stops or its `kodelet acp` process exits; on `SIGINT` or `SIGTERM`, the daemon exits without stopping runs. On every poll, the daemon checks the conversations of unfinished runs, including runs a previous daemon started, and records each outcome once the conversation finishes. It stops conversations that exceed `--run-timeout` and records them as timed out only after the server confirms they stopped. Until a run's conversation finishes, the run counts toward the concurrency limit and its schedule's next occurrence is skipped.

Only one daemon can use a database at a time. The daemon records a heartbeat, and `schedule_list` warns when it is not running or runs cannot get your environment.

### Environment

Service managers start the daemon with a minimal environment, without the `PATH` and credentials that your shell sets up. When a run's `kodelet acp` finds no local Kodelet server, it starts one, and the server, its runner, and every agent tool inherit the environment of `kodelet acp`. That server keeps running and serves your interactive sessions too.

So the daemon gives `kodelet acp` your login shell's environment. When it starts, it runs your shell as a fresh login would, `$SHELL -l -i -c` from your home directory with a minimal environment, `TERM=dumb`, and no terminal, and has it print its environment between random markers, so output from your rc files does not matter. It drops variables that describe the shell session, such as `PWD` and `SHLVL`, and looks up `kodelet` on the resulting `PATH`. The environment stays in the daemon's memory; it is never logged or stored. Supported shells are bash, zsh, fish, sh, dash, ksh, and mksh.

While the daemon reads your rc files, `KODELET_SCHEDULE_RESOLVING_ENV=1` is set, so they can skip slow or interactive setup:

```zsh
[[ -z $KODELET_SCHEDULE_RESOLVING_ENV ]] && source ~/.interactive-setup.zsh
```

If the shell fails or takes longer than 10 seconds, the daemon keeps running with its own environment, `daemon status` and `schedule_list` warn, and it tries again after a minute, backing off to 30 minutes. Once read, the environment is kept: after you change your rc files, run `kodelet-extension-schedule daemon restart`, and `kodelet server restart` if the daemon started the local server.

| Setting | Default | Purpose |
| --- | --- | --- |
| `login_shell_env` | `true` | Read the login shell's environment |
| `login_shell_env_vars` | all | Keep only these login shell variables, such as `[PATH]` |
| `env` | none | `NAME=value` entries set on top, such as `["PATH=/opt/bin:/usr/bin:/bin"]`; set it in the config file |

Check what runs get with `kodelet-extension-schedule daemon env`, which reads your login shell the same way and lists the variable names without their values.

## Storage

Schedules, the latest 20 runs of each schedule, and the daemon heartbeat live in the `db` setting, or `schedule/schedule.db` under `$KODELET_BASE_PATH` (default `~/.kodelet`). A relative `db` path is resolved under that `schedule` directory, and a leading `~` expands to your home directory. The extension and daemon must resolve the same path; set it in the config file or `KODELET_SCHEDULE_DB` rather than with `--db`, which only the command you run sees.

The extension and daemon apply pending schema migrations when they open the database, recording them in its `schema_migrations` table. An older executable refuses a database migrated by a newer one, so upgrade the extension and daemon together. To change the schema, append a migration to `scheduleMigrations` in `migrations.go`; never edit a released one.

The extension runs on the runner's host, so schedules are stored on that host and the daemon must run there too. For a remote runner, run the daemon on the runner's host with CLI access to the server.

List the schedules of every workspace on this host:

```bash
kodelet-extension-schedule list
kodelet-extension-schedule list --json
```
