# Terminal Display Width

> Status: Current canonical reference.

This is the canonical reference for Unicode column measurement in Crude.
Crude supports modern grapheme-aware terminals, legacy width behavior, WSL,
SSH, and terminal multiplexers without deriving width from the process OS.

## Invariant

Layout, the compositor, ultraviolet, and the terminal must agree on the
column width of every emitted string:

```
layout_width(s) == uv_cell_width(s) == terminal_advance(s)
```

If the first two differ, right-edge padding and scrollbars can leave stale
cells. If the terminal differs as well, cursor and hit-test positions drift.

## One Shared Method And Profile

Crude uses `ansi.GraphemeWidth` everywhere. A process-wide immutable terminal
profile refines that method after asynchronous calibration. Its atomic generation
changes with every profile publication, including clearing corrections; retained
width measurements use that generation as part of their cache key:

| Path | Role |
|------|------|
| `tui/rendering/width.go` | `WidthMethod`, `PlainWidth`, `FirstGrapheme` |
| `tui/rendering/ansi.go` | `VisibleWidth`: strip ANSI then measure |
| `tui/rendering/ansi_parser.go` | ANSI text to surface cells |
| `tui/surface/buffer.go` | Grapheme cell packing |
| `tui/compositor/output.go` | Surface cells back to ANSI |
| `third_party/bubbletea/` | UV screen buffer starts with `GraphemeWidth` |
| `third_party/bubbletea/width_probe.go` | Invisible CPR calibration of the effective grid |
| `third_party/xansi/` | Shared grapheme segmentation and atomic runtime corrections |

`go.mod` must retain all three replacements:

```
replace charm.land/bubbletea/v2 => ./third_party/bubbletea
replace github.com/charmbracelet/x/ansi => ./third_party/xansi
replace github.com/charmbracelet/ultraviolet => ./third_party/ultraviolet
```

Bubble Tea otherwise starts ultraviolet with `WcWidth`. That allows UV to place
a different number of cells from layout before negotiation completes.

## Startup Guess And Async Calibration

Initial rendering never waits for terminal I/O. The starting guess is the
Unicode-16 grapheme model used by current Kitty, Alacritty, Windows Terminal,
WezTerm, Ghostty, Contour, and foot releases. It is deliberately independent of
`runtime.GOOS`: a Linux process may be running under WSL/Windows Terminal, SSH,
tmux, screen, or a nested combination.

About 50 ms after initial paint, Bubble Tea starts asynchronous calibration.
It sends at most 32 graphemes at a time. A large burst can lose replies in
the middle, not only at the end. Cursor reports have no request ID.

1. Save the cursor and enable Unicode Core mode 2027 when supported.
2. Print each grapheme at column 1 of the scratch row and request a Cursor
   Position Report (CPR). End the batch with a CPR at column 18, outside the
   zero-to-16-cell measurement range. Skip grids too small for the marker or
   with only one row, where a CPR can also mean modified F3.
3. Restore the cursor and repaint the scratch rows in the same synchronized
   renderer flush. Do not clear the full screen between batches.
4. Wait for the marker before sending another batch. Reject the entire sample
   on a wrong reply count, an invalid measurement, loss of the scratch row or
   marker column, or a 750 ms batch timeout. Keep the startup guess instead.
5. Publish one immutable `ansi.TerminalWidthProfile` after all batches pass.
   Force one full redraw if a measurement differs from the guess.

On grids with at least three rows the first batch reserves three reports on
the penultimate row. It measures the column before a space, after a space with
OSC 66 `w=2`, and after one with `s=2`. Only the exact zero-based sequence
0, 2, 4 and a successful one-column `x` calibration enable sized text.
Width-only support is insufficient. Neither the probe nor an explicit
heading preference changes the ordinary grapheme width profile.

The corpus contains Crude's product chrome plus representative disputed classes:
East Asian ambiguous text, Unicode-version changes such as `☰`, combining
marks, ZWJ emoji, flags, standalone modifiers, format characters, keycaps,
text/emoji variation pairs, BMP media/control and geometric symbols, persistent
Nerd Font rail glyphs, and complex language graphemes. Other private-use
glyphs, such as dynamic file icons and the Errand ring cells of Crude RTL, take
the measured ambiguous width of their class; they are not added to the corpus.
Without a native picture, the rail paints the font ring only while each of
its three cells measures one column. Otherwise it keeps the Braille ring.
The native ring uses ordinary picture placeholders. The probe measures `⏺`
and `🛡` separately from their explicit text and emoji forms. A one-column
overestimate moves the rest of the row left on the terminal and can leave an
old character in the scrollbar column.
Supporting terminals never display the scratch writes because synchronized
output brackets them; save/erase/restore protects legacy terminals.

Inside tmux or screen, CPR normally reports the multiplexer's effective grid.
That is the grid the application must match. Exact corrections handle product
glyphs; an ambiguous-width measurement generalizes to that Unicode class; a
measured multi-cell ZWJ sequence enables legacy codepoint-sum fallback. The
calibration result is logged as `TERM width_calibrated` for diagnosis.

Every valid grapheme measurement is retained, even when it matches the initial
guess. Publishing the same profile can enable ambiguous-width or legacy class
fallbacks; those must never replace the terminal's exact measured width. The
logged correction count includes these retained exact measurements.

### Multiplexer limitation

Matching the multiplexer's CPR does not prove its physical output matches the
outer terminal. Live checks with tmux 3.4 and Kitty 0.32.2 found `👩‍💻` reported
as two cells inside tmux but four directly in Kitty, and `👨‍👩‍👧‍👦` reported as
four versus eight. Plain terminal output without Crude reproduces the mismatch;
tmux also has a fixed-size combined-character buffer and can lose parts of long
ZWJ sequences. More application probes cannot repair that output layer.

This pairing is not visually accepted for those clusters. Running without the
multiplexer avoids this extra translation layer; terminal/multiplexer upgrades
need the same real-output checks, not a blanket promise based on version or CPR.

Upstream tmux 3.8 paired with Kitty 0.49.2 was checked with the same emoji-filled
chat diff, collapse/reopen, scrolling and theme repaint. The reproduced emoji
drift and long-ZWJ truncation are absent with that pair; upgrading tmux alone
while retaining Kitty 0.32.2 was not sufficient. This does not establish support
for every complex-script cluster: tmux's combining rules can still differ from
the terminal. Version and isolated CPR checks do not replace visual acceptance.

## Width Rules

`x/ansi.FirstGraphemeCluster` segments UAX #29 extended grapheme clusters.
Printable ASCII followed by ASCII or EOF uses the existing exact boundary fast
path, shared with the ANSI decoder. A non-ASCII successor still goes through full
segmentation, so combining marks, variation selectors and keycaps remain attached.
There is no editor-local width correction or alternative Unicode iterator.
The shared `rendering.FirstGrapheme` wrapper accepts both string and byte-slice
inputs. Source-coordinate conversion uses borrowed bytes without copying a whole
line per caret; both input forms use the same profile and grapheme boundaries.

`correctClusterWidth` applies the measured profile before the default model:

| Input | Width |
|------|------:|
| ASCII | 1 |
| Box drawing, symbols, ambiguous text | measured, otherwise Unicode-16 default |
| VS15 text presentation | terminal/profile dependent |
| CJK and fullwidth text | 2 |
| `☰` and U+2630-U+2637 trigrams | measured, initial guess 2 |
| Text-default pictographs, such as `🛡` and `🛠` | normally 1 |
| Emoji-default symbols, VS16 emoji, skin-tone sequences, flags, ZWJ emoji | normally 2; measured legacy grids may be wider |
| Nonspacing mark attached to a base | 0 additional cells |

Unicode 16 changed U+2630-U+2637 from neutral to wide. This is exactly why OS,
`TERM`, `TERM_PROGRAM`, and `WT_SESSION` are hints rather than width contracts.
The terminal or multiplexer measurement wins.

Use the Unicode width table for bare pictographs. Do not mark an entire
block as wide: `🛡` and `🛫` are in the same block but have different default
widths. U+FE0F requests emoji presentation (`🛡️`). Preserve the original
cluster in messages, selection and copy.

## Rendering Pipeline

```
Widget text or styled spans
    -> VisibleWidth / FirstGrapheme
    -> surface cells (multi-column cells have Width-1 continuations)
    -> compositor direct cells with measured widths
    -> Bubble Tea / ultraviolet
    -> terminal
```

The main frame preserves cell widths through `PresentSurface`. Explicit ANSI
consumers must parse the bytes again, so both paths use the same `x/ansi`
grapheme method.

Right-to-left text reaches this pipeline already arranged
([bidi](bidi.md)): cells move as whole blocks and joined Arabic letters are
presentation-form characters with the width of their letter. The calibration
corpus measures representative letters and forms like any other cluster.

For every multi-column cell, the compositor emits the grapheme once and skips
all continuation cells. Surface composition and ultraviolet accept measured
widths beyond two for legacy effective grids; writing literal spaces for
continuations makes the row too wide and causes stale-cell artifacts.

Multi-column graphemes are also atomic under occlusion. If a floating border,
dropdown, or later component touches either a primary or any continuation
column, the complete old grapheme span is blanked before the new cell is
written. `CellBuffer.Set`, `FillRect`, `Blit`, opaque blit, alpha blend, and
merge all enforce this rule. Half-graphemes and orphan continuations must never
reach compositor ANSI or UV; this is the floating-window-over-emoji artifact.

An incremental terminal update must not write into a suffix and then shift
that same suffix. Insertion and deletion move only unchanged, complete glyphs.
Check the emitted VT with a terminal, not only the renderer's cached grid: a
Windows emoji defect showed extra glyphs and a second caret while the cached
frame was correct.

## Rules For Code

1. Use `rendering.VisibleWidth`, `PlainWidth`, and `FirstGrapheme` for layout,
   truncation, padding, and hit-testing.
2. Do not use `uniseg`, `runewidth`, or bare `lipgloss.Width` for layout.
3. Preserve the full grapheme text in a surface cell's `Content`; emitting only
   its first rune lets UV remeasure a different string. Arranged right-to-left
   cells are sent without the zero-width joining and direction controls Crude
   already applied ([bidi](bidi.md)); their width does not change.
4. Never add platform or widget-specific width exceptions. Add a calibration
   representative or a shared x/ansi class rule so layout and UV change
   together.
5. Never infer width from `runtime.GOOS`, `WT_SESSION`, `$TERM`, or
   `TERM_PROGRAM`; they cannot identify the effective grid through WSL, SSH,
   or multiplexers.
6. A cursor probe is valid only when its correction is installed in the shared
   x/ansi profile consumed by layout, surfaces, Bubble Tea, and UV together.

## Verification

```bash
go test ./tui/rendering ./tui/compositor ./tui/editor -count=1
go test ./... # in third_party/xansi, bubbletea, and ultraviolet
go test ./...
go build ./...
```

Key coverage:

| Test | Protects |
|------|----------|
| `tui/rendering/TestEmojiGraphemeWidth` | basic grapheme widths |
| `third_party/xansi/TestPictographPresentationWidths` | narrow symbols, wide emoji sequences and measured overrides in strings and bytes |
| `tui/viewmodel/TestNativeStreamingAssistantMatchesPresentedFrame` | emitted chat text and scrollbar cells match the terminal during streaming and after completion |
| `third_party/bubbletea/TestTerminalWidthProbeBuildsMeasuredProfile` | CPR measurements become one shared profile |
| `third_party/bubbletea/TestTerminalWidthProbePreservesMeasurementsAfterClassFallback` | class fallbacks cannot override exact measurements or shift rendered row sentinels |
| `third_party/xansi/TestTrigramWidthUsesModernGuessThenTerminalMeasurement` | runtime correction replaces OS policy |
| `tui/compositor/TestEndToEndWidthAgreement` | compositor and UV agreement |
| `tui/compositor/TestFloatingBorderOccludesEmojiWithoutHalfGrapheme` | floating borders cannot expose half an underlying emoji |
| `tui/surface/TestBlitBorderAtomicallyOccludesUnderlyingWideGrapheme` | all layer overlap is grapheme-atomic |
| `tui/editor/TestRenderWideGlyphsKeepScrollbarColumn` | wide glyphs (Markdown, `✅`) survive compositor→UV without shifting the editor scrollbar |
| `third_party/ultraviolet/TestCellbufMatchesXansiWidths` | UV and x/ansi agreement |
| `third_party/ultraviolet/TestStyledStringAcceptsMeasuredWidthBeyondFour` | legacy measured clusters remain representable |

## Pitfalls

- **Search plain text, never styled text.** `strings.Index(rawLine, label)` on
  an ANSI-styled string can match inside escape codes; strip with `ansi.Strip`
  (`third_party/xansi`) first.
- **UTF-8 byte positions**: Box-drawing chars like `│` (U+2502) are 3
  bytes. Byte-position assertions break if you count them as 1. Use
  `len([]rune(s))` or account for the 3-byte offset.
- **`VisibleWidth`** is the only layout width API — it must stay identical
  to ultraviolet’s grapheme measure (`third_party/xansi`).
- **Editor cells must retain full graphemes.** Geometry width plus only the
  first rune is lossy: UV remeasures the emitted rune and shifts right-edge
  chrome. Paint `Cell.Content` plus the calibrated width and continuations.
- **go.mod replaces**:
  - `charm.land/bubbletea/v2` → `./third_party/bubbletea`
  - `github.com/charmbracelet/x/ansi` → `./third_party/xansi`
  - `github.com/charmbracelet/ultraviolet` → `./third_party/ultraviolet`
  - `github.com/charmbracelet/x/powernap` → `./third_party/powernap`
    (vendored so the LSP transport can be patched; see [editor and language servers](editor.md))

## Historical: scrollbar artifact bug

`VisibleWidth` once used `uniseg` (☰ → 1) while UV used `ansi` (☰ → 2).
The first fix shared GraphemeWidth but incorrectly keyed a correction to
`runtime.GOOS`, which failed under WSL/multiplexers. The current solution is
the asynchronous effective-grid profile described above.

Deleted experiments: `terminal_probe.go`, `isWideCJK()`, `probedWide()`,
`makeNoColorBgTransparent()`.
