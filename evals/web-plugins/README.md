# Web plugin evals

These measure whether an agent can build a web plugin with only the [Kodelet skill](../../skills/kodelet/SKILL.md) and an installed `kodelet`. Use them before and after changing the [plugin guide](../../skills/kodelet/references/web-plugins.md), `kodelet web-plugin check` or the plugin API.

Each trial gives an agent a request like a user's, in an empty folder on an isolated server. The grader then installs what it made on another server and uses it in Chrome: it clicks, types, reloads and switches chats, themes and screen sizes. It judges what is on the page, not how the plugin works. A scripted model answers the plugin's chats.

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
- Agents get `skills/kodelet`, whichever `--binary` you pass. Use `--skill ''` to leave only what the binary's runner installs.
- For the old side, pass another commit's `--binary` and `--skill`, and run both at the same time so that the load is the same. `--mirror` names a clone that stands in for GitHub if that commit isn't pushed.
- `--effort medium` is quick and leaves more room to improve. Check the result again at `xhigh`, which is closer to daily use.
- Two trials are noisy. Read the transcripts and screenshots in `~/.cache/kodelet/web-plugin-evals/<label>/` before you trust a difference.
- On macOS, **choose Cancel** if a dialog says that a keychain can't be found. An agent started its own Chrome, which the runner is about to stop.
- Trials get a copy of the sign-in without its refresh token, so they can't replace yours.

## Change them

Tasks and their graders are in [tasks.mjs](tasks.mjs), and what every plugin is checked for is in [polish.mjs](lib/polish.mjs). A grader is wrong more often than it looks: step through a failure before blaming the plugin.

```bash
node evals/web-plugins/grade.mjs quote ./quote          # grade one plugin
node evals/web-plugins/regrade.mjs <results folder>     # grade saved work again, without new trials
```

Keep requests in a user's words, and don't copy a grader's details into the guide. Record what you learn in [RESULTS.md](RESULTS.md).
