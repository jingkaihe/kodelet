# What the evals have shown

Newest first. "Solved" means that every check passed.

## 1 January 2027: one UI companion

The original companion (`a94904a3`, `ui-base-a94904a3`) and the combined `kodelet-command-ui` (`0531344b`, `ui-new-0531344b`) both solved **14/14 trials, 265/265 checks**. Both used `web-plugin check` in every trial, including all three workspace cases. Regrading the 14 saved candidate submissions on the final panel-styling build (`0df1d473`) also passed all 265 checks. This is evidence of compatibility, not higher task success. See the separate [project panel comparison](../panels/RESULTS.md).

We ran all tasks once per build with `gpt-6.3-astra` via Codex OAuth, medium effort, three in parallel, each with its own pinned binary, matching companion and embedded skill (`--skill ''`). Both took 146 tool calls. Output tokens were 34,215 before and 35,551 after, with estimated usage costs of $3.78 and $3.82 respectively. Neither run showed access to this checkout. The candidate ran alongside other checks, so elapsed times aren't comparable.

## 1 January 2027: multiplexed service runner calls

Astra 6.3 at medium effort, one trial per workspace task with three in parallel, using each binary's embedded skill. Before (`2097fb8c`) all three passed (67/67 checks). After (`d320359e`) Shelf and Release passed; Stamp missed only the text-size check (66/67 total). Cross-grading reproduced the new submission's 15.2px text on the old binary, and the original Stamp passed on the new binary. No trial read this checkout.

Release used sequential custom stdio, so its pass checks compatibility, not parallelism. In separate Chrome probes a single service request read a workspace marker 40 times with four concurrent workers and no direct browser RPC. The Node SDK returned results in input order with read 1 held until read 40 started. The HTTP service used ten batches of four, with authentication checked on all eleven POSTs.

## 1 January 2027: runner RPC through a plugin service

Astra 6.3 at medium effort, one trial per task, using only the skill installed by each binary (`--skill ''`). The updated skill (`2097fb8c`) passed Release (service, 24/24) and Stamp (direct, 24/24). Both agents read the web plugin reference, used `source` and `check`, and stayed out of this checkout. Release called the workspace service once per refresh; the Node service issued two sequential `files.read` requests over stdio. The previous skill (`c0cbd548`) also passed Release (24/24) with the same exported guide, so this shows coverage, not a measured improvement.

The positive control caught a flaw in the grader: appending `.off` to the staged executable still left it discoverable. Moving it outside the plugin tree fixed the check; we regraded the saved baseline with that fix. The grader rejected both a browser that read the files directly alongside a decoy service request and a service that read the daemon's disk.

## 1 January 2027: workspace panels and runner companions

Astra 6.3, medium effort, one trial per task with three in parallel. Each build had its own matching skill and `kodelet-command-web-plugin`. The runs were sequential, so don't infer a speed difference.

| Build | Existing tasks | Shelf | Stamp | Checks passed | Median calls |
| --- | --- | --- | --- | --- | --- |
| `fc712fd6` before the API change | 11/11 | — | — | 198/198 | 8 |
| `488d05bb` with the exported Files pair | 11/11 | 19/19 checks | 24/24 checks | 241/241 | 8 |

Both new trials used `web-plugin source` and `check`. Shelf used a retained workspace panel without a backend. Stamp adapted the standalone Python example, registered only `stamp.read`, and exercised its companion with a fixture. The grader then changed the file, replaced it with a symlink and opened a saved chat in a different directory. Neither trial read this checkout. Both saved submissions also passed against `a4866fa1` after the reconnect fix.

The first positive controls caught a grader issue: Chrome's raw Enter key event didn't click an already focused button. Sending the carriage return as well fixed the test. Negative controls rejected an empty plugin, a stale reader and a linked companion executable.

## 30 December 2026: one short guide

The skill's guide repeated much of the [plugin guide](../../docs/web-plugins/README.md) and of the comments in `api.ts`. These are four versions of it, with Astra 6.3 at medium effort, twelve tasks and two trials each. Opus 5.6 tried the last one once.

| Skill's guide | Characters | Solved | Median time | Mean cost | Looks compared with the first |
| --- | --- | --- | --- | --- | --- |
| Everything | 18,890 | 23 of 23 | 1.5 min | $0.28 | |
| Only what the code can't say | 7,488 | 22 of 22 | 2.1 min | $0.27 | Not judged |
| Four steps that point to the plugin guide | 852 | 24 of 24 | 2.1 min | $0.29 | 6 wins, 12 losses, 4 ties |
| The same, with the second one's advice moved to the plugin guide | 1,084 | 24 of 24, Opus 12 of 12 | 1.7 min, Opus 3.1 min | $0.31, Opus $0.68 | 7 wins, 7 losses, 7 ties |

- **Kodelet now has the last one.** Agents that were only pointed to the plugin guide all read it, so one guide is enough.
- **These tasks no longer tell guides apart by what works.** Only looks differed, and by little. That would take harder tasks or a weaker model. One task that no plugin had failed, `reading-time`, is gone.
- **Asking for "a darker look", without the words "plugin" or "theme", worked in all 8 trials.** Each of them opened the skill.
- **Five trials aren't counted, because Astra got stuck in a tool call** and was stopped after 8 to 20 minutes. It seems to write one that never ends: a sixth trial had received 28,000 pieces of one when the service closed the connection, and then recovered. The two with the last guide were run again and solved.
- **Graders were wrong three more times:** they clicked a button before it was enabled, called a full-width button in a small dialog stretched, and missed a button with a longer accessible name.

## 30 December 2026: runners install the skill

Astra 6.3 at medium effort, with no skill set up beforehand. Two trials each of `failed-calls`, `prompts` and `scratchpad`.

| | No skill | The runner's own |
| --- | --- | --- |
| Solved | 5 of 6 | 6 of 6 |
| Median tool calls | 11 | 9 |
| Median time | 2.4 min | 1.8 min |

- **Agents find `source` and `check` without the skill, from `kodelet web-plugin --help`.** All of them ran that first. The skill saves some steps, but six trials can't show that it makes plugins better.
- **These requests make it easy**, because they say "Kodelet web plugin".

## 30 December 2026: `source`, `check`, shared slots and a rewritten guide

Compared with commit `cba27eef`. The old setup could read Kodelet's source from a local copy of its repository.

| | Old | New |
| --- | --- | --- |
| Astra 6.3, medium effort, ten tasks | 11 of 19 | 19 of 19 |
| Astra 6.3, `xhigh`, the seven easier tasks | 13 of 13, 20 calls, 5.1 min, $1.06 | 7 of 7, 17 calls, 4.7 min, $0.96 |
| Opus 5.6, `xhigh`, the seven easier tasks | 8 of 8, 23 calls, 7.7 min, $1.76 | 7 of 7, 16 calls, 6.1 min, $1.42 |
| Both at `xhigh`, the three harder tasks | Not run | 6 of 6 |
| Still works next to a plugin that uses the same slots | Never | Always |
| Looks better, judged blind | 6 wins | 22 wins, 3 ties |

This table leaves the check for a neighboring plugin out of "solved", because the old version could never pass it. Calls, minutes and costs are means of each task's mean. At `xhigh`, each new result is one trial for each task, so treat those differences as a hint.

- **Frontier models at `xhigh` didn't need a better guide to succeed.** They read the source and drove Chrome themselves. The new commands save them that work.
- **At lower effort, agents didn't look at what they made.** Only 3 of 19 opened the page, and typical failures were 16px text, stretched buttons and fixed colors. With `check`, all of them did.
- **Source beats description.** Most trials with the old setup fetched the source from GitHub, and every trial with the new one read what `source` printed. `kodelet web-plugin source` gives them the right version of it.
- **Line numbers matter.** Nine of 20 trials with the first version of `check` hit a syntax error, and it didn't say where.
- **Telling agents to look isn't enough.** Some still skipped the screenshots until `check` itself said what only they show.
- **Graders were wrong three times:** a race with a list that was refreshing, a heading with an icon, and screenshots in the wrong theme. Each looked like a plugin's fault.
- One trial on each side stalled because the model stopped responding. They aren't counted. The new one, `quote`, was run again twice and solved.
- **On macOS, Chrome with another `HOME` asks for a keychain in a dialog.** Kodelet's own Chrome no longer does, and trials have an empty keychain for any that an agent starts.
