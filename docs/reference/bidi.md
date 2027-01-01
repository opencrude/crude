# Right-to-Left and Bidirectional Text

> Status: Current reference — how Crude lays out right-to-left and
> mixed-direction text on a character grid, and who owns each decision.

Crude arranges right-to-left text itself. A terminal draws cells left to
right; terminals that arrange bidirectional text on their own do it per screen
row, which mixes panes and breaks a full-screen layout, and most terminals do
not arrange it at all (Windows Terminal shows Persian reversed and unjoined).
So the terminal receives cells in visual order, and the text models, carets,
selections and copies stay in logical order.

## Pipeline and owners

| Stage | Owner | Contract |
|---|---|---|
| Unicode data and UAX #9 levels | `third_party/typesetting/bidi` (pinned go-text, Unicode 17) | Rules P2–I2 and paragraph L1. Passes the full `BidiTest.txt` and `BidiCharacterTest.txt` level suites. |
| Arabic joining | `third_party/typesetting/arabic` | HarfBuzz's joining state machine and presentation-form table. No ligatures: a ligature would merge two cells. |
| Paragraph and display line | `tui/bidi` | `Analyze` resolves one paragraph from units (grapheme clusters, inline objects); `Layout.Line` applies L1 and L2 to one display line, maps L4 mirrors and joined forms, and maps columns both ways. Its ordering passes the visual-order fields of both conformance files. |
| Policy | `tui/bidi` `SetPresentation`, `SetVisualCaret`; `tui/termview` `SetArrangement` | Published by `tui/viewmodel/text_direction.go` from settings and the host terminal report. Caches key on `bidi.Generation()`. |
| Cells | `tui/surface` | `WriteString` arranges one label. `WriteLogical` plus `ApplyLine` arrange a display line built from several runs. `ReadLogical` returns painted cells to logical text. |
| Source code order | `tui/editor/bidi_syntax.go` | Isolates the code, string and comment tokens of a line from its syntax highlighting (UTS #55); `bidi.Unit.Before`/`After` carry the isolate controls. |
| Host terminal | `third_party/bubbletea/host_bidi.go` | DECRQM for BDSM at startup; explicit mode (`CSI 8 l`, `CSI 1 SP k`) while Crude arranges; restore on exit and suspend. `tui/viewmodel/text_direction.go` sends the wanted mode when the program starts (`Init`) and on every later change. |
| Terminal output | `bidi.TerminalText` (`tui/compositor`) | An arranged cell reaches the terminal without the joining and direction controls Crude already applied. |

`ApplyLine` moves whole blocks of painted cells. Every cell keeps its colors,
attributes and link, so selection, find matches, diagnostics, occurrences and
a block caret painted at logical columns travel with their characters. A block
whose source character is still painted takes its arranged glyph; a painter
that drew something else in its place (a whitespace marker, an indent guide)
keeps it. A line that would split a wide grapheme is refused and stays logical.

Each arranged cell carries a `cell.BidiMark` (level, line start, glyph
substitution) in existing struct padding. The Host's painted-text selection
uses it to copy logical text. Isolates are not recorded in cells: only the
editor and chat rows use them, and both copy from their source text.

An arranged cell keeps its source cluster, including a Persian half-space
(ZWNJ, U+200C), a ZWJ after a right-to-left letter and direction marks. Crude
has already applied them: the cell shows the joined form in visual order. The
compositor sends the cell without them (`bidi.TerminalText`). A terminal that
looks for one font with every code point of a cell drew "ـه‌" as a replacement
character (Ghostty), and one that shapes the cell drew the letter twice.
Emoji ZWJ sequences and Indic conjuncts keep their joiners; a cell of only
controls becomes a space, so widths never change.

Scaled Markdown headings use `AnalyzePixels` for the same ordering, joining
and column map even on hosts that arrange ordinary text themselves. A bitmap
or a set of independently positioned OSC 66 glyphs is not a paragraph the
terminal can reorder. Only the display positions scale; edits and copy use
the original source.

## Paragraphs and directions

| Surface | Paragraph | Direction |
|---|---|---|
| Labels (`WriteString`, ANSI lines) | the label | automatic (first strong character), like `dir="auto"` |
| Composer and text areas | each hard line | automatic; a line without letters keeps the line above (UAX #9 HL1) |
| Text fields | the value | automatic; masked values are never arranged |
| Chat Markdown prose | each parsed prose block | estimate the base from the complete prose block; derive every wrapped line from its levels. Inline code is a left-to-right isolate; fenced code stays left-to-right |
| Chat Markdown tables | the text of each parsed cell | the first directional header cell decides column order; a neutral header uses the enclosing block direction, then left-to-right. Each cell keeps its allocated box when the text wraps |
| Editor | each source line | left-aligned code grid. **By line** (default) isolates prose in its reading direction. **Left to right** uses LTR paragraph order for prose |
| Embedded terminal | each screen row | left-to-right, like a terminal in implicit mode; see below |

Prose surfaces can align a paragraph to its reading direction. Editor rows
never include unused viewport space in reordering. Inlay hints and reference
chips are inline objects and keep their own internal order.

## Source code order in the editor

The editor follows UTS #55 (Unicode Source Code Handling, section 4.1), which
applies protocol HL4 of UAX #9 to source code. It takes the tokens from the
syntax highlighter that colors the line (`syntaxLine.roles`, one role per
source column, mapped through edits like the colors). Semantic tokens change
color only, not the lexical boundaries used for direction:

- Each code token (keyword, name, operator, punctuation, escape), each number
  and each string or comment delimiter is an atom: a left-to-right isolate.
- The content of a string or a comment is a first-strong isolate, so a
  Persian comment reads in its own direction and two Hebrew strings never
  swap places. (UTS #55 gives string contents the atom direction by default
  and allows this choice.)
- Atoms separated only by spaces form one syntactic element, isolated left to
  right as a whole, so `#cite(<key>)` keeps its order inside a Persian
  sentence instead of losing its `#` or mirroring its brackets.
- Literal text (`Text` and `Generic` tokens: the prose of Markdown, Typst and
  similar formats) stays in the line's paragraph (UTS #55 section 4.1.4).

Chat applies the same rule to Markdown: the renderer records each inline
code span (`CopyText.MarkInlineCode` or `SourceTrace.MarkCode`, then `CopyText.InlineCode`), and
`chatprojection.ArrangedLine` isolates it left to right, so `./run.sh --all`
keeps its `./` inside a Persian or Hebrew sentence.

The source trace identifies prose blocks independently of their display rows.
Crude resolves each block as one paragraph, including source separators that a
soft wrap drops. Each display row uses only its slice of those levels. A block
starts at the reading edge of its actual Markdown box: RTL at the right, LTR at
the left. There is no extra reserve for a timestamp painted on a different row.
An unfinished streaming line stays literal until Markdown identifies its block.
It may still be code, so it uses the Unicode first-strong base provisionally.
Blinking the streaming cursor does not parse the text again.

Markdown estimates reading intent, not the language. A leading Latin product
name does not send a Persian explanation to the left margin, and a Hebrew
name does not send an English explanation to the right. Each whitespace-separated
word with a directional letter contributes once, regardless of length. Inline
code, Unicode isolates, digits, punctuation and web addresses do not vote.
A single word or a tie inherits a list or quote's direction when available;
otherwise the first voting word breaks a tie. Lists and quotes prefer their
first phrase over a lone introductory label. The rule does not read other
messages or depend on the terminal width. A leading LRM, RLM or ALM marks
the author's intended direction explicitly. Truly bilingual prose can be
ambiguous. This estimate selects only the base: Unicode bidi still orders
runs, including Latin names, numbers and links. Source editing, terminal
output and fenced code do not use the prose estimate.

List and quote gutters belong to their containers, not to each wrapped line.
An English paragraph or a code fence in a Persian quote does not move the
quote rail to the left. An ordered marker is an isolated run at inline-start,
as in [CSS Lists §3](https://drafts.csswg.org/css-lists-3/#markers). Its digits
and suffix use UAX #9 in the container direction; there is no special reversal
rule for punctuation. Continuation lines reserve the same marker width.
Fenced code retains its left-aligned grid *inside* the remaining box.
This is a Markdown layout policy, not a change to editor alignment or a second
implementation of the [Unicode Bidirectional Algorithm](https://www.unicode.org/reports/tr9/).

In agent replies, `mdsyntax` provides table cells and thematic breaks. Other
chat surfaces use Goldmark. Both layouts keep the columns in reading order: the first source
column of an RTL table is on the right. The first header cell with directional
prose in source order decides the table direction. A neutral header uses the
closest enclosing Markdown container with a strong prose direction. It falls back to
left-to-right if there is none. An unrelated paragraph and the table's body
cells cannot change the column order. Each cell resolves its own paragraph,
even when a continuation starts with different-direction text. Explicit
Markdown column alignment still applies. Wrapped columns share available text
width up to their natural size. A sparse column does not collapse to the width
of its typical empty or short cell.

Each layout marks the cell boxes and the content inside them, including
empty or wrapped boxes. Crude arranges only the content. Table rules,
dividers, margins and padding stay outside those paragraphs. A thematic
break spans its Markdown block and has no copyable text.

Paint, Find, selection, and links use the same column map. Source offsets
stay in source order, so a drag across visually reversed columns copies
the logical table cells with tabs between cells and newlines between rows.
The renderer discards the private layout records before painting. This
layout applies to rendered chat only; it does not change the editor,
composer, embedded terminal, or other text surfaces.

The editor separates alignment, reading order and clipping. The outer row
is left to right. In **By line**, a prose region has a first-strong isolate;
its indentation is outside the isolate. Each tab separates fields that keep
their source columns, even when whitespace markers are off. Openers leading into prose and
closers returning to code stay with the code. Inline code inside a sentence
retains its own nested isolate. A line without syntax uses its nonblank text
as one region. Empty rows start at the left margin. The existing go-text
resolver supplies levels and Arabic joining; there is no second bidi engine.

The design follows the separation in IntelliJ Platform's
[BidiRunUtil](https://github.com/JetBrains/intellij-community/blob/master/platform/platform-impl/src/com/intellij/openapi/editor/impl/view/BidiRunUtil.java)
(indent and lexical regions),
[LineLayout](https://github.com/JetBrains/intellij-community/blob/master/platform/platform-impl/src/com/intellij/openapi/editor/impl/view/LineLayout.java)
(logical lines and visual runs), and
[EditorCoordinateMapper](https://github.com/JetBrains/intellij-community/blob/master/platform/platform-impl/src/com/intellij/openapi/editor/impl/view/EditorCoordinateMapper.java)
(forward and inverse mapping over the same visual fragments).
Crude retains the visual map of the whole unwrapped line or actual soft-wrap
row. Horizontal scroll is a translation in visual columns. Paint seeks into
that map and clips at the pane edges. Clicks, drags, selection ink, caret
motion, reveal and popup anchors use that map. A resize with wrap off cannot
reorder the surviving cells. Source ranges and saved bytes remain logical.
For rectangular selection
`Line.LogicalRanges` maps every intersected visual block into logical ranges,
not just the two endpoints. This is the distinction made by OpenJDK's
[TextLayout.getLogicalRangesForVisualSelection](https://docs.oracle.com/en/java/javase/21/docs/api/java.desktop/java/awt/font/TextLayout.html#getLogicalRangesForVisualSelection(java.awt.font.TextHitInfo,java.awt.font.TextHitInfo)).

## Caret, pointer and selection

- The caret is a block on the character after the caret in text order, the
  model the terminal-wg BiDi recommendation uses. At the end of a line it sits
  on the first padding cell. In the editor this is after the left-aligned row.
- Pointer columns map through the row's `Line` before any existing hit test:
  editor (`positionOnRow`), text areas, text fields, chat selection and inline
  actions, comparison panes, terminal selection and forwarded mouse reports.
  In the editor blank space after text hits end of row. On direction-aligned
  prose surfaces the nearest edge decides.
- Up, Down, Page Up and Page Down keep the caret's screen column on its
  arranged row, with and without word wrap, folds and horizontal scrolling.
- Selections are logical ranges. A highlight can show as separate blocks on
  screen; copy returns the logical text.
- **Move on screen** (default): a plain Left or Right moves to the cell on that
  side. In the editor, word motion uses the run at the caret. Selection
  collapse uses visual endpoints. At the edge, plain motion crosses to the
  adjacent display row.
  **Follow text order**: Left is always backward. Up and Down keep the screen
  column. Secondary editor carets use the same motion as the primary caret.

## Embedded terminals

Rows are arranged after they are painted, as a terminal in implicit BiDi mode
does: each row is a left-to-right paragraph and right-to-left runs read right
to left in place, so prompts, columns and box drawing stay where the program
put them. The default arranges only the main screen. A full-screen program
uses the alternate screen and may arrange its own text (another Crude,
editors); libghostty-vt does not track BDSM, so programs cannot opt out
themselves. The Terminal setting chooses Shell output, All output or As
written. Copy returns the program's text from the grid, never painted cells.

## Host terminal

| DECRPM for BDSM | Crude |
|---|---|
| set (implicit) | writes explicit mode and redraws once, so the terminal's Erase in Display gives every line the new mode |
| reset (explicit) | writes explicit mode; on exit restores only the default direction |
| permanently set | never writes; stops arranging and leaves cells logical for the terminal |
| no answer, not recognized | writes explicit mode (ignored by terminals without BiDi); restores implicit mode on exit |

The App publishes the saved choice when it is built, but a message sent then
has no program to reach. `hostBidiStartCmd` sends the wanted mode with the
program's start-up commands, and every later change goes to the running
program. (Before 2026-11-19 the start-up request was dropped and never sent
again, so VTE terminals kept implicit mode and reversed Crude's text a second
time.)

Arranging stops entirely with **Terminal**, which also gives the host its own
mode back. **Automatic** (the default) is Joined, except in a terminal
that always reorders text and cannot be told to stop. Crude asks for the
terminal's name (XTVERSION) at start-up; Konsole answers `Konsole <version>`,
reports no BDSM and has no sequence to turn its BiDi rendering off, so Crude
leaves cells logical there. Konsole then arranges each row as one
left-to-right paragraph: text reads correctly, but the editor has no Crude-managed
code isolation, and pointer columns in right-to-left runs are
logical. A user who turns off "Bi-Directional text rendering" in the Konsole
profile chooses **Joined** to get Crude's arrangement. Behind tmux or
screen Crude sees the multiplexer's name, not Konsole's; choose **Terminal**
there.

The Linux probes below show the BDSM report, not the terminal's font or
width behavior. In `CSI 8 ; Ps $ y`, `0` means not recognized, `1` set,
`2` reset, `3` permanently set, and `4` permanently reset. DA1 is not a
mode-2027 report. Width calibration remains independent
([terminal width](terminal-width.md)).

| Terminal tested | BDSM reply | Automatic arrangement in Crude |
|---|---|---|
| Alacritty 0.13.2 | not recognized | Crude |
| Kitty 0.50.0 | not recognized | Crude; use `force_ltr yes` to avoid per-run host reversal |
| Ghostty 1.3.1 | no reply | Crude |
| Kwi (libghostty 1.0.1, KDE nightly) | not recognized | Crude |
| Tilix 1.9.6 / VTE 0.76 | set | Crude requests explicit mode |
| xterm 390 | not recognized | Crude |
| Konsole 23.08.5 | no reply | Terminal, identified by XTVERSION |
| WezTerm 20240203 | reset | Crude requests explicit mode |

The WezTerm capture did not establish correct mixed-source selection there.
A reset reply is not evidence of permanently implicit mode or of an inability
to disable host reordering. The native editor scroll and selection checks
below concern Alacritty and Ghostty.

## Fonts

The terminal draws the glyphs Crude sends; Crude cannot draw them itself. A
monospace font without Arabic or Hebrew makes the terminal borrow glyphs from a
proportional font: letters do not fill their cells, so joined words show gaps
and wide letters are squeezed. A font with ligatures on presentation forms
(Courier New, DejaVu Sans Mono) is wrong in a different way: it combines the
visual pair lam-initial, alef-final of "ال" into the ligature "لا".

**Crude RTL** (`assets/fonts/CrudeRTL-Regular.ttf`, `CrudeRTL-Bold.ttf`) is
the right-to-left fallback for Crude's window. Vazir Code Hack Without Latin
1.1.2 supplies the common Persian and Arabic alphabet, its joined forms,
and both digit sets, so whole words use one design. Arabic Kaf, Yeh and
Arabic-Indic digits stay distinct from their Persian counterparts. Both
weights use the same cell advance as JetBrains Mono (0.6 em). Joined strokes
overlap their neighbors at the baseline; nonjoining strokes stay inside
their cells. DejaVu still supplies the extended Arabic glyphs and marks,
the Hebrew letters and points, and mark positioning. Crude RTL has no Latin
glyphs or glyph substitution. Presentation forms not in the font (including some
Urdu, Sindhi and Kirghiz letters) come from the terminal's fallback.
`scripts/build_rtl_font.py` builds both faces from pinned and checksummed
archives. The upstream licenses are `assets/fonts/LICENSE-DejaVu` and
`assets/fonts/LICENSE-Vazir-Code`.

Crude RTL also carries Crude's own symbols at private-use code points. Crude
uses them only if the font probe finds this face, with all of them, as a
terminal fallback ([settings](settings.md)). Else it draws plain characters.

- From U+10D000, two cells each: the logos of the agents and services that a
  person can sign in to, and the drop of Crude, full and low, for Errand.
  `scripts/agent_logos` has the drawings, and `fileicons.AgentLogo` finds the
  logo of an account. Add a logo at the end of both lists, and build the font
  again.
- From U+10D100, the same logos in the same order, with a tilted arrow in the corner:
  a chat that began in another program (`fileicons.AwayLogo`). The builder draws them
  from the logos, so a new logo needs no second drawing.
- From U+10E000, one cell each: controls (`tui/fileicons/controls.go`). A scrollbar
  thumb has a start, a middle and an end, so its ends are round; no character of
  Unicode has that. The parts overlap at the cell edges, so a thumb stays closed
  when a terminal rounds its cells or adds space between its lines. The
  horizontal track is in the middle of the thumb. The meter is the line below a
  logo. The panel gap leaves a third of a row to each panel beside it.

A change to the symbols needs a new `REVISION`. Do not use the code points of an
older revision again: a terminal keeps a face that it has open.

| Window | How Crude RTL is used |
|---|---|
| Windows (native setup or `install.ps1`) | Copied into `%LOCALAPPDATA%\Microsoft\Windows\Fonts` and registered there for the user, with or without the GUI window. An update registers a new file instead of overwriting a face an open terminal is using. The Crude profile always uses `JetBrainsMono NF, Crude RTL` at 12 pt. The first face supplies Latin and icons. Crude RTL supplies missing right-to-left glyphs. |
| Linux (with or without `--gui`) | Copied to `$XDG_DATA_HOME/fonts/CrudeRTL` (normally `~/.local/share/fonts/CrudeRTL`); the private Ghostty profile maps Arabic, Hebrew and Crude's symbols to it before the normal fallback |
| macOS (standalone source build) | `crude --desktop install` installs the faces in `~/Library/Fonts` |
| Another terminal | Start the installed release or use [desktop repair](updates.md#desktop-actions-and-fonts), then add Crude RTL as the fallback after your font |

Ghostty's Crude profile also disables `rlig`, its required-ligature font feature.
Without this, Ghostty can combine two already joined presentation forms into a
single Lam-Alef glyph even though Crude gave each letter its own cell. This
leaves a wide gap before the next letter in words such as `سلام`. This setting
is private to the Crude window; it does not change another Ghostty profile.

On Linux, Alacritty and Tilix/Pango use Fontconfig for fallback. Install both
Crude RTL faces in the user's font directory and append the family after the
terminal's primary monospace family in a user Fontconfig rule. Keep the primary
family first; Crude RTL intentionally has no Latin glyphs. Check regular and
bold Arabic presentation forms and Hebrew with `fc-match <family>:charset=fee1`
and `fc-match <family>:charset=05e9`. Kitty uses `symbol_map` for the character
ranges actually present in the font; leave its primary and styled Latin fonts
unchanged. Kitty's `force_ltr yes` also stops its per-run reversal from arranging
Crude's already-arranged text a second time. Open a new terminal after changing
fallback or text-direction options.

### Native Linux review (2026-11-17)

Unicode bidi conformance, editor/composer selection and cursor mapping, chat
links and terminal lifecycle regressions pass on Linux. Native captures verify
file-link navigation and Persian/Hebrew display in Alacritty and Tilix at
160×40 and 80×24, with the user's installed font fallbacks. Kitty 0.49.2's
automated click check remains blocked: it reports an earlier pointer position
after XTEST moves. A raw terminal input probe reproduces this without Crude,
including with paced moves and clicks. Font selection and native display were
checked, but this is not a passing Kitty click journey. Do not compensate for
those coordinates in Crude's hit testing.

### Native editor scroll and selection check

Use a disposable workspace and a copy of a Persian Typst file. In Alacritty,
open the file, scroll horizontally, drag across a Latin word inside an RTL
sentence, replace it and save. Compare the file bytes, not just the highlight.
In Ghostty, pan by dragging the horizontal scrollbar and drag it back. On
Ghostty 1.3.1 the GTK frontend can consume a horizontal wheel event. Check
that the scrollbar actually moved before comparing captures. Double-click a
Persian word, replace it and verify that only its logical bytes changed.
For scroll acceptance compare the overlapping text rectangle after applying
the same horizontal translation as on an ASCII code line. Gutter, chrome,
pointer, cursor blink and clipped glyphs at the boundary are not text pixels.

## Settings

| Setting | Values | Owner |
|---|---|---|
| Appearance → Right-to-left text → Letters | Automatic (default), Joined, Separate, Terminal | `ui.right_to_left` (`auto`, `arrange`, `unjoined`, `terminal`) |
| Appearance → Right-to-left text → Arrow keys | Move on screen (default), Follow text order | `ui.caret_movement` |
| Editor → Line direction | By line (default), Left to right | `editor.text_direction` (`by_line`, `ltr`) |
| Terminal → Right-to-left text | Shell output (default), All output, As written | `terminal.right_to_left` |

Defaults are stored as absent fields and keep inheriting
([settings](settings.md)).

## Performance

`NeedsLayout` inspects only non-ASCII bytes and confirms candidates in a
range check proven against the whole pinned Unicode table
(`TestTriggerBlocksCoverUnicode`). Left-to-right text never builds a layout.
Paragraph layouts are cached per source line (editor), per content revision
(text areas) and per value (text fields). Rendered Markdown shares one
resolved layout across a paragraph's visible rows. Plain left-to-right
Markdown needs no bidi layout.

## Limits

- Arabic letters use presentation forms; letters outside the Unicode
  presentation-form blocks show in their nominal form, and Lam-Alef shows as
  two joined cells instead of one ligature.
- The terminal draws the glyphs. Without Crude RTL or another monospace font
  with presentation forms and no ligatures, joined words can show gaps or a
  wrong ligature ([Fonts](#fonts)).
- Embedded terminals show what the shell wrote; a shell or console host can
  break a long right-to-left line itself before Crude arranges its rows.
- Unparsed chat text, such as an unfinished streaming line, still resolves
  display rows separately with their source direction.
- Terminal rows are separate paragraphs; a soft-wrapped right-to-left line
  is arranged per row.
- Bidi formatting characters in code are honored, not highlighted.
- Code isolation needs the syntax highlighter's tokens: a file without a
  grammar lays out each line as plain text.
- Kitty and Ghostty use the font's fallback for a code point the primary font
  lacks; without Crude RTL (or `symbol_map` in Kitty) joined words can show
  gaps ([Fonts](#fonts)).

## Verification

```bash
cd third_party/typesetting && go test ./...
go test ./tui/bidi ./tui/surface ./tui/ui ./tui/editor ./tui/chatprojection ./tui/termview \
  ./tui/rendering ./tui/screens/shellchat ./tui/screens/diffview ./tui/screens/findinfiles
go test ./tui/compositor
go test ./tui/viewmodel -run 'RightToLeft|HostBidi|Konsole'
cd third_party/bubbletea && go test -run HostBidi .
uv run scripts/build_rtl_font.py   # rebuilds assets/fonts from the pinned sources
uv run scripts/test_rtl_font.py    # checks coverage, grid advance, joins and symbols in both weights
```

Native acceptance uses `scripts/tuishot.ps1 -WtProfile <profile>` with a
Windows Terminal profile that names `JetBrainsMono NF, Crude RTL`, and an
isolated `CRUDE_HOME` ([Windows capture](../guides/windows-visual-capture.md)).
On Linux, `scripts/tuishot.sh` with `TERMINAL=ghostty`, `tilix`, `konsole`,
`kwi`, `kitty`, `alacritty` and `wezterm` opens a Persian Typst file with
half-spaces, citations and labels; compare the order and joining of each
terminal against the table in [Host terminal](#host-terminal).
