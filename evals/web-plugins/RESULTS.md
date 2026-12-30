# What the evals have shown

Newest first. "Solved" means that every check passed.

## 30 December 2026: runners install the skill

Astra 6.3 at medium effort, with no skill set up beforehand. Two trials each of `failed-calls`, `prompts` and `scratchpad`.

| | No skill | The runner's own |
| --- | --- | --- |
| Solved | 5 of 6 | 6 of 6 |
| Median tool calls | 11 | 9 |
| Median time | 2.4 min | 1.8 min |
| Times an agent started Chrome by hand | 22 | 0 |

- **Agents find `source` and `check` without the skill, from `kodelet web-plugin --help`.** All of them ran that first. The skill saves some steps, but six trials can't show that it makes plugins better.
- **These requests make it easy**, because they say "Kodelet web plugin". Requests that don't, such as "make this page dark", are where the skill should matter more. They aren't tested yet.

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
- **On macOS, Chrome with another `HOME` asks for a keychain in a dialog.** Kodelet's own Chrome no longer does. Trial agents that start Chrome by hand still can, so the runner stops those within about a second.
