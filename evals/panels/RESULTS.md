# Panel authoring results

## 1 January 2027: matching the Web UI

We reused the twelve guide-only submissions below, not the earlier no-guide baseline. We copied `guide-a287d916` to `fit-before-5566d9c2` and regraded with `ded28108`, the same runtime and guide. The fresh batch (`fit-after-8eb744c3`) used the embedded skill, Astra 6.3 via Codex OAuth, medium effort, three trials per task and three in parallel. Prompts stayed fixed. The [same grader](README.md#measure-visual-fit) rendered each set with its matching binary. The judge also used Astra, with images but no labels or tools.

**First pass (`8eb744c3`).** All twelve new submissions opted into the styles. Next to chat, the judge preferred them on 11/12 pairs, with the same winners in reverse order. But the original standalone comparison went 0/12: compact controls and quiet headings worked beside chat, less so on a page of their own.

**Layout only (`e23e4588`).** We regraded a copy of those same submissions with roomier type, spacing and controls on standalone pages only. The judge preferred this layout to the compact one on 11/12 pairs, but to the guide-only baseline on just 2/12. The old panels often had stronger headings and more informative summaries. This was a renderer comparison, not another authoring run.

**Content first (`af3457e8`).** The host already titles both views. We dropped a heading experiment (`b186fa39`, stopped early and excluded) and kept full-width content on phones. We regraded the original twelve `8eb744c3` submissions again as `fit-content-af3457e8` with the final renderer. This tests how the earlier submissions look, not whether agents follow the final wording more often.

**The new panels fit better beside chat, not in isolation.** The blind native-fit judge preferred them in 11/12 pairs, with identical decisions when we reversed the order. Compact controls, typography and separators were common reasons. The inbox landing states varied between submissions (a list or an instruction to select a ticket); even excluding those, all nine other pairs favored the new panels. The standalone judge preferred the baseline 11/12 times, often citing hierarchy, spacing and accent colors. These are different questions, not votes to combine. Four tasks and a single model family are too little to establish a general preference.

| Measure | Guide only | Content first |
| --- | ---: | ---: |
| Solved trials | 12/12 | 12/12 |
| Functional checks | 159/159 | 159/159 |
| Views with text outside 11–18px | 19/24 | 6/24 |
| Views with controls outside 28–44px | 4/18 | 0/18 |
| Views with low contrast text | 1/24 | 0/24 |
| Wrong canvas theme or horizontal overflow | 0/24 | 0/24 |

The six remaining type flags were all expense reports with large totals, not necessarily defects. The twelve authoring trials requested the sample chat in `panel_check`; eleven emitted screenshots for inspection. Checker use rose from 9/12 to 12/12, tool calls from 71 to 73 and estimated authoring cost from $1.94 to $2.03. No trial read this checkout.

## 1 January 2027: a dedicated skill reference

We changed only the [Kodelet skill](../../skills/kodelet/references/panels.md). Both runs used the `a287d916` binary and its matching web-plugin companion, with Astra 6.3 via Codex OAuth, medium effort, three trials per task and three in parallel. `baseline-a287d916` used the embedded skill (`--skill ''`). `guide-a287d916` used the skill later committed as `ded28108`. A fresh runner built at that commit installed the same three changed files byte for byte. This does not test new CLI commands.

Both solved **12/12 trials and 159/159 checks**. Every candidate trial read the reference. No transcript showed use of this checkout. These are means per trial; costs are model usage estimates, not subscription charges. The two batches ran sequentially, so don't infer a speedup from the times.

| Tasks (6 trials per row) | Skill | Tool calls | Output tokens | Estimated cost | Minutes | Used panel check |
| --- | --- | ---: | ---: | ---: | ---: | ---: |
| Project: packing, ledger | Baseline | 4.5 | 1,457 | $0.136 | 0.72 | 6/6 |
| Project: packing, ledger | Guide | 5.5 | 1,500 | $0.138 | 0.80 | 6/6 |
| Extension: kit, inbox | Baseline | 10.7 | 3,018 | $0.257 | 1.53 | 4/6 |
| Extension: kit, inbox | Guide | 6.3 | 2,503 | $0.186 | 1.20 | 3/6 |

The gain was in finding the extension contract. Five of six baseline extension trials consulted `web-plugin source`; none did with the guide. Extension calls fell from 64 to 38, while ordinary panels cost an extra call apiece. Across all 12 trials calls fell from 91 to 71 and estimated cost from $2.36 to $1.94. The guide didn't increase use of the checker: none of the three new inbox trials tried the page with it. A blind Astra comparison of wide light and narrow dark screenshots preferred the baseline seven times and the guide five times. This small sample shows no improvement in correctness or looks.

The first baseline pass reported one narrow overflow. A repeat probe caught Chrome returning a zero-width frame before layout. We waited for the requested viewport, verified a deliberately over-wide page still failed, and regraded all 24 saved submissions with the same corrected grader. We also recovered the complete baseline transcripts from the trial daemon before shutdown: the asynchronous index had missed the last calls in some trials. Counts here use the complete events and exclude mere tool-description lookups.
