# TUI Performance Baselines

> Status: Current. Two enforcement layers ship in `make bench-gate`: leaf
> allocation ceilings from `scripts/perf_ceilings.txt`, and per-frame
> work-budget tests in `tui/viewmodel/perf_budget_test.go`. Timing is recorded
> but never machine-gated.

The semantic-editing and multi-caret gates sample 100 iterations per case.
These dense fixtures restore their source outside the mutation/paint timer;
automatic calibration spent over 12 minutes in semantic editing, then over eight
minutes in multi-caret preparation on Linux. Fixed sampling keeps the same timed
stages, dense sources and allocation ceilings. Other workloads retain duration
calibration, including the amortization of pooled scratch storage.

The warm single-row-change and tab-derivation scenarios finish history
materialization before their timers, as the idle scenario already does. A fixed
sample count otherwise exposes startup work that a long calibrated run merely
amortizes; cold/width-change workloads remain separate gates.

Recorded: 2026-08-30 (previous captures: 2026-07-17, 2026-07-31)

## Crowded Git comparisons (2027-01-01)

Windows amd64, i7-9850H, `GOMAXPROCS=6`, three samples of 25 operations.
`BenchmarkCrowdedChangeIndicators` uses a 100,000-line replacement followed
by one small edit. It measures the component, not a Git process, a complete
shell frame or the terminal. `BenchmarkDenseConflictResize` switches a
100,000-line comparison with **Both** selected between 144 and 48 columns.

| Stage | Before | After |
|---|---:|---:|
| Press the last change box, derive its exact range | 1.39–1.45 ms | 0.82–1.46 µs |
| Resize a whole-file review 148 → 52 → 148 columns | 2.95–3.56 ms | 2.90–3.18 µs |
| Resize the conflict host 144 → 48 → 144 columns | 0.92–1.21 ms | 10.1–14.0 µs |

Cell paint for 148×34 measured 80–94 µs before and 84–89 µs after. This
is not a paint speedup claim. `BenchmarkCrowdedBandRaster` measures the
separate worker drawing stage. Its eleven adjacent bands cross 16 rows
in an 84×1040 pixel strip. Check motion in Windows Terminal as well: use
`video:start` / `video:stop` around a scroll with direction changes. Compare
the decoded frame timestamps, source rows and both ends of each band. An
unchanged source with a redrawn divider, or a temporarily blank divider,
can be visible even when individual paint timings are low.

## Tree input and long-running command inventories (2027-01-01)

Windows amd64, i7-9850H, `GOMAXPROCS=6`, three samples of 25 operations.
`BenchmarkTreeInteraction` drives the mounted Files host and paints a 40×34
viewport over 50,000 ranked paths. The menu case constructs the selection
commands but does not open a window. `BenchmarkBackgroundCommandNotice`
applies the same inventory of 2,000 commands, one still running, to a chat.

| Local stage | Before | After | Bytes/op before → after |
|---|---:|---:|---:|
| Hover and paint | 3.37–3.46 ms | 69–72 µs | 6,807,939–6,807,955 → 369–379 |
| Press, release and paint | 8.67–10.0 ms | 140–145 µs | 16,418,112–16,418,238 → 1,321–1,436 |
| Single path and selection actions | 34–39 µs | 0.36–0.78 µs | 402,136 → 648 |
| Command notice | 369–454 µs | 16–17 µs | 483,328 → 240 |

`filetree.RowProjection` keys immutable rows by model identity and row
revision, not length. Marks, hover and the cursor stay live. The command
owner retains all output; the UI excludes already expired rows before
sorting. These measurements do not establish terminal flush latency or
explain the full duration of a sampled 327 ms click. The empty and 500-message
resize controls did not improve (both remained below 0.23 ms per frame).

A separate Windows Terminal check drove five right-clicks on the same
folder in a 142×38 connected shell, dismissing the menu between presses.
The empty workspace home took 2.65 ms median (4.14 ms max) from Update
entry through the first substantial stdout write after View. A chat with
500 seeded messages took 2.69 ms median (18.05 ms max). In the slowest
chat sample, Update plus View took 1.61 ms, the wait before the write
15.90 ms and the write 0.54 ms. The writer forwarded the unmodified bytes
to the real terminal. The captures showed the folder menu in both cases.
This small tree is not the 50,000-path benchmark. The sample does not
measure the delay before Update, monitor presentation or a reliable p95.

## Native Git tracking refs (2027-01-01)

Windows amd64, i7-9850H, `GOMAXPROCS=6`, two samples of two warm reads.
`BenchmarkSnapshotTrackingRefs` populates a real repository with native Git,
packs the refs and adds a symbolic remote alias. Each sample checks the count.

| Tracking branches | Snapshot before | Snapshot after | Bytes/op before → after |
|---|---:|---:|---:|
| 0 | 42–47 ms | 32–33 ms | 250–283 kB → 283–317 kB |
| 2,000 | 1.27–1.42 s | 43–48 ms | 422.6–422.7 MB → 1.64–1.68 MB |

Use the type of the reference returned by the iterator. Reopening a name for
its type rescanned the pack once per remote branch. The small-repository
control varies with native process startup; do not attribute its variation to
this change. This is asynchronous core time, not UI input-to-display latency.
The simulated warm recovery publication with a reused image took 1.43–1.68 ms
(1 KiB and 4 MiB, two samples of 10). It did not reproduce a 326 ms outlier
and does not establish a bound for database contention or cold publications.

## Core memory and workspace open (2026-12-23)

The core of a workspace with 24 saved worktrees held 3 GB from its first minute
and needed 15 to 16 seconds to open the workspace, at every start. The chat was
not the owner: a resumed session of 9,000 messages needs 30 MB. Each worktree
record held a copy of the project (up to 188 MB of JSON), and the open parsed,
checked and kept all of them. The records now name their files, which only a
review reads. On the same store:

| | before | after |
|---|---:|---:|
| read when the workspace opens | 3.0 GB | 352 KB |
| memory that stays | 3 GB | under 1 MB |
| one pin of a worktree | writes 168 MB | writes 1 KB |
| load for one review (8,500 files) | in memory | 1.4 s |

`TestOpenReadsNoProjectFilesOfSavedWorktrees` guards the open and the pin. The
one-time conversion of that store took 24 s in the startup data update.

## Documents, pictures and long chats on a phone (2026-12-24)

Measured on a Redmi Note 7 Pro with Android 15 and Chrome, with the shell on the
phone (`app/deviceshell`). Times come from the page and from screen recordings.

| | before | after |
|---|---:|---:|
| A pinch in a PDF until all of it is sharp | 1.8 to 3.8 s | 1.0 s |
| Time that the shell computes for one PDF zoom | 4.0 s | 1.9 s |
| Rows drawn without their picture in one run of flicks | 480 | 6 |
| Open a photo of 9 megapixels (6.2 MB) | more than 10 s | 2.4 s |
| Frames that moved the text while earlier messages came in | 6 | 0 |
| Frames with an empty row in the same run | 52 | 7 |

One pinch in a photo, a drawing or a 3D scene had no frame later than 33 ms after
the picture was there, except two frames (133 ms) in the first pinch of the photo.

Linux amd64:

- `BenchmarkEncodePage`: a PNG of a 552 × 504 page tile takes 1.4 ms and 18 KB
  with a palette. Without one it took 8.8 ms and 66 KB.
- `TestManyOpenPDFsShareOneMemoryBudget`: 12 PDFs that were each read keep
  155 MB of Go heap, before 816 MB. Six more of them add 2 MB.
- One more page of 128 earlier messages takes 0.7 ms in a chat of 600 messages,
  6.4 ms with 5,000 and 15 ms with 10,000.

## Oversubscribed picture readers and worker delivery (2026-12-24)

`TestReadProgressExceedsCache` uses 54 unique images in a 38-image cache,
then exceeds the 512-entry limit. With the old reader the first case was
still pending at 2,920 draws. It now measures each image once. Four visible
images also stay stable with a one-image reuse cache, including scroll-back
(`TestVisiblePicturesSurviveEvictionAndScroll`). `TestCacheBlockedDeliveryOwnsWorker`
held 192 completed jobs before the fix and now holds just the two general
workers. The reserved inline lane is independent.

A Linux amd64 replay through the shell and core used a copied 108-message
session and a 165×47 grid with 20×40 pixel cells. The previous binary hit the
experiment cutoff at 2,230 goroutines, 2,111 blocked delivering pictures.
The corrected frame-scheduled replay peaked at 155 and settled at 97. The
warm reopen, 11×24 cell and 86×23 grid cases also settled. These observations
include the test core. They are not RSS measurements or CI timing ceilings.

## Cross-system pressure regressions (2026-12-24)

Linux amd64, isolated profiles. The measurements below are different quantities:
bytes allocated per operation, the encoder's reservation estimate and resident
pixel references. They are not process RSS or changes to the performance gates.

| Work | Before | After |
|---|---:|---:|
| `BenchmarkToolArgumentStream`, 64 KiB in 4,096 fragments | 144.4 MB/op | 286 KB/op |
| `BenchmarkCaptureStream`, 8 MiB of pageable output | 16.7 MB/op | 36 KB/op |
| `TestRepeatedSearchLineWireSize`, 1,000 hits on one 4 MiB line, result reservation | 4,194,384,006 B | 4,297,315 B |
| `BenchmarkRestorePathsPreview`, one 4 MiB target and 24 unrelated changes | 46.9 MB/op | 0.95 MB/op |
| One 1920×1080 notebook PNG after nine one-column resizes, offscreen pixel references | 74,649,600 B | 8,294,400 B |

The original search reservation was measured without making a multi-gigabyte
allocation. The test also checks the replacement request and decoded offsets.
The current estimate includes the empty digest field on single-line hits.
Only multiline matches need the digest of the complete selected text.
`TestNotebookResizeReleasesOffscreenPixels` uses smaller images and checks that
the native placement survives resize and return. `TestDocumentMinimalEditsRetainOnlyChangedText`
checks the journal after repeated small changes and exercises undo and redo.

## Compact chat view (2026-12-23)

Linux amd64, i7-10750H, Go 1.27.4, `GOMAXPROCS=2`, three samples under
concurrent validation. The conversation has 1,000 turns and 14,000 messages.
Each cost includes the row export of a 100-column view, not terminal scanout.

| Work | Full view | Compact view |
|---|---:|---:|
| `BenchmarkBriefStream`, one streamed token | 145–161 µs, 76.4 KB | 92–104 µs, 39.4 KB |
| `BenchmarkBriefCall`, a call starts and settles, two frames | 0.71–0.91 ms, 317 KB | 0.52–0.58 ms, 195 KB |
| `BenchmarkBriefToggleTurn`, open or close an old turn | – | 7.2–8.7 ms, 3.05 MB |
| `BenchmarkBriefSwitch`, full to compact and its first frame | – | 51–57 ms, 33 MB |

A token and a call do not depend on the length of the conversation. Opening a
turn derives the items again and stays inside one frame. The switch derives
every message once; it is a choice in a menu, not a step of reading. All four
have allocation gates with about 20% headroom.

## Chat history on Linux (2026-12-22)

Linux amd64, i7-10750H, Go 1.27.4, `GOMAXPROCS=2`. Three samples under
concurrent validation. These are projection costs, not terminal scanout.

| Work | Before | After |
|---|---:|---:|
| `BenchmarkSmallDiffReflow`, expanded ten-line edit across two widths, 100 iterations | 1.87–2.65 ms, 5,344 allocations | 78–115 µs, 191 allocations |
| `BenchmarkHistoryPageFirstFrame`, 128 tall replies at 40 rows, 12 iterations | 7.50–9.03 ms, 6.43–6.44 MB | 2.58–3.10 ms, 1.36–1.39 MB |

The first benchmark reuses the same lexer input. Each new row still owns its
colored spans and full-width band. The second excludes source sync and uses a
controlled clock to isolate the visible work. When one message fills the pane,
the first export used to render 25 messages from the top or 53 when following
the tail. It now renders that message and the same four overscan items. The
rest still materialize nearest first. Both workloads have allocation gates.

## Deep and unfinished Markdown (2026-12-22)

`TestPathological` exceeded its two-second per-input limit under the Linux
race detector. The parser now remembers the indentation of an uninterrupted
list prefix and checks it against the next line's leading spaces. It no longer
writes an unused blank-line flag on every ancestor. List tightness still comes
from the final source line ranges. Unmatched brackets allocate no link node,
and inline HTML and autolinks need a possible closing `>`.

Linux amd64, i7-10750H, Go 1.27.4, `GOMAXPROCS=3`, three six-iteration
samples without race instrumentation, with concurrent validation:
`BenchmarkNestedLists` (2,000 levels) took 129–139 ms before and 13–17 ms
after. `BenchmarkUnclosedLinks` (30,000 incomplete destinations) took
94–108 ms before and 59–74 ms after, with about 31,400 allocations instead
of 151,800. These are whole-document parses, not per-key timings.

## Offline Typst plots (2026-12-17)

`BenchmarkTypstOfflinePlot` in `tui/imagepreview` compiles a Lilaq 0.6.0
plot with the engine and archive cache warm. It changes a data point on each
iteration and bypasses the finished vector and pixel caches to measure edits.
Keeping each imported source's parsed tree for the life of that sandbox
reduced the three-iteration average from 2.63 s to 1.09 s on Linux amd64
(i7-10750H, GOMAXPROCS=2). Allocated bytes were about 104 MB per compile
in both runs. These are worker costs, not frame times or first-use times.

## Typst atlas: returning from chat (2026-12-18)

Reopen the same viewport after all visible parts have finished, switch from
its file tab to an agent and back twice, and compare the actual image IDs and
scroll offset on the first frame back. Include a late heading-sizing report
while the file is hidden. `TestFirstChatReturnKeepsSettledTypst` guards this
path. Restart is a separate measurement: parse the same atlas with the four
bundled imports, then fit its spacing and alignment blocks with fresh Sources
and the same private cache. A transparent `#v(1em)` previously recompiled for
about 1.1 s on every restart. The result is now a checked empty record, not a
PNG. A second process can restore it in under 1 ms in the measured workload.
These are worker timings, not a terminal frame budget or a first-install promise.

With `GOMAXPROCS=2`, ten spacing/alignment requests from the atlas took
10.95 s before and 3.28 s after with no finished renders; a fresh process
reading the resulting cache took 7.51 s before and 0.14 s after. Both engines
had their compiled-code cache. The cold workload used 10.97 versus 3.31 CPU
seconds. The updated plot benchmark changes one data point per iteration;
a four-iteration run measured 143 ms and 718 KB allocated per edit with the
incremental compiler warm. Neither benchmark is a full-document export.

## Inline math and Typst (2026-12-20)

Windows amd64, i7-9850H, `GOMAXPROCS=3`. The connected Windows Terminal
fixture used 12 paragraphs with four different equations each, 134×34 cells,
warm compiled engines and a fresh finished-picture cache. It opened each
file through the file-tree selection path, dragged across equations, cleared
the selection, clicked one equation and pressed Esc. Count missing rasters
at the writer, not just completed layouts: one Typst flush had eight new
tiles with no pixels, even after removing inline loading animation. With
the normal and selection backgrounds prepared on the drawing worker, both
recordings had **zero** missing and **zero** held tiles. All 48 placements
reached the view in 108 ms for Typst and 76–99 ms for TeX. These times
exclude engine startup, imported packages and terminal scanout. In a separate
54×18 run the first equation with four package imports took 558 ms.
The first text can still move as it gives way to typeset math.

In the final recording all eight formula regions on the first two lines
retained ink through both selection gestures (67 recorded frames). The
largest sample gap was 67 ms. Use `TestSixelInlineFirstFlushAndSelection`
to check intervening writer output, not the video alone.

`BenchmarkSixelInlineSnapshot` in `third_party/bubbletea` measures only
the synchronous handoff of 48 placements. Scanning the grid once took
34–70 µs and 12,744 bytes versus 1.25–1.31 ms and 24,336 bytes per handoff
with a grid scan per placement (100 iterations). `BenchmarkInlineArrivals`
in `tui/screens/markdownlive` paints after each of 48 individual completions
without a compiler or terminal. The original run used 1,790,632 bytes and
13,600 allocations per document. The paragraph-local version with static
inline text used 506,554 bytes and 3,972 allocations (six iterations).

## Desktop file input (2026-12-21)

`BenchmarkDesktopDropInput` processes a 192 KiB window as 64 terminal
messages with `App.Update` and `View` at 120×32. Windows amd64,
`GOMAXPROCS=3`, 12 iterations: about 6.3–6.7 ms and 2,575 allocations per
window before using the shared presentation clock, then 0.40 ms and 401
allocations. All bytes are decoded in order. This measures shell input and
view preparation, not browser, network or file transfer throughput.

## PDF annotations (2026-12-21)

Windows amd64, i7-9850H, `GOMAXPROCS=3`, two runs of 100 iterations in
`tui/screens/pdfview`. `BenchmarkSavedHighlightViewport` looks up and clips
one visible highlight in a 10,000-page index: 192–393 ns, 51 B, one allocation.
This measures lookup, not drawing, storage or terminal latency. The existing
warm `BenchmarkScrollFrame` took 158–162 µs before and 160–166 µs after,
with one allocation. `BenchmarkSixelMultilineDrag` took 2.45–2.47 ms before
and 2.50–2.57 ms after. No budget or quality setting changed.

## PDF figure colors and drag selection (2026-12-21)

Windows amd64, i7-9850H, `GOMAXPROCS=3`, three runs of 140 iterations
in `tui/screens/pdfview`. These are worker and layout measurements,
not key-to-display latency.

| Work | Before | After |
|---|---:|---:|
| `BenchmarkJoinedSelection`, 65 lines of 110 overlapping RTL glyphs, geometry and tile hash | 256–265 µs, 1,217,312 B | 75–77 µs, 10,688 B |
| `BenchmarkSixelHighlight`, one line, 8,960 pixels per change | 326–438 µs | 185–198 µs |
| `BenchmarkSixelMultilineDrag`, extending line five at 150×40, before vs after band reuse | 15.2–16.0 ms | 3.47–4.01 ms |
| `BenchmarkScrollFrame`, warm Kitty scroll | 204–214 µs | 189–194 µs |

The multiline baseline already had the new tint and line geometry. Reusing
completed two-row bands avoids rebuilding their palettes and placements.
`TestHighlightBandsReuseUnchangedRows` checks both Sixel and Kitty.
`BenchmarkSixelReportOpen` on the synthetic one-page Persian and shaded
figure fixture took 108–114 ms before and 97–108 ms after (three runs of
ten opens, warm engine). This is not a general PDF open-time claim.

## Inline drawing and PDF opening (2026-12-21)

Windows amd64, i7-9850H, `GOMAXPROCS=3`. Interleaved before/after binaries.
`BenchmarkInlineArrivals` (120 iterations per sample, four samples) painted
the same 48 arrivals. Reusing the actual pending key, using numeric picture
positions and walking each visible block once reduced allocations from
2,907–2,915 to 1,424–1,442 per document, and time from 3.80–4.03 ms to
3.50–3.67 ms. These are aggregate costs over 49 paints, not one frame.

`BenchmarkTypstInlineWithImports` edits an equation after four imports
with a warm compiler and no finished-result hits. Resolving each export
once per guest reduced Go allocations from 1,140,094–1,140,207 bytes to
33,746–33,924 bytes per edit (four samples of 120 iterations). Timings
overlapped; this does not establish a first-use latency improvement.

`BenchmarkOpenFirstTile` opens a fresh 2,000-page book with 200 bookmarks
and renders a 600×300 tile, excluding engine startup. Bounded initial
contents reduced 40.5–48.2 ms and 1.38 MB to 16.1–18.6 ms and 148 KB
(25 iterations per sample). The viewer finishes the outline behind the
visible tiles. `TestLongOutlineOpensProgressivelyAndRejectsLateEntries`
checks navigation, selection and replacement. `BenchmarkSixelReportOpen`
on the Apple report below measured 466–637 ms for the full initial viewport
versus 612–616 ms before (two samples of five). These ranges overlap;
the large-book gain is not a general full-viewport speedup.

## Windows PDF and WebAssembly (2026-12-20)

Windows amd64, i7-9850H, `GOMAXPROCS=3`. A 160×42 Windows Terminal
capture used a connected shell, the file-tree selection path, versioned
core reads, 10×20 Sixel cells and `tea.WithObserver`. The first series
(three processes) used viewport strips. The second added compiled
interruption checks and independent columns. It used `-PaintWait 0`
and opened as soon as the restricted-mode choice and terminal negotiation
were complete. Times start at selection and end at terminal writes, not GPU
scanout. No test result includes a scheduled wait before file selection.

| Document | Strips only, full viewport | First pixels | Full viewport |
|---|---:|---:|---:|
| [Apple Environmental Progress Report 2024](https://www.apple.com/environment/pdf/Apple_Environmental_Progress_Report_2024.pdf), 113 pages, 30.8 MB | 733–757 ms | 93–96 ms | 375–402 ms |
| [IPCC AR6 synthesis summary](https://www.ipcc.ch/report/ar6/syr/downloads/report/IPCC_AR6_SYR_SPM.pdf), 42 pages, 5.6 MB | 173–185 ms | 75 ms | 111 ms |

The second series used fresh processes and compiled code on disk (two
Apple opens, one IPCC). From Windows process creation to the final write,
including fixture setup, starting a core, the trust prompt and its answer,
the totals were 2.11–2.20 s and 1.88 s respectively. The engine can also
take seconds to compile on first launch. Do not equate open time with
process startup or promise every document will open in this time. For the
worker path alone set `CRUDE_PDF_REPORT` to a local PDF and run
`BenchmarkSixelReportOpen` in `tui/screens/pdfview`. The benchmark excludes
fixture I/O, engine initialization and terminal writes. The old renderer
decoded all of the second page even when only a strip showed and rendered
an extra copy of each illustrated page for dark-mode classification.

On the 20-page text fixture, three sweeps of 32 wheel inputs at 33 ms
intervals moved the same distance. Median graphics flushes over 4 KiB
fell from 21.3–22.7 ms to 2.7–3.8 ms, including terminal writes.
`BenchmarkSixelDocumentScroll` in `third_party/bubbletea` measures a
three-row step at a counting sink: 114,975 → 21,867 bytes. Its replay
test checks every displayed row including reverse motion. A ten-step
`BenchmarkSixelHighlight` sample at 150×40 fell from 493,000 to 6,360
pixels per update, 16.9–17.7 ms to 0.16–0.31 ms (three runs).

Separate cold, unprimed codec probes reduced SVG initialization from
1.77 to 1.01 s, Mermaid from 13.0 to 7.24 s and Typst from 6.58 to 3.78 s.
These are individual cold observations, not interactive render times.
With compiled code on disk the same probes loaded in 101, 590 and 445 ms.

The [PDFium runtime comparison](https://github.com/klippa-app/go-pdfium/blob/main/experimental/BENCHMARKS.md)
identified the loop-to-host cost. We compared the same three embedded core
modules against Wasmtime 48.0.0 (Cranelift, epoch checks, two compile
workers), the engine family used by [Zed](https://github.com/zed-industries/zed/blob/main/crates/extension_host/src/wasm_host.rs).
Both hosts instantiated a fresh guest, supplied identical bytes, called the
same exports and copied the output. The SVG gradient (800×500), Mermaid
flowchart (one DejaVu Sans font) and Typst table had matching output
lengths and digest prefixes. Median of seven runs, milliseconds:

| Guest | Crude | Wasmtime |
|---|---:|---:|
| SVG | 8.26 | 7.24 |
| Mermaid | 17.99 | 14.18 |
| Typst | 10.43 | 9.24 |

Cold compilation was faster in Crude in this probe (1.03/7.60/4.00 s vs
2.50/17.30/10.13 s). Wasmtime was faster after compilation. The reference
used the Python bindings, not Zed itself. This is not a plugin-host benchmark.

## PDF view and picture reuse (2026-12-17)

`BenchmarkScrollFrame` in `tui/screens/pdfview` paints one scroll step of a
200-page document at 160 × 50 cells over tiles that are already drawn and
collects the Kitty placements into a reused slice. It waits for the tile
workers to finish first, so only the frame is measured. On Linux amd64
(i7-10750H, GOMAXPROCS=2), the warm frame took 403 µs and 16 B in one
allocation. Markers now come from the tile worker, not a 241 × 241 array
per resource on the paint path. The gate allows 800 B and 8 allocations.

`BenchmarkReopenPDF` verifies the 100-page input bytes again, then reuses
the parse. It took 422 µs with a memory source. This excludes file I/O and
first use: compiling the bundled engine without a disk cache took about four
seconds. `BenchmarkOpenLargeDocument` (`tui/pdfdoc`, GOMAXPROCS=3) opens
2,000 pages without a retained parse. In three runs, measuring the initial
window instead of every page and updating the binding reduced per-open
allocations from 66.7 MB to 1.4–1.5 MB. The new cancellable renderer costs
more on an uncached `BenchmarkRenderTile`: about 15 ms versus 7 ms on the
old binding. The worker shares a page bitmap between tiles up to two
megapixels. Higher zoom renders only the requested rectangles.

`BenchmarkContentKey` hashed a 1 MiB source at 4.2–4.6 GB/s in three runs.
Retaining parsed replies and reusing layout storage also brought
`BenchmarkDenseChatWidthCommit_500HeavyMsgs` from 3.26 MB and 4,367–4,368
allocations to 416 KB and 2,026 allocations under the 455 KB / 2,180 gate.
These are local measurements, not terminal flush or low-end hardware timings.

## Agent tab status

`BenchmarkAgentTabStatus` in `core/shellport/remote` reads the last 32
agent phases in a 512-agent snapshot. Linear scans took 71–75 µs per strip.
Indexing the snapshot once at installation took 0.67–0.75 µs per strip,
with zero allocations on the read path. These are lookup times, not frame times.

## Header usage on idle ticks

The plan usage used to read all application settings on every due tick,
even with the setting off. Connected shell stall samples showed the capability
settings copy in that read. The local benchmark profile showed the language
catalog copy. The header now retains an initialized empty roster while off.
Settings changes refresh the roster. Account and workspace changes invalidate
it. No tick rate or refresh interval changed.

Three one-second runs on Windows amd64, i7-9850H, `GOMAXPROCS=2`, 200 messages:
`BenchmarkIdlePresentedFrame` went from 255,038–255,055 B and 2,177 allocations
to 5,950–5,953 B and 121 allocations. `BenchmarkIdleTick_200Msgs` went from
253,849–253,857 B and 2,131 allocations to 4,768 B and 75 allocations.
These are local shell measurements, not a bound on live stalls under load.

## Smoothness targets and acceptance

Use a ThinkPad T470-class dual-core/four-thread mobile CPU, 8 GiB RAM, an SSD
and a local terminal as the low-end reference. Test at 80×24 and 160×40 with
200 retained messages, an active tool label and a streaming embedded terminal.
Input and source updates must never wait for an animation tick. Present the
latest available state within one 16 ms interval; target p95 ≤16 ms from
input admission to paint and no UI-thread stall over 32 ms. Check input,
Update, paint, handoff and terminal flush separately. Idle heartbeat stays
at least 2 Hz. Do not delay source events, skip damage or silence metrics to
meet a target. These are acceptance targets, not a guarantee about provider
response time, terminal emulator, scheduler or untested hardware.

For each improvement, record three runs before and after at the same size and
workload. Tighten the allocation ceilings when all three have headroom. Use
actual reference hardware for latency and dropped-frame claims; GOMAXPROCS=2
on a faster processor is a useful contention test, not T470 certification.

### SVG diagram preview (2026-12-13)

`BenchmarkSVGDiagramDesktop` in `tui/viewmodel` draws a labeled diagram
with a grid pattern, gradient, clipping, marker and filtered shadows at
1,056 × 528 pixels. It measures worker time on a picture cache miss after
the WebAssembly compiler starts, not frame paint or first use. A size-optimized
codec timed out at five seconds on Windows. The speed-optimized SIMD build
keeps per-loop cancellation enabled. On an i7-9850H, three two-iteration
runs took 370–390 ms and allocated 89.5 MB per drawing, mostly in repeated
linear memory growth. With cleared scratch reuse the same runs took
313–372 ms and allocated 2.76–2.77 MB per drawing. The scratch pool is
reclaimable; neither a pool hit nor a warm compiler is required for correctness.
The native file capture starts with a cold process. The renderer starts
preparing when the shell starts, not when the file is opened.

`TestImageOpenLatency` (`CRUDE_MEASURE_IMAGE_OPEN=1`) opens and closes
the same 2048×1024 PNG and labeled SVG three times through the tree.
At 100×30 with 10×21 cells and Sixel, three fresh Windows processes
originally took 2.09–2.11 s to the first SVG placement, then 660–690 ms
to reopen it. With `CRUDE_MEASURE_SVG_CACHE` set to a private, disposable
test directory, setup took 1.82 s on initial compilation and 81–83 ms
on the following starts. With that work complete, the initial SVG
placement took 40–43 ms, full resolution 470–487 ms and reopening 5–8 ms.
`BenchmarkReopenSVG` checks the warm worker path independently of
the tab lifecycle. These are placement times, not terminal output times.

The Windows Terminal 140×38 video journey in
[native image acceptance](../guides/windows-visual-capture.md#native-image-acceptance)
measures the visible transition. In the embedded shell, waiting to compile
until the first click left 2,133 ms between the tab and the first visible
drawing, followed by a 50 ms blank during refinement. Starting the compiler
at program attachment and retaining that exact preview through the Sixel
handoff gave 150, 83 and 183 ms with no intervening blank. These are
frame-sampled intervals after the shell appears, not process startup times.

### Refreshing recent workspaces (2026-12-12)

`BenchmarkCatalogMissingFolders` refreshes 128 saved databases after the
project folders disappear. Three five-iteration Linux runs on the i7-10750H
with `GOMAXPROCS=4` took 30.8–31.4 ms before and 0.49–0.96 ms after rechecking
missing paths instead of reopening unchanged databases. On a profile with
4,478 databases and two existing projects, `projectstore.List` took 6.2–6.3 s
per scan before. The first scan still took 6.7 s; three subsequent refreshes
took 29–33 ms and returned both projects. These are catalog times, not
shell startup or frame latency.

Each new core repeated that first scan: on 2027-01-02 it took 8.7–9.3 s on the
same profile. The missing folders are now also in `missing-workspaces.json`
beside the workspaces. A later core listed the same 4,478 databases in 42–84 ms
on a busy machine. `BenchmarkCatalogMissingFolders/started`, a core that has just
started, takes 0.9–1.4 ms for the 128 databases, and `/running` 0.7–1.3 ms.
A record hides a workspace only while its ID is the digest of the missing path
and the revision of its database is the recorded one (`FileChangeVersion`).
Without the file, or when it is damaged, the databases are opened.

### Chats list and open settings pages (2027-01-02)

The Chats list reads its saved rows again each minute, for the words that say how
long ago. Each row of another program parsed the list of programs twice from its
JSON, so every full minute had a frame of 34–48 ms. The list is now read once
for a process (`sessionimport.Sources`).

Every open settings page compared its draft with the saved settings and built its
form two times when any setting changed, 50–72 ms on the UI thread for two or
three pages. A page without a draft now builds one form and compares nothing:
`BenchmarkRefreshCleanPreferences` went from 26–32 ms and 142,000 allocations
to 6.1–6.7 ms and 39,800 (i7-10750H). `BenchmarkEditsManyAccounts` went from
2.2–2.4 ms to 0.84–0.87 ms.

### Allocations of chat and editor frames (2027-01-02)

`startSyntax` moved 384 B to the heap in every editor frame, for a worker that it
seldom starts. It now does so only for the worker: `BenchmarkWrappedEditorWorkload`
went from 5,030 B and 25 allocations to 38 B and 12. In the chat, `PlainText` sizes
its text once and a rebuilt list points at its old rows: `BenchmarkBriefCall/full`
went from 361 to 249 allocations and `BenchmarkBriefSwitch` from 76,900 to 62,100.
`BenchmarkBriefCall/compact` has 82, with the row that names the running call; it had
73 when that call was only in the status line.

Three ceilings were already passed before this change and still are:
`BenchmarkDenseCommandSettlementPresentedFrame` has 121 allocations (72; it had
167), and `BenchmarkIdlePresentedFrame` and `BenchmarkAnimatedPresentedFrame` have
7.5 and 7.9 KB (6.8 KB) from many small owners in the shell frame.

### Chats of other programs in a large database (2027-01-02)

The reader copied the whole database of OpenCode or Cursor before each first read
after a change. With a database of 7.4 GB and a log of 135 MB, opening one chat
took 16-21 s and left the copy in the temporary folder. The view now shares the
file and copies only the log (`storeView`), and one chat is found without a listing
of all. In a fresh process, 60 chats of that database opened in 0.11 s on average
and 1.9 s at worst, and 60 of a Cursor database of 3.5 GB in 0.01 s. The first
listing of 1,158 sessions takes 24-37 s once; a later start takes 12 ms.
`TestARefreshReadsOnlyTheChatsThatChanged` guards that a change of one chat does
not read the others, and `TestADatabaseWithALogIsSharedNotCopied` the copy.

### Windows Escape and grouped Changes (2026-12-12)

Three 32-press runs of `BenchmarkConsoleEscape` on Windows (i7-9850H)
measured the private console input write to a decoded key. The native
Escape p95 went from 60.33–60.58 ms to 8.67–8.70 ms. Encoded Escape went
from 8.58–8.80 ms to below the benchmark clock's resolution. This measures
input, not the physical display or OS shortcut execution.

`BenchmarkGroupedChanges` uses 2,000 repositories, two changes each and a
100×24 viewport. Three 100-iteration runs with `GOMAXPROCS=3` measured
layout and paint at 56–100 µs and 38 allocations (previously 439–454 µs
and 4,062). Checking one row took 0.38–0.84 µs and 2–6 allocations
(previously 763–842 µs and over 8,000). Counts update with the snapshot
and checkbox changes, not on each layout. Git discovery is not timed here.

### Font-aware tabs during pane resize (2026-12-12)

`BenchmarkMainPane/DividerMutation` on Windows amd64 (Go 1.27.4,
`GOMAXPROCS=2`, three 500 ms runs) used 2,864 bytes and 57–58 allocations
per motion. The allocation profile identified a temporary string for every
close mark and a copy of every strip's widths even when all tabs fit.
Measuring the gap and glyph separately and copying no widths in the common
case reduced this to 2,776 bytes and 41–42 allocations. The gate remains
54 allocations. The close hit area still includes its leading space.

### Windows project scans and Open File (2026-12-12)

Windows amd64, Go 1.27.4, i7-9850H, `GOMAXPROCS=2`, three 850 ms samples:
`BenchmarkDependentScan` used 225,833–225,834 bytes and 2,054 allocations
per 1,024 candidates (previous gate: 430,748 bytes and 4,103 allocations).
Windows reads into the caller's buffer through a delete-sharing handle,
without allocating an `os.File` for each candidate.

`BenchmarkRankedOpenFileInteraction` at 250,000 matches and 80×24 used
824–826 bytes and 25 allocations to install and paint (previously 3,875
and 63), and 607–608 bytes and 22 allocations to move, hover and paint
(previously 1,568 and 28). The picker reuses the unchanged breadcrumb
projection. A new path, status, width or theme rebuilds it.

### Bundled editor automation (2026-12-11)

Three native Windows trials per grid used two logical CPUs with processor
affinity and `GOMAXPROCS=2`. Each connected shell checked 20 ordinary keys and
seven expansions with exact Undo against the original Unicode/CRLF document.
The large file waited for exact shared syntax before timing expansion. Before
that syntax arrives, a large file takes plain Tab rather than making an edit
in unverified source.

| Grid and file | Attach and open to first composition | Ordinary key p95 | First expansion | Median warm expansion | Sampled peak working set |
|---|---:|---:|---:|---:|---:|
| 80×24, 208 bytes | 189–223 ms | 1.52–2.54 ms | 26–35 ms | 5.9–6.5 ms | 70.6–71.7 MiB |
| 160×40, 440,032 bytes | 253–303 ms | 7.76–7.89 ms | 41–46 ms | 25–28 ms | 98.0–99.3 MiB |

CPU samples accounted for 1.28–1.42 s and 2.34–2.53 s respectively. The edits,
Undo and source updates together allocated 28.2–28.4 MB and 277.2–277.5 MB
respectively. These are composited frames, not physical terminal scanout or
packaged startup. The [T450 gate](../plans/stable-v1.md#gate-1-smooth-on-a-weak-machine)
still requires the installed workload on the reference machine.

### Model terminal journeys (2026-12-11)

Each trial used the installed `b3e72001` Windows candidate in its own
disposable profile and project, with `ollama/deepseek-v4.1-flash:1017`. YOLO
was enabled with `/yolo` at the start of a fresh session. The model used only
`crude_commands` and `crude_control` terminal operations: `terminal.open` on a
visible PowerShell terminal, `terminal.control` with take-over, and text reads
(`terminal.output` for the line game, `terminal.rows` with `start:-1` for the
full-screen game). It had no vision, source or solver. Each result was checked
against the game's own exit record. The working set is the sampled peak of
the trial's shell and private core together, so shared pages count twice. CPU
is the last observed counter, a lower bound. Other tests ran on the machine at
the same time.

| Game | Trials | Moves (blocked) | Peak working set | CPU | Requests | Peak context | Input tokens (cached) | Output tokens |
|---|---:|---:|---:|---:|---:|---:|---:|---:|
| Line text | 4 | 22–23 (0–1) | 184.8–188.8 MiB | 14.7–15.8 s | 12–22 | 32,378–39,526 | 313,069–619,615 (275,328–582,912) | 3,179–4,624 |
| Full screen | 3 | 18–20 (0) | 179.8–183.4 MiB | 13.2–15.9 s | 12–13 | 28,400–29,011 | 303,683–329,994 (274,432–300,544) | 2,505–3,486 |

Token totals include tool discovery and the model's own reasoning context;
they are not the terminal's cost alone. One more full-screen trial stopped
before the model started, because the capture typed before the trust prompt
appeared; it is not counted. These are host measurements on an i7, not T450
results.

## Features are not a performance budget

This rule binds every agent and every change. Never make Crude faster by
removing, hiding, truncating, flattening or delaying a feature the user sees.
Make the feature's cost bounded instead: render only what changed, keep
derived rows in caches with explicit generations, spread backlog work over
frames within a budget, and render what the user looks at first. If a feature
cannot be made fast enough, stop and ask the user; never ship a weaker
feature as a performance fix.

These features were weakened before "for performance" and must stay whole:

- **Active thinking panes.** A long thought streams into its own pane with its
  own scrollbar. The pane and the chat scroll at the same time, and a wheel
  gesture over the chat never gets trapped in a pane
  (`WheelGesture.Stationary`). The pane renders Markdown (headings, lists,
  tables, code), never plain text as a shortcut. Dropping pane scrolling to
  avoid chat resize cost was a regression.
- **Expanded thoughts.** A finished thought of any length opens in its done
  pane with a scrollbar, fully rendered, the visible rows first.
- **Write and edit cards.** A written or edited file shows its whole diff in
  the chat card when expanded, with its syntax colors. Never cut the card to a
  summary line, and never stop at Markdown fences inside the written text.
- **Long transcripts.** Thousands of rows, panes and sessions stay readable and
  switchable; hydrated rows paint exactly as live rows.

Each of these has regression tests (`tui/viewmodel/thinking_scale_test.go`,
`tui/chatprojection/thought_body_test.go`,
`tui/chatprojection/diff_oldline_test.go`, `tui/tools/diff_test.go`). A change
that makes one fail is wrong even if a benchmark improves. Do not edit those
tests to pass a weaker feature.

Opening a completed 300 KB Markdown thought uses an initial 8 KiB parse
window instead of 32 KiB. Unfinished blocks can still grow, and subsequent
frames render through the last row. In three native Windows measurements
(`BenchmarkOpenCompletedThought`, 12 opens per sample), the first export took
6.3–6.8 ms instead of 11.5–12.4 ms and allocated 2.1–2.5 MB instead of
5.0–5.6 MB. Full rendering took about 1.8 s with either window in this
workload. These are projection timings, not terminal frame timings.

## Paged files and dense geometry (2026-12-21)

Focused Windows amd64 runs on an i7-9850H. These measurements do not
include the physical terminal. `CRUDE_LARGE_GIB=1` enables the real disk
workloads in `tui/viewmodel`; default fixtures are smaller for routine runs.

- `TestLargeRenderedFileJourney`: a connected local core, four different
  1 GiB files (Markdown, Typst, Go, text). One profiled run measured
  7.8–13.6 ms from tree selection to first app frame and 6.1–15.1 ms from
  Ctrl+End to visible tail. Other runs included first frames up to 460 ms.
  This measures time to visible content, not completion of indexing.
- `TestMixedLengthRangeFind`: a case-sensitive literal near the end of
  2,149,511,117 bytes of mixed Unicode and CRLF records took 0.87 s alone
  and 15.24 s during a concurrent race build. The host reads the file;
  these are not WAN measurements. The shell gets offsets and destination pages.
- `TestGrowingFileContinuesIndex` uses a 1 GiB in-memory range reader,
  the real file scanner and 50 appends at 200 ms intervals. It indexed
  1,073,742,624 bytes for the same final length, excluding version probes,
  sample checks and viewport reads. Capturing the checkpoint before the
  coalescing interval had scanned 2,717,910,560 bytes. An independent
  connected test uses a real external file with its Windows writer open.
- `TestHalfGiBSingleLineExplore`: 160 wheel events and view calls on a
  512 MiB wrapped line took 117 ms in the concurrent run. In
  `BenchmarkUnbrokenJump`, moving and painting a long line went from
  23.6 ms / 76.2 MB per jump to 2.3–2.5 ms / 9.6 MB, with 3 Go processors.
- `TestMultiGiBPDFReadsOnlyDemandedBlocks`: PDFium requested 9,472,998 bytes
  for preview and text on four pages of a virtual 3,230,436,326-byte PDF
  with a sparse gap before its cross-reference table.
- `BenchmarkMillionTriangleMotion`: 999,698 solid triangles at 320×200,
  4 Go processors and six iterations. Rejecting only triangles whose bounds
  miss every pixel center reduced mean render time from 46.9 ms to 8.0–9.2 ms.
  Full 1280×800 rendering measured 31.6–33.7 ms after, versus 67.4 ms before.
  A connected 1,411,200-triangle STL opened and drew in 1.50 s. This is
  a first-frame measurement, not an orbit frame. The viewer retained the
  triangle count through wheel zoom.
  Wireframe edges bypass this rejection. Camera setup uses a file scene's
  bounds computed on the loading worker, not a second scan on Update.

## Large Markdown files (2026-12-16)

`BenchmarkLiveLongListMotion` alternates Left and Right at child 1,100
of a 1,200-item list and paints a 52×14 view. Building a list of every
stop on each move accounted for 122 MB in a 100-step allocation profile.
Reusing independent layouts and looking up the nearby rows took 26–28 µs
and 333–358 B per movement and paint in two 60,000-step Linux runs with
two Go processors. The fixed sample amortizes background syntax work.
Since 2026-12-21 both list benchmarks finish and apply the background syntax
parse before the timed loop. Its allocations had landed in some runs and not
others, and pushed the motion count past its ceiling by one. Ten Linux runs
with two Go processors then gave 154 B and 3 allocations per motion step,
and 4.1 KB and 11 allocations per vertical step, the same in every run.
On 2026-12-22, a Linux allocation profile found three key-string conversions
per motion. Sharing the decoded key dropped three 60,000-step samples from
6–7 allocations per step to 4–5 with the same background syntax work. The
six-allocation ceiling is unchanged.
`BenchmarkLiveLongListVertical` moves between two styled items. Rewrapping
all 1,200 siblings took 3.19 ms and 2.94 MB per move. Retaining paragraph
inputs and rewrapping just the old and new items took 21–32 µs, about
4.3 KB and 16 allocations per move and paint at 60,000 steps.

`BenchmarkReplyDocumentLayout` lays out and arranges four copies of the
mixed Markdown sample through the reply path at 80 columns. Sharing a
parser arena and resolving prose only once reduced allocations from 1.75 MB
to 850 KB (2,760 allocations). Two Linux runs took 0.89–0.95 ms per full
projection. Retained rows and cursor-only updates are separate workloads.

A text file above 16 MiB uses 1 MiB reads, independent of the 128 KiB
working window. Moving that window parses only the new part. An edited-file search yields
between 256 KiB chunks, including when all the pages are cached. Clean text
uses the host scanner described above.

`tui/largetext` benchmarks use a 62,066,670-byte in-memory Markdown file and
a 60×40 view. Two five-iteration Linux runs on an i7-10750H measured typing
plus paint at 0.22–0.41 ms (368 KB allocated, down from 4.33 MB) and a jump
plus two paints at 4.6–4.7 ms (4.60 MB, down from 23.27 MB). Page Down took
0.58–0.63 ms. A full unsuccessful search took 162–217 ms in total, not in
one update. These numbers include test page copies, not RPC or terminal latency.

`BenchmarkLargeTyping` extends one word. The gate uses 4,096 consecutive
edits, so a faster CPU does not silently increase the paragraph length. In
two alternating runs with two Go processors, reusing cleared inline storage
and emitting graphemes directly cut allocations from 1.83 MB to 571 KB per
edit and paint. The means fell from 0.94–1.14 ms to 0.71–0.75 ms.

`BenchmarkLargeSaveApply` isolates the UI commit after 500 scattered edits.
Rebuilding history there used to take 750–756 ms and allocate 105 MB.
The save worker now indexes the saved ranges and prepares both history
stacks. Applying its result took under 3 µs and allocated 24 bytes. This
excludes worker time, file I/O, indexing and the next paint.

## Git Changes with hundreds of files (2026-12-13)

On the Crude checkout with 217 changed files, opening Changes compared every
file (6.1 s, one `git cat-file` process per file) and then prepared every diff
(12.9 s, nine tenths lexing whole files) before the preview showed anything,
and every status read started over. Batched conversion now compares 379 files
in 0.74 s and prepares them in 0.37 s; colours are lexed only for files in view.
The changes loader shows the selected file first and reloads only files whose
revision changed. Applying one 64-file batch to a 20,000-file list costs
21–39 µs and 37.7 KB on Update (`BenchmarkGitChangesPublish20000`); the previous
full republication cost 15.5 ms and 22 MB.

## Parent Git status with 2,000 submodules (2026-12-02)

Windows Git spent 46.79–49.57 s reading recursive status on the isolated
superproject. Skipping child worktree reads alone still left about 4.65 s
in the serial index refresh. Crude now proves unchanged submodule pointers
in parallel and lets Git skip those refreshes on a private copy of the
index. It still shows changed, staged and removed pointers; dirty files
belong to their own repositories. The parent snapshot took 0.30–0.34 s,
including branch and recent history. See [the reproduction and limits](../plans/git-parity.md#performance-evidence).
The first load of **All repositories** still checks each worktree in bounded
batches. The parent read number does not measure that full sweep or paint.

With only `README` staged beside the 2,000 gitlinks, `BenchmarkGitDenseStagedReview` on the same host measured 1.098–1.160 s and about 697 MB allocated per review. Comparing the captured HEAD tree and index in one walk took 11.26–11.51 ms and 3.26–3.28 MB. Three runs used five iterations each. The benchmark checks the sole staged path; these numbers do not include creating a commit or running hooks.

The header reads common local branch names in one core request. Four workers reading full snapshots from 2,001 worktrees took 25.47 s. Reading only refs, with a loose-ref check and fallback for packed or linked layouts, took 0.96–1.02 s in three runs of `BenchmarkGitCommonLocalBranches`. This measures listing, not switching branches.

## Hidden update projection on idle ticks (2026-11-30)

The update change made `BenchmarkTickHiddenNotices` allocate 576 B and 14
objects per refresh tick, above its existing 560 B ceiling. An allocation
profile attributed 208 B per tick to copying update status into a pointer while
checking connection animation. Tick cadence and the header need transport
health, not update details. The connection reader now samples update status only
when it builds its visible projection; the footer still reads the same current
status independently. `TestUpdateStatusIsReadOnlyWhenItsPopoverNeedsIt` first
reproduced the unwanted reads and also checks the open reader follows an update.

On Windows amd64, Go 1.27.4, i7-9850H and `GOMAXPROCS=2`, three post-fix runs
measured 368 B and 13 objects per tick (1.221–1.230 µs). The failing pre-fix gate
measured 576 B and 14 objects (1.394 µs). The ceiling was not changed. These are
local tick measurements, not end-to-end presentation or network latency.

## Core admission and frame handoff under load (2026-11-29)

Saved Windows evidence showed 0.6–1.5 s `request control` actor steps during
execution inspection/review, and a separate 107 ms UI frame handoff waiting on
the renderer's snapshot mutex (writer held it for 117 ms). These are distinct
owners, not evidence that a small color conversion or every Git call is slow.

Execution admission copied the complete baseline through JSON just to check its
owner. A metadata inspection copied it again before discarding the contents.
`BenchmarkExecutionControlAdmission` uses a real persisted 16 MiB artifact:
three native Windows/i7-9850H, Go 1.27.4, `GOMAXPROCS=2`, three-operation runs
measured 53–59 ms and 39–47 MB allocated per admission. Admission now captures
owners only; the joined control worker reads the existing compact summary and
checks ancestry before effects. The same runs measured 12–26 µs and 1,944 B.
Complete metadata reads fell from 104–105 ms / 78–86 MB to 19–29 µs / 3.7–4.1 KB.
These are local stages, not terminal or end-to-end input latency.

The renderer now exchanges three exclusively owned snapshots through a short
mailbox lock. Conversion, resize, text layout and cell comparison do not hold
that lock. Row generations retain all changes across conflated presentations.
`TestFrameMailboxKeepsBusyConsumerIndependent` holds the consumer's actual
snapshot while 100 newer frames arrive, requires its cells to stay unchanged,
and then requires the newest frame to reach the writer. Concurrent resize,
conflation, image lifetimes and zero-allocation warm frames have separate tests.

This separation costs three retained screen-sized buffers and another changed-row
copy. Three 200 ms samples of the existing 200×60 benchmarks measured a complete
unversioned handoff at 136–139 µs before and 174–180 µs after; one changed-row
handoff plus consumption at 1.93–1.94 µs before and 2.43–2.45 µs after. Both warm
paths still allocate zero bytes and objects. The added copy buys independent
producer/consumer lifetimes; these timings are not a claimed throughput speedup
or proof that all live stalls have disappeared. No ceiling was raised.

The actor's maintenance timer also used its scheduled deadline as the start of
work, charging a preceding blocked request to maintenance a second time.
`core.maintenance.wait` now retains that delay separately, with the same warning
and critical thresholds as actor work. Lifecycle advancement uses the actual
start time. The regression supplies a one-hour-old deadline without sleeping
and requires the delay to remain visible, not to become actor execution time.

The screenshot's older 551 ms frame coincided with a 101 ms process-wide GC pause
after a long system sleep; it has no sampled stack. On a copied 2,117-row session,
the existing connected archive journey measured 38.7 ms at open and 33.9 ms at
resize, and individually rendered rows were all below 10 ms. Thus large-Markdown
benchmarks do not establish that incident's cause. Native Git status on the
10,330-file checkout measured 49–61 ms and warm snapshots 52–53 ms with the
installed Git settings; the historical 4.2 s outlier remains unattributed.

## Opening a long session and sending at once (2026-12-06)

Measured on Windows with copies of one real session: 855 MB, about 14,500
transcript messages. The Windows capture script drives the installed shell
and records Enter. A loopback OpenAI-compatible provider records the first
arrival of each request's headers, before reading its body.

| Stage | Before | After |
|---|---:|---:|
| Open, settled (session RPC) | 1,396 ms | below the 1 s stall mark |
| Open, unfinished (session RPC) | 4,386 ms | 2,335–2,562 ms |
| First prompt after settled open, Enter to upload | 544 ms | 149–150 ms |
| First prompt after unfinished open, Enter to upload | 264 ms | 234–263 ms |
| Later prompts, Enter to upload | 71–89 ms | 65–89 ms |

Across three prompts on each copy, the retained wire prefix was byte-for-byte
identical. The full request bodies matched after masking only the new turns'
run IDs and timestamps. This checks the OpenAI-compatible chat wire, not a
hosted provider's cache counters.

`TestManyAgentsAcceptEveryPromptAtOnce` submits to 100 sessions in one
workspace over a single live core connection. A local provider holds every
response until all requests arrive. No submit was refused; p50 was 384 ms,
p95 was 580 ms and the last request arrived at 602 ms. These are command
burst to provider receipt timings, not key-to-paint or provider response time.

Resume reads transcript rows once per open in sequence order. For settled
sessions, the same read supplies the immutable provider identity in place
of the columns it replaces. Unfinished runs still verify the archive against
both stored transcript rows and immutable identities. Memory-mapped reads
reduce Windows SQLite page-read overhead without changing durability.
A settled root warms its own recovery-archive list on a read-only connection
in bounded chunks. Close cancels and joins that work before discarding cached
lists. The actor and wire now bound prompt admission independently of other
jobs. Collaboration reads share a read-only pool; writes remain isolated.

Three native Windows samples of `BenchmarkResumeWithUnfinishedRun` allocated
69.3 MB and about 166,000 objects per reopen. No allocation ceiling changed.

Opening the large transcript still performs work proportional to its size.
The shell's initial projection took 110–119 ms in these captures and still
raised an Update stall. An unfinished run still decodes and verifies the
archive on the open path. No thresholds changed.

## Reviving an interrupted run (2026-12-06)

On Windows, a copy of a 645 MB session with 13,215 transcript messages and
an unfinished run took 7.7 s to reopen. Resume now checks the archive's
immutable identities and verifies the stored transcript in bulk. It only
publishes missing transcript rows. Reopen took about 3.6 s on the same
copy; reading and decoding the large archive is still visible. The first
checkpoint after settling the parked run took 2.2 s before the restored
archive and in-memory transcript used the same display fields. It took
about 27 ms afterward; this measures checkpoint publication, not model latency.

`BenchmarkResumeWithUnfinishedRun` seeds 2,000 messages in a fresh session
and checks that resume retains the transcript and parked run. The old path
allocated about 111 MB and 497,000 allocations per reopen; the new path
allocated about 92 MB and 293,000 allocations on Windows at `GOMAXPROCS=2`.
The allocation gate allows 102 MB and 350,000 allocations per reopen.

The indexed root path holds the active context and unfinished suffix fixed.
`BenchmarkColdResumeArchivedHistory` compares 32 and 2,000 sealed messages:
9–11 ms and at most 101 KB for settled opens; 11–13 ms and at most 135 KB
for interrupted opens (Windows, 5 iterations, 3 samples, `GOMAXPROCS=2`).
Before indexing, 2,000 archived rows allocated 44 MB settled and 98 MB
interrupted. The gate uses the same ceiling for both archive sizes: 125,000
bytes and 1,200 allocations settled, 170,000 bytes and 1,800 allocations
interrupted. Large active provider requests still have their own cost.

The restored workspace opened copies of Tomasz with 14,437–14,502 sealed
messages in 129–185 ms (three cold samples per copy, excluding process
startup and the one-time database upgrade). The upgrade of those copies
took 8–11 s. Root chat starts from up to 128 stored rows before expansion
into display rows; the archived payload stays in SQLite until requested.
Windows terminal captures showed no UI stall on open. The first prompt
reached a loopback provider in 109–232 ms after Enter, and later prompts in
38–156 ms across settled and interrupted runs. This measures upload start,
not provider latency. All six saved request prefixes matched byte-for-byte.
Find still reads and searches archived painted text; projecting the complete
history off Update removed a 176–317 ms UI stall from that explicit read.

## Opening dense sessions and the Workspace panel (2026-11-28)

The dashboard showed "UI froze 1× (worst 48ms) — longest in frame paint after
shellport.ReplicaChangesMsg" and "Slow core requests: session.open — 1.5s". The
archived stall stack was `rendering.MatchLexer` inside `lexers.Match`: the first
paint of an opened session globbed chroma's thousand file patterns once per
distinct extension, about 2 ms each, on the UI goroutine.
`TestDenseArchiveJourney` ([validation](../guides/validation.md#dense-session-journeys))
replays four real sessions (2,201–4,255 rows, up to 1.1 GB) through a real core
and connected shell on a 12-thread i7-9850H. Scrolling the whole transcript,
the wheel, resizing, find, every Workspace page and tab switches stayed under
16 ms p95 (worst 14.6 ms, a page key). Only opening a session crossed the
budget, and the journey found no blocking call on the UI goroutine.

| Session open, worst frame (Update + View) | Before | After |
| --- | --- | --- |
| 2,973 rows, first open after start | 41 + 51 ms | 17–23 + 18 ms |
| 2,745 rows | 32 + 21 ms | 14 + 22 ms |
| 2,201 rows | 43 + 11 ms | 16–26 + 7–8 ms |
| 4,255 rows, 1.1 GB | 59 + 18 ms | 26–37 + 15–18 ms |

What changed, each measured on the same copies:

- `rendering.MatchLexer` replays chroma's matching walk over only the
  patterns that can match a name: the `*.ext` patterns of its extension (with
  or without a backup suffix) and the 81 other patterns, in chroma's order and
  with chroma's own test and priority sort. It agrees with `lexers.Match` for a
  name derived from every registered pattern
  (`TestMatchLexerAgreesWithChromaForEveryPattern`). A name without an
  extension, such as a folder or `Makefile`, took 2 ms and takes 13 µs
  (`BenchmarkMatchLexerDistinctNamesWithoutExtension`). The cold first view of
  the 2,973-row session fell from 29–31 ms to 16–17 ms, the same as a warm one.
- Glamour's code blocks memoize chroma's lexer lookup by fence language
  (`third_party/glamour/CRUDE.md`). An unlabeled fence asked `lexers.Get("")`,
  which globbed every pattern twice on each render: a two-fence message took
  3.6 ms and takes 0.65 ms (`BenchmarkMarkdownUnlabeledFence`).
- A sync derives tool eligibility (each command result is a JSON document:
  1,251 results took 25 ms on one core) and parallel batches on several cores
  while Update waits (`derivePerMessage`); results are installed on the UI
  goroutine and a sync parses each batch once, not once for command evidence
  and again for flattening (`TestBulkSyncGroupsLikeIncrementalSync`).
- A plan row asked whether a later plan replaced it by parsing every later
  plan message on each render. The answer is now derived once per transcript
  change, with plan IDs memoized by content.
- Local History reads the timeline's manifests in batches of 8 on several cores:
  the first `history.events` after a restart (55 points, 84 MB of manifests)
  took 1.5 s on one core and 0.6 s after.

Still open, measured: a first view renders the visible Markdown with glamour
(about half of its 16 ms) and the Update that installs a 4,255-row history
takes up to 37 ms; both stay under the dashboard's freeze limits (33 ms paint,
50 ms Update). See [reviving an interrupted run](#reviving-an-interrupted-run-2026-12-06)
for the separate core-open and first-submit measurements.

The Workspace panel's Overview jumped to its top on every refresh: while the
core read the totals, the page reported its loading height, and the scroll
model clamped the offset. A refresh now keeps the previous totals, their
height and the reader's place, and the heading says "updating…"
(`TestOverviewRefreshKeepsTotalsAndScroll`).

## Prompt send in dense sessions and dashboard false alarms (2026-11-27)

The Performance archive of a 66,000-second Windows core showed every
`agent.submit` at 1.1–2.0 s (`storage.session` 1.4–2.6 s: "Prepare and write"
0.7–1.0 s, then "Commit" 0.7–0.8 s) in a 908 MB session with 4,800 messages.
Each human message started a recovery incident whose archive held the whole
history (122 MB of JSON in that session); per-incident lists wrote it again on
every send and deleted it when the turn ended. Child agents mirror their
checkpoints into the same parent database, so the composer waited behind them
too. The rounds' archive also began with the request's system prompt, which
admission's archive lacked, so the first round checkpoint of each turn wrote the
whole archive a second time.

Recovery lists now belong to the runtime agent and a new incident extends them
([run recovery](run-recovery.md)). `BenchmarkNewTurnCheckpoint_2000Msgs`
(windows/amd64, i7-9850H, `-benchtime=10x`): 920–981 ms, 70.9 MB and 71,600
allocations before; 3.2–3.9 ms, 3.35 MB and 490–527 allocations after
(ceiling 4,000,000 B / 590 allocations). On a copy of the 908 MB session, a
warm admission checkpoint takes 2–5 ms. A list the process does not remember
is compared with its rows instead of being written again: 444 ms for the same
session when the rows match. The first turn after a restart usually still
stores the archive once, because the resumed archive lacks the hidden context
messages of the live one. Steady-state tool rounds are unchanged
(`BenchmarkRecoveryCheckpoint_2000Msgs` 357–359 allocations).

An append-only context checkpoint can reuse the unoccupied end of the last
committed message array. The cache transfers that capacity once under its lock;
readers keep immutable prefixes, returned slices are independent, and rollback
clears temporary references. At the same Linux iteration counts as the failed
v0.9.9 verified run, append (1,573 rounds) fell from 2.44 to 1.55 MB/op,
recovery (2,029 rounds) from 2.61 to 1.86 MB/op, and new-turn checkpoints
(840 rounds) from 4.22 to 2.70 MB/op. History, test workloads and ceilings did
not change.

Two dashboard findings were false. A latency percentile is its histogram
bucket's upper bound, so "Frame handoff waits: 1.0ms p95" meant at most 1 ms,
under the 1 ms threshold; percentiles now cross a threshold only above it.
Compaction, model-written commit messages and Git transfers wait for a model or
a remote server, and a 30–110 s compaction read as "Slow core work"; they are
timed in `core.requests.remote` and `link.requests.remote` without thresholds.
The same tables record `remote.access.watch`: it waits for a change or
cancellation. A 5.7 s watch produced a false slow-request alert. A local
pairing test reproduced this on both sides of the link. Remote access reads,
pairing actions and revocation still use the local latency thresholds.
Requests that run `git` (`git.*`) use the limits of `git.commands`: a status read
of a repository with 5,000 files takes 100 ms in `git` itself, and the general
100 ms limit kept the panel yellow.
`storage.session` now saves its operation labels, so archived stalls name the
write. Still open: a single offscreen assistant message whose Markdown takes
50–340 ms to render is materialized on the UI goroutine during `View`, inside
the 4 ms budget's first item (`materializeOffscreen`), and shows as "UI froze".

## Dense child panes and retained surface fills (2026-11-25)

`BenchmarkDenseChildPaneUpdate` measures a warm compact child's sync and first
paint after a text append or a completed command. The history has 100 expanded,
syntax-highlighted Go diffs and 100 settled commands with 512 output lines
each. The third case puts this child above 2,000 parent messages and advances
the blink phase before exporting the actual parent row snapshot at 80×24.
The new result arrives for an existing call; input delivery and restoring
that call for the next iteration are outside the timer.

| Stage | Before, ns/op | Before, B/op; allocs/op | After, ns/op | After, B/op; allocs/op |
|---|---:|---:|---:|---:|
| Streamed text | 51,908,640–167,914,290 | 17,560,255–17,565,723; 37,283–37,287 | 48,240–1,225,400 | 8,632–8,633; 59 |
| New command result | 52,435,060–185,997,280 | 17,771,886–17,776,830; 37,226–37,232 | 489,210–1,835,810 | 225,768–226,314; 99–100 |
| Offscreen result and blink, through parent export | 55,227,250–75,997,500 | 17,786,965–17,793,604; 37,281–37,288 | 497,640–722,070 | 264,355–264,880; 164 |

Native Windows/amd64, Go 1.27.4, i7-9850H, `GOMAXPROCS=2`, five runs of ten
updates per case. Both cohorts ran in the shared checkout based on development commit `8bd24c58`
(published counterpart `4796fa33`);
the after cohort had the per-message cache but not the later pending-syntax
notification. All diffs in this fixture fit the synchronous lexer budget.
Other builds ran on the workstation. The gate limits bytes and allocations,
not timing. The compact renderer now uses the sync's changed
IDs and retains the two dot shapes only for animated rows. A text delta does
not rebuild tool blocks. A geometry change can still move the later blocks'
line offsets; it does not reparse their results. Source replacement and width
changes still require a new layout. These are projection measurements, not
terminal writes or live outlier measurements.

`BenchmarkDenseChildPaneSync` uses the tick's unchanged-source sync entry point
with four warm children, 2,000 messages plus one active tool per child. It
retains its zero-byte, zero-allocation path; it does not measure initial
hydration, applying a new delta, or a presented frame. The live stack was
sampled at the source-version check, so it does not establish transcript work.

`BenchmarkDenseChildPanePaint` alternates the activity phase on the same four
compact panes. The header now reads the last retained row instead of exporting
the transcript. A compact pane retains settled tool rows and the alternate
ink for active rows. Phase changes keep row positions and settled spans; a
source or geometry change rebuilds the affected projection. The dense
regression requires both dot shapes, retained settled rows, and the new source
at the bottom after a transcript update. Three native Windows samples
went from 10.93–12.72 ms, about 11.82 MB and 71,536–71,538 allocations to
16.4–20.4 µs, 11,967 B and 92 allocations. The allocation gate adds only
limited headroom; existing ceilings remain unchanged.

`BenchmarkFillRectDenseSpans` clears a retained 160×48 grid across both edges
of wide cells. Restoring the prior grid is outside the timer. The old scan
blanked each complete grapheme before immediately overwriting its cells.
`FillRect` now clears only the uncovered columns of crossing spans and copies
from its first filled row, without scratch allocation. Three Windows runs
measured 115.6–118.6 µs before and 15.0–16.5 µs after. A regression checks
wide-span integrity, styles and link removal at both edges. These are paint
stages, not terminal write or screen latency. No earlier ceiling was raised.

`BenchmarkFillTerminalArea` covers the shared UI helper with a 200×50 terminal
inside a 208×65 shell. It used to write the whole background cell by cell
even though the surface already handles clipped fills and repairs crossing
graphemes. On Linux amd64 (i7-10750H, `GOMAXPROCS=2`, three 1,000-iteration
runs) the same fill took 70.6–84.8 µs before and 14.1–14.2 µs using the
surface operation. Both used zero allocations. This isolates the background
fill, not end-to-end keyboard latency.

`BenchmarkModelPickerCursor` moves the selection and paints the shared
92×15 model dropdown with 500 priced models. The form now compares the
choices with its retained rows before building a replacement list. Three
250-iteration Linux runs on the same machine measured 126–131 µs, 204,688–9 B
and 508 allocations before, and 92–94 µs, 73,808 B and seven allocations
after. The gate covers cursor movement, not filtering or fetching the catalog.

`BenchmarkModelPickerNarrowCursor` uses the same 500 choices with long names
at 46×15. Preserve the beginning and end of clipped identifiers. On Linux
amd64 with `GOMAXPROCS=2`, keeping every grapheme in a temporary slice took
61,872 B and 68 allocations per move. Finding the two byte boundaries in one
forward walk after measuring width used 41,208 B and 13 allocations in three
1,000-iteration runs. The gate allows 49,450 B and 16 allocations. The
92×15 case still uses 73,808 B and seven allocations.

## Whole-file search previews (2026-11-24)

`BenchmarkWholeFilePreviewViewport` paints a mounted 120×40 search window with
100,000 source lines and 1,000 results. Checking all results at each painted
cell took 1.39–1.55 ms. Selecting the candidates for each visible row once
brought that to 214–217 µs in three native Windows runs. The benchmark excludes
file transfer and initial indexing: those happen off the UI thread for the
selected file, not for every result. This is not a cold-open latency claim.

## MCP request preparation (2026-11-24)

`BenchmarkPrepareConnectedToolCatalog` measures a live catalog of 48 tools,
without network calls during measurement. Building an agent request used to
assemble a Settings snapshot, read secret names and re-encode the same schemas.
Using the request catalog directly reduced three native Windows runs from
1.31–1.38 ms and 995–996 allocations to 33–34 µs and 66 allocations. This is
local preparation time, not network latency or provider cache billing.

## Chat row painting (2026-11-24)

A saved 87 ms `ui.view` sample led through `paintMessageRow` to grapheme width.
Another sample (117 ms) was in the cell writer. The streaming-frame CPU profile
put 40% of the time in a second pass over trailing spaces. Row bounds come from
the viewport and pane gutters, not from the text: the logical painter now clips
the spans and owns padding and selection before bidi arrangement. The shell does
not measure the row or paint its padding again.

On this Windows machine, four runs of `BenchmarkChatStreamPaint_80x24` went
from 95.8–98.8 µs to 56.0–59.2 µs. At 120×40 they went from 241–243 µs to
143–145 µs. Both stayed at three allocations per frame. These are local timings,
not proof every archived UI stall has disappeared. No gate was relaxed.

## Activation progress and renderer contention (2026-11-23)

A Windows shell recorded a 572 ms `ui.present` stall waiting on `viewMu` and
an approximately contemporaneous 601 ms `render.flush`. These are wall times.
The old aggregate includes diffing, lock ownership and output; it does not
prove the console write took 601 ms. New `render.snapshot` observations time
only the writer's hold of the producer snapshot lock; `render.write` times
only the output write. Slow zero-byte passes remain observable without
changing the display pacer's last nonempty output cost. Slow context publication
stages retain their code-defined stage names, not paths or request content.
A provider taking seconds or an asynchronous gopls request near its deadline is
not itself evidence that the UI blocked for those seconds.

With a 200×60 direct surface and one changed row, the writer formerly compared
all cells while holding the producer lock. The renderer now accumulates rows
written across unconsumed deltas; resize, text surfaces, images or an unproven
base still require full comparison. `BenchmarkConsumeOneChangedRow` measured
105–117 µs before and 2.28–2.38 µs after, zero allocations in both, over three
250 ms runs on the local i7-9850H. This measures the repeatable critical section,
not a promise that a 572 ms live stall disappeared. Capture live stalls on the
new build before attributing further work or changing budgets.

The jobs deck uses the shared clock at the next 160 ms arc boundary when it is
visible. It does not request the 16 ms streaming cadence, and a hidden deck
requests no animation. Measured fill changes only with byte counts. Columns
measure mounted rows, and animation uses their retained status text; progress
digits reserve a fixed width.

On native Windows, the three-row `BenchmarkBackgroundJobsAnimationPaint` moved
from 39–41 µs and 19 allocations to 34–36 µs and 13 allocations per paint (three
250 ms runs, i7-9850H). `BenchmarkJobAnimationTick` still allocates zero bytes
with 200 retained jobs between elapsed-second and expiry boundaries.

`BenchmarkLongCommandPreview` (512 escaped script lines) keeps ordinary
partial-input decoding at 117–120 µs. A trailing unfinished escape takes about
142 µs versus 110–112 µs for the old raw fallback: a bounded prefix decode
supplies the already decoded text. If the visible operand is unchanged, the
stream publishes no preview event for that fragment, so it does not trigger
transcript reflow.

## Per-tick allocation and frame handoff (2026-11-22, second pass)

The panel still showed "UI froze" on `viewmodel.TickMsg`, 21 ms GC pauses and
35 ms frame handoffs after the first pass. The local-port Update + View benchmark exposed a separate allocation hotspot:
Trust reads cloned all settings and the language catalog. Connected shells use
the remote settings projection, so this benchmark does not attribute the live
40 ms paint stall or the process-wide GC maximum to those reads.

| Benchmark (i7-9850H, 160×48, 200 messages) | Before | After |
|---|---|---|
| `BenchmarkIdlePresentedFrame` (Update + View per tick) | 1.22 ms, 1.23 MB, 9,590 allocs | 0.17 ms, 5.6 KB, 146 allocs |
| `BenchmarkAnimatedPresentedFrame` (16 ms clock, one recovery row) | 1.22 ms, 1.23 MB, 9,590 allocs | 0.17 ms, 5.6 KB, 146 allocs |
| `BenchmarkDirectAnimationFrame` 200×60, one changed row | 0.31 ms (full snapshot) | 0.20 ms (changed rows only) |

- `Workspace.EffectiveAnalysisSettings` reads Trust from the workspace overlay
  and root binding only. It shares `boundAnalysis` and
  `setting.WorkspaceAnalysisChoice` with the complete merge, and a test proves
  both reads agree in every Trust state.
- The renderer snapshot copies only rows that changed since the generation it
  holds (`uv.DeltaSurface`). Any other state (unknown copy, resize, frame in
  progress, malformed row) redraws the full snapshot.
- `BenchmarkIdleTick_200Msgs` calls `handleTick` directly and could not see
  dispatch cost. The two presented-frame benchmarks run the real Update and
  View and are now in the bench gate.
- The tick rate did not change. The 16 ms streaming clock and 400 ms idle
  clock are as before.
- The Performance panel retains the original thresholds, maxima, core work
  and shell round-trip evidence. The samples are not paired across processes.
- `git status --porcelain=v2 --branch` returns working-tree state and exact
  upstream counts together. A snapshot no longer needs a separate `rev-list`
  or a second authority for tracking refs. Ten warm reads of the repository
  (9,832 index entries, 160 changes) took 93–106 ms, median 100 ms. These are
  service measurements, not shell round-trip times. Status still reads disk.
- The tide paint benchmark on this machine at GOMAXPROCS=2 measured
  12.5–14.8 μs before and 7.6–7.8 μs after skipping blends outside the crest.
  Three 250 ms samples establish local cost, not actual T470 latency.

## Windows shell and core investigation (2026-11-22)

The native shell archive showed an 8 ms UI-update p99 on both compared builds
but maxima of 473 ms and 1.18 s. One live five-minute window attributed the
longest update (174 ms) to a tick. These aggregates do not identify which
function caused any individual stall.

| Repeatable workload | Before | After |
|---|---|---|
| Read the connected footer count and toast, 153 retained notices | 96 KiB and two allocations per frame | No allocations; expiry still uses the current time |
| Refresh tick with 153 notices and the panel closed | 507 KiB, 984 allocations | 400 bytes, 13 allocations |
| Prepare a recovery snapshot of 2,000 messages (before SQLite) | 6.06 MB, 4,027 allocations | 1.89 MB, 24 allocations |

The connected shell derives footer facts from the installed status revision.
Hidden workspace panels no longer rebuild their rows on the one-second refresh;
opening a panel projects the latest data. Trust and desktop presence read the
effective settings without constructing a Settings form. Before the change,
three such form reads with 12 accounts allocated about 990 kB and took 1.24–1.27 ms.
The replacement reads allocated zero bytes in all three samples.

On the 9,832-file development checkout with normal Git settings, seven warm
`GitService.Snapshot` reads had a median of 264 ms before the change and 169 ms
after. Fresh worktree status, refs, upstream counts and operation markers still
require work. Only a successful walk of immutable commit history is reused
by HEAD hash, and the already-open worktree supplies its private Git directory.
These are local samples, not a latency guarantee.

**Performance → Services → Context publication stages** separates transaction
start (including connection wait), preparation/writes before commit, and the
commit itself. The existing session-write total and warning thresholds remain.
A steady-state SQLite recovery checkpoint took about 2.5 ms here; this does
not reproduce the 385 ms live outlier. The disk-coverage finding applies to
the core host that measures the data folder; a missing shell CPU or memory
sample is still reported. Provider first-output time remains a separate measure.

## Mixed-direction editor pan

`BenchmarkEditorMixedDirectionPan` alternates horizontal wheel events and
paints a 90-column editor over the middle of an already resolved line. Both
64 and 2,048 repetitions of the same mixed-script fragment measured 194 B
and 13 allocations per wheel plus paint in three 200-iteration Linux samples.
Both use the same 240 B / 15 allocation ceiling. This is a warm pan, not
cold paragraph analysis or native frame latency.

On 2026-12-10, the language detection cache pushed both cases to 242 B and
15 allocations. An allocation profile pointed to the string key rebuilt for
fold and indentation facts. Comparing the catalog, path and language
identities directly restored both cases to 194 B and 13 allocations in
three one-second runs on Ubuntu WSL amd64 (`GOMAXPROCS=2`). The ceiling is
unchanged.

## Mixed-direction chat documents

`BenchmarkMixedMarkdownLayout` uses an 80-column document with Persian prose,
English identifiers, quoted text, lists and tables. It measures reflow (parse,
wrap, bridge, arrange) separately from arranging already-retained rows.
`BenchmarkMixedMarkdownStreamingBlink` re-renders the active streaming message,
including its header, incomplete paragraph and cursor. Three Linux/amd64
samples on the same i7-10750H with Go 1.27.4 and `GOMAXPROCS=2`:

| Stage | Before (`f7209e22`) | After |
|---|---:|---:|
| Reflow | 6.75–7.38 ms, 2.10–2.11 MB | 2.87–3.37 ms, 1.11–1.12 MB |
| Retained arrangement | 44.8–47.6 µs, 156 allocations | 0.63–0.70 µs, zero allocations |
| Streaming cursor re-render | 71.3–82.2 µs, 128 allocations | 9.1–10.1 µs, 30 allocations |

These are projection costs, not terminal frame latencies. The bench gate
enforces each stage's allocation ceiling independently. Neither a fast warm
paint nor a fast cursor tick excuses a cold reflow regression.

## Errand suggestions (2026-11-18)

The Performance dashboard lists these **Errand suggestions** series on
the **Services** tab.
The core records request stages in microseconds. Thresholds below are in
milliseconds. When a series has no explicit stall threshold, it uses Critical.
Reused answers, including cached answers and follow-up changes, record only
the core total.

| Owner | Series | Measures | Warn | Critical | Stall |
|---|---|---|---:|---:|---:|
| Core | `suggest.context` | Collect and select the request context. | 5 | 20 | 20 |
| Core | `suggest.ledger` | Reserve tokens and start the request's charge against the hourly limit. | 5 | 50 | 50 |
| Core | `suggest.first_byte` | Start of the provider call to the first text in chat, or the return of a fill-in-the-middle response. | 300 | 1,000 | 5,000 |
| Core | `suggest.model` | Start of the provider call to the end of the answer. | 500 | 2,000 | 10,000 |
| Core | `suggest.check` | Check and select changes before returning them to the shell. | 2 | 10 | 10 |
| Core | `suggest.total` | Request to core answer, including reused answers. | 300 | 1,000 | 10,000 |
| Core | `suggest.index` | Gauge: estimated bytes for all live workspace text indexes. | — | — | — |
| Shell | `suggest.visible` | Key or request to the shell showing the change. Includes any wait for the completion list. | 300 | 1,000 | 10,000 |
| Shell | `suggest.shown` | Count of shown changes. | — | — | — |
| Shell | `suggest.accepted` | Count of changes taken in whole or in part with an acceptance key. | — | — | — |
| Shell | `suggest.typed` | Count of changes typed in full without partial acceptance. | — | — | — |
| Shell | `suggest.dismissed` | Count of changes dismissed with Esc. | — | — | — |
| Shell | `suggest.outcomes` | Table: count and time from showing a change to each outcome, grouped by outcome and context source. | — | — | — |

The table counts the same change under each listed source. The result's
`Sources` lists the optional context sent with a chat request: recent edits,
problems, completion list or related code. Fill-in-the-middle sends no optional
context. A reused next change lists follow-up. The shell also records code at
the caret for every change. These rows do not attribute an outcome to any one
source.

`suggest.visible` ends when the shell installs the change for the next frame.
It does not measure terminal paint or flush. The 300 ms median time to a visible
suggestion is a target, not a gate. It still needs repeated measurement on a
real connection.

`BenchmarkRelated` measured lookup in an index with 2,000 files and 120 lines
per file. On Windows (i7-9850H, Go 1.27.4, `-benchtime=2s -count=3`), the three
runs took 117,610 / 125,997 / 147,779 ns/op. This is lookup time after the
initial build, not suggestion latency.

## Chat file-link interaction (2026-11-17)

The existing Markdown parse recognizes source references without filesystem
work. Links retain their action in the cached projection; clicks use the same
row-start index and bidi hit mapping as selection, not a transcript scan.
Linux amd64, i7-10750H, Go 1.27.4, GOMAXPROCS=2, three 200 ms samples measured
`BenchmarkDenseFileLinkHit` (complete press/release) at 0.42–0.54 µs for both
100 and 20,000 messages, with no allocations. Source-reference parsing measured
0.34–0.36 µs with no allocations. The gate retains those zero-allocation
ceilings. These are local interaction costs, not disk-open or terminal latency.

## Right-to-left arrangement (2026-11-17)

Every label passes the right-to-left check; left-to-right text never builds a
layout. `BenchmarkWriteStringLeftToRight` (mixed ASCII, symbols and CJK) and
`BenchmarkWriteStringRightToLeft` (a Persian label hitting the arranged-line
cache) both allocate nothing; their ceilings are 0 B/0 allocs and 16 B/0
allocs (pooled scratch after a GC).

The editor first asked for each painted row's line geometry a second time to
decide whether the row needs arranging. `PieceTable.Line` copies the line, so
dense editor frames gained one allocation per row (`EditorOrientation`
83 → 123 allocs/op). The arrangement now remembers, per line text, whether the
line can reorder, and line geometry reads a buffer view instead of a copy.
Native Windows, GOMAXPROCS=2, before the bidi work → now: `EditorOrientation/200`
83 → 43 allocs, `WrappedEditorWorkload/200` 36 → 12,
`SemanticEditingDense/semanticfalse/paint` 141 → 101,
`MultipleCaretStages/1/paint` 133 → 93 allocs/op.

## Find in Files scan and navigation (2026-11-16)

The user reported slow project search. The real checkout reproduced 5.69–6.08 s
per query (`direction is`, `ProjectSearch`, `noSuchStateMachine`), with
4.13–4.16 million Go allocations. CPU profiles put most work in case-insensitive
regexp scanning and repeated fuzzy term preparation/token scans, not file I/O.

Literal matching now uses pinned `strcase` v0.0.6 for allocation-free Unicode
simple-fold search and `strings.Cut` for case-sensitive search. The shared matcher
retains original byte spans, whole-word checks and the regexp path for regular
expressions. Regressions compare against Go regexp and exercise every Unicode
simple-fold pair. Fuzzy queries compile once per project scan; fzf V1 rejects
impossible whole-line candidates before the unchanged token/V2 scoring path.
One bounded borrowed scratch buffer serves each match; returned positions remain
detached. Files without hits are not line-indexed after discovery capacity fills.
Exact hits still lead and are not displaced by the discovery limit.

Linux amd64, Go 1.27.4, i7-10750H, GOMAXPROCS=2, three one-iteration samples:

| Workload | Before | After |
|---|---:|---:|
| 512-file fixture, absent query | 154–177 ms; ~74,565 allocations | 15.5–18.8 ms; ~7,970 allocations |
| Same fixture, rare late exact hit | 157–161 ms; ~74,550 allocations | 75.5–82.0 ms; ~7,965 allocations |
| Same fixture, full suggestion set plus late exact hit | 116–131 ms; ~36,520 allocations | 17.7–18.3 ms; ~20,015 allocations |
| Real checkout, three representative queries | 5.69–6.08 s; 587–644 MB | 0.82–0.95 s; 515–517 MB |

These are uncached scan measurements with warm filesystem caches, not key-to-screen
latency or resident memory. The shared 120 ms query debounce remains. Reproduce the
checkout measurement with `CRUDE_SEARCH_BENCH_ROOT` and
`BenchmarkSearchProjectRepository`; `BenchmarkSearchProjectDense` is reproducible
without that checkout.

Result rows now reconcile only when their source structure changes, not on every
selection or layout. Three 200 ms samples of `BenchmarkProjectSearchSelection`
with 1,000 results improve from 0.624–0.653 ms / ~279.6 KB / ~6,970 allocations to
0.123–0.128 ms / ~53.5 KB / ~703 allocations. Preview and selection still update
on every action. Clearing/replacing results closes the old preview.

New Linux-only scan and navigation allocation ceilings have approximately 20%
headroom. Other operating systems have no measured baseline for these new cases.
Existing limits remain unchanged.

## Background command reveal (2026-11-14)

`BenchmarkDenseCommandReveal` measures explicit expansion/reveal plus collapse,
with the row export after each operation, in a fully hydrated 4,000-row
conversation. It does not measure provider work or terminal scanout. A
regression separately checks that a hidden activity leaf is visible in the
first export after a width change, without rebuilding the transcript groups.

Three 100-iteration Linux amd64 / Go 1.27.4 runs on i7-10750H with
GOMAXPROCS=2 measured 0.622–0.690 ms, 1,241,009–1,241,180 B and 143 allocations
per expand/collapse pair. Other validation commands were active. This is a new
warm baseline, not a before/after speedup claim. The new allocation ceiling is
1,500,000 B / 175 allocations, with about 20% headroom. No existing ceiling
was raised.

On Windows amd64 with Go 1.27.4, changing a command row's height copied the
entire borrowed message-row slice twice per pair. Reusing the slice for
height-only changes keeps the line-map rebuild and the first visible frame
intact. Three 100-iteration runs dropped from a reproduced 1,570,858 B and
145 allocations per pair to 145,247–145,253 B and 141 allocations. The
allocation ceiling stays unchanged.

## Completion source normalization (2026-11-12)

`BenchmarkCompletionNormalization` measures the workspace's original completion
response parser and source-coordinate normalization, not editor input or a
presented frame. The previous implementation revalidated and rescanned the
entire immutable source for every row and UTF-16 endpoint. A source index now
validates once, indexes line starts and uses sparse UTF-16 checkpoints on long
lines. The original strict column resolver still owns each final lookup.

On Linux amd64, Go 1.27.4, i7-10750H, GOMAXPROCS=2, three sequential 300 ms
runs measured the unchanged benchmark against the original and indexed code:

| Source and rows | Before | After | After Go allocations |
|---|---:|---:|---:|
| 20,000 lines, empty answer | 189–191 µs | 188–190 µs | 704 B, 9 |
| 40 lines, one row | 11.8–12.4 µs | 11.0–11.2 µs | 5,469–5,470 B, 67 |
| 20,000 lines, 128 rows | 107.3–110.8 ms | 1.83–1.87 ms | 698,955–699,107 B, 6,699 |
| 262 KiB line, 128 rows | 171.7–186.9 ms | 1.98–2.11 ms | 655,623–655,725 B, 6,710–6,711 |

The extra index allocation is bounded by the source length and is released with
normalization. Empty answers still validate the cursor but skip indexing. The new
allocation ceilings use approximately 20% headroom; no existing ceiling was raised. Timing is not machine-gated. A separate source
regression checks exact original UTF-16 ranges and surrogate refusal on a large
Unicode document. These results do not establish provider or terminal latency.

## Highlight source and projection (2026-11-12)

`BenchmarkHighlightNormalizationLongLine` and `BenchmarkOccurrenceProjectionLongLine`
measure a 64 KiB line with 128 UTF-16 ranges near its end. The first measures core
normalization; the second measures installation in the editor, not provider or
terminal presentation latency. The original code rescanned the whole line for
each endpoint. Normalization now prepares the shared strict source index once;
editor projection orders endpoints by line and walks its shared grapheme/tab
geometry once per line. No wire schema or source authority changed.

On Linux amd64, Go 1.27.4, i7-10750H, GOMAXPROCS=2, a single before sample and
two five-iteration after samples taken while other tests were active measured:

| Stage | Before | After | After Go allocations |
|---|---:|---:|---:|
| Core normalization | 25.57 ms | 1.45–1.47 ms | 348,006–348,009 B, 6,843 allocs |
| Editor installation | 153.64 ms | 0.59–0.62 ms | 314,838 B, 28 allocs |

These samples are a diagnostic comparison, not a latency guarantee or a
presented-frame measurement. The allocation gate adds ceilings with roughly 20%
headroom for these two workloads. No existing ceiling was raised.

## Inlay reader layout (2026-11-11)

`BenchmarkInlayReaderStableLayout` measures a warm measure/layout pair for the
popup's chosen size, with short and 1,200-line tooltips. Before the two-width
wrap cache, two 200 ms Linux amd64 / Go 1.27.4 runs at GOMAXPROCS=2 measured
1.48–1.50 µs, 256 B and 16 allocations for a short reader, and 0.839–0.855 ms,
153,728 B and 4,812 allocations for the long reader. The two widths are the
reader body and its scrollbar-reserved width.

Three 300 ms runs after the fix measured 0.53–0.88 µs and zero allocations for
both cases. Other tests were running during these measurements. These are layout
measurements, not painted-frame or terminal-presentation latency. The allocation
gate records zero for both workloads; no existing ceiling was raised. A separate
regression verifies both widths invalidate when content or the terminal profile
changes, rather than turning the cache into stale geometry.

A separate temporary probe times installation of selected detail and its first
measure/layout, including literal escaping and original JSON validation. Three
300 ms runs on the same host, while other tests ran, measured 3.79–4.02 ms for
1,200 Unicode tooltip lines and 6.30–6.70 ms with 1,800 lines plus one near-1 MiB
original object. A combined valid fixture with 32 tooltip parts and two near-1 MiB
JSON objects measured 10.13–10.77 ms and about 2.60 MB / 42,382 allocations.
These are single-operation timings, not end-to-end presented-frame latency or a
platform-independent ceiling. The benchmark's first overlarge top-level tooltip
was rejected by the existing per-field bound and is not included in these figures.

## Source-aware chat wrapping (2026-11-13)

The first source-aware copy projection exceeded the existing dense width-commit
ceiling: 604,185 B / 2,978 allocations against 455,000 B / 2,180. An exact heap
profile traced the excess to narrow plain-text fallback rows, not Markdown
parsing: wrapping rebuilt strings, paint rebuilt rows, and each row's plain-text
mirror copied them again.

`WordWrapRanges` now publishes byte boundaries from the existing word/grapheme
segmentation. `WordWrap`, composer rune starts and native row wrapping all derive
from those same boundaries. Source rows slice their immutable text and use one
owned, capacity-fenced row/span slab per render; this is not a retained fixture
or a cache that skips reflow. A single-span `PlainText` needs no string copy.
A temporary before/after probe compared 8,692 deterministic wrap and rune-start
cases (including repeated spaces, ANSI, CJK, combining text and emoji); all were
byte-identical. The permanent source-offset and selection regressions cover
repeated text, partial tabs, soft wraps and wrapped table-cell ownership.

Three sequential one-second Linux amd64 / Go 1.27.4 runs at GOMAXPROCS=2 measured
443,914–445,707 B and 848–904 allocations for the unchanged
`BenchmarkDenseChatWidthCommit_500HeavyMsgs`, at 0.506–0.535 ms per commit/first
shell frame. This does not measure terminal scanout. The allocation ceiling and
benchmark workload are unchanged; mutation/presentation still execute in full.

### Rich paragraphs at the real document width

Using the full document width brought the dense resize fixture through rich
Markdown instead of the former narrow plain-text path. After compact row
storage, the unchanged commit benchmark still cost 4.04 MB and about 23,090
allocations. Profiles located the cost in rebuilding source annotations,
restyling the same paragraphs, and bridging the wrapped ANSI again.

The renderer now keeps a bounded working set of prepared paragraphs keyed by
message identity, source, and presentation configuration. A width commit
calculates fresh line breaks with the same x/ansi wrapper as Glamour, then
slices the prepared spans, retaining styles, links, and semantic copy ranges.
The layout uses the full document box and the existing bidi arrangement.
The cache holds no wrapped rows or previous widths. Structured documents
such as tables, quotes, and fenced code still use the full Glamour layout.
Theme, conversation, and terminal-width calibration changes invalidate the
prepared source.

Three 500 ms runs of the unchanged gate (Linux amd64, Go 1.27.4,
`GOMAXPROCS=3`) measured 0.831–1.155 ms, 339,363–339,525 B and 1,251–1,256
allocations per commit, below the 455,000 B / 2,180 ceiling. A temporary
probe drove the same sidebar gesture in one direction and asserted that
each release committed a new chat column count. Three runs of 14 first-visit
widths measured 0.763–0.918 ms, 332,628–332,851 B and 1,217–1,224 allocations
per commit. This measures cold width layout of already loaded source, not
first display of a new message or terminal scanout.

## Dense editing stage isolation (2026-11-13)

The previous allocation gate reproduced failures in semantic-enabled mutation
(276 objects against 237) and single-caret mutation (1,689,380 B against
1,660,000 B). A heap profile showed source/lexer jobs from the preceding off-timer
paint/Undo overlapping the next measured operation. The dense stage benchmarks
now join the real source job at their off-timer preparation boundaries and during
cleanup. The edits, paints, document sizes, assertions and existing ceilings remain
unchanged. Syntax preparation keeps its separate benchmarks. This correction
isolates the stated stage; it is not a claim that background analysis is free.
The native Windows sweep also exposed semantic benchmark fixtures that were only
closed after all calibration runs. Each calibration now closes and joins its own
editor before the next run. The shared inlay fixture uses the same joined cleanup.
After a key in paint-only preparation, the fixture now drains the real
`SyntaxCommand` path and waits for that source. `HandleEvent` alone did not admit
the replacement job: joining a nonexistent job let Render start source work
inside the paint allocation sample. The real shell drains this command after
input. Syntax preparation remains separately measured; these paint-only samples
do not establish key-to-presented-frame latency.

For off-timer source restoration, only an already admitted job is joined.
Starting a new complete parse after
every off-timer Undo changed the preparation workload and made the benchmark take
minutes, so it is not used. Stable paint installs its immutable provider snapshot
once: reinstalling the same full token set before each frame measured neither a
stable state nor a meaningful wall-clock workload.

After that boundary correction, three native Windows 100-iteration samples
consistently reported 221 objects for semantic-off paint (limit 209) and 213 for
single-caret paint (limit 212). An exact object profile attributed per-line
allocations to the lexical lookup cursor escaping through the returned semantic
lookup closure. The shared projector now keeps its semantic cursor on the stack
and calls lexical fallback directly; it adds no cache or second color path.

Three more 100-iteration samples on Windows amd64 / Go 1.27.4, GOMAXPROCS=2,
measured semantic-off/on paint at 141 objects and about 251.5 KB, and
1/32/256-caret paint at 133/166/429 objects and about 255.1/256.6/261.6 KB.
Every sample passes its existing byte and object ceilings. Other tests ran
concurrently; these are grid allocation measurements, not presented-frame latency.
The initial complete allocation sweep failed before these corrections. Only its
failed paint and recovery workloads were repeated after the corrections; this
is not a fresh pass of the entire allocation script.

The snippet typing + first-paint benchmark also joins that frame's admitted job
between measured keys. Joining only the initial job left a later cancelled parse
overlapping the next sample (1,970 objects against the unchanged 1,320 limit).
Three isolated dense 64-mirror runs after the boundary correction measured
383–386 objects and 2.56–2.60 MB; keys, source, mirrors and first paints still run
inside the timer. Full source preparation completes outside this stage, not in a
suppressed or fake worker.

A later Linux handoff run exposed the remaining same-frame overlap: an 8-mirror
key/grid sample reached 1,394 objects against 1,110 while Render admitted a lexer
inside the sample. Draining the real `SyntaxCommand` after the measured key and
before the measured grid paint separates source preparation, just as in the
paint-only stages above. Three 100-iteration samples now measure 237 objects /
2,107,367 B with eight mirrors and 421 objects / 2,298,518 B with 64 mirrors.
Every key, mirror and grid paint still runs; exact mirror-text assertions were
added. Full source preparation remains real but outside this stage's timer.
This is a measurement-boundary correction, not a product latency improvement.

Full-link metadata adds one shared pointer to a cell (40 to 48 bytes on amd64).
The unchanged orientation gate then exposed a 240,064 B/frame result against its
240,000 B limit at 20,000 lines. The exact heap profile also found the editor's
hand-built decimal strings in every gutter/status/fold-label paint. Replacing that
helper with `strconv.Itoa` keeps the same text, uses the standard small-number
representation and cuts 154 allocations to 83. Three runs of each dense orientation
case now measure 239,957 B/frame, with the 240,000 B / 185-object ceiling unchanged.
The fresh test surface still remains in the benchmark; it was not reused to hide
its memory cost.

## Semantic-token source and paint (2026-11-11)

The protocol consumer processes 20,000 relative token tuples against one
immutable source. On Linux amd64, Go 1.27.4, i7-10750H, GOMAXPROCS=2, three
300 ms runs measured decoding at 0.756–0.789 ms, about 803 KB and one allocation;
JSON parsing measured 4.48–4.64 ms, about 1.13 MB and 27–28 allocations. The
initial per-integer JSON decoder measured about 10.6 ms, 2.74 MB and 100,041
allocations. A bounded linear integer scanner replaces those per-value allocations.

`BenchmarkSemanticEditingDense` uses 20,000 source lines and tokens. It times an
actual source key and the first 120×40 editor-grid paint after a key separately;
source restoration and renewed evidence are outside the timer. Three repetitions:

| Semantic tokens | Key mutation | First grid paint after key | Stable grid paint |
|---|---|---|---|
| Off | 0.433–0.453 ms, 1.49–1.50 MB, 55–106 allocs | 0.253–0.269 ms, 665–691 KB, 172–174 allocs | 0.178–0.184 ms, 206 KB, 289–297 allocs |
| On | 0.456–0.469 ms, 1.58–1.60 MB, 146–197 allocs | 0.255–0.277 ms, 597–601 KB, 178–181 allocs | 0.181–0.184 ms, 204 KB, 258–261 allocs |

These are grid and Go-allocation measurements, not provider, RPC, native RSS or
terminal presentation latency. Background syntax workers can contribute to
allocation counts. The new ceilings use roughly 20% headroom above observed
maxima; no existing ceiling changed. The complete gate must be run after all
parallel tests and captures have ended.

**Retained semantic colors (2026-11-13).** The rows above measured the first
paint after a key while semantic colors were dropped on every edit, which was
the reported color flash. Semantic colors now follow each edit (VS Code's sparse
token store), so that paint projects the colored visible rows again after the
private parse lands. Three repetitions measured 0.410–0.426 ms, 564–578 KB and
269–276 allocations; the semantic-off paint is unchanged at 114–115 allocations.
Caching each token type's color string removed one formatted string per painted
cell (654 to about 272 allocations). The `semantictrue/paint` allocation ceiling
moves from 218 to 335 (about 20% above the observed maximum); its byte ceiling and
every other ceiling are unchanged.

## Multiline completion indentation (2026-11-11)

`BenchmarkCompletionLeadingStopsDense` isolates source-coordinate discovery for
255 numeric stops after 60,000 indentation bytes. The first implementation
rescanned that prefix per stop: three 300 ms Linux amd64/Go 1.27.4 runs measured
31.6–33.0 ms, 29,296 B and 528 allocations per operation. Source-preorder
traversal now visits each byte once; the same workload measured 0.107–0.122 ms,
27,354 B and 5 allocations. These are helper timings, not presented-frame latency.
The new allocation ceiling of 33,000 B/6 objects has approximately 20% headroom;
the initial per-stop allocation pattern fails it. No existing ceiling changed.
The editor also tests a 100-line adjustment without per-line allocations, while
retaining bounded output and active snippet mirrors.

`BenchmarkAdjustedCompletionDense` compares literal and adjusted snippets in the
real editor on 20,000 lines. Across three 500 ms repetitions, literal insertion plus
Undo took 1.73–1.87 ms and 3,535,421 B/93 allocations; adjusted insertion plus Undo
took 1.88–1.96 ms and about 3,543,859 B/166 allocations. Adding a 120×40 grid paint
gave 5.20–5.55 ms and 20,291–20,305 allocations for literal insertion, versus
5.36–5.44 ms and 20,367–20,378 allocations for adjusted insertion. Each iteration
checks that Undo restores source. These are combined iteration measurements;
Go's allocation counts can include asynchronous work. They are not presented-terminal
latency or a standalone paint cost. The numeric helper and existing editor, source
and paint allocation gates remain separate.

## Editor minimap and indentation guides (2026-11-11)

`BenchmarkEditorOrientation` measures a new 120×40 grid paint after source workers
settle; `BenchmarkMinimapRebuild` measures just the bounded image reconstruction.
The source worker remains enabled and separately gated. Initial measurements that
overlapped its preparation included process-wide worker allocations, so they did
not isolate the map's cost. Three 300 ms Linux amd64 / Go 1.27.4 repetitions,
GOMAXPROCS=2, i7-10750H (repository tests were running in another process):

| Source lines | Paint, guides/map off | Paint, guides/map on | Minimap rebuild |
|---|---|---|---|
| 200 | 0.222–0.229 ms, 199,003 B, 154 allocs | 0.238–0.299 ms, 199,003 B, 154 allocs | 0.105–0.123 ms, 8,960 B, 161 allocs |
| 20,000 | 0.216–0.226 ms, 199,088 B, 154 allocs | 0.224–0.257 ms, 199,088 B, 154 allocs | 0.106–0.119 ms, 8,960 B, 161 allocs |

These are grid timings, not terminal transport or presented-frame latency. The
initial unimplemented Minimap field had no visible consumer; a passing fast paint
was not feature evidence. The new image uses at most four samples per pane row,
not per source line. A behavioral regression rejects rescanning on scroll/theme
changes and checks that source edits rebuild only the bounded image. A separate
regression catches wrapped continuations that looked empty. Unsampled content past
the 1 KiB source-prefix budget is marked, never interpreted as source whitespace.

Six new allocation ceilings retain approximately 20% headroom (240,000 B / 185
allocs for paint; 10,800 B / 194 allocs for rebuilding). Existing ceilings stay
unchanged. Cold source preparation and Unicode geometry keep their existing gates.

The first complete gate also exposed 5,079 allocations in 256-caret Undo against
the unchanged 5,034 ceiling. A heap profile attributed 62% of all scenario objects
to source-position/offset conversions copying whole lines. The shared grapheme
wrapper and coordinate converters now accept borrowed byte slices as well as
strings; they still delegate to the same calibrated x/ansi iterator. No unsafe
alias, new geometry cache or alternate Unicode algorithm was added. The offset
roundtrip regression changes from two allocations to zero. Three unchanged
256-caret Undo repetitions then measured 1.49–1.63 ms and 1,742–2,247 allocations,
with background syntax still enabled. The original ceiling is not raised.


## Multiple-caret editing (2026-11-11)

The first 20,000-line implementation rebuilt source once per caret during Undo
and remeasured every line width. One typing/grid-paint/Undo iteration cost 7.73 ms
for one caret, 25.82 ms for 32 and 134.63 ms for 256. The 256-caret run allocated
312 MB and 597,344 objects. Profiling then located most remaining CPU in Unicode
line-width measurement after the edit-vector correction.

Standalone history and received canonical changes now apply one simultaneous
vector. The shared source-offset owner marks affected width rows instead of forcing
a full scan. A behavioral budget checks that two changed lines cause no more than
two width measurements, including Undo. Background source preparation stays enabled.

Linux amd64, Go 1.27.4, i7-10750H, GOMAXPROCS=2, three quiet 300 ms repetitions:

| Carets | Mutation | Grid paint | Undo | Combined iteration |
|---|---|---|---|---|
| 1 | 0.666–0.682 ms | 0.243–0.252 ms | 0.673–0.704 ms | 1.61–1.70 ms, 3.39–3.48 MB, 295–323 allocs |
| 32 | 0.779–0.820 ms | 0.318–0.324 ms | 0.835–0.847 ms | 1.84–1.90 ms, 3.79–3.86 MB, 1,221–1,242 allocs |
| 256 | 1.20–1.29 ms | 0.449–0.472 ms | 1.59–1.63 ms | 3.80–3.84 ms, 7.29–7.36 MB, 10,050–11,208 allocs |

The stage benchmark excludes the other stages from its timer; the combined
benchmark includes all three. Grid figures include a fresh 120×40 test surface,
not terminal transport or physical presentation. Background preparation contributes
to process allocation counts, so stage maxima are not additive. Twelve new ceilings
use approximately 20% headroom above the observed maxima. No existing ceiling is
raised. The initial per-caret rebuild fails these budgets by a wide margin.

## Wrapped and folded source rows (2026-11-11)

The first synchronous 20,000-line cold projection measured 45–48 ms and
223,614–228,778 allocations. Profiling attributed 71% of sampled CPU to source
measurement, mostly repeated grapheme segmentation. The shared ANSI boundary
fast path and source-sized metric arenas reduce that work; cold and large-edit
measurement now runs in a cancellable, generation-fenced source worker. Source
edits are never delayed. Folding stays effective while wrapping is pending.

Linux amd64, Go 1.27.4, i7-10750H, GOMAXPROCS=2, three 500 ms repetitions:

| Stage | Time | Bytes / allocations |
|---|---|---|
| Warm wrapped paint, 200 lines, 80×24 | 128.6–129.5 µs | 2,380 / 60 |
| Warm wrapped paint, 20,000 lines | 124.6–128.0 µs | 2,496 / 84 |
| Cold source metrics plus initial wrap, 20,000 lines | 27.4–28.8 ms | 10,527,082–10,527,084 / 40,028 |
| Width-only reflow, 20,000 lines | 0.73–0.77 ms | 0 / 0 |
| Typing and grid paint, 20,000 lines | 2.81–2.94 ms | 5,664,396–5,786,629 / 171–172 |

These are grid/worker measurements, not terminal latency. The row benchmarks
are now gated with approximately 20% allocation headroom; resize retains zero
allocations. No earlier ceiling changes. Behavioral checks fence stale workers,
keep changed-line measurement bounded, retain cold fold-only geometry, compress
multi-megabyte uniform lines, and exclude hidden syntax from visible projection.

A later orientation gate exposed 7,235,873 B per typing/paint operation, above
the unchanged 6,950,000 B limit. Five isolated repetitions measured 7.16–7.33 MB.
An allocation profile showed that reading one preceding grapheme for Backspace
copied the entire 1.8 MB source. `PieceTable.GetText` now makes its owned string
from the requested byte range only. Its regression verifies Unicode, CRLF, reversed
selection and a detached result after editing; an ASCII selection uses one instead
of two allocations. Five further 1-second repetitions measured 5.96–6.14 MB and
157–162 allocations with source and syntax workers enabled. This is the original
benchmark's total process allocation, not an isolated mutation or latency claim.

`BenchmarkSmallColumnSpacedLineReflow` covers width-only reflow of a 2 MiB
spaced line, with and without a wide grapheme. Width 1 takes arithmetic runs;
other narrow widths traverse wrap boundaries once. On the i7-10750H, two
250 ms repetitions measured 25–29 ns at width 1 for ASCII, 186–210 ns with one
wide grapheme, and 2.1–10.7 ms at widths 2, 3 and 8. This excludes source
measurement and paint.

`BenchmarkRankedOpenFileInteraction` separates ready-result installation from
keyboard and pointer input with 250,000 matches at 80×24. Two 250 ms repetitions
measured 126–184 µs and about 1.9 KB for install and paint, and 110–118 µs and
about 0.85 KB for Down, hover and paint. The shell reads the prepared rows without
copying the result set; these numbers exclude directory walking and ranking.

## Structural editor analysis (2026-11-11)

The new named-node selection and bracket index runs in the existing source
analysis worker, never Update/Paint. Its first preparation gate failed at 65
allocations for 200 lines (unchanged ceiling: 64). An allocation profile attributed
33% of sampled objects to the binding's heap-allocated current node. The value
accessor removes per-visit Go objects while retaining the original tree lifetime.
The independent binding regression checks identity and zero per-visit allocations.

Linux amd64, Go 1.27.4, i7-10750H, three quiet 300 ms repetitions:

| Stage | Before structure | With structure and value traversal |
|---|---|---|
| Fresh preparation, 200-line docstring | 64.6–66.7 µs, 8,116–8,117 B, 41 allocs | 85.4–87.1 µs, 8,413–8,414 B, 48 allocs |
| Fresh preparation, 20,000-line docstring | 2.82–2.87 ms, 569,562–569,579 B, 60 allocs | 3.58–3.63 ms, 569,868–569,921 B, 67 allocs |
| Incremental full projection, 20,000 lines | 3.18–3.21 ms, 569,658–569,664 B, 62 allocs | 3.91–3.94 ms, 569,947–569,960 B, 69 allocs |

The added source scan has a measured cost; this is not a parse-latency improvement
or a physical-display guarantee. The complete existing allocation/work-budget gate
passes with no ceiling changes. Bracket paint uses binary search over the retained
index; selection scans only bounded current intervals when the command runs.

## Typing preserves unchanged line geometry (2026-11-10)

The dense snippet gate exposed 1,767 allocations per 64-mirror typing-and-grid
operation (ceiling: 1,320), even though quieter repetitions measured 1,090–1,092.
An allocation profile put 70% of allocated objects in line geometry. Every edit
cleared the entire viewport cache despite each entry already checking its exact
line bytes. This repeated work was unnecessary and amplified benchmark variation.

The editor now retains those content-checked entries across edits and navigation.
Only changed text is rebuilt; width-profile changes still clear all geometry.
The regression verifies changed source, unchanged painted cells/cache identity,
and correct geometry after inserting a line with Unicode and tabs.

Three Linux amd64, i7-10750H, `GOMAXPROCS=2` repetitions of the unchanged
`BenchmarkSnippetTypingDense` workload measured 297–299 allocations with eight
mirrors and 480–487 with 64 mirrors (3.07–3.15 MB / 3.28–3.34 MB, 1.31–1.45 ms).
All existing allocation ceilings are unchanged. This measures real mutation plus
120×40 editor-grid painting, not provider, transport or physical-display latency.

## Animations with terminal focus (2026-11-10)

The Home loading rule previously advanced in 30/30 presented clock frames with
the terminal closed, but 0/30 with an idle or streaming terminal focused.
`BenchmarkLauncherClockWithTerminal` measured 0.16–0.24 ms per warm frame on
Windows amd64 (i7-9850H, `GOMAXPROCS=2`, two 500 ms runs). The low open-terminal
cost was missing work, not an optimization success.

Home now publishes changed animation ink to its Host region independently of
keyboard focus. Settled action glyphs publish only when they change; hidden Home
does not invalidate chat. The shared clock, terminal stream admission and dense
transcript caches are unchanged. The regression checks painted rule cells at
160×44 and 80×30 with the terminal closed, idle and streaming; the companion chat
activity check guards paint-only motion without transcript rederivation.

After the correction, three quiet one-second runs measured 0.25–0.26 ms with the
terminal closed, 0.31–0.32 ms with it idle and 0.32–0.33 ms while streaming.
The dense 500-message single-row benchmark used 20,730–20,754 B and 624–631
allocations, below the unchanged 65,000 B / 2,740 ceiling. Runs concurrent with
build/race work exceeded that dense-chat ceiling; those runs are not passes.
Connected native captures at both sizes observed 176 and 183 changed Home-rule
frames while the terminal retained focus. These are shell/capture measurements,
not a physical display FPS guarantee.

## File-delete progress and safety capture (2026-11-10)

An active delete now participates in `wantsFastTick` at the shared 16 ms
cadence. Previously it inherited the 250–500 ms idle clock (2–4 animation
steps per second). This is clock admission, not a second timer or delayed
mutation. Clock paint damage still separates footer progress from chat/tab
animation, so a delete does not invalidate dense transcript panes each frame.

The delete safety stage previously walked and snapshotted the entire project.
`BenchmarkDeleteSafetyInDenseWorkspace` (Windows amd64, 1,000 unrelated files,
three operations per run, two runs) measured 300–317 ms before and 8–10 ms
with subtree-only capture. This is safety-stage time, not the complete delete
or outer-terminal frame latency. `TestDeleteSafetyCapturesOnlyDeletedTree`
verifies recoverable ignored descendants and unchanged unrelated files.

## Diagnostic hover within a span (2026-11-08)

`BenchmarkDiagnosticHoverWithinSpan` moves across one source span with 1,000
published diagnostics on Windows amd64. Two runs measured 1.44–1.63 µs,
48 B and 3 allocations per move. The companion `BenchmarkDiagnosticHoverPrevious`
replays the previous scan-and-copy path, measuring 80–105 µs, 319,393 B and
16 allocations. This measures editor hit testing, not end-to-end frame latency.
The cached interval is invalidated when its diagnostic set or publication changes.

## Chat find (2026-11-06)

Find in chat counts matches in the rows the chat paints (see
[chat activity](chat-activity.md#find-in-chat)). Linux amd64, Go 1.25,
GOMAXPROCS=2, `-count=3`, 20 000 messages of 4 lines (6.7 MB of text):

| Benchmark | Result | Ceiling |
|---|---|---|
| `BenchmarkChatFindCount_20000Rows` (query change) | 14.9–15.1 ms, 8–9 B, 1 alloc | 48 B / 3 allocs |
| `BenchmarkChatFindFirstCount_20000Rows` (cold) | 14.9–15.5 ms, 247,696 B, 14 allocs | 252,000 B / 16 allocs |
| `BenchmarkChatFindStreamFrame_20000Rows` | 78–90 µs, 304 B, 4 allocs | 450 B / 6 allocs |

The count rows above were remeasured with Go 1.27.4, Linux amd64, three
12-operation runs. The previous test amortized the one-time row cache over a
machine-dependent iteration count: under load it reported 4,594 B/op for the
same work. Cold and retained counts now have independent gates; the retained
ceiling is tighter, not raised. Both still scan all 80,000 lines.

The same text through `textsearch.Compile` (a case-insensitive regular
expression, the editor's matcher) ran at 23–31 MB/s: 330–450 ms per query
change. A purpose-built folded literal scan is the reason chat does not reuse
it; the allocations above come from the benchmark's own query and rows. Find is
time-sliced to 3 ms per frame, so even a count that exceeds one frame never
holds a key press. With find closed the paint path adds one boolean check;
`BenchmarkChatStreamPaint_*` ceilings are unchanged.

## Narrow chat margin check (2026-11-04)

The Errand sidebar page (removed the same day; Errand now opens as a normal agent
tab) mounted the existing transcript and question deck. A trial change
to the shared message margin also enabled rich Markdown in narrow views that
previously used plain wrapping. That was not a free geometry correction:
`BenchmarkDenseChatWidthCommit_500HeavyMsgs` rose to 6.34–6.42 ms, 1.47 MB and
110,676 allocations per committed frame (Linux amd64, Go 1.25.9, GOMAXPROCS=2,
two 120-operation runs). CPU and allocation profiles located most of the added
cost in Glamour and Lip Gloss's byte-at-a-time wrapping.

The margin change was removed, not hidden behind an Errand mode or a second
renderer. Two runs with the established margin measured 0.837–0.854 ms,
311,305–311,487 bytes and 1,589–1,595 allocations. An isolated upstream-writer
backport experiment reduced the trial's allocations but still failed the
existing ceiling, so no dependency fork or cache was added. The original
455,000-byte / 2,180-allocation gate is unchanged. This is committed reflow
evidence, not native terminal latency or certification of every Markdown width.

## Dense-session streaming and resume (2026-11-01)

Reproduced on a read-only copy of a real 850 MiB session (17,447 messages)
through the App with the actual transcript, measured per event plus the
presented frame:

| Step | Before | After |
|---|---|---|
| Streamed token | 256 ms | 15.6 ms |
| Tool call + result | 490 ms | 11.7 ms |
| Phase change (p95) | 271 ms | 10.9 ms |
| Core session open (`ResumeSessionWithDir`) | 5.8 s | 1.6 s |

Causes, each fixed at its owner:

- Every agent event rebuilt every transcript item. `syncActivityItems`
  reclassified all history, and `activityEligible` JSON-decoded each settled
  command result. Items now rebuild only from the earliest affected position:
  the first moved identity, the earliest changed row, or the first row of a
  round in the recent-round window. The verdict for each retained message is
  memoized against every input it reads. A randomized equivalence test
  (`TestIncrementalActivityItemsMatchCompleteRebuild`) compares both sync paths
  with a fresh complete build after every live mutation.
- Every event re-exported and converted the whole Conversation
  (`chatMessagesFromConversation`). The shell replica now journals what it
  installs, and a retained projection advances by `ChangesSince`
  (`syncConversationChanges` → `Renderer.SyncChanges`). It falls back to a
  complete export only on a new source, generation or journal gap.
- A height change (one item materializing offscreen) re-exported every row and
  reboxed every VirtualList payload. Rows are now re-exported only when
  geometry changes or their item was dirty.
- Resume decoded every message row twice (`LoadMessages` and
  `LoadMessagesWithMeta`) and decoded every identity registry row, including
  ones that are not in the transcript. It now does one ordered read, decodes
  only the transcript's identities, and runs the independent per-row JSON
  decode on bounded workers (`decodeParallel`). SQLite iteration stays
  sequential.

Gate: `TestDenseSessionStreamTokenCostIndependentOfHistory` (allocations per
streamed token at 200 vs 8,000 messages; measured 395 vs 396). It fails on the
previous code (1,223 vs 32,888).

## Single-line prediction projection prerequisite (2026-11-01)

Linux amd64, i7-10750H, `GOMAXPROCS=2`, two 200 ms repetitions of
`BenchmarkEditorGhostWarmRender` on an 80x16 editor surface:

| Source lines | Private candidate | Warm editor grid + hit lookup | Go bytes/op | Allocations/op |
|---|---|---|---|---|
| 20 | absent | 36.84-38.37 us | 308-311 | 51 |
| 20 | offered | 38.55-39.06 us | 292-294 | 50 |
| 20,000 | absent | 40.13-40.44 us | 5,338-5,658 | 140-145 |
| 20,000 | offered | 40.91-41.78 us | 5,376-6,140 | 140-152 |

The dense regression separately requires the source byte cache, width cache and
combined inlay/ghost projection to retain their identities across 30 warm frames,
without source exports, revision changes or width remeasurement. This measures
local warm grid paint and hit testing only: not cold candidate preparation,
mutation/ACK durability, provider latency, native terminal presentation or RSS.
The candidate is supplied by a fixture; consent, inference scheduling and budget
integration remain open. Existing allocation ceilings and frame budgets are
unchanged.

## Read-only inlay projection (2026-10-31)

Linux amd64, i7-10750H, `GOMAXPROCS=2`, two 200 ms repetitions of
`BenchmarkEditorInlayWarmRender` after focused rendered-editor regressions:

| Source lines | Warm editor grid + hit lookup | Go bytes/op | Allocations/op |
|---|---|---|---|
| 20 | 39.17-47.94 us | 250-254 | 47 |
| 20,000 | 40.51-47.31 us | 5,871-6,073 | 146-149 |

The test independently retains the same insertion projection/width cache and
guards content-change export counters across warm frames. Cold projection,
provider latency, canonical durability, terminal transport/pixels and native RSS
are not measured by this benchmark. Other focused acceptance ran concurrently.
The isolated projection baseline measured literal preparation at 2.28-2.57 us
(3,064 B, 12 allocations), one dense line at 267.6-314.3 us (525,304 B, 28
allocations), and warm source/cell lookup at 85.46-105.4 ns (0 B, 0 allocations),
with two 100 ms repetitions. Those helper timings are not whole-editor paint.
Existing allocation ceilings and frame budgets are unchanged.

The consolidated viewmodel profile exposed an independent post-program editor
readiness stall: two existing recovery journeys each spent 35.09-35.10 seconds
rereading canonical text after document topics had been fenced. The same command
capturer now accepts an exact owner/revision read only within the exclusive
shutdown flush, without manufacturing topic readiness. Two focused repetitions
of each recovery journey measured 0.09-0.37 seconds. An independent framed-port
regression checks one edit and two canonical reads; the old owner fails after a
third read with zero edits. It also checks rejected reads retain private text,
ordinary admission stays blocked, and flush never implicitly saves disk.
These are deterministic local journey durations, not whole-suite timings or
native presentation latency. The 180-second ordinary package limit is unchanged.

## Linked editor views of one document (2026-11-07)

Windows amd64, default `GOMAXPROCS=12`, `-benchtime=300x`, one run of
`BenchmarkLinkedViewTyping` (`tui/editor/linked_view_bench_test.go`). One view
types and Backspaces while 1, 4 or 8 views show other parts of the same file.
"Mutation" is the edit and its publication to every view; "paint" also paints
every view at 120x40, as a frame with all views visible does. No other test ran.

| Workload | 1 view | 4 views | 8 views |
|---|---|---|---|
| 200 lines, mutation | 26 µs; 19.5 KB; 25 allocs | 25 µs; 21.3 KB; 62 allocs | 44 µs; 23.5 KB; 109 allocs |
| 200 lines, paint | 0.43 ms; 186 KB; 1,108 allocs | 1.87 ms; 708 KB; 4,553 allocs | 3.41 ms; 1.36 MB; 8,821 allocs |
| 20,000 lines, mutation | 1.22 ms; 1.99 MB; 36 allocs | 1.13 ms; 1.99 MB; 73 allocs | 1.18 ms; 1.99 MB; 120 allocs |
| 20,000 lines, paint | 1.75 ms; 2.90 MB; 1,101 allocs | 3.17 ms; 4.20 MB; 4,533 allocs | 4.68 ms; 4.89 MB; 8,840 allocs |

The document cost of a mutation is paid once: with 20,000 lines eight views
cost the same time and bytes as one, plus about 12 small allocations per extra
view for its anchor remap and cache reset. Paint scales with the number of
visible views only, each one painting its own viewport. The single-view
allocations match the baseline before linked views (`b03b4fae`: 25 / 36
allocations, 19.5 KB / 1.99 MB). The 1.99 MB per dense keystroke is the existing
single-editor PieceTable cache rebuild, not a linked-view cost.

## Numeric snippet mutation and editor rendering (2026-10-31)

Linux amd64, i7-10750H, `GOMAXPROCS=2`, 200 ms repetitions of
`BenchmarkSnippetTypingDense`. The benchmark alternates real editor typing and
Backspace with 20,000 unrelated source lines, retaining active private fields
throughout. Mutation-only and mutation plus a 120x40 editor-grid render are
separate cases; neither is native terminal transport, provider response, core
durability, physical presentation or RSS evidence. Before has two repetitions;
the corrected owner has three. Other focused acceptance ran concurrently.

| Workload/stage | Before, per-mirror primitive/reflow | One checked PieceTable batch |
|---|---|---|
| 8 occurrences, mutation | 6.69-7.11 ms; 15.28 MB; 395 allocations | 0.96-1.14 ms; 2.28 MB; 98-99 allocations |
| 8 occurrences, mutation + grid | 14.25-16.30 ms; 16.80-17.01 MB; 21,227-21,228 allocations | 1.64-1.77 ms; 3.14-3.21 MB; 923-925 allocations |
| 64 occurrences, mutation | 55.30-62.86 ms; 128.56 MB; 3,275-3,278 allocations | 1.17-1.31 ms; 2.44-2.45 MB; 275 allocations |
| 64 occurrences, mutation + grid | 62.47-70.45 ms; 129.89-130.29 MB; 24,093-24,098 allocations | 1.59-2.02 ms; 3.41-3.45 MB; 1,091-1,097 allocations |

A CPU/allocation profile of the old 64-occurrence mutation locates about 67% of
CPU samples and 98.6% of allocated space in PieceTable cache construction. The
correction does not drop mirrors or buffer input: one authoritative checked batch
constructs pieces once, advances source/geometry once and retains every sparse
observer/history operation. Mirrored edits invalidate their actual source region
rather than force a full document-width pass. Single edits use the same owner,
not a second fast-path writer. Source-cache rebuilding still contributes to each
actual edit; this is not a constant-cost buffer or parser-only typing claim.

Four new allocation ceilings cover the dense 8/64-occurrence mutation and grid
cases, at approximately 20% headroom over repeated measurements. The old owner
fails those bounds. Existing ceilings are unchanged. Independent literal Unicode/
CRLF and atomic-refusal checks plus instrumented byte-vector and mirror fuzzers
guard the new mutation/observation ordering; repository, native and complete-plan
acceptance remain separately recorded gates.

## Changed-file diagnostic delivery (2026-12-07)

Linux amd64, i7-10750H. Before, every language-server change published a
complete diagnostic snapshot on the LSP state topic; the shell decoded it,
cloned it and compared every file. One file's new result in a dense workspace
cost, per publication:

| Files × problems | Before: encode, decode, replica, consumer | After: `BenchmarkDiagnosticChangeOneFile` |
|---|---|---|
| 100 × 2 | 0.95 ms, 0.51 MB, 4,123 allocations, 88 KB wire | 11 µs, 6.4 KB, 59 allocations, 0.9 KB wire |
| 1,000 × 4 | 8.8 ms, 6.4 MB, 47,031 allocations, 1.1 MB wire | 63 µs, 8.4 KB, 66 allocations, 1.2 KB wire |
| 4,096 × 8 | 53.5 ms, 37 MB, 241,743 allocations, 6.2 MB wire | 0.25 ms, 12 KB, 79 allocations, 1.6 KB wire |

The state topic now carries only the path-log cursor; the replica reads the
changed files (`lsp.diagnostic_changes`) and the shell reads its mirror with
its own cursor. The gate holds the allocation ceilings in
`scripts/perf_ceilings.txt`. The remaining per-read cost is one pass over the
retained file headers, not a copy of their results. Problems rebuilds only the
changed files' rows; the measured edit-to-result times per server are in
[freshness](editor.md#freshness-pacing-and-delivery).

## Qualified diagnostic summaries (2026-10-30)

Linux amd64, i7-10750H, Go 1.25.9, GOMAXPROCS=2, three 200 ms runs:
`BenchmarkProjectInsightsCached10kDiagnostics` measured 119.2-125.4 ns/op,
0 B/op and 0 allocations/op with 10,000 diagnostics across 100 observed units.
The fixture now seeds qualified facts with explicit unknown build context and
independently checks the observed counts before timing. The existing zero-byte,
zero-allocation ceiling is unchanged.

`TestProjectInsightsUnchangedReadDoesNotExportDenseFacts` guards repeated status
reads; a negative overlay forcing full diagnostic export on every read fails
that regression. Summaries cache by fact generation and severity/display policy,
not frame, focus or tab. This measures unchanged derived reads only, not source
mutation, first summary derivation, core publication, native server latency or
keystroke-to-screen presentation. The shared fact store's accounted 16 MiB bound
is not a native LSP process RSS limit.

## Native syntax foundation (2026-10-30)

Exploratory Linux amd64, i7-10750H, Go 1.25.9, GCC 13.3, GOMAXPROCS=2,
three repetitions with three operations each. Native preparation reuses a
compiled query but starts with a fresh source tree; cold query/session setup
is measured separately. These are worker timings and cumulative Go
allocations, not native RSS, retained memory, editor integration or displayed
keystroke latency. Existing editor gates are unchanged.

| Workload | Current Chroma preparation | Native preparation |
|---|---|---|
| Python docstring, 200 lines | 0.648-0.693 ms; 369,072 B; 5,878 allocations | 0.089-0.090 ms; 8,202-8,282 B; 41-43 allocations |
| Python docstring, 20,000 lines | 58.7-59.4 ms; about 35,525,024 B; 560,290 allocations | 2.904-2.924 ms; 569,226-571,125 B; 60-63 allocations |
| Native same-width edit inside the long Python string | not measured here | 3.201-3.847 ms; about 569,200 B; 62 allocations |
| Cold TypeScript session/query plus tiny source | not measured here | 22.86-24.36 ms; about 57,150 B; 512-514 allocations |
| Current editor Go source, about 27 KB | earlier exploratory comparison only | 12.84-12.91 ms; about 922,740 B; 6,608 allocations |
| Current site TSX source, about 36 KB | earlier exploratory comparison only | 13.30-13.45 ms; about 1,335,770 B; 14,597-14,598 allocations |

Tree reuse is not an incremental highlighting claim: the whole-document query
and exact source comparison still run, and the long string edit can require
scanner work across that string. The cold-session cost motivates shared,
explicitly owned grammar/query configuration during service integration, not
compiling queries on Update. Bench ceilings cover only the first four native
rows' Go allocations with limited headroom; C memory and end-to-end latency
need their own acceptance evidence. See [native syntax](native-syntax.md).

## Tool-title project paths (2026-10-28)

On Windows amd64 (i7-9850H, `GOMAXPROCS=2`, three 350 ms samples),
`BenchmarkDenseProjectPathsPresentedFrame` with 4,001 tool calls measured
54–71 µs and 15,558 B per warmed export for relative paths without icons.
With file icons it measured 49–60 µs and 15,694 B. The ranges overlap;
the icons add 136 B per export, not per retained row. Simple path shortening
and a warm file-icon lookup each allocate nothing.

The renderer prepares one lexical project-root matcher per renderer; it does no
filesystem I/O or path derivation during paint. On Linux amd64, i7-10750H, three
`BenchmarkProjectPathSimpleOperand` runs measured 24.16–25.32 ns/op and zero
allocations for an in-project POSIX path. `BenchmarkDenseProjectPathsPresentedFrame`
exports a warmed 4,001-tool activity projection with one animated read leaf:
absolute titles measured 41.88–42.08 µs and 267 allocations per export; relative
titles measured 38.15–38.33 µs and 267 allocations. This is retained-row export,
not terminal presentation or mutation latency. Shorter labels account for less
rendered text; the comparison is not a claim about all workloads or native
Windows/macOS runtime performance. Existing gates are unchanged.

## Native attachment images (2026-10-25)

`third_party/bubbletea`'s `BenchmarkKittyRendererWarmFrame` compares an
unversioned 40×10 complete-cell handoff with no image versus one retained image.
Three 200 ms Linux amd64 runs measured 9.716–10.236 µs/op without an image and
9.683–11.114 µs/op with one; both retain 176 B/op and one existing cell-handoff
allocation. This includes repeated cell snapshot work, not actual emulator pixel
presentation. `TestKittyRendererWarmHandoffAndReconcileAllocateNothing` separately
asserts zero extra resource-handoff/reconciliation allocations and no terminal
commands for unchanged resources and empty resource sets.

PNG decoding/normalization and immutable resource construction happen once on
the attachment worker. Upload is single-writer work; move reuses source data and
resize replaces only virtual geometry. Placeholder strings are cached by image
identity and fitted geometry; no PNG encode or per-pixel color conversion occurs
in a graphics frame. Frame conflation keeps image descriptors paired with the
completed cell publication, not the newest unpainted screen state. Existing
bench-gate ceilings are unchanged.

### Windows Sixel orbit workload

`BenchmarkSixelOrbit` in `tui/screens/sceneview` submits 40 camera updates
8 ms apart at 960 × 576, then releases. On Windows amd64, i7-9850H, two
iterations produced 41 terminal image identities and 27.4 MB per orbit
before coalescing, 7 and 8.4 MB afterwards. This measures the scene worker,
not terminal presentation FPS. The worker allows 110 ns per destination
pixel (at least 16 ms) between native Sixel motion images. The final image
and all camera mutations are independent of this encoder allowance.

### Windows Sixel images (2026-11-21)

`TestSixelRendererWarmFramesAndUnrelatedTextReuseRaster` requires zero
allocations and zero terminal bytes for a repeated versioned image frame. It
also verifies that text on another row neither re-encodes nor retransmits the
image. `TestSixelRendererKeepsDisjointImageOnSharedRows` and
`TestSixelRendererRestoresRasterAfterTerminalLineErase` distinguish updates
beside a raster from text erases that actually intersect it.
Movement reuses a raster when only its screen position changes. Resource/geometry
handoff remains independent of a stalled terminal writer.

The November 16 striped-source baseline was 142.9–147.4 ms/op and
30.1–41.3 MB/op at 1280×640. A same-host before/after run on Windows amd64,
Go 1.27.4, i7-9850H used three runs of three iterations each:

| Cold conversion, no terminal I/O | Before | After |
| --- | --- | --- |
| 1280×640 enlarged stripes | 122–128 ms, 32.8–41.4 MB/op | 74–82 ms, 4.5 MB/op |
| 810×560 photo | 443–470 ms, 54.1–60.2 MB/op | 105–122 ms, 8.1–8.2 MB/op |
| 1530×1360 photo, near the raster cap | 2.05–2.08 s, 224–242 MB/op | 364–438 ms, 23.4 MB/op |

In `third_party/bubbletea`, set `CRUDE_SIXEL_PHOTO` to a photographic JPEG
and run `go test -run '^$' -bench 'BenchmarkSixel' -benchtime=3x -count=3 -benchmem`.
The comparison used Windows `Web/Wallpaper/ThemeC/img29.jpg` (3840×2400,
SHA-256 `7d82931777aff713a5cbaf76988ee9eaa1fcc7d2f6c528bd1da8e685f3d2d209`).
`BenchmarkSixelEncodePhoto` excludes image loading and PNG preparation. The
old cold profile was dominated by exhaustive palette search during diffusion
and sparse scans of full-image colour bitplanes. The encoder now preserves
adaptive colour and error diffusion with exact candidate pruning and one-band
staging. The 2,097,152-pixel limit and native Sixel selection are unchanged.

`BenchmarkSixelRendererPhoto` runs the renderer through a counting sink, not
Windows Terminal. Opening and resizing the typical photo now send the new text
frame in 0.55–1.22 ms in this harness, with native Sixel bytes available to the
sink after 88–116 ms including conversion. Previously the first flush included
conversion (435–475 ms). Warm frames sent zero bytes and allocated nothing;
an unrelated text edit took 0.29–0.70 ms and sent no Sixel. Moving a cached
raster took 0.70–1.17 ms at the sink and still sent 494 kB for each new position.
Encode-only payloads are 491 kB for the typical photo and 1.67 MB near the cap.
These times separate encoding and writer CPU from ConPTY throughput and emulator
paint, which are not measured by a counting sink.

#### Quantize once, hold pixels (2026-11-23)

The Sixel image blinked on hover, tooltips, zoom and tab switches: a changed
raster key dropped the old payload before the new one existed, an overlay split
re-keyed every tile, and frames without a prepared raster rendered text without
damage tracking. `third_party/bubbletea/sixel_stability_test.go` replays every
flushed frame through a modelled terminal (`sixel_screen_test.go`, decoding real
DCS payloads) and fails if any image cell is blank or shows stale pixels in any
frame: overlay open/close, zoom with the new raster pending, an image switch,
and a drag preview handing over to native pixels. All four failed before.

Same host, Windows amd64, Go 1.27.4, i7-9850H, `img29.jpg`, three runs of five
iterations (`-benchtime=5x -count=3`):

| Stage | Before | After |
| --- | --- | --- |
| Encode, 810×560 photo | 103 ms | 39–43 ms |
| Encode, 1530×1360 near the cap | 333 ms | 85–92 ms |
| Open until native bytes reach the sink | 88–116 ms | 33–38 ms |
| Warm frame | 0 bytes | 0 bytes, 0 allocations |
| Close a tooltip over the image | whole image blank, then a full resend | only the covered cells resent |

The palette's median cut sorted colours with a comparison sort; it now uses a
counting sort over the 101 Sixel levels (noise fixture 197 → 64 ms to quantize).
Floyd–Steinberg diffusion runs as a bit-identical parallel wavefront
(`TestEncoderDitherMatchesStandardDiffusion` still compares every pixel with
`image/draw`). Crops of a quantized raster encode in 0.24 ms for a tooltip-sized
area and 3.9 ms for the whole 810×560 raster (`BenchmarkQuantizedEncode`).

Windows Terminal 1.25.3131 on the same host accepted 30 back-to-back
synchronized Sixel frames from a throwaway probe program at 22.6 ms per
810×560 frame (523 kB), 6.7 ms per 405×280 frame (157 kB) and 82 ms per
1530×1360 frame (2.1 MB). Undithered rasters of the photo were only 9–18%
smaller, so dithering is not what makes moving images expensive; the byte count
of a photo at Sixel's 256 colours is. Moving a window and panning therefore stay
native up to 640,000 pixels (about 30 frames per second); a resize drag, which
needs a new raster per step, and larger images keep the cell preview.
`TestSixelPanCropsThePreparedMarginWithoutPreparingAgain` requires pans inside
the prepared margin to send one crop each without reading the source again, and
`TestSixelImageSwitchNeverMixesImagesAndRevisitsFromCache` requires a switch
back to a recent image to paint in the same frame from the cache.

`BenchmarkSixelRendererPhoto/SharedRow` used Go's `video-001.jpeg` at 90×28
cells, 9×20 cell pixels, in three 30-iteration Windows runs. One disjoint changed
cell fell from 463,446 bytes to 2.1 bytes at the sink. The writer restores
intersected rasters without re-encoding them, even when a terminal erase extends
past the changed text.

`TestSixelAttachmentPacedDragThroughTerminalWriter` observed five 80 ms moves
of the Windows wallpaper at 176×48 cells. Live cell previews sent 113.9–114.0 kB
per move and no Sixel DCS; open and release each sent a 643.6 kB native raster.
Send-to-sink was 1.1–2.6 ms. The shell does not delay gesture mutations; release
restores the final native placement, and the writer keeps the preview on screen
until that raster is ready. Isolated wheel and key steps stay native. Three
changing steps in a large pane within a burst use the same preview; it keeps
following input until the pane has been quiet for 160 ms. Snapshot handoff
replaces the raster request even when a terminal write is still in flight.
The raster cache retains newly finished and visible rasters before evicting
older entries, so it does not keep rebuilding an evicted current view. That test's 112×34-cell window
(685,440 pixels) is above the native-motion limit, so its moves still preview. This measures the writer sink,
not the emulator's paint latency. The paced drag check also replays the
actual VT in libghostty-vt: every half-block and both colours must move exactly
one column per pointer step. On Unix, the test's cooked output path expands
LF to CRLF before terminal replay, as a tty does. Byte counts and times still
come from the unmodified writer output. Moving a verified suffix with ICH/DCH does not
require sending its glyphs again. With the synthetic gradient, later steps
sent 947 bytes without losing any preview cells.

`TestImageWorkingSetManyTabs` opened 24 distinct 2048×1024 images from the file
tree. Three Windows runs retained one mounted placement and eight decoded
images, with 64.4–64.5 MiB live heap growth and 353–396 ms for the batch of opens.
Retaining all 24 decoder results alone used 192 MiB for Sixel, and 193 MiB for
Kitty. This is a memory comparison across stages, not a latency speedup. The
64 MiB allowance caps dormant decoded/native backing, not visible panes or the
private compressed snapshots retained on disk.


`BenchmarkSixelPendingRemovalPhoto` gates the photographic source at its first
sample and releases it during removal. The gate uses the generic resampler;
its before value (1.01–2.15 s) measures writer starvation, not ordinary photo
conversion. Removal took 0.48–0.60 ms after the change. The paced-renderer
regression requires the removal to reach the sink while the gate is still
closed and rejects stale Sixel output. Resize and stop/restart tests also fence
pending work. Existing bench-gate ceilings are unchanged.

## Read-only Markdown readers

`TestBlockRenderingEqualsWholeDocument` in `tui/chatprojection` checks block
rendering against whole rendering for text, styles, links, copy sources and
actions at 36 and 100 columns. Editable files use the live view instead.

## Performance reports (2026-11-23)

Save report reads the saved history off the UI goroutine with a read-only
SQLite connection, at most 4,096 process-hours and 40 stalls per role.
`TestStalledUpdateRecordsTheStalledCode` (`tui/perf`) runs a real program loop
whose Update sleeps 150 ms and requires the `ui.update` stall to name the
message type and the sleeping function's file and line.

## Protocol v2 terminal hot paths (2026-10-23)

Measured Linux amd64, i7-10750H, native libghostty-vt, Go 1.25.9. These are
focused workload observations, not relaxed limits or a substitute for the active
[protocol acceptance gates](../plans/core-protocol-v2.md#acceptance-gates).

| Stage and workload | Before | After |
|---|---|---|
| SDK Apply, every cell changes truecolor, 200×50 | 953,408 B, 453 allocations/frame | 327,808–327,809 B, 53 allocations/frame |
| View install, immutable SDK 200×50 page | 329,058 B, 53 allocations/frame | 2,657 B, 3 page-container allocations/frame |
| Direct 200×50 new RGB frame | 64,112 B, 20,001 allocations, 0.963–1.020 ms | 80 B, 1 allocation, 0.591–0.629 ms |
| Retained renderer pen SGR append | intermediate color/style strings per cell | 0 B, 0 warmed allocations/transition |
| 200×50 RGB complete renderer flush | 217,468–217,524 B/frame, 1.70–1.82 ms | 37,770–37,825 B/frame, 1.59–1.66 ms; reusable actual-size envelope |
| Native 200×50 RGB StreamRows export | 5.44–5.61 ms mean, 20,212 allocations | 1.09–1.14 ms mean, 261 allocations; one C transfer/row |
| 20 KiB reply, forty individually applied 512-byte appends | 40,107 complete mux-carrier bytes (1.9583×) | 23,766 bytes (1.1604×), unchanged <1.5× gate |
| Terminal key with no local ink change, real Update + View | 127.9–129.3 µs, 14,787–14,788 B, 120 allocations | 38.8–43.1 µs, 13,874 B, 97 allocations before registry-map reuse; same completed publication |

SDK changed rows allocate one actual-width buffer and remain immutable. Explicit
immutable view installation shares those rows but detaches headers/wrap metadata;
mutable page callers retain detachment. UV uses one tagged scalar color and one
append SGR encoder, not per-cell interface boxes or an unbounded RGB cache.
Transcript metadata comparison ignores only the independent observation clock,
not status transitions or the suffix's token timestamp.

The R6 separate-core full-color flood measured shell GC 4.4835% of active shell
runtime CPU, but traced enqueue→PTY-write p99 was 8.288 ms (failed <3 ms). A
separate profile located per-cell cgo row extraction holding the terminal service
lock. Later clean-key retention and zero-allocation Host registry generations
remove needless shell composition without delaying input or losing source damage.

The final R16 three-run cohort measures 2.430815 / 2.904142 / 2.699153 ms p99
enqueue→successful PTY-master write, and 3.987291 / 4.071365 / 4.166104% shell GC
CPU. Each run independently verifies 100 exact keys and 59.994–59.999 full redraws/s
at the 200×50 truecolor source. In-kernel seccomp filtering traces write/writev
without stopping unrelated syscalls; PTY write trace overhead remains included.
Source redraws and 50.20–50.90 content writer flushes/s are not outer displayed
FPS. Earlier latency/GC failures remain evidence; no ceiling was changed.

The R16 native Alacritty mpv run measures 2.367363 ms input p99, 4.971892% shell
GC and 36.125 distinct, coherent tagged source-frame identities/s over an
eight-second capture; every one-second bin has at least 32. A lossless 60 Hz
source carries the same ten-bit frame index in top/middle/bottom bands, decoded
from actual pixels. The recording has 339 actual frames with 16–34 ms PTS steps,
not 480 simply because its nominal rate is 60 Hz. Passthrough decoding excludes
16 mixed-tag and five ambiguous samples. mpv's default line buffering is unsynchronized; counting
only agreeing tags is not a claim of atomicity for its incomplete raster states.
The longer input/GC sample is 20 seconds; capture rate and writer flush rate are
not substituted for the observed source-frame identities. Three agreeing tags
are not independent verification of every pixel between them.

### Linux redraw and presentation recheck (2026-12-22)

The raw source used to format 10,000 color changes on every tick. Two of
three Linux runs completed only 478 and 473 of the required 480 redraws.
Preparing its exact 256-frame cycle before entering the alternate screen
preserves the byte stream (47,993,184 bytes per cycle, pinned by `--self-test`).
The oracle still counts only completed writes. On an i7-10750H, three
eight-second runs with `scripts/terminal_native_gate.py` completed all 480
redraws and all 100 keys each. Enqueue to PTY-write p99 was 2.186, 1.298
and 1.214 ms; active shell GC CPU was 3.45%, 1.94% and 2.00%.

With `mpv` 0.41.0, Alacritty on NVIDIA X11, a 200×50 terminal and the
60 Hz three-band test video, the 20-second trace measured 2.458 ms p99
and 1.65% shell GC CPU. The lossless eight-second window recording had
365 actual samples, 11 mixed and one ambiguous. It showed 324 distinct
agreeing tags (40.5/s; one-second counts 34, 38, 39, 41, 44, 43, 44, 41).
This is not a result for all emulators or players. Software-rendered Xvfb
was below 30/s even with about 50 shell flushes/s. The older `mpv` 0.37.0
also lacked synchronized output and frequently showed mixed bands.

## Performance dashboard and dense-session freezes (2026-10-22)

For readings beyond the live ring, see [Durable performance](durable-evidence.md#compare-builds).
The archive does not change the live measurements or the benchmark ceilings.

`internal/metrics/` records bounded per-second history for one process: the shell and
the core each own a registry, and the app-level Performance surface (bottom-bar
**Performance**, palette "Performance", `tui/screens/perfdash/`) reads both, the
core's through `coreprotocol.CoreMetricsMethod`. An observation is a clock read,
a ring-slot update and, past the series' stall threshold, one bounded event (about 80 ns, no
allocation, no I/O). Full snapshots run off `Update` once per second while the panel is open and
not paused, or on explicit diagnostic requests. A closed panel requests a
health reading on the first tick and every 30 seconds. `metrics.Query.HealthOnly`
includes host CPU, memory and free disk space, not a process tree or a walk of
saved files. Results belong to the requesting shell, workspace generation and
request. A failed core request does not clear the last good rating.

The Performance button is available without a session and moves to **More**
on narrow terminals. It takes the worse of the last diagnosis and the last
minute of shell events (checked once per second). UI, core and resource
findings count in full. Services, agents and runtime count one level lower
on the button, not in the panel. Critical alerts blink on the shared clock
until the person opens Performance. The alert stays red until it clears.
**Mute for 1 hour** applies to one rule in one shell, not to the evidence.
The mute ends at **Unmute**, at expiry or when available memory or disk space
falls to half its value at mute time. A still-critical alert can then blink
again. The phone drawer shows the same critical state.

- **Red** is any pause of Crude itself past the limit of its series (33 ms for a
  frame), also when it happens one time. The steps of one slow turn (Update,
  handoff, paint) count as one pause. Never raise these limits.
- **"Your computer is busy"** is a warning, never red. It replaces the pause of
  Crude when the computer used 85% or more of its CPU and Crude less than one
  core. A pause of one second or more, or one without a CPU reading, stays a
  pause of Crude.
- One slow call alone is a warning, unless it took three times the critical limit
  (`aloneFactor`). A table keeps its worst call for two minutes, so one chat that
  opened in 1.1 s made the button red and blink for that time. Pauses of the
  interface keep their own rule: one is enough.
- A critical latency, busy share or request also becomes a warning when more
  than half of its slow observations happened on such a full computer.

In 36 hours of saved use, the computer used 85% or more of its CPU in 76% of
1,036 UI stalls. A frame loop on the same computer (Windows, 12 logical cores)
beside two programs that used every core had 240 of 277 frames over 33 ms and
a worst frame of 2.1 s. With the lower priority of agent commands it had 0 of
576 over 33 ms and a worst frame of 24 ms.
Commands of agents also [give way to Crude](background-commands.md#lifetime-and-termination).
Third-party Bubble Tea
hands frames, resizes and control sequences to the renderer under `viewMu`
only and writes the terminal under `flushMu`, so a slow console never blocks
the next `Update` (`third_party/bubbletea/observer_test.go`).

A stall event names the message type; it now also names the code. Bubble Tea's
optional `LoopWatcher` binds before the first Update and marks Update, command
handoff, View and frame handoff of each loop
iteration (`metrics.BeginUIWork`/`EndUIWork`: one reused timer, reset and
stopped; no allocation). At 25 ms the watchdog samples raw PCs with
`runtime.GoroutineProfile`, before the 33 ms paint and 50 ms update limits.
It checks the iteration and phase before resolving code locations. Resolution
can finish later, but can update only that exact event, never a reused slot.
If the runtime's 32-PC limit hides the loop frames, the same watchdog can
request an extended concurrent profile (`pprof` debug=1) while the phase
is still current. Neither collector uses an all-goroutine `runtime.Stack`
dump. Keep at most 32 frames. Never guess between tied matches.
Only the phase sampled during the stall carries the frames in `stack`;
combined input latency and RPC round trips do not borrow a UI stack.
**Events** shows the sampled location or why a stack is missing.
`performance.shell`, archived evidence and reports include the frames
or the `stack_note` explanation. With 200 waiting goroutines, three 250 ms
runs of `BenchmarkUIStallCapture` on Windows amd64 (`GOMAXPROCS=2`) went
from 291–292 µs and 2,455–2,475 allocations to 202–230 µs and 413 allocations
per watchdog sample. This is not work on every frame.
Captures are limited to one per second; the archive prioritizes traced stalls
when a window has more stall events than it can keep. A stall retains the
producer build, the watchdog delay beyond its capture threshold (when sampled),
and the latest nearby one-hertz CPU/Go runtime interval if available. CPU is
measured separately for the process and its host. Go's process-wide scheduler
latency and GC pause are maximum bucket bounds; GC assist CPU is a sum, not
elapsed UI time. The sample interval may end before the stall. A stack marks
where the UI was sampled; none of these readings assigns cause by itself.
Only the existing off-UI runtime sampler reads CPU counters or histograms.
Observations attach an immutable sample without allocating or making OS calls.
Save report displays the same bounded evidence without private stall labels.
A continuous execution trace (`runtime/trace.FlightRecorder`, Go 1.25+) would
also show scheduling, GC and syscalls, but it costs CPU on every event, so it is
not enabled. `internal/metrics/stall_test.go` proves that a blocked UI goroutine
is found among decoys and that the frames reach the archive.

**Resources** (second tab) shows what Crude occupies on each attributable machine: resident
memory and CPU of the shell, the core and every process they started
(terminals, language servers, commands; core/shell trees are deduplicated only
when Linux boot identity and process creation time prove equivalence), the machine's memory and CPU, and Crude's data folder
by part and by saved workspace (sessions, Local History, worktrees), with the
workspaces whose project folder no longer exists. The Overview's Memory and
CPU tiles show the individual shell and core processes, not descendants.
Resources labels totals as tree memory and tree CPU. Go heap and process CPU
stay under Runtime. `runtime.cpu` is the time that the operating system charged
to the process. Never use the runtime's `/cpu/classes` for it: they change only
when a garbage collection ends, so a shell that used 9% of a core and collected
every 80 seconds showed 749% and kept the panel red.
Disk space is critical below the smaller of 5% and 10 GiB, and low below
the smaller of 10% and 40 GiB. Free space comes from the device on every
reading, independently of folder totals. Memory thresholds remain 5% and 10%.
A new process uses CPU time since creation for its first interval when it
started after the previous tree reading. A missing child reading makes the
total partial, not the host unhealthy. Process and machine figures come from gopsutil. Demand snapshot
collection (`internal/metrics/resources.go`) owns the process
lists, memory, disks, and attributable tree CPU. The runtime worker's separate
CPU-only stall sample does not start any resource-tree or disk scans when the
surface is hidden; an explicit diagnostic read can request full resources. Each platform builds the process tree in one pass
(`/proc`, one Toolhelp snapshot, or the OS process list). Disk usage walks
every saved file, so the core's `projectstore.UsageSampler` measures in the
background at most once a minute, only on a full request, and `Take`
returns the latest result; each workspace's project folder is read from its
database once per core. On the user's 15 GB data folder (4,753 workspaces)
the first measurement takes about 5 s in the background and later ones about
0.25 s.

Semantic `performance.core` and `performance.shell` expose the same process-owned
histogram/counter/gauge/table aggregation, with summary-first bounded immutable
pages and optional points. `internal/perfdata/` owns findings and headlines for both the
dashboard and agents; presentation does not own another diagnosis rule set.
`core.queue` is sampled from current channel occupancy across retained actors,
including a stalled actor, removing stopped owners. The existing metric sampler
is its single writer, not a last-writer-wins per-actor value. Per-workspace capacities
and applied-ACK pressure come from existing runtime/topic owners through
`diagnostics.core`; see [diagnostic bounds](control-contract.md#on-demand-diagnostics).
Resource samples carry timing, CPU warmup and known/omitted counts; unknown or
cross-host figures never become a healthy zero or combined machine total.
Diagnosis uses one-second UI busy peaks and gauge window-edge values independent
of requested chart-point geometry. Keyed tables retain bounded row summaries for
diagnosis beyond the top-24 display rows; the display cap cannot hide a rare slow
owner or alter its share denominator. `UI busy` sums `ui.update` and `ui.view`,
never double-counts attributed `ui.blocking` inside them.

Measured on the user's sessions:

| Workload | Before | After |
|---|---|---|
| Open a 2,628-message session, worst frame | 2.4 s | 58 ms |
| Enter → "Preparing" status | ~400 ms | ~40 ms |
| Local History pre-message capture, 2,000 files | 145 ms | 43 ms |
| Supervised tool-round checkpoint, 560 messages / 4 MB context (`BenchmarkRecoveryCheckpoint_560Msgs`) | 345 ms | 1.7 ms |
| Same, 2,000 messages (`BenchmarkRecoveryCheckpoint_2000Msgs`) | ~1.2 s | 2.3 ms |
| Checkpoint on a copy of the user's 103 MB session (first round moves the stored lists to rows) | ~345 ms each | 177 ms once, then 1.4–2.3 ms |

- Offscreen history materializes nearest-first within
  `chatprojection.DefaultMaterializeBudget` (4 ms) per frame. A width-only
  reflow keeps offscreen items at their previous heights until exposed; it never
  spends the budget in the commit frame (`BenchmarkDenseChatWidthCommit_500HeavyMsgs`).
  Benchmarks that open history call `settleHistory` before timing, so they
  measure the steady state rather than the budgeted settle.
- Core receipts use WAL with `synchronous=NORMAL`: commits survive process
  crashes without the per-commit flush that cost tens to hundreds of
  milliseconds on Windows.
- Local History reuses a stored entry when size, mtime, change key and file
  identity match a scan older than the timestamp granule; restore planning
  always reads files.
- A tool-round checkpoint used to decode the stored context, re-validate every
  committed message against the transcript, re-encode the context and the
  recovery archive, and rewrite ~16 MB of blobs. Message lists are now stored as
  tail rows (see [run recovery](run-recovery.md)), so a round validates, encodes
  and writes only the messages it adds. What still scales with history is an
  in-memory comparison and copy of message headers. A published checkpoint
  shares its immutable active message array with recovery; an archive with
  the same messages also shares that copy. The checkpoint benchmarks
  are gated on allocations; their allocation counts are flat from 560 to 2,000
  messages (GOMAXPROCS=2, i7-10750H Linux).
- Expanded file-edit rows lex at most 1 KiB synchronously; larger diffs get
  their syntax colors from a background lexer. On the 2,628-message session
  `apply_patch` rendering during history settle fell from 477 ms (worst row
  24 ms) to 134 ms (worst 9 ms). Markdown first paint is now the largest row
  cost (assistant messages average ~1.7 ms, the longest ~19 ms).
- The footer builds its pills into one sized slice; a reallocation per frame
  was the `BenchmarkIdleTick_200Msgs`/`BenchmarkAgentSwitchWarm_80Msgs`
  regression.
- Making Performance permanent also exercises footer overflow during ordinary
  chat. Retained fitting scratch keeps guidance and completion notices visible
  without rebuilding temporary slices on every paint. Three Linux/i7-10750H,
  Go 1.25.9, `GOMAXPROCS=2` runs of `BenchmarkFooterOverflowPaint` at 120×2
  measure 27.0–27.7 µs / 160 B / 14 allocations, versus 29.0–29.8 µs / 3,376 B /
  34 allocations before scratch reuse. These are component paint measurements,
  not terminal latency. Idle, warm-switch and tab-rederivation remain within
  their unchanged ceilings; the footer leaf now has its own allocation gate.

## Bounded question reading and review (2026-10-21)

`BenchmarkQuestionLongReflow` alternates 48/49-column layouts over a roughly
64 KiB question plus a similarly long choice. Initial Windows/amd64 Go 1.25.8
i7-9850H measurements found 74 ms per reflow: the shared `WordWrap` rescanned
the entire remaining suffix for every row. It now maintains the remaining width
incrementally, preserving existing line-break semantics. Three ten-iteration
samples measure 9.8–10.8 ms, about 16.7 MB and 12,185 allocations; the source is
reflowed only on content/geometry/calibration changes. These are diagnostic
component measurements, not a portable latency guarantee or an unbounded-size
promise.

`BenchmarkQuestionLongPaint` includes repeated Host layout and paint at 80×16
with the same long source. Caching the rail's short labels removes a per-frame
full-question width scan: 2.1–2.2 ms becomes 52–80 µs, 2,232 B and 23 allocations
in three ten-iteration samples. Complete source and tail remain reachable in the
bounded reader and editable final review. Existing allocation ceilings are not
raised.

Native sequential Windows 160×40, 80×24 and 60×18 captures exercise mixed choices,
wrapped questions, write-ins, explicit review/edit/Submit, workspace-panel
Hide, and preserved composer drafts. Another 80×24 run reads a 600-line question
and a long option through its final marker, reviews its complete answer and
submits through the connected core; a 60×18 run verifies the same long-content
review and submission with the rail hidden. Native pointer slash selection opens the
actual Sessions destination. This is selected-journey evidence, not every
possible terminal/agent scenario. The full native suite and bench gate still
report unrelated startup/session-platform failures and existing recovery-image
and database-startup allocation failures; no timeout or ceiling was relaxed.

## Command disclosure (2026-10-20)

`BenchmarkCommandOutputDisclosure` measures the first tool-body projection of a
1,000-line, 26 KiB command result, not provider execution or a cached full frame.
Three Linux/amd64, Go 1.25.9 i7-10750H samples at 120 columns
(`-benchtime=20x -count=3`) measured:

| Projection | Before | After |
|---|---|---|
| Compact | 1.09–1.21 ms; ~256 KB; 1,104–1,105 allocations | 87–101 µs; ~59 KB; 38 allocations |
| Expanded | 1.31 ms; ~571 KB; 5,091 allocations | 1.12–1.20 ms; ~563 KB; 5,090 allocations |

Compact rows now omit the output body rather than preparing an invisible
head/tail teaser. Expanded rows retain the complete supplied evidence. These
short component measurements are diagnostic, not portable latency guarantees;
no existing allocation ceiling or frame-work budget was raised.

## Native release schema startup (2026-10-19)

The full race suite exhausted the existing five-minute session-package budget
inside repeated schema initialization, not a deadlocked test. The initializer
autocommitted every table/index and reparsed the schema for 21 mostly failing
legacy column additions on every open. Current schemas now initialize in one
transaction; failed validation rolls back without changing existing rows.
The separate startup updater now handles older session formats; ordinary opens do not run conversion steps.

`BenchmarkSessionDatabaseStartup` measures fresh on-disk session creation and
close with WAL and durability enabled. Three Linux/amd64 Go 1.25.9 i7-10750H
samples, running alongside validation, measured 44.7–61.9 ms and 289 allocations
before, versus 9.89–10.05 ms and 172–174 allocations after (ten iterations).
Five-iteration race samples measured 308–609 ms before versus 119–131 ms after.
These are startup costs, not frame latency or portable timing guarantees.
The Linux allocation gate is 9,000 B / 215 allocations; no existing ceiling or
test timeout was raised. `TestMigrateFailureDoesNotLeavePartialSchema` also
guards rollback and preservation of preexisting data.

### Native Windows call-adapter allocations (2026-11-02)

The same unchanged fresh on-disk startup benchmark exceeded its allocation gate
on Windows/amd64. An allocation profile located the cost in escaping variadic
argument slices in modernc's Windows `LazyProc.Call` adapters, including file
I/O, locks, path conversion and virtual memory calls, not in another schema or
settings projection.

With Go 1.25.8, i7-9850H, `GOMAXPROCS=2`, ten iterations and three repetitions:

| Workload | Original adapters | Fixed-arity entry points using `syscall.SyscallN` |
|---|---|---|
| Fresh session database, schema, WAL and close | 30,616–30,641 B/op; 728 allocations | 7,931–8,129 B/op; 193–194 allocations |

The independently repeated after run took 26.66–26.83 ms/op. This is native
database startup and close, not frame latency or a portable timing promise.
The 9,000 B / 215-allocation gate, benchmark workload, WAL, synchronization and
atomic schema initialization are unchanged.

The local [libc](../../third_party/modernc-libc/CRUDE.md) and
[memory](../../third_party/modernc-memory/CRUDE.md) replacements retain the
complete pinned upstream modules, versions and licenses. Only the existing
Windows call adapters change. Fixed-arity pointer annotations protect direct
calls, while indirect and pending operations retain explicit caller-owned
memory until native completion. Native regressions cover actual bytes/counts,
Unicode paths, errno, lock conflicts, allocation/free failures, GC pressure and
a pinned pending read completed through a native event. Repeated synchronous
I/O allocates zero argument slices; the same regression reports two allocations
with the original adapters.

The upstream memory suite initially exhausted a shared 180-second package
budget at `Test3Big`. All 16 discovered top-level cases then ran exhaustively,
one per process with the same 180-second budget per case and unchanged data
sizes/assertions. Each passed in 1.2–15.4 seconds, with no exclusions. This
separates accumulated suite duration from a stalled or weakened allocator test.

## Large language inventories (2026-12-04)

`BenchmarkResolveAssemblyManyCustomLanguages` resolves 2,048 custom language
identities in one assembly without starting a process. On Windows amd64 the
single before sample took 3.17 s and 799 MB of allocation. Three after runs
measured 8.8–11.1 ms, 2.58 MB and 4,164 allocations per assembly. The allocation
ceiling is 3,200,000 B and 5,200 allocations. Prepared resolution validates and
indexes the same settings and catalog once per batch.

## Sparse Git History searches (2026-12-03)

`BenchmarkGitLogSparseSearch` scans 100,000 nonmatching native log records
before a typing match. On Windows with an i7-9850H and `GOMAXPROCS=2`, three
samples allocated 19.24 MB per walk when copied field by field and 8.04 MB
after copying only matching records. The gate caps the walk at 8.5 MB and
100,100 allocations. The final samples took 64–68 ms under concurrent
validation. These numbers measure parsing and matching, not Git startup,
storage latency, transport or presented frames. Git walks, fuzzy matching
and graph preparation run off the UI thread; each accepted page only adds
its new rows to the mounted list.

## Git comparison reliability (2026-10-19)

The long-line reproduction uses the real Git dock and review with one 2,000,000-
character line, plus an empty untracked file. The old painter materialized two
complete grapheme arrays on every visible row before clipping, making the shell
unresponsive despite preparation running in a command. Three Linux/amd64,
Go 1.25.9, i7-10750H runs (`GOMAXPROCS=2`, `-benchtime=3x`, `-count=3`) of
`BenchmarkGitDiffLongLinePaint` at 120×12 measured:

| Source line | Before | After |
|---|---|---|
| 128 characters | 32.8–33.5 µs; 25,613 B; 30 allocations | 30.9–49.4 µs; 637 B; 17 allocations |
| 2,000,000 characters | 338–356 ms; 725,698,080 B; 70 allocations | 44.8–48.4 µs; 637 B; 17 allocations |

Other checks were running during the after measurement; this is component paint,
not isolated terminal latency. All source bytes remain available for copy and
reviewed mutation. A 100,000-line addition uses three presentation spans instead
of a second 100,002-row array during install and split. Preparation, I/O and
source search remain distinct background costs. Live typing found another UI
stall in synchronous Find; search now runs on immutable snapshots, cancels old
queries and visibly bounds match storage. Existing allocation gates are unchanged.

Sequential real shell captures at 160×40 and 80×24 cover large-line Find, split,
empty files, a clean repository and historical read-only previews. A separate
100,000-line replacement preserves complete +100,000/−100,000 stats and shows
the explicit first-10,000 search-match limit. A deliberately stalled Git smudge
filter leaves input responsive, settles the preview's timeout, and recovers via
Ctrl+R after the filter is removed. That journey also caught a missing exact
screen payload on the review's keyboard Refresh path.

### Sparse geometry completion on native Windows

The final sparse iterator uses a value cursor instead of escaping nested iterator
closures. Three Windows/amd64, Go 1.25.8, i7-9850H runs at 120×12
(`go test ./tui/screens/gitdiff -run '^$' -bench 'BenchmarkGitDiffLongLine' -benchmem -benchtime=100x -count=3`, default GOMAXPROCS=12) measured:

| Workload | WIP sparse iterator | Completed value cursor |
|---|---|---|
| 128-character line, left edge | 23.3–27.6 µs; 1,145 B; 27 allocations | 25.4–29.5 µs; 632 B; 17 allocations |
| 2,000,000-character line, left edge | 22.4–23.0 µs; 1,145 B; 27 allocations | 23.5–25.4 µs; 632 B; 17 allocations |
| 2,000,000-character line, far right | 20.9–21.1 µs; 1,145 B; 27 allocations | 21.5–22.3 µs; 632 B; 17 allocations |

The WIP sample used ten iterations; the completed sample used 100. These small
timing differences are not a speedup claim. The removed ten allocations bring
all three workloads below the unchanged 800 B / 22-allocation ceilings; far-right
paint now has its own gate. A later run during integrated checks measured up to
36.6 µs and 634 B, still 17 allocations. Component paint is not full-shell or
terminal latency, and source preparation/search remain separate background costs.

Native sequential 160×40 and 80×24 captures exercise far-right Find in real Git
reviews and local disk comparisons of the 2 MB line, including an empty untracked
file and local split/unified fallback. Explicit fixture-oracle tests cover sparse
grapheme/tab/control/CRLF boundaries, exact partial copy, recalibration, in-flight
preparation, replacement, close, workspace switch/failed-switch restoration and
shutdown. The original horizontal-content assertion remains and now goes through
the owned reflow command/result lifecycle rather than expecting a synchronous scan.

This is not an all-repository-gates-passing baseline. The native full bench gate
passes the comparison and frame workloads but fails the unchanged large-image
recovery publication allocation ceiling (8,693 allocations versus 190). A separate
three-iteration sample reproduces roughly 10,456–10,462 allocations; short samples
include additional database startup costs. No recovery-publication implementation
or ceiling was changed by the comparison completion. An allocation profile locates
the dominant object count in modernc's Windows ReadFile/WriteFile adapters during
SQLite page I/O, not in comparison traversal. The native normal suite also
reproduces the directory-watch rename failure in
`TestDocumentWatchRemovedDirectoryReleasesAndReopens`; core/session journey timeouts
in the concurrent full run passed when rerun in isolation. These failures remain
open, not hidden by skipped tests or relaxed limits.

The full native race run (`CC=gcc`, `go test -race -p=2 ./... -count=1 -timeout=600s`)
completed without a data-race warning, but failed the existing 1100×1100 clipboard
image response wait, one temporary-directory cleanup in
`TestEditorAgentSwitchWorkBounded`, and the same directory-watch rename test. The
control visual harness did not fail. After the final cancellation hardening,
complete normal core/viewmodel packages pass, all five comparison screen packages
pass normally and under race, and three repeated focused App/control race runs
pass. Build, whole-repo lint, design/docs and non-cgo Linux/macOS cross-builds pass.
Native Windows capture covers the selected comparison journeys, not every lifecycle
or another platform's terminal. Zig's Windows race executable failed before tests
with a ThreadSanitizer allocation error; the successful native race checks use GCC.

## Connected clipboard image preparation (2026-10-18)

The real connected clipboard journey with an uncompressed 1100×1100 PNG failed
its unchanged eight-second post-admission response wait under `-race`. A CPU profile located
repeated large context/recovery writes and repeated multipart JSON decoding before
the provider request, not a detected memory race or corrupted clipboard bytes.
Starting a committed input no longer republishes its initial recovery envelope;
receipt-only publications update the revision without rewriting unchanged context
payloads; token estimation decodes multipart once instead of three times.
Three repeated race runs pass all twelve combinations of Ctrl+V/bracketed paste
and 91-byte/4,843,302-byte images, checking exact bytes and one provider request.
For the large image, capture takes 3.16–3.28 s and admission 3.33–3.48 s; Enter to
visible response takes 9.70–10.16 s, including admission. The remaining response
wait is 6.31–6.69 s, within the unchanged eight-second bound. Race instrumentation
is deliberately included here; these are not normal-build latency claims.

Three Linux/amd64, Go 1.25.9, i7-10750H runs (`GOMAXPROCS=2`, `-benchtime=3x`,
`-count=3`) measure the leaf costs separately from the connected user journey:

| Benchmark | Before | After |
|---|---|---|
| `BenchmarkEstimateMultipartImage/bytes_4194304` | 63.1–64.9 ms; 25,217,048–25,217,080 B; 50 allocations | 21.6–23.0 ms; 8,405,688–8,405,720 B; 17 allocations |
| `BenchmarkPublishContextRecoveryImage/bytes_4194304` | 170.0–175.2 ms; 43.4–46.2 MB; 156–162 allocations | 162.4–169.0 ms; 33.6–37.8 MB; 143–153 allocations |

SQLite still retains the complete archive and recovery context; this is not a
claim that large-media persistence is constant-cost. Trigger-based tests prohibit
rewriting unchanged source payloads while checking exact recovery bytes, rollback
and stale-revision rejection. No timeout or existing allocation ceiling was raised.

## Document-owned syntax acceptance (2026-10-18)

The former 256-line viewport restart inverted Python docstring/code and long
block-comment boundaries. Lexing now runs once per document revision off the UI
thread; visible cell maps project compact source spans without re-lexing on scroll.
Three Linux/amd64, Go 1.25.9, i7-10750H runs (`GOMAXPROCS=2`, ten iterations,
`go test ./tui/editor -run '^$' -bench '^BenchmarkSyntax(LongPythonViewport|DocumentPreparation)' -benchmem -benchtime=10x -count=3`)
measured 376–404 ns / 0 B / 0 allocations for a warm 40-line viewport inside a
20,000-line Python string. The old, incorrect warm path measured 1.60–2.17 µs /
640 B / 40 allocations (1,000 iterations, GOMAXPROCS=12); timings are not an
isolated same-configuration speedup claim.

Complete source preparation is separate: 200 lines measured 0.72–0.75 ms /
369,072–369,073 B / 5,878 allocations; 20,000 lines measured 60.1–62.1 ms /
35,525,028–35,525,046 B / 560,290 allocations. These are cumulative allocation,
not retained heap or input-to-terminal latency. Chroma's regex machinery remains
allocation-heavy. Removing its repeated string coalescing reduced the 20,000-line
preparation from 209.9 MB to 35.5 MB; two concurrent workers bound active parses,
and superseded revisions cancel before replacement admission. New allocation
ceilings retain roughly 20% headroom; no existing ceiling is raised.

Real shell captures at 160×40 and 80×24 cover direct jumps deep into the string,
the far-away closing delimiter and subsequent executable code, plus dark/light
themes. Regression journeys cover offscreen delimiter deletion/undo, tab changes,
CRLF/Unicode, pending navigation and stale close/replacement results. Existing
paint goldens remain unchanged; cold source work is not hidden in warm-paint
benchmarks.

### Typing presentation regression (2026-10-19, native Windows)

The first async-syntax implementation cleared every visible colour map on each
source edit. A deliberately blocked replacement lexer reproduces 678 unchanged
visible cells changing to plain ink after a single identifier character. Waiting
for completion before painting hid this regression in the original acceptance.
The same pending-frame assertion now observes zero unrelated colour changes.

Visible decorations now map through the existing 32-revision line journal. Inline
edits retain current grapheme/tab geometry; line insertion/deletion shifts surviving
rows. New parse results atomically replace this provisional ink, so an offscreen
delimiter edit still updates the complete downstream context. Missing history,
whole-source replacement, theme and width changes do not reuse unrelated maps.
The journal retains at most 4 KiB per inline edit, never large paste payloads.
The native capture additionally caught diagnostics dropping underlines on
unchanged lines after every edit. Diagnostic paint now retains only mapped
unchanged rows; touched rows discard old ranges, and hover/navigation still
refuse prior-revision diagnostics. The connected presentation test includes
diagnostic ink and checks complete cell attributes, not just syntax colours.

`TestConnectedEditorTypingKeepsUnchangedPresentation` exercises real framed editor
edits and paints before and after their commands at 160×40 and 80×24. It checks
unchanged source/sidebar cells and replays the exact views through Bubble Tea's
real terminal renderer. One sample emits 40–83 bytes for character frames and 19
bytes for acknowledgement-only frames (including a test title marker), without
clear-screen or alternate-screen resets. Key-to-View measured roughly 0.6–1.8 ms
for this 2,000-line fixture; that is not physical terminal latency. Sequential
native captures cover paced individual characters at both sizes with real gopls
diagnostics; static screenshots alone do not establish transient-frame behavior.
Final before/after captures have zero changed pixels in the untouched source-body
regions at both sizes. The narrow stable-geometry check types inside a comment:
typing past the right edge legitimately scrolls the viewport, and changing Go
syntax can legitimately replace the server's diagnostic set.

Three Windows/amd64, Go 1.25.8, i7-9850H runs (`GOMAXPROCS=2`) measured
`BenchmarkSyntaxMapInlineDecorations` at 3.14–3.20 µs, 688 B and two allocations.
Its new allocation gate is 830 B / three allocations; no existing ceiling changes.
`BenchmarkSyntaxTypingPendingPaint` separately includes source mutation, buffer
cache rebuild and viewport paint with the parser blocked: about 0.32–0.36 ms /
204–206 KB for 200 lines and 1.08–1.23 ms / 1.89 MB for 20,000 lines. Both are about
943–956 allocations, not a constant-cost editing claim; piece-table rebuilding and
history still contribute. These are repeated steady samples, not a direct timing
comparison with the shorter ten-iteration reproduction.

Mapping preserves coloured cells that were previously blanked; converting their
existing hex colours directly through the shared rendering conversion avoids a
per-cell boxed colour allocation. Warm editor paint remains below all unchanged
ceilings (about 754 B / 84 allocations at 80×24 and 1,378 B / 146 at 120×40).
Final affected editor/shell/viewmodel packages, repeated focused race checks,
build, lint, design/docs and affected Linux/macOS cross-builds pass. The full
normal run before the diagnostic-paint refinement fails only the already-recorded
directory-watch rename test; the full bench gate fails only the unchanged large
recovery-image allocation ceiling (8,693 versus 190 allocations). Those repository
failures remain open; they are not evidence of an all-green full-suite result.

## Editor pointer acceptance (2026-10-17)

Stationary selection scrolling uses one owner/tick-fenced 50 ms repeat, not a
motion-event-sized scroll. `BenchmarkPointerScrollMutation` isolates warm
gesture/viewport mutation from paint. Three 1,000-iteration Linux/amd64 runs
(`GOMAXPROCS=2`, Go 1.25.9, i7-10750H) measured 2.90–5.70 µs / 265 B / five
allocations for 200 lines and 2.86–3.08 µs / 326 B / six allocations for 100,000
lines. These include scheduling the next command, not waiting for its timer or
terminal transport. They are local acceptance measurements, not timing ceilings.

The unchanged `make bench-gate` passes: editor paint/scroll repaint remains
3,936 B / 546 allocations at 80×24 and 7,360 B / 993 allocations at 120×40;
large-file 120×40 paint is 7,488 B / 993 allocations. Real Linux captures at
160×40 and 80×24 exercise held edge scrolling, release stop, gutter/thumb drags,
horizontal scrolling and selection replacement with Undo/Redo.

## Editor transaction acceptance (2026-10-17)

The source-boundary/history correction keeps existing allocation ceilings.
`make bench-gate` on Linux/amd64, Go 1.25.9, i7-10750H reports 3,936 B / 546
allocations for 80×24 editor paint and 7,360 B / 993 allocations for 120×40
paint and scroll repaint. Large-file 120×40 paint reports 7,488 B / 993
allocations. These measure component paint, not terminal transport latency.

Three ten-iteration runs of
`GOMAXPROCS=2 go test ./workspace -run '^$' -bench '^BenchmarkDocumentDurableEditAfterHundredOps$' -benchtime=10x -count=3`
include SQLite publication after 100 accepted edits. The 4 MiB case measures
2.99–4.85 ms / 4.236 MB / 135–137 allocations per edit, within its unchanged
16 ms gate; SQLite page growth is 1,638 B/op. Other repository checks were
running concurrently, so these are acceptance measurements, not an isolated
before/after speedup. Undo suffix normalization is bounded by retained history
but can be quadratic; these ordinary-edit numbers do not measure its worst case.

## Semantic control acceptance (2026-10-12)

The initial control integration failed existing allocation gates: idle tick
44,416 B, warm switch 46,042 B, and two-agent presentation 123,371 B per operation.
Profiles located unnecessary semantic mount construction on ordinary Host layout
and a per-lookup glyph table escape. Semantic inventory now starts only on
explicit observation; observed lifetimes still reconcile unmounts. Glyph lookup
uses allocation-free value defaults and retains theme overrides. No frame or
model mutations were suppressed and no ceiling was raised.

The complete `make bench-gate` rerun on Linux/i7-10750H with `GOMAXPROCS=2`
measured 12,612 B / 204 allocations for idle tick, 14,238 B / 202 for warm agent
switch, 39,770 B / 560 for editor-plus-agent presentation, and 46,464 B / 489 for
two-agent presentation. All current gates passed. These are local benchmark
measurements, not network/terminal latency. Explicit inspection remains source-sized
hashing work and returns at most 128 records within a 64-KiB serialized page;
it never exports every virtual row to find a mounted control after the first 4,096.

## Core/shell resource checkpoint (2026-10-09)

Parent-supplied real-process acceptance sampled twenty retained workspaces and
ten independently rendered CLI tmux shells. The initial core sample recorded
138,440,704 B RSS, 222 file descriptors and roughly 10% CPU; ten shell processes
aggregated 740,962,304 B RSS, with roughly 10–13% CPU each during a two-second
sample. These are initial workload/process observations, not settled idle rates,
a prior-architecture comparison, final optimized numbers or proof of a smaller
footprint. Retained ownership alone is not a performance result.

Final isolated binary rerun measured 139,075,584 B core RSS, 222 FDs, 9% of one
CPU over two seconds; ten shells aggregated 730,644,480 B RSS and about 9–11.5%
CPU each. This remains an observed short post-startup sample, not settled idle
or a comparison against the pre-extraction architecture.

`workspace.BenchmarkDocumentDurableEditAfterHundredOps` measures SQLite-backed
accepted edits after 100 commands at 4 KiB, 1 MiB and 4 MiB, including allocations
and `sqlite-growth-B/op`. The source contains a 16 ms ordinary-edit budget for the
4 MiB case with at least ten iterations. Parent verified three 10-iteration
measurements of the final checkpoint-v2/delta implementation: 4 MiB ordinary
durable edits took 2.20–2.45 ms and about 4.24 MB allocation versus 46–57 ms /
about 27 MB before. Accepted operation deltas, affected-author history metadata
and exact durable SQL receipts commit in one revision-CAS transaction. The SQL
receipt ledger remains durable/growing; only its per-document in-memory cache
is bounded at 256 entries. Rolling history retains at least 512 at its 1,024
operation boundary. These are service/SQLite edit timings, not full-shell
presentation latency or a settled process-resource comparison. Do not substitute an ephemeral text helper benchmark or
omit durable receipt/history growth. Final results must state binary/source,
hardware, workload, command, repetitions and memory/storage/latency separately.
Independent parent rerun on Linux/i7-10750H (`go test ./workspace -run '^$'
-bench '^BenchmarkDocumentDurableEditAfterHundredOps$' -benchtime=10x -count=3`)
measured 0.807–0.832 ms / 48.6–49.3 KiB for 4 KiB, 0.921–0.981 ms /
1.094 MB for 1 MiB, and 2.136–2.238 ms / 4.240 MB for 4 MiB. SQLite page growth
was 1,638 B/op in each case, excluding total WAL bytes. No existing allocation
ceiling was relaxed. Structural checkpoints/cold replay remain separate costs.
See [review workflows](../guides/core-shell-workflows.md) and the
[active acceptance plan](../plans/core-shell-separation.md).

## Main View Panes (2026-10-08)

### Aligned Git/local comparison reader

Three Linux/i7-10750H runs (`GOMAXPROCS=2`, 200 ms, 10,000 source lines,
160×40 viewport) measured 266–279 µs / 149,701 B / 311 allocations for syntax
diff paint and 291–299 µs / 143,624–143,625 B / 539 allocations for aligned
plain-source paint. Preparation is separate, off-UI: 16.4–17.2 ms and about
16.9 MB for the plain 10,000-line fixture. Whole-document fallback lexing and
temporary per-grapheme width slices initially cost 131–135 ms / 265 MB; removing
that unnecessary plain-text work restored bounded preparation without changing
rendering. Paint allocation gates add modest headroom; no prior gate is loosened.
These are reader/component timings, not filesystem, full-shell or terminal
transport latency. Syntax preparation and query changes remain source-sized work.

### Main-group presentation

At 200×50, with 300 mixed-role messages per retained agent, three isolated
Linux/i7-10750H runs (`GOMAXPROCS=2`, 200 ms benchmark duration) measured:

| `BenchmarkMainPane` stage | Time/op | Bytes/op | Allocs/op |
|---|---:|---:|---:|
| Presentation: editor + dense agent | 0.804–0.844 ms | 39,536–39,538 | 554 |
| Presentation: two dense agents | 0.909–0.932 ms | 46,210–46,213 | 486 |
| Divider mutation, no presented frame | 15.8–16.3 µs | 9,751 | 44 |

Presentation includes the real `App.View` compositor/ANSI path, not terminal
transport or emulator latency. Divider mutations and drag previews keep dense
message generations warm; release commits final width using existing lazy
viewport/overscan reflow. Warm agent switching still fits its unchanged
15,000 B / 315 allocation gate: 14,075–14,128 B, 197–198 allocations,
153.8–157.0 µs. Main-pane ceilings add bounded headroom; no existing gate is raised.

The 2026-11-12 highlight checkpoint exposed a divider mutation regression:
three 500 ms Linux/i7-10750H, Go 1.27.4, `GOMAXPROCS=2` runs measured
43.3–45.4 µs, 34,152–34,153 B and 230 allocations against the unchanged
11,750 B / 54 allocation ceiling. An allocation profile traced the added work
to cloning the language catalog during every automatic highlight reconciliation.
A constant-size preference read and an early check for the highlight port avoid
that copy. Three repeat runs measured 14.8–15.2 µs, 1,720 B and 43 allocations.
This benchmark exercises the real dense-pane pointer update with a local test
workspace, not a connected provider or terminal presentation. A separate
regression checks zero steady-state allocations with a connected highlight
fixture, and connected/installed-provider tests check that highlights still work.
No existing ceiling was raised.

## Recovery Disclosure Clock (2026-10-05)

The compact recovery row caches expanded diagnostic evidence separately from
its clock-driven header. `BenchmarkExpandedRecoveryClockShort` and
`BenchmarkExpandedRecoveryClockDense` exercise real renderer export with one
versus 2,000 diagnostic paragraphs, keeping a live countdown and Retry now
target. Three Windows/i7-9850H runs measured 3.75–3.90 µs per clock update:
2,467 B / 23 allocations for the short case and 2,066–2,068 B / 24 allocations
for the dense case. Work does not grow with the diagnostic's retained rows.
These are projection/export measurements, not full-shell paint timings.
The existing repository allocation ceilings remain unchanged.

## Workspace Home (2026-10-02)

`BenchmarkLauncherDenseFrame` paints and relays out a 160×40 home screen with
1,000 recent workspaces. With the original outlined controls, right-pane resource
spacing and aligned edges, three Linux/i7-10750H runs measured 146.8–181.3 µs,
14,930–14,931 B and 96 allocations per frame. The benchmark also asserts that
animation/paint frames never rebuild the resource index. Pending listing loads
use the fast shared clock for the ProgressRule; settled home returns to the
ordinary 400 ms idle tick. These are screen timings, not complete shell timings.

## Capability Integration And Plain-Text Recovery (2026-10-01)

The complete bench gate passes with the capability/runtime/TUI integration.
`BenchmarkDenseChatSingleRowChange_500Msgs` was reproduced at 3,218 allocations,
64 KB and 0.543–0.545 ms. The profile located the work in Markdown rendering,
not the new catalogs or shell painting. A narrow plain-text fast path recognizes
only space-separated ASCII letters without leading/trailing whitespace; markup,
punctuation, newlines, URLs and indented code keep the full Markdown path.
Three isolated Linux/i7-10750H runs now measure 196 allocations, 24,537–24,538 B
and 0.377–0.381 ms per changed-row presentation. Rich hierarchy/color tests stay
unchanged, and the existing 65,000 B / 2,740 allocation ceiling is not loosened.
Earlier Markdown overages recorded below are historical and now resolved.

## Oversized Context Extraction (2026-09-29)

`BenchmarkExtractionCursorOversizedToolResult` reads a 2 MB text tool result as
complete attributed parts of a 60K-token request budget. Three runs on
Linux/i7-10750H measured 7.26-7.85 ms, 6.37 MB and 134 allocations per complete
split with the earlier chunk splitter; the chained-part cursor measured
7.58-8.07 ms, 6.35 MB and 210 allocations on 2026-11-26. Work runs on the compaction owner, never the UI thread, and is proportional
to source size rather than allocating a maximum-context buffer per item.
The benchmark excludes provider latency and does not assert summary quality.
See [adaptive context handling](adaptive-context.md) for capacity, transactional
recovery and source-retention contracts.

## Editor Savepoints And Gutter (2026-09-26)

Measured on Linux/i7-10750H, two isolated runs. Immutable piece-span savepoints
make a change/revert identity check on a 100,000-line buffer cost 79.6-81.8 ns,
0 B and 0 allocations (`BenchmarkBufferSavepointManualRoundTripLargeFile`).
This checks bytes, not a probabilistic hash, and is distinct from the cached
`Buffer.IsDirty` query.

`BenchmarkImmediateGitGutterLargeFile` measures a real edit plus undo on a
20,000-line file: 1.66-1.67 ms / 3.59 MB / 91 allocations with a tracked Git
baseline, versus 1.72-1.97 ms / 3.58 MB / 48 allocations without annotations.
The untracked-file control measures 2.71-2.79 ms / 5.73 MB / 56 allocations.
Most allocation remains in existing PieceTable mutation/cache construction;
ordinary tracked changes re-diff only the affected line window. Full replacement
and changes touching a large existing hunk may require a larger exact diff.

Known independent gate failure: `BenchmarkDenseChatSingleRowChange_500Msgs`
reports 3,217 allocations against its 2,740 ceiling. Three isolated runs of
both untouched commit `a348e22` and this worktree reproduce exactly 3,217
allocations with `CGO_ENABLED=0`. Its Markdown rendering profile is unrelated to
the editor/settings/history changes. The ceiling remains unchanged.

The 2026-09-28 Markdown restoration preserves that allocation profile: three
isolated `BenchmarkDenseChatSingleRowChange_500Msgs` runs measured 3,216
allocations and 0.586-0.598 ms per update. Native bridging now shares the colour
map across each rendered block and retains styles across line breaks. The
existing 2,740-allocation gate overage remains; no ceiling was loosened.

## Warm Agent Switching (2026-10-07)

`BenchmarkAgentSwitchWarm_80Msgs` retains renderer-source generation checks while
reusing the active screen's item, row-start and prefix storage. Indexed payloads
avoid boxing complete rows and always resolve against the current snapshot; no
second per-source cache or frame suppression was introduced.

| Measurement | Before | After |
|-------------|--------|-------|
| Bytes/op | 31,661-31,663 | 14,491-14,504 |
| Allocs/op | 270 | 193-194 |
| Time/op | 172.4-178.1 us | 158.7-181.6 us |

Linux/i7-10750H measurements use `GOMAXPROCS=2`, three normal benchmark runs and a
bounded validation run. Timing ranges overlap; the verified improvement is about
54% fewer allocated bytes and 28-29% fewer allocations, not a guaranteed latency
speedup. Profiles locate the removed allocations in list installation. A warmed
list-installation regression fails with 84 allocations before and passes with zero
after. Source collisions, changed-row paint, snapshot lifetime, selection, scroll
and disclosure contracts remain guarded. The existing 15,000 B / 315 allocations
gate is unchanged. This benchmark paints the shell, not the ANSI/terminal path.

## Recovery publication measurement on Windows (2026-11-14)

`BenchmarkPublishContextRecoveryImage` measures repeated recovery publication of
an unchanged immutable image. The first recovery publication now runs before the
timer, after the initial input publication. Previously its one-time payload-cache
fill was divided by the machine-dependent calibration count: ten-iteration Windows
samples reported 1.69–2.11 MB/op even though later publications reused the payload.
That made the steady-state allocation gate depend on disk speed and iteration
count. The fixture still commits the full recovery once, then measures the same
real subsequent publications; no publication, source bytes, durability check or
allocation ceiling is removed. This benchmark does not attest cold first-recovery
latency or allocation cost.

## Context Publication (2026-10-07)

The revision-fenced context publisher is covered by the canonical benchmark gate.
Three Linux runs with `GOMAXPROCS=2` measured:

| Benchmark | Time/op | Bytes/op | Allocs/op | Allocation ceiling |
|-----------|---------|----------|-----------|--------------------|
| `BenchmarkPublishContextReplaceUnrelatedArchiveHistory/unrelated_0` | 0.82-0.84 ms | 8,095-8,100 | 156 | 10,000 B / 190 allocations |
| `BenchmarkPublishContextReplaceUnrelatedArchiveHistory/unrelated_2000` | 0.71-0.74 ms | 8,087 | 157 | 10,000 B / 190 allocations |

This measures a real SQLite replacement transaction including the immutable
identity lookup, not a proxy counter. Unrelated archive size adds no payload
scan or allocation growth. The removed historical scan comparison cost about
6.5-6.7 ms, 2.32 MB and 34,010 allocations for 2,000 unrelated rows; no legacy
scanner remains in the product or benchmark suite. Timing is reported, not
hardware-gated. Allocation limits are machine-readable in
`scripts/perf_ceilings.txt`; the gate parses named sub-benchmarks as well as leaf
names. Owner-source size and dense UI presentation have separate existing gates.

## Purpose

The compact-result follow-up (2026-11-09, Linux/i7-10750H, `GOMAXPROCS=2`)
adds `BenchmarkDenseCommandSettlementPresentedFrame`: 2,000 command starts and
their exact late settlements, plus one active command. Three isolated runs
measured 36.0–39.9 µs, 22.2 KB and 59 allocations per presented frame. The
allocation gate is 27,000 B / 72 allocations; wall time remains observational.
Process-lifetime indexing happens only on source changes, not on clock frames.
Optional provider outcomes also keep ordinary checkpoint copies within the
unchanged append/recovery allocation ceilings.

A CPU-hammering regression in a tick-driven TUI is almost never one
function getting fatter — it is a **call-frequency regression**: cached state
re-dirtied every tick until steady state becomes a full-session re-render.
Per-call benchmarks are nearly blind to it (every individual call still looks
cheap), so the performance system is deliberately layered:

1. **Leaf gate** — per-call paint/alloc benchmarks with allocation ceilings,
   catching a function getting fatter.
2. **Scenario gate** — work-budget tests over whole frames driven through
   `app.handleTick` + `paintShellFrame`, with render work counted at pipeline
   chokepoints, catching anything that re-dirties cached state per tick.

No benchmark threshold is allowed to justify violating rendering correctness,
terminal-width invariants, component ownership, or accessibility semantics.

## Resume And Lifecycle Freezes (2026-09-10)

Activity tree follow-up (2026-09-25, Linux/i7-10750H):
`BenchmarkDenseActivityPresentedFrame`, 4,000 settled file reads plus one active
command at 100 columns, measures each blinking-dot presentation separately from
source mutation. Caching summary/visible membership at source-change boundaries
reduced 199-201 us / 36 KB per frame to 6.6 us / 3.3 KB for the original one-leaf
window. Retaining two request rounds measures 10.7 us / 5.1 KB, including the
additional completed leaf. Stable action/operand/metadata color spans and
span-preserving wrapping measure 12.2-12.9 us / 6.1 KB for the same retained
window. The six-tool / whole-request-round retention floor measures 30.7-31.0 us
/ 14.2 KB per frame (three isolated runs), now painting six leaves instead of
two. Completed source messages are not rescanned on ticks; model updates are not
deferred or discarded. Live local-provider acceptance exercised nine promoted
thought/read requests, stop, expanded tree disclosure, and passive resume at
160x40 and 80x24. Long thoughts rejoin the tree on completion; pane-to-tree
boundaries retain exactly one transcript-owned spacer.

`BenchmarkTextTidePaint` measures the shared paint-only summary/activity ink
sweep at 15.8-16.3 us and 192 B / 2 allocations for a 120-column line (three
isolated runs). The clock does not invalidate summary Markdown or transcript
row snapshots. Live captures covered semantic chunk replacement, expanded
history, stop, passive resume, model-accounting disclosure, and dark/light
desktop/narrow terminal layouts.

`BenchmarkLargeOpenDiff` covers a fully expanded 3,000-line Go diff, without
omitting any source rows. A bounded render-local syntax cache avoids tokenizing
identical segments repeatedly: repeated source fell from 130-143 ms / 39 MB to
13.6-13.8 ms / 8.9 MB. The all-unique control remains 130-132 ms / 39 MB. The
existing race-instrumented `TestProviderWaitWithLargeDiffRemainsResponsive` now
passes its unchanged 500 ms first-frame ceiling; before this correction it took
6.7 seconds even in isolation. The cache is per file/render and capped at 256
entries, with independent gutter/background spans for each painted row.

Measured on Linux/i7-10750H. The archive reproduction reads a session DB in
read-only mode without starting a backend or transmitting its contents.

| Stage / workload | Before | After |
|---|---:|---:|
| Archive first paint, 694 display rows / 15,108 parsed diff rows | 23.9 s | 625 ms |
| Archive hydration, same transcript | 145 ms | 1.4 ms |
| `BenchmarkLargeDiffPreview`, 3,000 source rows | 8.36 s / 39.7 MB | 8.0 ms / 2.67 MB |
| `BenchmarkOpenIndexedHistory`, 500 snapshots x 1,400 entries | 5.19 s / 939 MB | 12.1 ms / 368 KB |
| Shutdown during memory maintenance delay | 3.05 s | Immediate cancellation and join |

Diff lexer selection is per file, not per wrapped line. Collapsed previews count
the full visual extent for their footer but tokenize/paint only the preview
budget. Local-history startup recovers unindexed manifests/plans only; indexed
snapshots and their entries were committed atomically. Loading a manifest for
restore or verification still checks its hash. Hydration normalizes stopped
streams and publishes one transcript instead of every growing prefix.

Resume visibility is applied before row geometry: context-only provider envelopes
without display snapshots produce no display rows. Otherwise each recalled-memory
envelope becomes two blank fallback rows, sorted after visible messages by the
later persistence timestamp. `TestAgentView_ResumeContextOnlyMessagesDoNotCreateBlankTail`
covers SQLite round-trip, one and six turns, immediate/settled frames, and narrow
resize. Explicit restore/compaction snapshots remain visible. Lazy width reflow
still touches viewport plus overscan only; its second materialization pass must
invalidate the height index when it changes newly exposed rows.

Memory shutdown no longer starts a new provider request or waits a fixed five
seconds. It cancels optional extraction/maintenance, joins workers before the
workspace DB closes, and preserves durable turn mirrors and extraction watermarks
for recovery, including when reopening the same session.

`TestProviderWaitWithLargeDiffRemainsResponsive` guards the large-diff wait-frame
regression. For local diagnosis, set `CRUDE_TEST_ARCHIVE` to a session DB and run
`go test ./tui/viewmodel -run '^TestResumeLatencyArchive$' -v`.
`TestLiveOllamaWaitLatency` is separately opt-in with `CRUDE_TEST_LIVE_OLLAMA=1`:
it privately reads configured Ollama Cloud credentials, uses `glm-5.3`, synthetic
context, and a temporary session/project. It never sends the archived transcript.
Three measured 425 KB live requests completed in 5.20-6.65 s with 332-443 UI
frames each, a 4.2 ms maximum update, and a 365 ms maximum paint for the large
synthetic input. The intermittent multi-second live-provider pause was not
reproduced in those runs. Isolated archive copies were also checked through
`scripts/tuishot.sh` at 160x40 and 80x24, including scroll and application exit.

### Status overhaul hot paths (2026-09-10)

The active header reads generation-cached request usage, and project status reads
diagnostic counters maintained at diagnostic mutation boundaries. On the same
i7-10750H reference machine:

| Benchmark | Workload | Result |
|---|---|---:|
| `BenchmarkProjectInsightsCached10kDiagnostics` | Project snapshot after 10,000 reported diagnostics | 67 ns/op, 0 B/op, 0 allocs/op |
| `BenchmarkUsageSummaryCached1000Requests` | Per-agent summary after 1,000 request records | 108 ns/op, 0 B/op, 0 allocs/op |

Painting, ticks, focus changes, and merely opening another tab must not scan the
diagnostic cache or request ledger. Mutations invalidate the exact aggregate.

A usage report changes that aggregate on the workspace actor, where each other
agent of the workspace waits. Until 2026-12-30 it read all earlier requests of
the session again: a session with 3,000 requests held the actor for 50 to
130 ms on a busy computer, and the Performance button blinked. The usage ledger
(`workspace/usage_ledger.go`) now changes only the totals of one agent
(i7-9850H, Windows):

| Benchmark | Before | After |
|---|---:|---:|
| `BenchmarkUsageReportLongSession/100` | 314 µs/op, 491 KB/op | 5.4 µs/op, 2.5 KB/op |
| `BenchmarkUsageReportLongSession/10000` | 35.8 ms/op, 73.5 MB/op | 5.2 µs/op, 2.3 KB/op |

## Local History incremental capture

Recorded 2026-09-01 on i7-10750H, Linux, 1,000 small source files with one file
changed per snapshot:

```text
BenchmarkSnapshotAfterOneSmallEdit-12  58.3 ms/op  9.28 MB/op  73,587 allocs/op
```

The initial implementation allocated one 8 MiB chunk buffer plus the chunker
reader buffer per file (about 9 GiB/op). Small files now bypass CDC as one
content-addressed chunk and large-file CDC buffers are pooled. Wall time remains
review-only; the benchmark is retained in `workspace/localhistory/benchmark_test.go`.

## Local History message-boundary capture on Windows (2026-11-15)

The user reported long **Preparing** phases on Windows at session start, when
a turn continues or ends, and with several main agents at once. Session logs
showed that the time from admission to the first model request was the
before-message capture (2.4-31 s); the request itself followed in 20-70 ms.
Measured on the user's Windows 11 machine against Crude's own repository
(9,846 entries, 1,397 directories, 878 of them ignored), with other agents
active:

| Stage | Before | After |
|---|---|---|
| Ignore files (one walk, ignored trees skipped) | 1.8-4.0 s | 0.12-0.2 s |
| Unchanged capture | 3.7 s (8-9 s under load) | 0.54-0.85 s |
| Three captures at once | 3.5 / 7.4 / 11.2 s | 0.45 / 0.98 / 0.98 s |
| First capture after a core restart | 18.3 s under load | 0.54 s |

The causes were an ignore-file walk that read every ignored tree and re-read
each subtree once per ancestor; one read-access open plus one object `stat` per
file on one thread, each tens of microseconds behind the antivirus filter;
captures that queued one full scan per waiting agent; and a stat cache that
the next core started without. Profiles came from `go test -cpuprofile` over a
temporary capture of the real tree. Wall time is review-only, as for the
incremental benchmark above.

## Layer 1: Leaf allocation gate

`scripts/tui_bench_gate.sh` (wired into `make bench-gate`) runs the canonical
benchmarks and fails when a result exceeds its ceiling in
**`scripts/perf_ceilings.txt`** — the machine-readable, single source of truth
for allocation ceilings:

```
# One benchmark per line: "<Name> <bytes/op> <allocs/op>"
BenchmarkEditorPaint_120x40  20000  2200
```

Rules for editing that file are documented in its header: tighten on a fix
with ~20% headroom; loosen only with a written explanation of the new cost;
verify on a quiet machine with `-count=3` (a flaky ceiling rots the gate's
credibility).

Wall-clock timing is intentionally NOT gated: CPU frequency variation across
runners makes time thresholds noise. Timing regressions are handled as a
review gate instead (see "Timing review guidance").

## Layer 2: Work budgets (`tui/perf` + `perf_budget_test.go`)

`tui/perf` carries atomic per-frame counters at the render chokepoints:
`ItemsRendered`, `LinesRendered`, `StatusRenders`, `PaneRenders`,
`CacheInvalidations`, `ItemInvalidations`, `ANSIFrames`, `ANSICells`.

`tui/viewmodel/perf_budget_test.go` pins what a frame is allowed to do:

| Test | Pins |
|------|------|
| `TestIdleTicksStayWithinWorkBudget` | 25 warm idle ticks re-render ~nothing (≤4 items / ≤64 lines outside status-row churn). |
| `TestRenderCachePersistsAfterIdleWindow` | After warm-up, every non-exempt message holds `CachedLines` (catches caches written to transient copies). |
| `TestHydrationRendersOnceThenStaysWarm` | A hydrated dead session renders each row once; mid-flight rows persisted streaming/active must be transitioned on hydration. |
| `TestTabRederivationRendersNothing` | Re-deriving the SAME agent tab per tick renders exactly zero. |
| `TestEditorAgentSwitchWorkBounded` | editor↔agent round trips render at most one session pass; steady re-derivation after the switch is zero. |
| `TestIdleWorkScalesSublinearlyWithSessionSize` | Idle work at 500 msgs ≤ 3× work at 50 msgs + constants (virtualization guard). |
| `TestPointerBurstCoalescesPresentationWithoutBufferingGeometry` | 1,000 pointer mutations apply the latest geometry while full presentation stays frame-bounded. |
| `TestAgentToAgentSwitchKeepsBothProjectionsWarm` | Focus-only agent switches render zero message rows. |
| `TestIdleCadenceNeverDropsBelowTwoFPS` | Idle cadence remains 250–500 ms (2–4 FPS), preserving cursor animation without high CPU. |
| `TestRenderDeclaredFrameDependenciesAnimateWithoutStaticInvalidation` | Every rendered frame-dependent row advances; static rows remain cached without role-specific tick logic. |
| `TestTransientLifecycleMetricsDoNotInvalidateTranscript` | Context-upload/progress metric changes do not invalidate transcript rows. |

Two by-design carve-outs keep the budgets honest:

- **Transient turn-status rows re-render every tick on purpose**. Retained
  recovery evidence is cached; only its compact clock header changes.
  Status work is counted separately via `StatusRenders` and never counted
  in the item/line budgets. The seed keeps status-row count FIXED across
  session sizes so the scaling guard measures only real work. Note that
  `transcript.Conversation.insertMessage` keeps the last turn-status row pinned
  at the visual tail; the budget tests call `clearTurnTail` (a thin
  `ClearTurnStatus` wrapper) so steady state matches a completed turn.
- **Streaming rows are exempt while live** (`nilCacheExempt`): the streaming
  cursor, active thinking, and streaming tool output re-render per tick by
  necessity. The hydration test's whole point is that they must NOT stay live
  after hydration.

### Mutation verification

The four historic regressions that motivated this system were re-introduced by
hand and confirmed caught (2026-08-30):

| Regression | Test that fails | Observed churn |
|------------|-----------------|----------------|
| Render cache written to a discarded copy | `TestRenderCachePersistsAfterIdleWindow` | 176/180 messages lost their cache |
| Per-tick tab-switch invalidation (no same-tab guard) | idle, hydration, tab, scaling tests | 4,400 items / 29,625 lines vs ≤100 budget |
| Unconditional trailing-assistant cache drop per tick | idle + hydration | 25 items/550 lines idle; 1,615 lines hydrated |
| Dead-stream cleanup skipped on hydration | `TestHydrationRendersOnceThenStaysWarm` | 50 items / 1,850 lines per idle window |

If you add a new budget test, verify it against a hand-applied regression
another time this happens — a budget tool that has never caught its bug is
cargo cult.

## Layer 3: Runtime sentinel

Live runs can be watched for the same signature by setting
`CRUDE_PERF_LOG=<path>` before launching crude. Every 32 ticks
(`SentinelTick` from `handleTick`) it samples the `tui/perf` counters; if a
window exceeds the work budget while the app is idle, it appends one throttled
line (`crude-perf: idle window exceeds work budget ... top=<site>`) to the
file. The top site comes from the opt-in probe attribution, so a diagnosis
session usually starts, not ends, with that file:

```bash
CRUDE_PERF_LOG=/tmp/crude-perf.log ./crude --resume <session-id>
```

Input and streaming mark the app "active" and suppress warnings — repaints
during interaction are the product working, not a degenerate loop. `main.go`
discards slog to protect the TUI surface, which is why the sentinel writes
directly to the file. For interactive CPU profiling use
`CRUDE_PPROF=":6060"` (pprof endpoint in `main.go`), then
`go tool pprof` against `curl localhost:6060/debug/pprof/profile?seconds=10`
captures.

## Reference Environment

```text
OS: linux/amd64
Kernel: Linux 6.17.0-29-generic
Go: go1.25.9
CPU: Intel Core i7-10750H @ 2.60GHz
Cores/threads: 6/12
GOMAXPROCS: 12
```

CPU frequency scaling was enabled during capture; ranges below include normal
scheduler and frequency variation.

### Windows allocation calibration (2026-10-04)

The allocation gate keeps the Linux reference rows as its generic CI baseline
and applies a narrow `windows` override only where the same Go benchmark has a
different runtime allocation shape. On `windows/amd64`, Go 1.25.8, three
repeated clean-HEAD runs measured:

| Benchmark | Observed time range (ns) | Bytes/op | Allocs/op |
|-----------|--------------------------|----------|-----------|
| `BenchmarkAgentSwitchWarm_80Msgs` | 153,795-157,145 | 34,170-34,174 | 303 |
| `BenchmarkOpenIndexedHistory` | 17,106,233-17,214,597 | 493,349-497,866 | 11,628-11,629 |

The unchanged `HEAD` archive and the edited worktree produced the same agent
switch allocation result. The Windows profile includes UTF-16 environment
lookups and Windows-specific SQLite/runtime paths, so allocations are
hardware-independent but not OS/runtime-independent. The Windows ceilings in
`scripts/perf_ceilings.txt` retain approximately 20% headroom; the generic Linux
ceilings are unchanged.

## Reproduction

```bash
# Leaf benches
GOMAXPROCS=12 go test -run '^$' \
  -bench 'Benchmark(DemoGallery|Blit|WriteString|Flatten|FullRender|GenerateANSI)' \
  -benchmem -count=5 \
  ./tui/ui ./tui/surface ./tui/compositor

# Product-screen paint benches
GOMAXPROCS=12 go test -run '^$' \
  -bench 'Benchmark(EditorPaint|EditorScrollRepaint|ChatStreamPaint)' \
  -benchmem -count=5 \
  ./tui/screens/shelleditor/ ./tui/screens/shellchat/

GOMAXPROCS=12 go test -run '^$' -bench '^BenchmarkBufferDirtyCheckLargeFile$' \
  -benchmem -count=5 ./tui/editor/

# Scenario benches (steady-state work budgets)
GOMAXPROCS=12 go test -run '^$' \
  -bench 'Benchmark(IdleTick|TabRederive)' -benchmem -count=5 ./tui/viewmodel

# The enforced gates:
make bench-gate                     # leaf + scenario allocation ceilings
go test ./tui/viewmodel -count=1    # work-budget tests
```

Record environment information with `go version`, `go env GOOS GOARCH
GOVERSION`, `uname -srmo`, and `lscpu`. For before/after comparisons capture
both revisions with the same command and compare with `benchstat`; never
compare across power modes without noting it.

## Recorded Results (2026-08-30 capture)

| Benchmark | Observed time range (ns) | Bytes/op | Allocs/op |
|-----------|--------------------------|----------|-----------|
| `DemoGalleryPaint_80x24` | 22,006-23,064 | 280 | 31 |
| `DemoGalleryPaint_120x40` | 34,915-37,772 | 280 | 31 |
| `DemoGalleryHandleKeyEditCycle` | 899-970 | 64 | 3 |
| `Blit_80x24` | 5,219-5,354 | 0 | 0 |
| `WriteString_Line` | 1,590-1,640 | 0 | 0 |
| `FlattenZOrder_Nested` | 766-789 | 2,168 | 8 |
| `FullRender_80x24` | 75,433-76,777 | 8,255 | 4 |
| `GenerateANSI_80x24` | 38,919-41,954 | 8,231 | 2 |
| `EditorPaint_80x24` | 112,558-113,689 | 4,288 | 633 |
| `EditorPaint_120x40` | 249,929-257,167 | 7,952 | 1,144 |
| `EditorPaint_LargeFile_120x40` | 253,526-256,495 | 7,952 | 1,144 |
| `EditorScrollRepaint_120x40` | 249,929-253,725 | 7,952 | 1,144 |
| `BufferDirtyCheckLargeFile` (2026-09-17) | 0.59-0.63 | 0 | 0 |
| `ChatStreamPaint_80x24` | 106,946-109,622 | 6,747 | 122 |
| `ChatStreamPaint_120x40` | 231,827-235,747 | 16,412 | 226 |
| `BenchmarkIdleTick_200Msgs` (2026-10-17) | 142,566-144,123 | 12,664 | 205 |
| `BenchmarkTabRederive_80Msgs` (2026-10-17) | 136,478-139,346 | 11,709-11,710 | 173 |
| `BenchmarkPointerMotionCoalesced` | 12,207 | 9,835 | 42 |
| `BenchmarkAgentSwitchWarm_80Msgs` | 199,537-209,565 | 12,281 | 262 |
| `BenchmarkSidebarResizePresentedFrame_500Msgs` | 325,690-343,457 | 20,963 | 262 |
| `BenchmarkSidebarResizeMutation_500Msgs` | 10,774-11,689 | 8,463 | 48 |
| `BenchmarkDenseChatSingleRowChange_500Msgs` | 483,005-507,837 | 53,711-53,901 | 2,277 |
| `BenchmarkDenseChatWidthCommit_500HeavyMsgs` | 950,978-1,318,798 | 377,352-377,462 | 1,810-1,811 |

`DemoGalleryHandleKeyEditCycle` measures one insertion plus Backspace per op
(keeps input length constant). The scenario benches measure a full
`handleTick` + shell-frame paint, not a single render call: `IdleTick_200Msgs`
pumps idle frames against a hydrated 200-message mixed-role session;
`TabRederive_80Msgs` re-derives the same agent tab per frame.

**Idle frame note (2026-10-17):** both had drifted to 15,049 B / 226 allocs and
14,094 B / 194 allocs, over their byte ceilings. The profile showed panel
chrome probing the terminal environment for Nerd Font support on every paint;
each `os.Getenv` allocates on Windows. The environment is fixed for the process,
so `filetree.DetectNerdFont` now probes once. A root agent's pane also made
`wantsFastTick` hold every idle session at the 16 ms streaming tick; the idle
benches now measure the true idle cadence (bytes are identical on both paths).

**Editor allocation fix note:** the four `EditorPaint`/`EditorScrollRepaint`
benches used to exceed their old byte ceilings (13,520B at 80x24, 25,152B at
120x40) because the per-frame steady path re-materialized the line string
(`string(b)` before the geometry cache check) and rebuilt the grapheme-cluster
slice on every call. `lineGeomInfo` and `lineRenderInfo` now serve cache hits
without allocating (~-68% bytes/op); the ceilings were tightened to the new
measured values +20% headroom.

**Text-edit undo note:** shared TextField undo retains one inverse-edit record.
Insert+immediate-Backspace coalesces that record and measures 64B/3 allocs; its
ceiling is 80B/3 allocs (20% byte headroom), rather than dropping undo semantics
to preserve the obsolete 48B limit.

**Interaction scheduling note:** model mutation remains immediate, but
high-frequency pointer, stream, and terminal-output presentations are
coalesced to one 16 ms deadline. Idle uses the existing 400 ms tick (2.5 FPS).
`BenchmarkPointerMotionCoalesced` measures the cached-ANSI drain path;
`BenchmarkAgentSwitchWarm_80Msgs` measures a complete warm focus transition.
`BenchmarkDenseChatWidthCommit_500HeavyMsgs` measures the release/committed
reflow frame with 500 rich twelve-line Markdown messages; only viewport plus
overscan is synchronously reflowed.

**Dense chat diagnosis:** before the single-authority fix, a 500-message
presented resize frame cost 7.5-7.9 ms, 2.22 MB, and about 20,500 allocations.
`computeContentLayout` wrote the intermediate width into the renderer and
`configureChatScreenWithLayout` immediately wrote the committed width, causing
two full cache invalidations per frame. Layout is now pure; projection
configuration is the only writer. The generation-owned `MessageRowsSnapshot`
and indexed row deltas keep one animated-row frame effectively constant from
50 to 500 messages (~0.49 vs ~0.51 ms, equal allocation count).

## Timing review guidance

Not machine-enforced; a merge reviewer should ask for a benchstat comparison
when measured time moves materially:

| Benchmark | Expected upper time |
|-----------|---------------------|
| `DemoGalleryPaint_80x24` | 45,000 ns/op |
| `DemoGalleryPaint_120x40` | 70,000 ns/op |
| `DemoGalleryHandleKeyEditCycle` | 750 ns/op |
| `Blit_80x24` | 15,000 ns/op |
| `WriteString_Line` | 5,000 ns/op |
| `WriteStringLeftToRight` | 6,000 ns/op |
| `WriteStringRightToLeft` | 20,000 ns/op |
| `FlattenZOrder_Nested` | 1,500 ns/op |
| `FullRender_80x24` | 175,000 ns/op |
| `GenerateANSI_80x24` | 70,000 ns/op |
| `EditorPaint_80x24` | 250,000 ns/op |
| `EditorPaint_120x40` | 400,000 ns/op |
| `EditorPaint_LargeFile_120x40` | 400,000 ns/op |
| `EditorScrollRepaint_120x40` | 400,000 ns/op |
| `ChatStreamPaint_80x24` | 250,000 ns/op |
| `ChatStreamPaint_120x40` | 500,000 ns/op |
| `BenchmarkIdleTick_200Msgs` | 500,000 ns/op |
| `BenchmarkTabRederive_80Msgs` | 400,000 ns/op |
| `BenchmarkAgentSwitchWarm_80Msgs` | 350,000 ns/op |
| `BenchmarkSidebarResizeMutation_500Msgs` | 50,000 ns/op |
| `BenchmarkSidebarResizePresentedFrame_500Msgs` | 1,000,000 ns/op |
| `BenchmarkDenseChatSingleRowChange_500Msgs` | 1,000,000 ns/op |
| `BenchmarkDenseChatWidthCommit_500HeavyMsgs` | 2,000,000 ns/op |

## Interpretation Rules

1. Compare like-for-like benchmark names, terminal sizes, GOOS/GOARCH, Go
   versions, and CPU power modes.
2. Treat allocation growth as a regression unless the change documents why.
   The ceilings live in `scripts/perf_ceilings.txt`; there is no second list
   in this file to drift out of sync.
3. Treat a repeated timing increase above 15% as requiring investigation even
   under the expected-time ceiling.
4. Any new steady-state render path needs a work-budget counterpart (or an
   explicit carve-out in `nilCacheExempt` / the budget constants) — not just a
   leaf benchmark.
5. Do not optimize by bypassing `docs/reference/terminal-width.md`, Surface
   compositing, theme tokens, component semantics, or proper invalidation.
6. Add a benchmark when introducing a materially new hot path such as
   variable-height virtualization, root Host paint, or product-screen
   component composition.

## Known Baseline Costs

- Turn-status rows re-render every tick by design (never cached) and are
  counted separately (`StatusRenders`), not budgeted.
- `buildGlobalPaneLineMap` (chatprojection renderer) rebuilds a global
  line map over all messages per frame — O(N) retained when it could be
  per-pane/virtualized. Measured acceptable at current session sizes; revisit
  if the scenario benches move.
- `Present()` regenerates a full ANSI frame (`GenerateANSI(c.back)`) whenever
  any damage exists — no dirty-rect stripping. Counted via `ANSIFrames` /
  `ANSICells` so a change in frame cost is visible in the sentinel.
- Hydration is O(N²) in the current load path (session messages are read and
  re-inserted per row through the append path) and the session DB is loaded
  twice on resume. Both are startup-bound, not frame-bound.
- The remaining steady editor-path allocations (~633-1,144/op) are per-cell
  `cell.NewCell` construction and per-line `PieceTable.Line` buffers; further
  reduction wants a retained line-paint model, not micro-fixes.

## Inline photograph fitting

`BenchmarkFitPhotograph` fits a 1920 × 1080 JPEG in 90 × 24 cells. Three
Windows runs of two iterations on an i7-9850H gave median cold preparation
of 138 to 55 ms for Sixel and 180 to 73 ms for Kitty. Allocations fell from
31.4 to 4.8 MB and 33.3 to 6.6 MB, respectively. These are worker costs,
not terminal frame times. `TestPhotoMatchesReference` compares the streaming
Catmull-Rom filter with x/image/draw within one channel level.
