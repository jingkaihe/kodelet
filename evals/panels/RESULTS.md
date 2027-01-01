# Panel authoring results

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
