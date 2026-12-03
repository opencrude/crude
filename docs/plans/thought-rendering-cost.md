# Thought rendering cost

> Status: PROPOSAL, not approved. Written 2026-12-03 during the v0.9.10
> release. Nothing here is scheduled. Thinking keeps its two modes, inline and
> pane; the pane keeps full Markdown rendering and its own scroll. No option
> below adds a mode or a second rendering path.

## Why this exists

The v0.9.10 hosted Linux race run failed `TestExpandedThoughtOpensAsBoundedPane`
at its 32 s end-to-end ceiling. A 300 KB Markdown thought took too long to
finish in its done pane under the race detector. v0.9.10 ships a bounded fix
inside the existing pane worker (`tui/chatprojection/thought_work.go`):

- The worker prepares the thought's source once, not in every slice.
- A worker slice lasts at least four times as long as the previous assembly
  took, so the copies stay a fixed share of the work and completion is linear
  in the thought's length.

The current metrics pass with that fix. This document records the remaining
costs that profiling found, and what it would take to remove them, so the
decision can be made on numbers.

## Measurements

Fixture: `markdownThinking(300_000)` from `tui/viewmodel/thinking_scale_test.go`,
width 143. Machine: i7-9850H, Windows, `GOMAXPROCS=2`.

| Measurement | Before v0.9.10 | v0.9.10 |
|---|---:|---:|
| Worker completion, race | 20.1 s, 1035 jobs, 3.97 GB | 13.0 s, 344 jobs, 2.39 GB |
| Worker completion, normal | 1.50 s, 151 jobs, 792 MB | 1.43 s, 142 jobs, 760 MB |
| End-to-end pane test, race | about 20 s locally, over 32 s hosted | 13.3–13.8 s locally |
| UI frames during completion, normal | | 137–140 frames, 71–79 ms in total, worst 3.0–3.5 ms |
| One full render of the thought, normal | 1.26 s, 505 MB | unchanged |

The UI thread is within budget: no frame comes near the 16 ms target. Almost
all of the cost is Markdown rendering on the worker.

## Where the remaining cost is

1. **A new renderer for every block.** `rendering.MarkdownRenderer.renderParsed`
   builds a Goldmark renderer, a Glamour ANSI renderer and a bluemonday
   sanitizer policy for each rendered block, because the source trace is a
   constructor option. That is about 20% of the allocations and 6–8% of the
   CPU of a full render. Every Markdown render in Crude pays it: transcript,
   preview and panes.
2. **The Chroma color table for every code block.** Chroma's 256-color
   formatter recomputes its escape-sequence table, with a nearest-color search
   per style entry, on each `Format` call. That is about 12% of the CPU of a
   full render of this fixture.
3. **Whole-thought copies.** Each worker publication copies every row into a
   new flat slice, and the renderer copies the rows again when it adopts a
   publication. For an active thought, the caret insertion copies every row on
   each render. The v0.9.10 slice rule bounds the worker copies to a fixed share.
   The per-adoption and per-caret copies remain proportional to the thought's
   length. At 300 KB they cost well under 1 ms per frame.

## Options

| Option | Removes | Effort | Regression risk | Return |
|---|---|---|---|---|
| A. Reuse one renderer per Markdown renderer; cache Chroma tables per style | Causes 1 and 2 | Small: 0.5–1 day | Low to medium: shared renderer state across blocks; golden Markdown tests cover the output | High: an estimated 15–20% of CPU and 20% of allocations on every Markdown render in Crude |
| B. Immutable chunked rows for the pane: a publication shares unchanged chunks, the renderer borrows them, the caret applies to the visible rows only | Cause 3 | Large: 2–4 days with visual and race acceptance | High: changes the item list or item construction that the main transcript also uses, plus pending, invalidation, copy, find and selection | Low today: matters only for live thoughts well over 1 MB or instrumented CI |
| C. Do nothing more | Nothing | None | None | Current metrics already pass |

## Recommendation

1. Do A as its own change after v0.9.10. It is cheap, it helps every Markdown
   surface, and its output is checked by the existing golden tests.
2. Do not start B now. Reconsider it only with evidence: a Gate 1 run in the
   [stable v1 plan](stable-v1.md#gate-1-smooth-on-a-weak-machine) that shows
   a frame or completion breach with a long live thought, or a user report.
3. If B is approved later, it must keep the pane's two-mode contract and its
   Markdown rendering. It replaces the flat-row hand-off; it does not add a
   path beside it.

## Acceptance for option A

- A full render of the 300 KB fixture uses at least 15% less CPU and 20% fewer
  allocations, measured three times before and after.
- Markdown golden tests and the Markdown preview tests are byte-identical.
- `TestExpandedThoughtOpensAsBoundedPane` passes three times under race.
- No change to what inline thinking or the thinking pane shows.
