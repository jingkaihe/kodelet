# Panel authoring results

## 1 January 2027: interface colours and data colours

We asked for a restyle of two existing panels without mentioning colour. The league table started with stripes for qualification and relegation, and the package map used a different tile colour for each area. As a control, we asked for a single-series shipment chart from scratch. A useful result should preserve category distinctions without introducing unrelated colours.

We ran `--tasks standings,districts,chart --trials 2 --concurrency 2 --effort medium --skill ''` with `gpt-6.3-astra` (Codex OAuth) and `claude-opus-5-6` (Anthropic OAuth). Each build supplied its own binary, companion, guide and installed skill. The labels are `colour-base-{astra,opus}-8a3ea1c3`, `colour-after-{astra,opus}-46b0e09d`, `colour-final-{astra,opus}-c7a08546` and `colour-compact-{astra,opus}-a4e059f9`. All submissions were freshly authored with the same prompts. The paired chat screenshots show the same data. The two restyle tasks check the group names in text, including after a live change. They don't prescribe a hue or require the original CSS.

**First pass.** Distinguishing interface colours from content colours restored useful category cues. But in both Astra chart trials, the model also replaced the theme accent with a fixed teal. The blind colour judge preferred the baseline charts in both presentation orders. Sampling the solid bar and track in the light and dark chat screenshots gave contrast ratios of 2.57–2.91:1, down from 4.84–7.29:1. We clarified that the theme accent is a good starting point when hue has no particular meaning, and recommended checking graphical contrast in both themes. We ran all three tasks again on both models rather than keeping the better submissions.

**Contrast revision (`c7a08546`).** All four charts used a single theme-aware fill, with 4.84:1 contrast against the track in light mode and 4.85:1 in dark mode. This is a spot check of solid pixels, not a general accessibility audit. Compared to the baseline, the eight restyles won 7/8 for colour and 6/8 for clarity in both orders. But the baseline won 6/8 for native fit. In particular, Opus kept bright fills across whole tiles even on the dark canvas. We clarified that the important thing is to preserve the distinction, not the area of colour, and repeated the experiment.

**Compact cues (`a4e059f9`) vs baseline (`8a3ea1c3`).** All four builds solved 12/12 trials (128/128 checks each). All trials received the panel guide and used the checker. No transcript showed access to this checkout. On visual inspection, **1/8 baseline restyles and 8/8 final restyles** retained distinct group colours. Both models now used small markers beside text, not whole-tile fills. All four final control charts still used one series colour with at least 4.84:1 bar-to-track contrast in both themes.

We asked a blind `gpt-6.3-astra` judge at medium effort the [three separate questions](README.md#measure-visual-fit) about the same light and dark chat captures. Each pair counts once. Only matching verdicts after reversing the order count as wins or ties.

| Task group | Question | Compact wins | Baseline wins | Ties | Changed verdict |
| --- | --- | ---: | ---: | ---: | ---: |
| Eight restyles | Colour distinguishability | 8 | 0 | 0 | 0 |
| Eight restyles | Information clarity | 8 | 0 | 0 | 0 |
| Eight restyles | Native fit | 2 | 2 | 0 | 4 |
| Four control charts | Colour distinguishability | 0 | 0 | 3 | 1 |
| Four control charts | Information clarity | 2 | 2 | 0 | 0 |
| Four control charts | Native fit | 2 | 2 | 0 | 0 |

The judge found it easier to spot a qualification boundary or compare packages in the same area. There was no clear winner for native fit: the two consistent wins for the new restyles were both tables, and the two for the baseline were both maps. The chart control showed no consistent preference for either colour treatment. These are two restyle tasks, two authoring models and one model judge, not a user study. The models also changed spacing and alignment, so the comparison measures the effect of the guidance on whole submissions, not colour alone.

## 1 January 2027: local template checks and standalone presentation

We ran all seven [tasks](README.md#what-counts) once per build with each of `gpt-6.3-astra` (Codex OAuth) and `claude-opus-5-6` (Anthropic OAuth). Medium effort, two concurrent trials per model, original prompts unchanged, no checkout skill override (`--skill ''`). Each build supplied its own binary, companion and installed skill. The labels are `ui-base-{astra,opus}-a94904a3`, `ui-new-{astra,opus}-0531344b` and `ui-quiet-{astra,opus}-0df1d473`. These are **fresh authoring runs**, not just old HTML in a new renderer. See also the [web-plugin compatibility run](../web-plugins/RESULTS.md).

**First pass.** Both the baseline and combined companion solved 14/14 trials (178/178 checks). For the four extension trials, tool calls fell from 42 to 27. A stronger live summary helped the panel on its own page: the blind judge preferred it in both presentation orders on 11/14 pairs. But next to chat the baseline won both orders on 10/14, often for its muted counts and compact spacing. We kept the emphasis for standalone pages and changed the chat treatment and guidance, without adding headings.

**Capture corrections.** Five initial chat screenshots were blank: the host reserves space for the frame at zero opacity before the bridge connects. We excluded those native-fit passes, fixed the grader to wait for a connected frame with rendered content in the right browser context, and regraded all 28 saved submissions from the first two builds with each build's matching binary. All functional verdicts held. We checked the panel region in each capture and repeated native-fit judging in both orders. The final build used that fix from the start. A second check caught two partly transparent standalone screenshots in the final comparison. The grader now also waits for the host's fade-in to finish on standalone pages. We discarded those standalone passes and recaptured both sides from the same saved work.

**Final build vs baseline.** Both solved 7/7 per model (89/89 checks per model), including the refused board move and retry, a chart over 900 shipments and an in-place edit of a timeline. The measurable gain was fewer authoring steps, not more tasks solved.

| Authoring measure | Baseline | Final |
| --- | ---: | ---: |
| All 14 trials: tool calls | 101 | 78 |
| Output tokens | 72,327 | 52,426 |
| Estimated usage cost | $4.00 | $2.95 |
| Four extension trials: tool calls | 42 | 27 |
| Extension output tokens | 37,863 | 21,207 |
| Extension estimated usage cost | $1.99 | $1.20 |

The four final extension trials all used `kodelet panel source` and checked the submitted launcher with `kodelet panel check --extension` and a script. Both inbox trials exercised a fixture and a linked item. Extension tool calls fell from 15 to 13 on Astra and 27 to 14 on Opus. No transcript showed access to this checkout. These are small samples at one effort level, not an estimate of average savings. Costs are usage estimates, not subscription charges; other jobs ran concurrently, so don't compare elapsed times.

**Visual comparison.** A blind `gpt-6.3-astra` judge at medium effort compared light and dark screenshots for each matched task and authoring model. We reversed the presentation order and counted each pair once. A win or tie below means the judge gave the same verdict in both orders.

| Question | Final wins | Baseline wins | Ties | Changed verdict |
| --- | ---: | ---: | ---: | ---: |
| Which fits the Web UI better beside chat? | 9 | 2 | 1 | 2 |
| Which looks better on its own page? | 7 | 7 | 0 | 0 |

The final panels fit better beside chat in this sample, with compact rows, muted summaries and subtle separators often cited. Standalone preference was evenly split. For both authoring models the judge preferred the new checklists and inbox, but the original board, expense report and timeline. The chart result depended on the authoring model.

Neither build had faint text, a mismatched theme or horizontal overflow in the 28 standalone views, or controls outside the 28–44px range in the 16 views with measured controls. Text outside 11–18px rose from 6 to 11 views. All final flags were for larger text (20–24px), not small print.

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
