package ui

import (
	"slices"
	"sort"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	tea "charm.land/bubbletea/v2"

	"crude/tui/bidi"
	"crude/tui/cell"
	"crude/tui/rendering"
	"crude/tui/surface"
)

// ChipTone selects the display state of an AtomicRange chip. Zero value is
// the normal attached state; Error marks a chip whose backing reference or
// file vanished (deleted elsewhere, moved, or missing on disk).
type ChipTone uint8

const (
	ChipToneNormal ChipTone = iota
	ChipToneError
)

// AtomicRange is a flat [Start, End) rune range that is treated as an
// indivisible token by the editor (e.g. @reference chips). The cursor
// snaps across it and backspace/delete removes it as a unit.
type AtomicRange struct {
	ID    string
	Start int
	End   int
	Tone  ChipTone
}

// TextAreaSubmitEvent is emitted by the legacy Update bridge when Enter is
// pressed in single-line mode. Component-tree callers should prefer the
// input.submit Action returned by Handle.
type TextAreaSubmitEvent struct {
	Text string
}

// TextArea is the native multi-line text editor component. It owns a
// rune-safe line/col editing engine (the same algorithm that powered
// components.TextInput) and renders directly into a CellBuffer via Paint.
//
// TextArea lives in the foundation package (tui/ui) alongside the
// single-line TextEdit. Higher layers (composer, text overlay, chat input)
// migrate onto this primitive. The engine supports wrap-aware vertical
// navigation, goal-column preservation, multi-line selection, atomic
// ranges, and the full legacy key set.
//
// Chat input has no leading prompt glyph. Callers may set a custom prefix
// via SetPrompt; an empty value paints text from column 0. Wrapped rows
// indent only when a prompt is configured.
//
// This is the Phase 6 multi-line input primitive. It satisfies ui.Component.
type TextArea struct {
	Base
	tokens      *TokenSet
	edit        *textAreaEngine
	placeholder string
	prompt      string
	submitID    string
	multiLine   bool
	bg          cell.Color
	bgSet       bool
	// textWidth is the wrap width for visual line calculation; set during
	// Layout based on the allocated width.
	textWidth int
	// widthProfile identifies the cell widths used for the last layout.
	widthProfile uint64
	// scroll tracks the first visible visual row when content overflows.
	scroll ScrollModel
	// viewH is the allocated body height, used for scroll clamping.
	viewH  int
	cursor CursorBlinkState
	// hoverFlat is the flat rune index under the pointer (-1 = none). It
	// drives chip hover highlighting; updated on every mouse motion over
	// the text body, independent of selection drags.
	hoverFlat      int
	lastClickTime  time.Time
	lastClickX     int
	lastClickY     int
	clickCount     int
	pressX, pressY int
	pointer        textSelectionGesture
	// clipboardCopy builds the command that writes text to the system
	// clipboard. Hosts may inject their own write path; tests inject a
	// recorder so copy payloads are asserted without touching the clipboard.
	clipboardCopy func(string) tea.Cmd
	styles        []TextStyleRun
	colorRevision uint64
	// links are the web addresses and file references of read-only prose
	// (SetLinks); hovered is whether the pointer was over the text when it
	// was painted, for link hover feedback.
	links   textAreaLinks
	hovered bool
}

// TextStyle is the ink of read-only text: a theme role or an explicit colour,
// an optional background and text attributes. Roles follow theme switches.
type TextStyle struct {
	Role   SemanticColor
	FG     cell.Color
	FGSet  bool
	BgRole SemanticColor
	BgSet  bool
	BG     cell.Color
	BGSet  bool
	Attr   cell.Attrs
}

// TextStyleRun styles the flat rune range [Start, End).
type TextStyleRun struct {
	Start, End int
	Style      TextStyle
}

// NewTextArea creates a multi-line text area. multiLine controls Enter
// behavior: when true, Enter inserts a newline (use the submit action for
// the explicit submit key, typically Ctrl+Enter); when false, Enter emits
// the submit action.
//
// There is no default prompt glyph. Use SetPrompt only for labeled
// fields that need a visible prefix.
func NewTextArea(id ComponentID, tokens *TokenSet, multiLine bool) *TextArea {
	t := &TextArea{
		Base:      NewBase(id),
		tokens:    tokens,
		edit:      newTextAreaEngine(),
		multiLine: multiLine,
		submitID:  "input.submit",
		hoverFlat: -1,
	}
	return t
}

// SetTokens updates the theme token set.
func (t *TextArea) SetTokens(ts *TokenSet) { t.tokens = ts }

// SetPlaceholder sets empty-state hint text.
func (t *TextArea) SetPlaceholder(s string) { t.placeholder = s }

// SetPrompt sets a leading prompt drawn before the first line. An empty
// prompt paints no prefix and no leading space.
func (t *TextArea) SetPrompt(s string) {
	t.prompt = s
	if bounds := t.Bounds(); !bounds.Empty() {
		t.textWidth = max(bounds.W-t.promptPrefixWidth(), 1)
		t.edit.SetTextWidth(t.textWidth)
		t.clampScroll()
		t.EnsureCursorVisible()
	}
}

// promptChar returns the configured prefix, or empty when none is set.
func (t *TextArea) promptChar() string {
	return t.prompt
}

// promptPrefix returns the full prefix string (glyph + trailing space)
// used for the first visual row, or the continuation indent otherwise.
func (t *TextArea) promptPrefix(isFirst bool) string {
	pc := t.promptChar()
	if pc == "" {
		return ""
	}
	if isFirst {
		return pc + " "
	}
	return strings.Repeat(" ", rendering.VisibleWidth(pc+" "))
}

// PromptPrefixWidth is the visible width of the first-row prefix, or 0
// when the chat input has no prompt glyph.
func (t *TextArea) PromptPrefixWidth() int {
	return t.promptPrefixWidth()
}

func (t *TextArea) promptPrefixWidth() int {
	return rendering.VisibleWidth(t.promptPrefix(true))
}

// SetBackgroundColor overrides the field background fill.
func (t *TextArea) SetBackgroundColor(c cell.Color) { t.bg, t.bgSet = c, true }

// ClearBackgroundColor returns the text area to the theme's input fill.
func (t *TextArea) ClearBackgroundColor() { t.bgSet = false }

// BackgroundColor reports the explicit fill override, if one is set. Deck
// contracts use it to lock flat chrome (no raised popup fill) on embedded
// prompt areas.
func (t *TextArea) BackgroundColor() (cell.Color, bool) { return t.bg, t.bgSet }

// SetSubmitAction sets the action ID emitted on Enter (single-line mode) or
// Ctrl+Enter (multi-line mode).
func (t *TextArea) SetSubmitAction(id string) { t.submitID = id }

// SetMultiLine controls whether Enter inserts a newline or submits.
func (t *TextArea) SetMultiLine(v bool) { t.multiLine = v }

// SetReadOnly freezes mutations, not reading interactions or selection.
func (t *TextArea) SetReadOnly(v bool) {
	if t.edit.readOnly != v {
		t.StopSelecting()
		t.edit.readOnly = v
		if v {
			t.clampScroll()
		} else {
			t.EnsureCursorVisible()
		}
	}
}
func (t *TextArea) PasteText(text string) {
	t.StopSelecting()
	t.edit.InsertString(text)
	t.EnsureCursorVisible()
}

// PasteActive reports whether this text area accepts paste.
func (t *TextArea) PasteActive() bool { return !t.edit.readOnly }
func (t *TextArea) NeedsFrame() bool  { return true }

// Value returns the full text content.
func (t *TextArea) Value() string { return t.edit.Value() }

// SetRuneColors colors graphemes by their starting flat rune offset. Wrapping,
// selection and copy still use the original text. Any content edit retires the
// colors; a theme change resolves the semantic roles again at paint time.
func (t *TextArea) SetRuneColors(colors map[int]SemanticColor) {
	runs := make([]TextStyleRun, 0, len(colors))
	for offset, role := range colors {
		runs = append(runs, TextStyleRun{Start: offset, End: offset + 1, Style: TextStyle{Role: role}})
	}
	t.SetTextStyles(runs)
}

// SetTextStyles styles graphemes by the run that holds their starting flat
// rune offset, with the same lifetime as SetRuneColors. Runs must not overlap.
func (t *TextArea) SetTextStyles(runs []TextStyleRun) {
	t.styles = slices.Clone(runs)
	slices.SortFunc(t.styles, func(a, b TextStyleRun) int { return a.Start - b.Start })
	t.colorRevision = t.edit.contentRevision
}

func (t *TextArea) styleAt(offset int) (TextStyle, bool) {
	i := sort.Search(len(t.styles), func(i int) bool { return t.styles[i].End > offset })
	if i < len(t.styles) && t.styles[i].Start <= offset {
		return t.styles[i].Style, true
	}
	return TextStyle{}, false
}

// TextAreaState fences asynchronous editor acknowledgements without copying
// the text. ContentRevision also distinguishes edit/undo and replacement ABA.
type TextAreaState struct {
	ContentRevision uint64
	Cursor          int
	SelectionFrom   int
	SelectionTo     int
	Scroll          int
	Selecting       bool
}

func (t *TextArea) EditState() TextAreaState {
	from, to := t.SelectionRange()
	return TextAreaState{ContentRevision: t.edit.contentRevision, Cursor: t.CursorFlat(),
		SelectionFrom: from, SelectionTo: to, Scroll: t.ScrollOffset(), Selecting: t.IsSelecting()}
}

// SetValue replaces the content and places the cursor at the end.
func (t *TextArea) SetValue(s string) {
	t.StopSelecting()
	t.edit.SetValue(s)
	t.cursor.MarkActivity()
	t.EnsureCursorVisible()
}

// Clear empties the buffer and resets the cursor.
func (t *TextArea) Clear() {
	t.StopSelecting()
	t.edit.Clear()
	t.SetScrollOffset(0)
	t.cursor.MarkActivity()
}

// ClearWithHistory is one reversible user edit. Clear remains an owner reset
// for submitted drafts and replacement content.
func (t *TextArea) ClearWithHistory() {
	if t.edit.Len() == 0 {
		return
	}
	undo := append(t.edit.undo, t.edit.snapshot())
	t.Clear()
	t.edit.undo = undo
}

// Len returns the total rune count including newlines.
func (t *TextArea) Len() int { return t.edit.Len() }

// CursorFlat returns the flat rune cursor offset.
func (t *TextArea) CursorFlat() int { return t.edit.CursorFlat() }

// SetCursorFlat sets the cursor by flat rune offset.
func (t *TextArea) SetCursorFlat(pos int) {
	t.edit.SetCursorFlat(pos)
	t.EnsureCursorVisible()
}

// CurLine returns the current logical line index.
func (t *TextArea) CurLine() int { return t.edit.CurLine() }

// CurCol returns the current column within the logical line.
func (t *TextArea) CurCol() int { return t.edit.CurCol() }

// CursorVisualLine returns the wrap-aware visual row of the cursor.
func (t *TextArea) CursorVisualLine() int { return t.edit.CursorVisualLine() }

// TotalVisualLines returns the total number of visual rows (wrap-aware).
func (t *TextArea) TotalVisualLines() int { return t.edit.TotalVisualLines() }

// Scroll is the shared reading-position owner, also used by composed scrollbars.
func (t *TextArea) Scroll() *ScrollModel { return &t.scroll }
func (t *TextArea) ScrollOffset() int    { return t.scroll.Offset() }
func (t *TextArea) SetScrollOffset(offset int) {
	t.clampScroll()
	t.scroll.ScrollTo(offset)
}

// VisualLineCount returns the visual row count for a given wrap width.
func (t *TextArea) VisualLineCount(textW int) int { return t.edit.VisualLineCount(textW) }

// Height returns the visual line count for the current textWidth.
func (t *TextArea) Height() int {
	if t.textWidth < 1 {
		return 1
	}
	return t.edit.VisualLineCount(t.textWidth)
}

// Lines returns the raw rune slices per logical line.
func (t *TextArea) Lines() [][]rune { return t.edit.Lines() }

// InsertString inserts a string at the cursor, handling newlines.
func (t *TextArea) InsertString(s string) {
	t.StopSelecting()
	t.edit.InsertString(s)
	t.cursor.MarkActivity()
	t.EnsureCursorVisible()
}

// SetTextWidth sets the wrap width used by both layout queries and the
// editing engine's visual cursor navigation. Keeping these in sync is
// required when keyboard input arrives before the next paint pass.
func (t *TextArea) SetTextWidth(w int) {
	t.textWidth = w
	t.edit.SetTextWidth(w)
	t.clampScroll()
}

// SelectionRange returns the normalized [start, end) flat offsets.
func (t *TextArea) SelectionRange() (int, int) { return t.edit.SelectionRange() }

// HasActiveSelection reports a non-empty selection.
func (t *TextArea) HasActiveSelection() bool { return t.edit.HasActiveSelection() }

// IsSelecting reports whether a mouse-drag selection is in progress.
func (t *TextArea) IsSelecting() bool { return t.pointer.active }

// SetSelection sets half-open insertion boundaries; it never starts capture.
func (t *TextArea) SetSelection(anchor, end int) { t.StopSelecting(); t.edit.SetSelection(anchor, end) }

// ClearSelection drops the selection.
func (t *TextArea) ClearSelection() { t.StopSelecting(); t.edit.ClearSelection() }

// SelectedText returns the selected substring.
func (t *TextArea) SelectedText() string { return t.edit.SelectedText() }

// StopSelecting ends the pointer gesture and keeps the selected range.
func (t *TextArea) StopSelecting() { t.pointer = textSelectionGesture{} }

// TextValue returns the entire value (TextClipboardTarget).
func (t *TextArea) TextValue() string { return t.edit.Value() }

// TextEditable reports whether edits are allowed (TextClipboardTarget).
func (t *TextArea) TextEditable() bool { return !t.edit.readOnly }

// TextSecret is always false: TextArea has no masked mode
// (TextClipboardTarget).
func (t *TextArea) TextSecret() bool { return false }

// ReplaceTextValue replaces the entire value and parks the cursor at the end
// (TextClipboardTarget). Read-only areas ignore the call.
func (t *TextArea) ReplaceTextValue(v string) {
	if t.edit.readOnly {
		return
	}
	t.SetValue(v)
}

// TextSelection returns the active selected text (TextClipboardTarget).
func (t *TextArea) TextSelection() (string, bool) {
	if !t.edit.HasActiveSelection() {
		return "", false
	}
	return t.edit.SelectedText(), true
}

// ClearTextSelection drops the selection without touching the text
// (TextClipboardTarget).
func (t *TextArea) ClearTextSelection() { t.ClearSelection() }

// DeleteTextSelection deletes the active selection as one undo step and
// reports whether anything was deleted (TextClipboardTarget).
func (t *TextArea) DeleteTextSelection() bool {
	t.StopSelecting()
	if !t.edit.deleteActiveSelectionWithHistory() {
		return false
	}
	t.EnsureCursorVisible()
	return true
}

// HandleClipboardKey applies the shared clipboard/selection chords
// (Ctrl+C and Ctrl+Shift+C copy, Ctrl+X cuts, Esc drops the selection) and
// reports whether the key was consumed. Legacy (non-component) hosts call this
// before their own key handling so they inherit exactly the component
// contract; hosts with a fallback (the chat composer clears its draft on an
// unhandled Ctrl+C) inspect the handled flag.
func (t *TextArea) HandleClipboardKey(m tea.KeyPressMsg) (EventResult, bool) {
	t.StopSelecting()
	res, handled := textClipboardChord(t, t.clipboardCopyFn(EventContext{}), m)
	if handled {
		t.cursor.MarkActivity()
		t.EnsureCursorVisible()
	}
	return res, handled
}

// SetClipboardCopy overrides how copy commands are built (tests inject a
// recorder; hosts may route copies through their own write path). Passing nil
// restores the host clipboard writer.
func (t *TextArea) SetClipboardCopy(fn func(string) tea.Cmd) {
	t.clipboardCopy = fn
}

// clipboardCopyFn returns the active clipboard writer.
func (t *TextArea) clipboardCopyFn(ctx EventContext) func(string) tea.Cmd {
	if t.clipboardCopy == nil {
		return ctx.CopyText
	}
	return t.clipboardCopy
}

// FlatToLineCol converts a flat offset to (line, col).
func (t *TextArea) FlatToLineCol(pos int) (int, int) { return t.edit.FlatToLineCol(pos) }

// DeleteRange deletes a flat [start, end) range.
func (t *TextArea) DeleteRange(start, end int) { t.edit.DeleteRange(start, end) }

// SetAtomicRanges sets the atomic (untouchable) ranges for reference chips.
func (t *TextArea) SetAtomicRanges(ranges []AtomicRange) {
	if t.edit.SetAtomicRanges(ranges) {
		t.EnsureCursorVisible()
	}
}

// AtomicRanges returns a copy of the currently registered atomic ranges,
// including display tone. Attachment flows use it to verify chip state.
func (t *TextArea) AtomicRanges() []AtomicRange {
	return slices.Clone(t.edit.atomicRanges)
}

// MouseToFlatPos translates a local (x, y) within the painted area to a flat
// rune cursor offset. Returns the end offset if y is below the content.
func (t *TextArea) MouseToFlatPos(localX, localY int) int {
	if t.textWidth < 1 {
		return 0
	}
	// Mouse coordinates are relative to the whole control; the editor
	// text starts after the prompt/continuation prefix.
	textX := max(localX-t.promptPrefixWidth(), 0)
	return t.edit.visualToFlat(t.textWidth, textX, localY+t.ScrollOffset())
}

// Measure: fill available width, with height based on the available text
// column after the prompt prefix. This must not rely on a previous Layout
// pass: component hosts measure before they assign final bounds.
func (t *TextArea) Measure(_ LayoutContext, cs Constraints) Size {
	tw := max(cs.MaxW-t.promptPrefixWidth(), 1)
	h := max(t.edit.VisualLineCount(tw), 1)
	return cs.ClampSize(Size{W: cs.MaxW, H: h})
}

// Layout stores bounds and recomputes the wrap width.
//
// The wrap width is reduced by the prompt-prefix width (glyph + space,
// or continuation indent) so wrapped rows align with the text column,
// not the prompt glyph. This matches the legacy components.TextInput
// which deducted padLR*2 + 2 from the available width.
func (t *TextArea) Layout(_ LayoutContext, r Rect) {
	// Composites can publish the new text width before mounting the new
	// viewport. Compare with the last mounted bounds, not that pending width.
	previousWidth := max(1, t.Bounds().W-t.promptPrefixWidth())
	previousHeight := t.viewH
	profile := rendering.WidthProfileGeneration()
	reflow := t.widthProfile != profile
	t.widthProfile = profile
	t.SetBounds(r)
	prefW := t.promptPrefixWidth()
	tw := max(r.W-prefW, 1)
	t.textWidth = tw
	t.viewH = r.H
	t.edit.SetTextWidth(tw)
	t.clampScroll()
	// Initial layout, width reflow or a smaller viewport can hide the caret.
	// More vertical space cannot: preserve wheel browsing while a frame reveals
	// its body instead of snapping back to an untouched caret on every step.
	if previousHeight == 0 || reflow || tw != previousWidth || r.H < previousHeight {
		t.EnsureCursorVisible()
	}
}

func (t *TextArea) clampScroll() {
	t.scroll.SetContent(t.TotalVisualLines())
	t.scroll.SetViewport(t.viewH)
}

// EnsureCursorVisible scrolls the viewport so the cursor's visual row is visible.
func (t *TextArea) EnsureCursorVisible() {
	t.clampScroll()
	t.scroll.EnsureVisible(t.edit.CursorVisualLine())
}

// Paint renders the text area into the cell buffer.
//
// Rendering mirrors the legacy components.TextInput.View pipeline:
//   - First visual row: prompt glyph (accent) + space, then text.
//   - Continuation/wrapped rows: 2-space indent, then text.
//   - Text is painted with InputText (Fg) foreground.
//   - Atomic ranges (@reference chips) are painted bold Accent2.
//   - The cursor is an overlay-only reverse-video block: solid after input,
//     then blinking from PaintContext.Frame through CursorBlinkState. It preserves the grapheme
//     under the cursor and never shifts text or consumes layout width.
//   - Selection is painted with a Selection background.
func (t *TextArea) Paint(buf *surface.CellBuffer, originX, originY int, ctx PaintContext) {
	r := t.Bounds()
	if r.Empty() {
		return
	}
	ox := originX + r.X
	oy := originY + r.Y

	fg, bg := cell.NoColor, cell.NoColor
	if t.tokens != nil {
		// Text to read is no control: it does not light up under the pointer.
		st := ResolveControlState(false, ctx.Focused, false, false, ctx.Hovered && !t.edit.readOnly)
		fg, bg, _ = t.tokens.InputColors(st)
	}
	cursorFG := fg
	if t.tokens != nil {
		cursorFG = t.tokens.Color(ColorCursor)
	}
	if t.bgSet {
		bg = t.bg
	}
	if !bg.IsDefault() {
		// FillRect adds r.X/r.Y internally; pass the PAINT origin (not the
		// already-translated ox/oy) so the bg fills the bounds exactly once.
		// Passing ox/oy double-counts the origin and shifts the fill below
		// and right (the textarea's white bg painted over the status bar).
		FillRect(buf, originX, originY, r, cell.BlankCell(bg))
	}

	textW := max(t.textWidth, 1)
	prefW := t.promptPrefixWidth()
	textX := ox + prefW
	cursorVisible := ctx.Caret() && t.cursor.Visible(ctx.Frame)

	// Placeholder when empty
	if t.placeholder != "" && len(t.edit.buf) == 1 && len(t.edit.buf[0]) == 0 {
		// First-row prompt glyph
		t.paintPromptPrefix(buf, ox, oy, fg, bg, true)
		phFG := fg
		if t.tokens != nil {
			phFG = t.tokens.Color(ColorMuted)
		}
		ph := rendering.TruncateLine(t.placeholder, textW)
		buf.WriteString(textX, oy, ph, phFG, bg, 0)
		if cursorVisible {
			PaintBlockCursor(buf, textX, oy, cursorFG, bg)
		}
		return
	}

	selStart, selEnd := int(-1), int(-1)
	if t.edit.HasActiveSelection() {
		selStart, selEnd = t.edit.SelectionRange()
	}
	selBG := bg
	if t.tokens != nil {
		selBG = t.tokens.Color(ColorTextSelection)
	}

	t.hovered = ctx.Hovered
	w := t.edit.wrapped(textW)
	first := t.ScrollOffset()
	cursorRow := w.lines[t.edit.curLine].first + w.lines[t.edit.curLine].rowAtCursor(t.edit.curCol, textW)
	cursorPos := w.lines[t.edit.curLine].flat + t.edit.curCol
	for li := w.lineAtRow(first); li < len(w.lines); li++ {
		line := w.lines[li]
		for si := max(0, first-line.first); si < len(line.rows); si++ {
			row := line.first + si
			y := oy + row - first
			if y >= oy+r.H {
				return
			}
			seg := line.rows[si]
			t.paintPromptPrefix(buf, ox, y, fg, bg, row == 0)
			t.paintSegment(buf, textX, y, textW, t.edit.buf[li], line.flat, seg.Start, seg.End, row == cursorRow,
				cursorPos, selStart, selEnd, cursorVisible, ctx.Focused, fg, cursorFG, bg, selBG, w.clipped, t.lineLinks(li))
			buf.ApplyLine(textX, y, t.edit.rowLine(li, seg.Start, seg.End-seg.Start))
		}
	}
}

// paintPromptPrefix paints a configured prompt (or continuation indent)
// at the start of a visual row. Empty prompts paint nothing.
func (t *TextArea) paintPromptPrefix(buf *surface.CellBuffer, x, y int, fg, bg cell.Color, isFirst bool) {
	pref := t.promptPrefix(isFirst)
	if pref == "" {
		return
	}
	pf := fg
	if isFirst {
		if pc := t.promptChar(); pc != "" {
			if t.tokens != nil {
				pf = t.tokens.Color(ColorFg)
			}
			buf.WriteString(x, y, pc, pf, bg, 0)
			// trailing space keeps default fg (or bg fill)
			buf.Set(x+rendering.VisibleWidth(pc), y, cell.NewCell(' ', fg, bg, 0))
			return
		}
	}
	// continuation indent: two spaces
	buf.WriteString(x, y, pref, fg, bg, 0)
}

func (t *TextArea) paintSegment(buf *surface.CellBuffer, x, y, width int, line []rune,
	flatOffset, start, end int, isCursorSeg bool, cursorPos, selStart, selEnd int,
	cursorVisible, focused bool, fg, cursorFG, bg, selBG cell.Color, clipped map[int]string, links []textAreaLink) {
	hoveredLink := t.hoveredLink()
	col := 0
	pos := start
	for pos < end && col < width {
		flatPos := flatOffset + pos

		// Atomic range chip: render the whole token at once, then advance.
		if ar, ok := t.edit.atomicRangeStartingAt(flatPos); ok && ar.End <= flatOffset+end {
			label, ok := clipped[flatPos]
			if !ok {
				label = string(line[pos : pos+ar.End-ar.Start])
			}
			cursorInChip := focused && isCursorSeg && cursorPos >= ar.Start && cursorPos < ar.End
			col += t.paintAtomicChip(buf, x+col, y, label, ar, cursorInChip,
				cursorVisible, cursorPos, selStart, selEnd, fg, cursorFG, bg, selBG)
			pos += ar.End - ar.Start
			continue
		}

		cluster, clusterW := rendering.FirstGrapheme(string(line[pos:end]))
		if len(cluster) == 0 {
			break
		}
		clusterLen := len([]rune(cluster))
		if clusterLen == 0 {
			break
		}
		if col+clusterW > width {
			// A one-cell viewport cannot paint half of a wide grapheme.
			// Keep its source intact and show the clipped position.
			cluster, clusterW = "…", 1
		}
		inSel := selStart >= 0 && selStart != selEnd &&
			flatPos < selEnd && flatPos+clusterLen > selStart
		cellFG, cellBG := fg, bg
		attr := cell.Attrs(0)
		if t.tokens != nil && t.colorRevision == t.edit.contentRevision {
			if style, ok := t.styleAt(flatPos); ok {
				cellFG = t.tokens.Color(style.Role)
				if style.FGSet {
					cellFG = style.FG
				}
				if style.BGSet {
					cellBG = style.BG
				} else if style.BgSet {
					cellBG = t.tokens.Color(style.BgRole)
				}
				attr = style.Attr
			}
		}
		link := linkAtColumn(links, pos)
		if link != nil && t.tokens != nil {
			cellFG, attr = t.tokens.Color(LinkRole), attr|LinkAttr
			if link == hoveredLink {
				cellBG = t.tokens.Color(ColorHover)
			}
		}
		if inSel {
			cellBG = selBG
			if t.tokens != nil {
				cellFG, cellBG = t.tokens.TextSelectionColors(cellFG)
			}
		}
		if cursorVisible && focused && isCursorSeg && cursorPos >= flatPos && cursorPos < flatPos+clusterLen {
			cellFG = cursorFG
			attr |= cell.AttrReverse
		}
		buf.WriteLogical(x+col, y, cluster, cellFG, cellBG, attr, link)
		if clusterW > 0 {
			col += clusterW
		}
		pos += clusterLen
	}
	// WordWrap omits whitespace at the start of continuation rows. A cursor
	// inside that omitted run belongs at column zero of the following visible
	// segment even though its flat offset precedes start. Paint after the text
	// so the block preserves and reverses the first visible grapheme.
	if cursorVisible && focused && isCursorSeg && cursorPos < flatOffset+start {
		PaintBlockCursor(buf, x, y, cursorFG, bg)
	}
	// End-of-line block cursor (after the last char on the cursor segment)
	if cursorVisible && focused && isCursorSeg && cursorPos >= flatOffset+end {
		if col >= width && t.edit.readOnly {
			// A reader does not add insertion rows. At its full edge,
			// mark the last whole painted grapheme for keyboard navigation.
			col = width - 1
			for col > 0 && buf.Get(x+col, y).Width == 0 {
				col--
			}
		}
		if col < width {
			PaintBlockCursor(buf, x+col, y, cursorFG, bg)
		}
	}
}

// paintAtomicChip renders a @reference chip as a filled pill: a Selection
// background across the whole token with bold Accent2 text, so attachments
// read as blocks rather than plain prose. Error-tone chips (backing file or
// reference gone) switch to ColorError text. Hovering highlights the pill
// background. A visible text cursor reverses only the grapheme under it.
func (t *TextArea) paintAtomicChip(buf *surface.CellBuffer, x, y int, label string,
	ar AtomicRange, cursorInChip, cursorVisible bool,
	cursorPos, selStart, selEnd int, fg, cursorFG, bg, selBG cell.Color) int {
	chipFG := fg
	chipBG := bg
	if t.tokens != nil {
		chipFG = t.tokens.Color(ColorAccent2)
		chipBG = t.tokens.Color(ColorSelection)
		if ar.Tone == ChipToneError {
			chipFG = t.tokens.Color(ColorError)
		}
	}
	if t.hoverFlat >= ar.Start && t.hoverFlat < ar.End && t.tokens != nil {
		chipBG = t.tokens.Color(ColorHover)
	}
	col := 0
	pos := 0
	for len(label) > 0 {
		cluster, clusterW := rendering.FirstGrapheme(label)
		if len(cluster) == 0 {
			break
		}
		clusterLen := len([]rune(cluster))
		cellFG, cellBG := chipFG, chipBG
		if selStart >= 0 && selStart != selEnd &&
			ar.Start+pos < selEnd && ar.Start+pos+clusterLen > selStart {
			cellBG = selBG
			if t.tokens != nil {
				cellFG, cellBG = t.tokens.TextSelectionColors(cellFG)
			}
		}
		attr := cell.AttrBold
		if cursorVisible && cursorInChip &&
			cursorPos >= ar.Start+pos && cursorPos < ar.Start+pos+clusterLen {
			cellFG = cursorFG
			attr |= cell.AttrReverse
		}
		if edge := cluster == "[" && pos == 0 || cluster == "]" && len(label) == 1; edge && attr == cell.AttrBold && cellBG == chipBG && t.tokens.roundDrops() {
			// Only the picture of the brackets changes. The caret, a selection
			// and a copy have the text.
			shapeDrop.paintEnd(buf, x+col, y, pos > 0, true, true, chipBG, bg, t.tokens)
		} else {
			buf.WriteLogical(x+col, y, cluster, cellFG, cellBG, attr)
		}
		if clusterW > 0 {
			col += clusterW
		}
		pos += clusterLen
		label = label[len(cluster):]
	}
	return col
}

// Handle processes keyboard, paste, and mouse events. Read-only areas still
// accept every reading interaction (pointer selection,
// Ctrl+C, scrolling, cursor movement) and refuse only what would mutate the
// text (typing, paste, delete, undo, cut).
func (t *TextArea) Handle(ctx EventContext, evt Event) EventResult {
	switch evt.Kind {
	case EventKey:
		t.StopSelecting()
		t.lastClickTime = time.Time{}
		return t.handleKey(ctx, evt.Key)
	case EventCustom:
		if paste, ok := evt.Custom.(tea.PasteMsg); ok {
			t.StopSelecting()
			t.lastClickTime = time.Time{}
			if t.edit.readOnly {
				return EventResult{Handled: true}
			}
			t.edit.InsertString(PastedLineBreaks(paste.Content))
			t.cursor.MarkActivity()
			t.EnsureCursorVisible()
			return EventResult{Handled: true, Invalidate: InvalidatePaint}
		}
	case EventMouseClick:
		if evt.MouseClick.Button != tea.MouseLeft {
			return EventResult{}
		}
		pos := t.MouseToFlatPos(ctx.LocalX, ctx.LocalY)
		if pos >= 0 {
			pos = t.edit.pointerPosition(pos)
		}
		if pos >= 0 {
			now := time.Now()
			if now.Sub(t.lastClickTime) <= 500*time.Millisecond &&
				intAbs(ctx.LocalX-t.lastClickX) <= 1 && intAbs(ctx.LocalY-t.lastClickY) <= 1 {
				t.clickCount++
			} else {
				t.clickCount = 1
			}
			t.lastClickTime, t.lastClickX, t.lastClickY = now, ctx.LocalX, ctx.LocalY
			t.pressX, t.pressY = ctx.LocalX, ctx.LocalY
			unit := textSelectionCharacter
			switch {
			case evt.MouseClick.Mod.Contains(tea.ModShift):
				anchor := t.edit.CursorFlat()
				if t.edit.selActive {
					anchor = t.edit.selAnchor
				}
				t.edit.SetSelection(anchor, pos)
				t.edit.SetCursorFlat(pos)
				unit = textSelectionCaret
			case t.clickCount >= 3:
				t.edit.selectLineAt(pos)
				t.clickCount = 0
				unit = textSelectionLine
			case t.clickCount == 2:
				t.edit.selectWordAt(pos)
				unit = textSelectionWord
			default:
				t.edit.SetSelection(pos, pos)
				t.edit.SetCursorFlat(pos)
			}
			// A plain click on a link opens it on release, unless the
			// pointer moves: then it selects, as on any text.
			t.links.press = nil
			if unit == textSelectionCharacter && t.clickCount == 1 {
				t.links.press = t.linkAt(pos)
			}
			start, end := pos, t.edit.pointerUnitEnd(pos)
			if unit == textSelectionCaret {
				start, end = t.edit.selAnchor, t.edit.selAnchor
			} else if unit != textSelectionCharacter {
				start, end = t.edit.SelectionRange()
			}
			t.pointer = textSelectionGesture{active: true, unit: unit, start: start, end: end}
		}
		return EventResult{Handled: true, Invalidate: InvalidatePaint | InvalidateFocus}
	case EventMouseMotion:
		if t.IsSelecting() {
			if ctx.LocalY < 0 && t.ScrollOffset() > 0 {
				t.scroll.ScrollBy(-1)
				ctx.LocalY = 0
			} else if ctx.LocalY >= t.viewH && t.ScrollOffset() < t.scroll.MaxOffset() {
				t.scroll.ScrollBy(1)
				ctx.LocalY = max(0, t.viewH-1)
			}
		}
		pos := t.MouseToFlatPos(ctx.LocalX, ctx.LocalY)
		if pos != t.hoverFlat {
			t.hoverFlat = pos
		}
		if pos >= 0 && t.IsSelecting() {
			t.projectPointer(pos)
		}
		return EventResult{Handled: true, Invalidate: InvalidatePaint}
	case EventMouseRelease:
		if evt.MouseRelease.Button != tea.MouseLeft || !t.IsSelecting() {
			return EventResult{}
		}
		pos := t.MouseToFlatPos(ctx.LocalX, ctx.LocalY)
		moved := t.pointer.moved || ctx.LocalX != t.pressX || ctx.LocalY != t.pressY
		if pos >= 0 && moved {
			t.projectPointer(pos)
		}
		t.StopSelecting()
		if press := t.links.press; press != nil {
			t.links.press = nil
			if !moved && t.linkAt(pos) == press {
				return EventResult{Handled: true, Invalidate: InvalidatePaint, Action: LinkAction(press)}
			}
		}
		return EventResult{Handled: true, Invalidate: InvalidatePaint}
	case EventMouseWheel:
		before := t.ScrollOffset()
		delta := evt.WheelDelta()
		if delta == 0 {
			return EventResult{}
		}
		t.scroll.ScrollBy(delta)
		return EventResult{Handled: before != t.ScrollOffset(), Invalidate: InvalidatePaint}
	}
	return EventResult{}
}

func (t *TextArea) CancelPointerCapture() { t.StopSelecting() }

func (t *TextArea) projectPointer(pos int) {
	pos = t.edit.pointerPosition(pos)
	start, end := pos, pos
	switch t.pointer.unit {
	case textSelectionWord:
		start, end = t.edit.wordAt(pos)
	case textSelectionLine:
		line, _ := t.edit.flatToLineCol(pos)
		start = t.edit.lineColToFlat(line, 0)
		end = t.edit.lineColToFlat(line, len(t.edit.buf[line]))
		if line < len(t.edit.buf)-1 {
			end++
		}
	}
	t.edit.selAnchor, t.edit.selEnd = t.pointer.project(start, end)
	t.edit.selActive = true
	t.edit.setCursorFlat(t.edit.selEnd)
	t.pointer.moved = true
}

func (t *TextArea) handleKey(ctx EventContext, m tea.KeyPressMsg) EventResult {
	if res, handled := textClipboardChord(t, t.clipboardCopyFn(ctx), m); handled {
		t.cursor.MarkActivity()
		return res
	}
	// A clipboard chord that fell through (Ctrl+C with nothing selected) stays
	// unhandled so the host owns the next rung of its ladder: the chat
	// composer clears its draft.
	if ClipboardChordFor(m) != ClipboardChordNone {
		return EventResult{}
	}
	// Esc is a host-owned back/cancel gesture after selection dismissal,
	// including read-only readers. It is not a forbidden mutation to swallow.
	if m.Code == tea.KeyEsc {
		return EventResult{}
	}
	if t.edit.readOnly && !t.readOnlyKeyAllowed(m) {
		return EventResult{Handled: true}
	}
	if IsPasteChord(m) {
		if t.edit.readOnly {
			return EventResult{Handled: true}
		}
		return EventResult{Handled: true, Action: &Action{ID: ActionTextPaste, Payload: ClipboardPasteTarget(t)}}
	}
	if m.Code == tea.KeyPgUp || m.Code == tea.KeyPgDown {
		delta := max(1, t.viewH-1)
		if m.Code == tea.KeyPgUp {
			delta = -delta
		}
		t.edit.moveVisualRows(delta, m.Mod.Contains(tea.ModShift))
		// Page navigation moves the viewport with the cursor, preserving its
		// relative row. Revealing only the cursor leaves the first PageDown at
		// the bottom of the same page, which is not a page of reading progress.
		t.SetScrollOffset(t.ScrollOffset() + delta)
		t.EnsureCursorVisible()
		return EventResult{Handled: true, Invalidate: InvalidatePaint}
	}
	// Where Enter submits, the newline chord breaks the line; it outranks the
	// commit chord they share (Alt+Enter), which would only repeat Enter.
	if !t.multiLine && IsNewlineChord(m) {
		t.edit.handleKey(m)
		t.cursor.MarkActivity()
		t.EnsureCursorVisible()
		return EventResult{Handled: true, Invalidate: InvalidatePaint}
	}
	// The commit chord always submits (even in multi-line mode).
	if IsCommitChord(m) {
		if t.submitID != "" {
			return EventResult{
				Handled:    true,
				Action:     &Action{ID: t.submitID, Payload: t.edit.Value()},
				Invalidate: InvalidatePaint,
			}
		}
	}
	// Single-line Enter submits
	if m.Code == tea.KeyEnter && !t.multiLine {
		if t.submitID == "" {
			return EventResult{Handled: true}
		}
		return EventResult{
			Handled:    true,
			Action:     &Action{ID: t.submitID, Payload: t.edit.Value()},
			Invalidate: InvalidatePaint,
		}
	}
	// All other keys (including Enter in multi-line mode) go to the engine
	t.edit.handleKey(m)
	t.cursor.MarkActivity()
	t.EnsureCursorVisible()
	return EventResult{Handled: true, Invalidate: InvalidatePaint}
}

// readOnlyKeyAllowed reports whether a key may reach the engine while the area
// is read-only. Reading keys (cursor movement, scrolling, select-all) never
// mutate the text; everything else (typing, newlines, delete, word-delete,
// undo/redo) is refused so a preview stays immutable.
func (t *TextArea) readOnlyKeyAllowed(m tea.KeyPressMsg) bool {
	if m.Code == tea.KeyEsc {
		return false
	}
	primary := m.Mod.Contains(tea.ModCtrl) || m.Mod.Contains(tea.ModSuper)
	if len(m.Text) > 0 && !primary {
		return false
	}
	switch m.Code {
	case tea.KeyLeft, tea.KeyRight, tea.KeyUp, tea.KeyDown,
		tea.KeyHome, tea.KeyEnd, tea.KeyPgUp, tea.KeyPgDown:
		return true
	}
	if !primary || m.Mod.Contains(tea.ModAlt) {
		return false
	}
	switch m.Code {
	case 'a', 'e':
		// Select all / move to line end: cursor and selection only.
		return true
	}
	return false
}

// Semantics returns the accessibility/test metadata.
func (t *TextArea) Semantics() Semantics {
	return Semantics{
		Role:  RoleTextInput,
		Label: t.placeholder,
		Value: t.edit.Value(),
	}
}

// Update applies a message to the engine, mirroring the legacy
// components.TextInput.Update signature for bridge callers. Single-line
// Enter returns TextAreaSubmitEvent; multi-line Enter inserts a newline.
//
// Clipboard and selection chords run through the same shared handler the
// component path uses, so bridge hosts (the chat composer) can never drift
// from the component contract. Callers that need the handled/unhandled
// distinction (the composer clears its draft on an unhandled Ctrl+C) call
// HandleClipboardKey themselves before delegating.
func (t *TextArea) Update(msg tea.Msg, disabled bool) tea.Cmd {
	if disabled {
		return nil
	}
	if key, ok := msg.(tea.KeyPressMsg); ok {
		t.StopSelecting()
		t.lastClickTime = time.Time{}
		if res, handled := t.HandleClipboardKey(key); handled {
			return res.Cmd
		}
		if t.edit.readOnly && !t.readOnlyKeyAllowed(key) {
			return nil
		}
		if key.Code == tea.KeyEnter && !t.multiLine && !IsNewlineChord(key) {
			return func() tea.Msg { return TextAreaSubmitEvent{Text: t.Value()} }
		}
		t.edit.handleKey(key)
		t.cursor.MarkActivity()
		t.EnsureCursorVisible()
		return nil
	}
	if paste, ok := msg.(tea.PasteMsg); ok {
		t.StopSelecting()
		t.lastClickTime = time.Time{}
		if t.edit.readOnly {
			return nil
		}
		t.edit.InsertString(PastedLineBreaks(paste.Content))
		t.cursor.MarkActivity()
		t.EnsureCursorVisible()
		return nil
	}
	return nil
}

var _ Component = (*TextArea)(nil)
var _ TextClipboardTarget = (*TextArea)(nil)

// ---------------------------------------------------------------------------
// textAreaEngine: the multi-line editing model
//
// This is the engine from components/text.go, relocated into the foundation
// package (tui/ui) so TextArea can own it natively without an import cycle.
// Source offsets stay rune-based while user movement/deletion is grapheme-atomic.
// Pointer capture belongs to TextArea, independently of this selection anchor.
// ---------------------------------------------------------------------------
type textAreaEngine struct {
	buf             [][]rune
	curLine         int
	curCol          int
	lastVisCol      int
	selActive       bool
	selAnchor       int
	selEnd          int
	lastInputTime   time.Time
	frame           int
	textWidth       int
	readOnly        bool
	atomicRanges    []AtomicRange
	undo            []textAreaSnapshot
	redo            []textAreaSnapshot
	contentRevision uint64
	wrap            [2]textAreaWrap
	atomicRevision  uint64
	bidi            textAreaBidi
}

// textAreaBidi caches the bidirectional layout of every logical line for one
// content revision, chip set and presentation policy.
type textAreaBidi struct {
	valid                                 bool
	content, atoms, presentation, profile uint64
	lines                                 []textLineBidi
}

type textAreaSnapshot struct {
	value               string
	atoms               []AtomicRange // immutable, shared with the engine until an edit replaces them
	cursor, anchor, end int
	selActive           bool
}

func newTextAreaEngine() *textAreaEngine {
	return &textAreaEngine{buf: [][]rune{{}}}
}

func (e *textAreaEngine) touchContent() { e.contentRevision++ }

// beginSelectionIfShift starts or extends a selection when Shift is held.
// When no selection is active and Shift is pressed, it anchors at the
// current cursor position. When a selection is already active and Shift
// is pressed, the anchor is preserved and only the cursor moves.
func (e *textAreaEngine) beginSelectionIfShift(mod tea.KeyMod) {
	if !mod.Contains(tea.ModShift) {
		return
	}
	if !e.selActive {
		pos := e.CursorFlat()
		e.selActive = true
		e.selAnchor = pos
		e.selEnd = pos
	}
}

// finishMovementIfNoShift clears the selection when no Shift modifier is
// held, so plain arrow movements collapse any active selection.
func (e *textAreaEngine) finishMovementIfNoShift(mod tea.KeyMod) {
	if !mod.Contains(tea.ModShift) && e.selActive {
		e.selActive = false
		e.selAnchor = 0
		e.selEnd = 0
	}
}

func (e *textAreaEngine) handleKey(msg tea.KeyPressMsg) {
	// Ctrl+J is LF, the line break every terminal delivers distinctly from
	// Enter's CR; it edits exactly like Enter.
	if msg.Code == 'j' && msg.Mod == tea.ModCtrl {
		msg = tea.KeyPressMsg{Code: tea.KeyEnter}
	}
	shift := msg.Mod.Contains(tea.ModShift)
	primary := msg.Mod.Contains(tea.ModCtrl) || msg.Mod.Contains(tea.ModSuper)
	word := primary || msg.Mod.Contains(tea.ModAlt)
	// In right-to-left text the arrows point the other way in text order.
	right := msg.Code == tea.KeyRight
	if msg.Code == tea.KeyLeft || msg.Code == tea.KeyRight {
		ln, _, _, _ := e.cursorRow()
		right = bidi.ArrowForward(right, ln)
	}
	if !shift && !word && e.HasActiveSelection() && (msg.Code == tea.KeyLeft || msg.Code == tea.KeyRight) {
		start, end := e.SelectionRange()
		if !right {
			e.setCursorFlat(start)
		} else {
			e.setCursorFlat(end)
		}
		e.ClearSelection()
		e.lastVisCol = -1
		return
	}
	if primary && msg.Code == 'z' {
		if shift {
			e.Redo()
		} else {
			e.Undo()
		}
		return
	}
	if primary && msg.Code == 'y' {
		e.Redo()
		return
	}
	before := e.snapshot()
	beforeValue := before.value
	if e.HasActiveSelection() && (msg.Code == tea.KeyEnter || (!primary && msg.Text != "")) {
		start, end := e.SelectionRange()
		e.deleteRange(start, end)
		e.setCursorFlat(start)
		e.ClearSelection()
	}

	switch msg.Code {
	case tea.KeyEnter:
		e.ClearSelection()
		e.insertText("\n")
	case tea.KeyBackspace:
		if word && !e.HasActiveSelection() {
			pos := e.cursorPrevWord()
			cf := e.CursorFlat()
			e.deleteRange(pos, cf)
			e.setCursorFlat(pos)
			break
		}
		if e.HasActiveSelection() {
			s, end := e.SelectionRange()
			e.deleteRange(s, end)
			e.setCursorFlat(s)
			e.selActive = false
			e.selAnchor = 0
			e.selEnd = 0
			break
		}
		pos := e.lineColToFlat(e.curLine, e.curCol)
		if pos > 0 {
			if ar, ok := e.atomicRangeAround(pos - 1); ok {
				e.deleteRange(ar.Start, ar.End)
				e.setCursorFlat(ar.Start)
				break
			}
			start := pos - 1
			if e.curCol > 0 {
				start = e.lineColToFlat(e.curLine, rendering.PreviousGrapheme(e.buf[e.curLine], e.curCol))
			}
			e.deleteRange(start, pos)
			e.setCursorFlat(start)
		}
		e.selActive = false
		e.selAnchor = 0
		e.selEnd = 0
	case tea.KeyDelete:
		if word && !e.HasActiveSelection() {
			pos := e.CursorFlat()
			e.deleteRange(pos, e.cursorNextDeleteWord())
			e.setCursorFlat(pos)
			break
		}
		if e.HasActiveSelection() {
			s, end := e.SelectionRange()
			e.deleteRange(s, end)
			e.setCursorFlat(s)
			e.selActive = false
			e.selAnchor = 0
			e.selEnd = 0
			break
		}
		pos := e.lineColToFlat(e.curLine, e.curCol)
		if pos < e.Len() {
			if ar, ok := e.atomicRangeAround(pos); ok {
				e.deleteRange(ar.Start, ar.End)
				e.setCursorFlat(ar.Start)
				break
			}
			end := pos + 1
			if e.curCol < len(e.buf[e.curLine]) {
				end = e.lineColToFlat(e.curLine, rendering.NextGrapheme(e.buf[e.curLine], e.curCol))
			}
			e.deleteRange(pos, end)
		}
		e.selActive = false
		e.selAnchor = 0
		e.selEnd = 0
	case tea.KeyUp:
		_, visCol := e.cursorVisualInfo()
		e.lastVisCol = visCol
		e.beginSelectionIfShift(msg.Mod)
		e.cursorUpVisual()
		if e.selActive {
			e.selEnd = e.CursorFlat()
		}
		e.finishMovementIfNoShift(msg.Mod)
	case tea.KeyDown:
		_, visCol := e.cursorVisualInfo()
		e.lastVisCol = visCol
		e.beginSelectionIfShift(msg.Mod)
		e.cursorDownVisual()
		if e.selActive {
			e.selEnd = e.CursorFlat()
		}
		e.finishMovementIfNoShift(msg.Mod)
	case tea.KeyLeft, tea.KeyRight:
		// right is the text-order direction: on an arranged row a plain
		// arrow first moves on screen, and only its edge continues in text
		// order.
		e.beginSelectionIfShift(msg.Mod)
		onScreen := !word && e.stepOnScreen(msg.Code == tea.KeyRight)
		switch {
		case onScreen:
		case word && right:
			e.setCursorFlat(e.cursorNextWord())
		case word:
			e.setCursorFlat(e.cursorPrevWord())
		case right && e.curCol < len(e.buf[e.curLine]):
			e.curCol = rendering.NextGrapheme(e.buf[e.curLine], e.curCol)
		case right && e.curLine < len(e.buf)-1:
			e.curLine++
			e.curCol = 0
		case !right && e.curCol > 0:
			e.curCol = rendering.PreviousGrapheme(e.buf[e.curLine], e.curCol)
		case !right && e.curLine > 0:
			e.curLine--
			e.curCol = len(e.buf[e.curLine])
		}
		e.snapCursorAcrossAtomic(right)
		e.lastVisCol = -1
		if e.selActive {
			e.selEnd = e.CursorFlat()
		}
		e.finishMovementIfNoShift(msg.Mod)
	case tea.KeyHome:
		e.beginSelectionIfShift(msg.Mod)
		if primary {
			e.curLine = 0
		}
		e.curCol = 0
		e.lastVisCol = -1
		if e.selActive {
			e.selEnd = e.CursorFlat()
		}
		e.finishMovementIfNoShift(msg.Mod)
	case tea.KeyEnd:
		e.beginSelectionIfShift(msg.Mod)
		if primary {
			e.curLine = max(len(e.buf)-1, 0)
		}
		e.curCol = len(e.buf[e.curLine])
		e.lastVisCol = -1
		if e.selActive {
			e.selEnd = e.CursorFlat()
		}
		e.finishMovementIfNoShift(msg.Mod)
	default:
		if primary && len(msg.Text) == 0 {
			switch msg.Code {
			case 'a':
				// Ctrl+A: select all (unless Shift also held: in that
				// case the legacy binding to go to line start still
				// applies, so honour shift+ctrl+a as select-all too).
				total := e.Len()
				e.selActive = true
				e.selAnchor = 0
				e.selEnd = total
				e.setCursorFlat(total)
			case 'e':
				e.curCol = len(e.buf[e.curLine])
				e.lastVisCol = -1
			case 'u':
				start := e.cursorLineStart()
				cf := e.lineColToFlat(e.curLine, e.curCol)
				if start < cf {
					e.deleteRange(start, cf)
					e.setCursorFlat(start)
				}
				e.selActive = false
				e.selAnchor = 0
				e.selEnd = 0
			case 'k':
				end := e.cursorLineEnd()
				cf := e.lineColToFlat(e.curLine, e.curCol)
				if end > cf {
					e.deleteRange(cf, end)
				}
				e.selActive = false
				e.selAnchor = 0
				e.selEnd = 0
			case 'w':
				if e.lineColToFlat(e.curLine, e.curCol) > 0 {
					pos := e.cursorPrevWord()
					cf := e.lineColToFlat(e.curLine, e.curCol)
					e.deleteRange(pos, cf)
					e.setCursorFlat(pos)
				}
				e.selActive = false
				e.selAnchor = 0
				e.selEnd = 0
			}
		} else {
			printable := strings.Map(func(r rune) rune {
				if isEditableRune(r) {
					return r
				}
				return -1
			}, msg.Text)
			if printable != "" {
				e.insertText(printable)
			}
			e.selActive = false
			e.selAnchor = 0
			e.selEnd = 0
		}
	}
	e.lastInputTime = time.Now()
	e.frame++
	if e.Value() != beforeValue {
		e.undo = append(e.undo, before)
		if len(e.undo) > 200 {
			e.undo = e.undo[len(e.undo)-200:]
		}
		e.redo = nil
	}
}

func (e *textAreaEngine) Value() string {
	parts := make([]string, len(e.buf))
	for i, line := range e.buf {
		parts[i] = string(line)
	}
	return strings.Join(parts, "\n")
}

func (e *textAreaEngine) SetValue(s string) {
	e.atomicRanges = nil
	lines := strings.Split(s, "\n")
	e.buf = make([][]rune, len(lines))
	for i, l := range lines {
		e.buf[i] = []rune(l)
	}
	if len(e.buf) == 0 {
		e.buf = [][]rune{{}}
	}
	e.curLine = max(len(e.buf)-1, 0)
	e.curCol = len(e.buf[e.curLine])
	e.selActive = false
	e.selAnchor, e.selEnd = 0, 0
	e.undo = nil
	e.redo = nil
	e.touchContent()
}

func (e *textAreaEngine) InsertString(s string) {
	if strings.ContainsRune(s, '\r') {
		s = strings.ReplaceAll(s, "\r", "")
	}
	before := e.snapshot()
	changed := false
	if e.HasActiveSelection() {
		start, end := e.SelectionRange()
		e.deleteRange(start, end)
		e.setCursorFlat(start)
		e.ClearSelection()
		changed = true
	}
	if s != "" {
		e.insertText(s)
		changed = true
	}
	e.lastInputTime = time.Now()
	e.frame++
	if changed {
		e.undo = append(e.undo, before)
		e.redo = nil
	}
}

// insertText splices text into the buffer at the cursor in one pass. Editing
// rune by rune made a paste quadratic in both line count and line length
// (lineColToFlat rescanned every preceding line, insertRuneAt reallocated the
// whole target line), so a multi-megabyte system prompt froze Update for
// minutes while the composer, which promotes large pastes off the UI, stayed
// responsive.
func (e *textAreaEngine) insertText(text string) {
	if len(e.buf) == 0 {
		e.buf = [][]rune{{}}
	}
	lineIdx := min(max(e.curLine, 0), len(e.buf)-1)
	line := e.buf[lineIdx]
	col := min(max(e.curCol, 0), len(line))
	if len(e.atomicRanges) > 0 {
		pos := e.CursorFlat()
		e.spliceAtoms(pos, pos, utf8.RuneCountInString(text))
	}
	parts := strings.Split(text, "\n")
	if len(parts) == 1 {
		inserted := []rune(parts[0])
		merged := make([]rune, 0, len(line)+len(inserted))
		merged = append(merged, line[:col]...)
		merged = append(merged, inserted...)
		merged = append(merged, line[col:]...)
		e.buf[lineIdx] = merged
		e.curCol = col + len(inserted)
		e.touchContent()
		return
	}
	firstPart := []rune(parts[0])
	lastPart := []rune(parts[len(parts)-1])
	buf := make([][]rune, 0, len(e.buf)+len(parts)-1)
	buf = append(buf, e.buf[:lineIdx]...)
	first := make([]rune, 0, col+len(firstPart))
	first = append(first, line[:col]...)
	first = append(first, firstPart...)
	buf = append(buf, first)
	for _, part := range parts[1 : len(parts)-1] {
		buf = append(buf, []rune(part))
	}
	tail := make([]rune, 0, len(lastPart)+len(line)-col)
	tail = append(tail, lastPart...)
	tail = append(tail, line[col:]...)
	buf = append(buf, tail)
	buf = append(buf, e.buf[lineIdx+1:]...)
	e.buf = buf
	e.curLine = lineIdx + len(parts) - 1
	e.curCol = len(lastPart)
	e.touchContent()
}

func (e *textAreaEngine) Clear() {
	e.atomicRanges = nil
	e.buf = [][]rune{{}}
	e.curLine = 0
	e.curCol = 0
	e.selActive = false
	e.selAnchor = 0
	e.selEnd = 0
	e.undo = nil
	e.redo = nil
	e.touchContent()
}

func (e *textAreaEngine) Len() int {
	n := 0
	for _, line := range e.buf {
		n += len(line)
	}
	if len(e.buf) > 0 {
		n += len(e.buf) - 1
	}
	return n
}

// wordSpan bounds a word scan to prose between chips. A chip, even one
// touching prose without intervening whitespace, is a word of its own.
func (e *textAreaEngine) wordSpan(pos, total int) (start, end int, chip bool) {
	i := e.atomAfter(pos)
	if i < len(e.atomicRanges) {
		a := e.atomicRanges[i]
		if a.Start <= pos {
			return a.Start, a.End, true
		}
		end = a.Start
	} else {
		end = total
	}
	if i > 0 {
		start = e.atomicRanges[i-1].End
	}
	return start, end, false
}

func (e *textAreaEngine) cursorPrevWord() int {
	pos := e.CursorFlat()
	if pos <= 0 {
		return 0
	}
	buf := []rune(e.Value())
	pos--
	for pos > 0 && buf[pos] == ' ' {
		pos--
	}
	start, _, chip := e.wordSpan(pos, len(buf))
	if chip {
		return start
	}
	for pos > start && buf[pos-1] != ' ' {
		pos--
	}
	return pos
}

func (e *textAreaEngine) cursorNextWord() int {
	pos := e.CursorFlat()
	buf := []rune(e.Value())
	for pos < len(buf) && buf[pos] == ' ' {
		pos++
	}
	_, end, chip := e.wordSpan(pos, len(buf))
	if chip {
		return end
	}
	for pos < end && buf[pos] != ' ' {
		pos++
	}
	return pos
}

func (e *textAreaEngine) cursorNextDeleteWord() int {
	pos := e.CursorFlat()
	buf := []rune(e.Value())
	if pos >= len(buf) {
		return len(buf)
	}
	_, end, chip := e.wordSpan(pos, len(buf))
	if chip {
		return end
	}
	space := unicode.IsSpace(buf[pos])
	for pos < end && unicode.IsSpace(buf[pos]) == space {
		pos++
	}
	return pos
}

func (e *textAreaEngine) cursorLineStart() int { return e.lineColToFlat(e.curLine, 0) }
func (e *textAreaEngine) cursorLineEnd() int {
	return e.lineColToFlat(e.curLine, len(e.buf[e.curLine]))
}

func (e *textAreaEngine) deleteRange(start, end int) {
	if start == end || start > end {
		start, end = end, start
	}
	if start < 0 {
		start = 0
	}
	totalLen := e.Len()
	if end > totalLen {
		end = totalLen
	}
	if start >= end {
		return
	}
	start, end = e.atomicBoundary(start, false), e.atomicBoundary(end, true)
	e.spliceAtoms(start, end, 0)
	defer e.touchContent()
	sLine, sCol := e.flatToLineCol(start)
	eLine, eCol := e.flatToLineCol(end)
	if sLine == eLine {
		newLine := make([]rune, len(e.buf[sLine])-(eCol-sCol))
		copy(newLine, e.buf[sLine][:sCol])
		copy(newLine[sCol:], e.buf[sLine][eCol:])
		e.buf[sLine] = newLine
	} else {
		firstPart := e.buf[sLine][:sCol]
		lastPart := e.buf[eLine][eCol:]
		merged := make([]rune, len(firstPart)+len(lastPart))
		copy(merged, firstPart)
		copy(merged[len(firstPart):], lastPart)
		newBuf := make([][]rune, 0, len(e.buf)-(eLine-sLine))
		newBuf = append(newBuf, e.buf[:sLine]...)
		newBuf = append(newBuf, merged)
		newBuf = append(newBuf, e.buf[eLine+1:]...)
		e.buf = newBuf
	}
}

func (e *textAreaEngine) CursorFlat() int { return e.lineColToFlat(e.curLine, e.curCol) }
func (e *textAreaEngine) CurLine() int    { return e.curLine }
func (e *textAreaEngine) CurCol() int     { return e.curCol }
func (e *textAreaEngine) Lines() [][]rune { return e.buf }

func (e *textAreaEngine) CursorVisualLine() int {
	visLine, _ := e.cursorVisualInfo()
	return visLine
}

func (e *textAreaEngine) TotalVisualLines() int { return e.visualLineCount() }

func (e *textAreaEngine) VisualLineCount(textW int) int {
	return e.wrapped(textW).count
}

func (e *textAreaEngine) SelectionRange() (start, end int) {
	if e.selAnchor <= e.selEnd {
		return e.selAnchor, e.selEnd
	}
	return e.selEnd, e.selAnchor
}

func (e *textAreaEngine) HasActiveSelection() bool {
	s, e2 := e.SelectionRange()
	return s != e2
}

func (e *textAreaEngine) SetSelection(anchor, end int) {
	anchor, end = min(e.Len(), max(0, anchor)), min(e.Len(), max(0, end))
	anchor, end = e.atomicBoundary(anchor, anchor > end), e.atomicBoundary(end, end > anchor)
	e.selActive = true
	e.selAnchor = anchor
	e.selEnd = end
}

func (e *textAreaEngine) ClearSelection() {
	e.selActive = false
	e.selAnchor = 0
	e.selEnd = 0
}

func (e *textAreaEngine) SelectedText() string {
	s, e2 := e.SelectionRange()
	if s == e2 {
		return ""
	}
	runes := []rune(e.Value())
	s = max(0, s)
	if e2 > len(runes) {
		e2 = len(runes)
	}
	if s >= e2 {
		return ""
	}
	return string(runes[s:e2])
}

func (e *textAreaEngine) snapshot() textAreaSnapshot {
	return textAreaSnapshot{
		value: e.Value(), atoms: e.atomicRanges, cursor: e.CursorFlat(), anchor: e.selAnchor,
		end: e.selEnd, selActive: e.selActive,
	}
}

func (e *textAreaEngine) restore(snapshot textAreaSnapshot) {
	lines := strings.Split(snapshot.value, "\n")
	e.buf = make([][]rune, len(lines))
	for i, line := range lines {
		e.buf[i] = []rune(line)
	}
	if len(e.buf) == 0 {
		e.buf = [][]rune{{}}
	}
	e.atomicRanges = snapshot.atoms
	e.setCursorFlat(snapshot.cursor)
	e.selAnchor, e.selEnd, e.selActive = snapshot.anchor, snapshot.end, snapshot.selActive
	e.touchContent()
}

func (e *textAreaEngine) Undo() bool {
	if len(e.undo) == 0 {
		return false
	}
	e.redo = append(e.redo, e.snapshot())
	last := len(e.undo) - 1
	e.restore(e.undo[last])
	e.undo = e.undo[:last]
	return true
}

func (e *textAreaEngine) Redo() bool {
	if len(e.redo) == 0 {
		return false
	}
	e.undo = append(e.undo, e.snapshot())
	last := len(e.redo) - 1
	e.restore(e.redo[last])
	e.redo = e.redo[:last]
	return true
}

func (e *textAreaEngine) deleteActiveSelectionWithHistory() bool {
	if !e.HasActiveSelection() {
		return false
	}
	e.undo = append(e.undo, e.snapshot())
	e.redo = nil
	start, end := e.SelectionRange()
	e.deleteRange(start, end)
	e.setCursorFlat(start)
	e.ClearSelection()
	return true
}

func (e *textAreaEngine) wordAt(pos int) (start, end int) {
	line, col := e.flatToLineCol(pos)
	flat := pos - col
	lo, hi, chip := e.wordSpan(pos, flat+len(e.buf[line]))
	if chip {
		return lo, hi
	}
	lo, hi = max(flat, lo), min(flat+len(e.buf[line]), hi)
	a, b := textWordRange(e.buf[line][lo-flat:hi-flat], pos-lo)
	return lo + a, lo + b
}
func (e *textAreaEngine) selectWordAt(pos int) {
	start, end := e.wordAt(pos)
	e.SetSelection(start, end)
	e.setCursorFlat(end)
}

func (e *textAreaEngine) selectLineAt(pos int) {
	line, _ := e.flatToLineCol(pos)
	start := e.lineColToFlat(line, 0)
	end := e.lineColToFlat(line, len(e.buf[line]))
	if line < len(e.buf)-1 {
		end++
	}
	e.SetSelection(start, end)
	e.setCursorFlat(end)
}

func (e *textAreaEngine) moveVisualRows(delta int, extend bool) {
	if delta == 0 {
		return
	}
	if extend && !e.selActive {
		pos := e.CursorFlat()
		e.SetSelection(pos, pos)
	}
	_, col := e.cursorVisualInfo()
	e.lastVisCol = col
	for range intAbs(delta) {
		if delta < 0 {
			e.cursorUpVisual()
		} else {
			e.cursorDownVisual()
		}
	}
	if e.selActive {
		e.selEnd = e.CursorFlat()
	}
	if !extend {
		e.ClearSelection()
	}
}

func (e *textAreaEngine) FlatToLineCol(pos int) (int, int) { return e.flatToLineCol(pos) }
func (e *textAreaEngine) SetCursorFlat(pos int)            { e.setCursorFlat(e.atomicBoundary(pos, false)) }
func (e *textAreaEngine) DeleteRange(start, end int)       { e.deleteRange(start, end) }

func (e *textAreaEngine) SetAtomicRanges(ranges []AtomicRange) bool {
	if slices.Equal(e.atomicRanges, ranges) {
		return false
	}
	ranges = slices.Clone(ranges)
	for i, a := range ranges {
		if a.Start > a.End {
			ranges[i].Start, ranges[i].End = a.End, a.Start
		}
	}
	sort.Slice(ranges, func(i, j int) bool { return ranges[i].Start < ranges[j].Start })
	e.atomicRanges = ranges
	e.atomicRevision++
	e.snapCursorAcrossAtomic(true)
	if e.selActive {
		e.SetSelection(e.selAnchor, e.selEnd)
	}
	return true
}

// spliceAtoms updates object positions for the same logical splice as the
// text. Keep the old slice immutable: undo and redo retain its identities.
func (e *textAreaEngine) spliceAtoms(start, end, inserted int) {
	i := e.atomAfter(start)
	if i == len(e.atomicRanges) {
		return
	}
	next := make([]AtomicRange, i, len(e.atomicRanges))
	copy(next, e.atomicRanges[:i])
	delta := inserted - (end - start)
	for _, a := range e.atomicRanges[i:] {
		if a.Start < end {
			continue
		}
		a.Start += delta
		a.End += delta
		next = append(next, a)
	}
	e.atomicRanges = next
}

func (e *textAreaEngine) SetTextWidth(w int) { e.textWidth = w }
func (e *textAreaEngine) atomAfter(pos int) int {
	return sort.Search(len(e.atomicRanges), func(i int) bool { return e.atomicRanges[i].End > pos })
}

func (e *textAreaEngine) atomicRangeAround(pos int) (AtomicRange, bool) {
	i := e.atomAfter(pos)
	if i < len(e.atomicRanges) && e.atomicRanges[i].Start <= pos {
		return e.atomicRanges[i], true
	}
	return AtomicRange{}, false
}
func (e *textAreaEngine) atomicRangeStartingAt(pos int) (AtomicRange, bool) {
	a, ok := e.atomicRangeAround(pos)
	return a, ok && a.Start == pos
}
func (e *textAreaEngine) atomicBoundary(pos int, forward bool) int {
	if a, ok := e.atomicRangeAround(pos); ok && a.Start < pos {
		if forward {
			return a.End
		}
		return a.Start
	}
	return pos
}
func (e *textAreaEngine) snapCursorAcrossAtomic(forward bool) {
	pos := e.CursorFlat()
	if boundary := e.atomicBoundary(pos, forward); boundary != pos {
		e.setCursorFlat(boundary)
	}
}

func (e *textAreaEngine) flatToLineCol(pos int) (line, col int) {
	if pos <= 0 {
		return 0, 0
	}
	remaining := pos
	for li, lineRunes := range e.buf {
		if remaining <= len(lineRunes) {
			return li, remaining
		}
		remaining -= len(lineRunes) + 1
	}
	if len(e.buf) == 0 {
		return 0, 0
	}
	last := len(e.buf) - 1
	return last, len(e.buf[last])
}

func (e *textAreaEngine) lineColToFlat(line, col int) int {
	if len(e.buf) == 0 {
		return 0
	}
	if line < 0 {
		line = 0
	}
	if line >= len(e.buf) {
		line = len(e.buf) - 1
	}
	pos := 0
	for i := 0; i < line; i++ {
		pos += len(e.buf[i]) + 1
	}
	if col > len(e.buf[line]) {
		col = len(e.buf[line])
	}
	return pos + col
}

func (e *textAreaEngine) setCursorFlat(pos int) {
	e.curLine, e.curCol = e.flatToLineCol(pos)
	e.curCol = rendering.GraphemeBoundary(e.buf[e.curLine], e.curCol)
}

func (e *textAreaEngine) pointerUnitEnd(pos int) int {
	line, col := e.flatToLineCol(pos)
	if col >= len(e.buf[line]) {
		return pos
	} // EOL press never silently selects a newline
	if a, ok := e.atomicRangeAround(pos); ok {
		return a.End
	}
	return e.lineColToFlat(line, rendering.NextGrapheme(e.buf[line], col))
}

func (e *textAreaEngine) pointerPosition(pos int) int {
	if a, ok := e.atomicRangeAround(pos); ok {
		return a.Start
	}
	line, col := e.flatToLineCol(pos)
	return e.lineColToFlat(line, rendering.GraphemeBoundary(e.buf[line], col))
}

func (e *textAreaEngine) visualLineCount() int {
	if e.textWidth < 1 {
		return len(e.buf)
	}
	return e.VisualLineCount(e.textWidth)
}

func (e *textAreaEngine) cursorVisualInfo() (visualLine, visualCol int) {
	if e.textWidth < 1 {
		return e.curLine, e.curCol
	}
	w := e.wrapped(e.textWidth)
	line := w.lines[e.curLine]
	idx := line.rowAtCursor(e.curCol, e.textWidth)
	ln, col, _, _ := e.cursorRow()
	return line.first + idx, ln.Visual(col)
}

func (e *textAreaEngine) cursorUpVisual() {
	visLine, visCol := e.cursorVisualInfo()
	targetVisCol := e.lastVisCol
	if targetVisCol < 0 {
		targetVisCol = visCol
	}
	if visLine <= 0 {
		e.curCol = 0
		e.lastVisCol = -1
		return
	}
	e.setCursorFromVisualLine(visLine-1, targetVisCol)
}

func (e *textAreaEngine) cursorDownVisual() {
	visLine, visCol := e.cursorVisualInfo()
	targetVisCol := e.lastVisCol
	if targetVisCol < 0 {
		targetVisCol = visCol
	}
	total := e.visualLineCount()
	if visLine >= total-1 {
		last := max(len(e.buf)-1, 0)
		e.curCol = len(e.buf[last])
		e.lastVisCol = -1
		return
	}
	e.setCursorFromVisualLine(visLine+1, targetVisCol)
}

func (e *textAreaEngine) setCursorFromVisualLine(targetVisLine, targetVisCol int) {
	if e.textWidth < 1 {
		if targetVisLine >= 0 && targetVisLine < len(e.buf) {
			e.curLine = targetVisLine
			e.SetCursorFlat(e.lineColToFlat(targetVisLine, targetVisCol))
		}
		return
	}
	e.setCursorFlat(e.visualToFlat(e.textWidth, targetVisCol, targetVisLine))
}

// visualToFlat converts a visual (x, y) position to a flat rune offset,
// used for mouse-to-cursor mapping. x is relative to the text column
// (prompt already subtracted), y is the visual row from the top of content.
func (e *textAreaEngine) visualToFlat(textW, x, y int) int {
	if textW < 1 {
		textW = 1
	}
	if y < 0 {
		return 0
	}
	w := e.wrapped(textW)
	li := w.lineAtRow(y)
	if li >= len(w.lines) {
		return e.Len()
	}
	line := w.lines[li]
	row := line.rows[y-line.first]
	if _, ok := w.clipped[line.flat+row.Start]; ok && x < textW {
		return line.flat + row.Start
	}
	col := e.rowLine(li, row.Start, row.End-row.Start).Logical(x)
	if y-line.first == len(line.rows)-1 && col >= row.Cells {
		return line.flat + len(e.buf[li])
	}
	pos := line.flat + row.Start + rendering.ColToRuneIdx(e.buf[li][row.Start:row.End], col)
	return e.atomicBoundary(pos, false)
}

// bidiLines returns the bidirectional layout of every logical line. Each
// line is a paragraph; a line without strong characters keeps the
// direction of the line before it, so an empty line in a Persian message
// starts at the right edge.
func (e *textAreaEngine) bidiLines() []textLineBidi {
	c := &e.bidi
	generation := bidi.Generation()
	if c.valid && c.content == e.contentRevision && c.atoms == e.atomicRevision &&
		c.presentation == generation && c.profile == rendering.WidthProfileGeneration() && len(c.lines) == len(e.buf) {
		return c.lines
	}
	lines := c.lines[:0]
	rtl, flat := false, 0
	for _, runes := range e.buf {
		lb := analyzeTextLine(runes, flat, e.atomicRanges, rtl)
		// A line without a layout resolved left-to-right.
		rtl = lb.rtl()
		lines = append(lines, lb)
		flat += len(runes) + 1
	}
	*c = textAreaBidi{valid: true, content: e.contentRevision, atoms: e.atomicRevision, presentation: generation, profile: rendering.WidthProfileGeneration(), lines: lines}
	return lines
}

// rowLine is the arrangement of one painted row: the runes [start,
// start+n) of logical line li on a row as wide as the text column.
func (e *textAreaEngine) rowLine(li, start, n int) *bidi.Line {
	if e.textWidth < 1 {
		return nil
	}
	lines := e.bidiLines()
	if li < 0 || li >= len(lines) {
		return nil
	}
	return lines[li].line(start, n, e.textWidth)
}

// cursorRow returns the arranged row under the caret, the caret's logical
// column on it, and the row's rune range.
func (e *textAreaEngine) cursorRow() (ln *bidi.Line, col, start, n int) {
	if e.textWidth < 1 || e.curLine < 0 || e.curLine >= len(e.buf) {
		return nil, 0, 0, 0
	}
	w := e.wrapped(e.textWidth)
	line := w.lines[e.curLine]
	seg := line.rows[line.rowAtCursor(e.curCol, e.textWidth)]
	col = rendering.RuneIdxToCol(e.buf[e.curLine][seg.Start:seg.End], e.curCol-seg.Start)
	return e.rowLine(e.curLine, seg.Start, seg.End-seg.Start), col, seg.Start, seg.End - seg.Start
}

// stepOnScreen moves the caret one cell left or right on an arranged row.
// It reports false when the row paints as written or the caret is at its
// edge; the caller then moves in text order.
func (e *textAreaEngine) stepOnScreen(right bool) bool {
	ln, col, start, n := e.cursorRow()
	if ln == nil || !bidi.VisualCaret() {
		return false
	}
	next, ok := ln.Step(col, right)
	if !ok {
		return false
	}
	runes := e.buf[e.curLine][start : start+n]
	e.curCol = start + rendering.ColToRuneIdx(runes, next)
	return true
}
