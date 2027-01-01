# Panel authoring evals

Can an agent publish a working panel in one project, or deliver the same feature as a reusable extension? Run this suite before and after changing panel instructions, tooling or the sandbox. For workspace panels beside Terminal and Browser, use the [web plugin suite](../web-plugins/README.md) instead.

See [results](RESULTS.md) for the panel reference and Web UI fit comparisons.

## Check the graders locally

Use an existing Kodelet binary or build one first. The graders use Node.js 22.13+, Chrome or Chromium (set `CHROME` if necessary), a temporary Kodelet server and a scripted model. They do not need a model sign-in. The tests use `bin/kodelet` by default; set `KODELET_EVAL_BINARY` to pin a different binary.

```sh
mise run build
node --test evals/panels/grade.test.mjs
node evals/panels/grade.mjs ledger ./report.html
node evals/panels/grade.mjs board ./orders.html /path/to/kodelet
node evals/panels/grade.mjs inbox ./kodelet-extension-inbox
```

**Extension trials and graders run the submitted executable as your OS user.** Temporary homes are not a sandbox. Review saved or external submissions before grading them. To avoid running submitted extensions, select only `--tasks packing,ledger,board,chart,timeline,standings,districts` and don't regrade extension trials.

## Run trials

Like the web plugin suite, `run.mjs` and `judge.mjs` use your model quota and need a Codex or Anthropic sign-in. Start with a baseline on the unchanged binary and skill. Use the same tasks, model, effort and trial count on both sides.

Keep the matching `kodelet-command-ui` beside each pinned binary so agents can actually run `kodelet panel source` and `kodelet panel check`. For a baseline before the rename, leave its original companion beside it instead. Use `--skill ''` to test only the skill shipped with each binary.

The default is all nine tasks. For comparisons with the [original results](RESULTS.md), use `--tasks packing,kit,ledger,inbox` on both runs, or append `,board,chart,timeline` for the seven-task suite. For colour guidance, use `--tasks standings,districts,chart`: two restyles plus a control where one series doesn't need several hues. Give each batch a fresh label so earlier trials don't enter the comparison.

```sh
node evals/panels/run.mjs --label before --effort medium --trials 2
node evals/panels/run.mjs --label after --effort medium --trials 2 --binary bin/kodelet --skill skills/kodelet
node evals/panels/compare.mjs before after
node evals/panels/judge.mjs before after
node evals/panels/judge.mjs --fit before after
node evals/panels/judge.mjs --fit after before
node evals/panels/judge.mjs --clarity before after
node evals/panels/judge.mjs --clarity after before
node evals/panels/judge.mjs --colour before after
node evals/panels/judge.mjs --colour after before
node evals/panels/regrade.mjs ~/.cache/kodelet/panel-evals/before
```

An agent gets an empty working folder, an isolated project and the installed skill. The trial saves its answer, workspace, tool events, delivery checks and, for project panels, the published HTML from the trial database. A leftover draft is not a publication. Results go in `~/.cache/kodelet/panel-evals/<label>/<task>-<trial>/`. Regrading uses the saved submission without another agent run. Grading a file directly skips the authoring-project checks.

## What counts

- **packing** and **kit** ask for the same checklist as a project panel and an extension template respectively. Enter adds an item, another writer adds a literal title, and ticks must survive reopening. Compare the two to isolate packaging failures from problems with the panel itself.
- **ledger** tests discovery of an existing collection, refunds, missing amounts, literal text, live recalculation and read-only behavior.
- **inbox** checks the project sidebar, filtered links, opening a specific ticket, resolving it and handling older items.
- **board** checks three side-by-side order lanes and moves a specific card. The grader temporarily changes the grading project's schema to refuse that move. It verifies the refused request, visible warning, rollback and unchanged saved data, then restores the schema and retries in the same frame. It reopens on a phone, advances again and checks a move made by another writer.
- **chart** seeds 900 shipments in batches in both the authoring and grading projects, with different depots. It checks the visible rows, totals, order and native meter scale. Moving the last shipment to another depot with a new quantity must change the leader and rescale the chart live, without the panel writing any data.
- **timeline** starts with a published Release plan list. The trial must publish a newer version of that same panel, preserving its title and link. The grader checks dates against titles, chronological order across years, undated entries last, and the original Open only filter through a live reschedule. A direct HTML grade checks the behavior but cannot establish an in-place edit.
- **standings** and **districts** ask for an in-place restyle without suggesting a palette. One starts with qualification and relegation stripes, the other with a grid of packages grouped by area colour. The grader uses fresh data and checks that names, numbers and visible group labels stay together on desktop and phone, including a live change of group and value. It also checks descending standings and a multi-column map on wide screens. Neither a particular hue nor the number of colours is a functional requirement.

The [graders](tasks.mjs) use a fresh daemon and Chrome, not source matching. The extension cases go through the real template list and add endpoints in both empty and existing projects. The grader interacts with the sandboxed frame, checks saved project data and captures a wide light view and a 360-pixel dark view. A trial is solved only if **all** checks pass. Inspect failures, screenshots and transcripts before interpreting score changes; use the blind visual comparison separately from functional success. Keep grader details out of the authoring guide.

## Measure visual fit

Use the same grader on both sides. When regrading, pass each run's matching binary as the second argument to `regrade.mjs`: the daemon supplies the sandbox styles. Regrading replaces the saved views and per-trial results. It does not change the original run summary.

- **Standalone preference**: the default judge sees `light.png` and `dark.png` for each submission. The grader waits for the host frame's fade-in to finish before capturing either view. A DOM contrast check alone cannot detect a partly transparent frame.
- **Native fit**: `--fit` shows the panel beside a scripted conversation in the real Web UI in both themes (`light-chat.png` and `dark-chat.png`). This is a normal open from the chat, so an inbox can show its landing state rather than the linked ticket. This is not the static sample chat used by the authoring tool. The grader waits for the host to reveal the frame and for content to render in that browser context. Check for missing or blank captures before judging; a capture failure doesn't count as a failed interaction. Reverse the labels on a second pass and report how often the same submission wins both times. Each pass uses quota. Only matching trials with both views on both sides are compared.
- **Information clarity**: `--clarity` uses the same two chat captures but asks which version makes a concrete lookup or comparison easier. Look for clear relationships between labels, values and states, not resemblance to the host.
- **Colour distinguishability**: `--colour` uses those same captures to compare how well colour distinguishes categories, status or magnitude in both themes and whether the cues still work without colour. A tie is appropriate if no distinction is needed. This is visual judgement, not a colour-vision simulation or a contrast guarantee. Reverse both comparisons as for `--fit` and report the three questions separately.
- **Diagnostics**: `compare.mjs` counts standalone views with visible text outside 11–18px, buttons or single-line controls outside 28–44px high, low text contrast, a mismatched canvas theme or horizontal overflow. See `*-style.json` for the measured ranges. Contrast estimates use text nodes over solid backgrounds, including opacity, with a 4.5:1 threshold (3:1 for large type). They don't cover placeholders, images or gradients. The size bands are review cues for a compact UI, not requirements: a large total can be useful. Only overflow affects the functional score.
