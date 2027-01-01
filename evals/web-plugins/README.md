# Web plugin evals

These measure whether an agent can build a web plugin with only the [Kodelet skill](../../skills/kodelet/SKILL.md) and an installed `kodelet`. Use them before and after changing the [plugin guide](../../docs/web-plugins/README.md), `kodelet web-plugin check` or the plugin API.

Each trial gives an agent a request like a user's, in an empty folder on an isolated server. The grader then installs what it made on another server and uses it in Chrome: it clicks, types, reloads and switches chats, themes and screen sizes. It checks the page and its requests, not the submitted source. A scripted model answers the plugin's chats.

## Run them

You need Node.js 22.13+, Chrome and a Codex or Anthropic sign-in. **Trials use your model quota**: at `xhigh` effort, one takes 2 to 15 minutes. Build first, since agents get `bin/kodelet` and `skills/kodelet`.

```bash
mise run build
node evals/web-plugins/run.mjs --label new --trials 2
node evals/web-plugins/run.mjs --label new-opus --model claude-opus-5-6 --trials 2
node evals/web-plugins/compare.mjs old new     # solved, time, tool calls and what failed
node evals/web-plugins/judge.mjs old new       # which looks better, without knowing which is which
```

- **A task is solved only if every check passes.** Some checks also pass for a plugin that does nothing.
- Agents get `skills/kodelet`, whichever `--binary` you pass. Use `--skill ''` to leave only what the binary's runner installs. Keep the matching `kodelet-command-ui` next to the binary. Both authoring suites copy it, falling back to `kodelet-command-web-plugin` for old builds.
- For the old side, pass another commit's `--binary` and `--skill`, and run both at the same time so that the load is the same.
- `--effort medium` is quick and leaves more room to improve. Check the result again at `xhigh`, which is closer to daily use.
- Two trials are noisy. Read the transcripts and screenshots in `~/.cache/kodelet/web-plugin-evals/<label>/` before you trust a difference.
- Trials get a copy of the sign-in without its refresh token, so they can't replace yours.
- The `stamp` grader runs a submitted runner executable and `release` runs a submitted Node service as your OS user. Temporary homes and scripted models are not a sandbox. Review the code before grading saved or externally supplied work. The grader supplies its own daemon, runner and credentials.

## Change them

Tasks and their graders are in [tasks.mjs](tasks.mjs) and [workspace.mjs](lib/workspace.mjs), and what every plugin is checked for is in [polish.mjs](lib/polish.mjs). A grader is wrong more often than it looks: step through a failure before blaming the plugin.

```bash
node evals/web-plugins/grade.mjs quote ./quote          # grade one plugin
node evals/web-plugins/grade.mjs stamp ./stamp          # root of the pair, not its web subfolder
node evals/web-plugins/grade.mjs release ./release      # the grader supplies Files
node evals/web-plugins/run.mjs --tasks shelf,stamp,release --label workspace
node evals/web-plugins/regrade.mjs <results folder>     # grade saved work again, without new trials
```

`shelf` is UI-only: it checks keyboard activation, a retained filter, literal selection insertion and the phone overlay. `stamp` also needs a real companion. The grader takes only `extensions/stamp/kodelet-extension-stamp` from the submitted pair, stages it globally as `example@stamp/stamp` on a throwaway runner and installs `web-plugins/stamp` on the daemon. It changes unpredictable file content after installation, tests a missing file and a symlink, then opens a saved chat rooted in another directory. Neither browsing nor inserting should start a turn. Both tasks save open-panel screenshots on desktop and phone.

`release` tests service-mediated runner RPC with the existing [Files companion](../../docs/web-plugins/files/). It changes two files in a draft and a saved chat, checks for one service request per refresh and rejects direct browser calls to the runner. The embedded runner shares the daemon's filesystem, so the grader also removes only the staged companion while both files are still readable. This distinguishes a real runner dependency from a service that reads local files.

Keep requests in a user's words, and don't copy a grader's details into the guide. Record what you learn in [RESULTS.md](RESULTS.md).
