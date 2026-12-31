package ui

import (
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"

	"crude/tui/bidi"
	"crude/tui/cell"
	"crude/tui/rendering"
	"crude/tui/surface"
)

// TextField is a single-line text input built on TextEdit.
// It is the canonical replacement for ad-hoc filter strings and hand-rolled
// prompt editors.
type TextField struct {
	Base
	edit        *TextEdit
	placeholder string
	prompt      string // optional prompt glyph/string (not part of value)
	promptAtEnd bool
	search      bool
	flat        bool          // setFlat
	surface     SemanticColor // what a flat field stands on
	touchClear  bool          // a phone's search bar: Clear is a touch icon at its end
	readOnly    bool
	disabled    bool
	password    bool
	submitID    string // action ID on Enter; empty = no submit action
	// horizontal viewport for long values
	viewStart int
	// viewReset shows the HEAD of a programmatically replaced value until the
	// user interacts. Without it, SetValue (cursor placed at end-of-value)
	// scrolls a long URL to its tail, hiding the changed part, as when a
	// provider switch looked like "the base URL just has a 1 in it".
	viewReset     bool
	bg            cell.Color
	bgSet         bool
	tokens        *TokenSet
	cursor        CursorBlinkState
	lastClickTime time.Time
	lastClickX    int
	pressX        int
	clickCount    int
	pointer       textSelectionGesture
	// clipboardCopy builds the command that writes text to the system
	// clipboard. Hosts may inject their own write path; tests inject a
	// recorder so copy payloads are asserted without touching the clipboard.
	clipboardCopy func(string) tea.Cmd
	// bidi caches the value's bidirectional layout per value and policy.
	bidi textFieldBidi
}

type textFieldBidi struct {
	value      string
	generation uint64
	line       textLineBidi
}

// NewTextField creates a single-line field.
func NewTextField(id ComponentID, tokens *TokenSet) *TextField {
	return &TextField{
		Base:     NewBase(id),
		edit:     NewTextEdit(),
		submitID: "input.submit",
		tokens:   tokens,
	}
}

// NewSearchInput creates a single-line query with the standard clear action.
// Ordinary text fields, including replacement text, have no clear action.
func NewSearchInput(id ComponentID, tokens *TokenSet) *TextField {
	t := NewTextField(id, tokens)
	t.search = true
	t.promptAtEnd = true
	t.prompt = SearchGlyphEnd(tokens)
	return t
}

// SetTokens updates the theme token set.
func (t *TextField) SetTokens(ts *TokenSet) {
	t.tokens = ts
	if t.flat {
		t.setFlat(t.surface)
	}
}

// SetPlaceholder sets empty-state hint text.
func (t *TextField) SetPlaceholder(s string) { t.placeholder = s }

// SetPrompt sets a prompt glyph/string (not part of value). By default it
// paints at the start of the field; call SetPromptPlacement(PromptEnd) for
// trailing search glyphs.
func (t *TextField) SetPrompt(s string) { t.prompt = s }

// PromptPlacement selects whether the prompt paints before or after the value.
type PromptPlacement int

const (
	PromptStart PromptPlacement = iota
	PromptEnd
)

// SetPromptPlacement puts the prompt at the start (default) or end of the field.
func (t *TextField) SetPromptPlacement(p PromptPlacement) { t.promptAtEnd = p == PromptEnd }

// SetBackgroundColor overrides the field background fill.
func (t *TextField) SetBackgroundColor(c cell.Color) { t.bg, t.bgSet = c, true }

// ClearBackgroundColor removes the background fill override.
func (t *TextField) ClearBackgroundColor() { t.bg, t.bgSet = cell.NoColor, false }

// SetSubmitAction sets the action ID emitted on Enter.
func (t *TextField) SetSubmitAction(id string) { t.submitID = id }

// SetReadOnly toggles read-only mode. Read-only values display from their
// beginning rather than tracking the editing cursor at end-of-value.
func (t *TextField) SetReadOnly(v bool) {
	if t.readOnly != v {
		t.CancelPointerCapture()
	}
	t.readOnly = v
	if v {
		t.viewStart = 0
	}
}

// SetDisabled toggles disabled mode.
func (t *TextField) SetDisabled(v bool) {
	if t.disabled != v {
		t.CancelPointerCapture()
	}
	t.disabled = v
}

// SetPassword masks painted characters.
func (t *TextField) SetPassword(v bool) { t.password = v }

// SetValue replaces the field value and shows its start until the user
// interacts (typing, cursor motion, or click take over the viewport).
func (t *TextField) SetValue(s string) {
	t.CancelPointerCapture()
	t.edit.SetValue(s)
	t.viewStart = 0
	t.viewReset = true
	t.cursor.MarkActivity()
}

// ClearWithHistory lets Undo restore the text, cursor and selection.
func (t *TextField) ClearWithHistory() {
	t.CancelPointerCapture()
	t.edit.ClearWithHistory()
	t.viewStart = 0
	t.viewReset = false
	t.cursor.MarkActivity()
}

// Value returns the field value.
func (t *TextField) Value() string { return t.edit.Value() }

// BindEdit makes ed this field's editing model. Overlays whose text outlives
// their rebuilt frames (find/replace, the command palette filter, tree
// prompts) bind the frame's field to the retained TextEdit, so keys, pastes,
// clipboard chords and pointer selection all edit that one model through
// this field's contract instead of a mirrored copy.
func (t *TextField) BindEdit(ed *TextEdit) {
	if ed == nil || ed == t.edit {
		return
	}
	t.edit = ed
	t.CancelPointerCapture()
	t.viewReset = false
	t.ensureCursorVisible()
}

// SyncEditFrom copies value, cursor, and selection from ed into this field.
func (t *TextField) SyncEditFrom(ed *TextEdit) {
	if ed == nil {
		return
	}
	t.CancelPointerCapture()
	ed.CopyStateTo(t.edit)
	t.ensureCursorVisible()
}

// Edit exposes the underlying model for advanced callers/tests.
func (t *TextField) Edit() *TextEdit      { return t.edit }
func (t *TextField) HasSelection() bool   { return t.edit.HasSelection() }
func (t *TextField) SelectedText() string { return t.edit.SelectedText() }

// HasActiveSelection reports whether the field has a nonempty selected range.
func (t *TextField) HasActiveSelection() bool { return t.HasSelection() }

// IsSelecting reports whether the pointer is dragging a text range.
func (t *TextField) IsSelecting() bool { return t.pointer.active }

func (t *TextField) CancelPointerCapture() {
	t.pointer = textSelectionGesture{}
}
func (t *TextField) PasteText(text string) {
	t.CancelPointerCapture()
	t.edit.InsertRunes(text)
	t.ensureCursorVisible()
}
func (t *TextField) PasteActive() bool { return !t.disabled && !t.readOnly }
func (t *TextField) NeedsFrame() bool  { return !t.disabled }

// ViewStart returns the horizontal viewport offset (visible runes).
func (t *TextField) ViewStart() int { return t.viewStart }

// CursorVisible reports whether the editing cursor lies inside the
// horizontal viewport for the current bounds.
func (t *TextField) CursorVisible() bool {
	cw := t.contentWidth()
	if cw <= 0 {
		return true
	}
	cur := t.edit.Cursor()
	if cur < t.viewStart {
		return false
	}
	runes := t.displayRunes()
	cur = min(cur, len(runes))
	return rendering.VisibleWidth(string(runes[t.viewStart:cur])) < cw
}

// Measure: one row, full available width.
func (t *TextField) Measure(_ LayoutContext, cs Constraints) Size {
	return cs.ClampSize(Size{W: cs.MaxW, H: 1})
}

func (t *TextField) Layout(_ LayoutContext, r Rect) {
	t.SetBounds(r)
	if t.readOnly {
		t.viewStart = 0
		t.viewReset = false
	} else if !t.viewReset {
		t.ensureCursorVisible()
	}
}

func (t *TextField) canClearQuery() bool {
	return t.search && !t.readOnly && !t.disabled && t.edit.Len() != 0
}

func (t *TextField) visiblePrompt() string {
	switch {
	case !t.canClearQuery():
		return t.prompt
	case t.touchClear && t.tokens.NerdFont():
		return " " + clearIcon + LargeIconMark
	}
	cross := "× "
	if t.tokens.NerdFont() {
		cross = t.tokens.Glyphs().Close + " " // the cross of a tab
	}
	if t.atEnd() {
		return " " + cross
	}
	// The text keeps its column when the cross takes the place of the icon.
	return cross + strings.Repeat(" ", max(0, rendering.VisibleWidth(t.prompt)-rendering.VisibleWidth(cross)))
}

// clearIcon empties a query in a phone's search bar. Its disc tells it from
// the plain cross that closes the bar or the sheet around it.
const clearIcon = "\U000f0159"

// atEnd reports whether the prompt stands after the value.
func (t *TextField) atEnd() bool { return t.promptAtEnd || t.touchClear }

func (t *TextField) promptWidth() int {
	w := rendering.VisibleWidth(t.visiblePrompt())
	if w >= t.Bounds().W {
		return 0 // Keep space for the value and caret before showing a prompt.
	}
	return w
}

func (t *TextField) promptX(width int) int {
	if t.atEnd() {
		return t.Bounds().W - width
	}
	return 0
}

func (t *TextField) contentX() int {
	if t.atEnd() {
		return 0
	}
	return t.promptWidth()
}

func (t *TextField) contentWidth() int {
	b := t.Bounds()
	w := b.W - t.promptWidth()
	if w < 0 {
		return 0
	}
	return w
}

func (t *TextField) displayRunes() []rune {
	if t.password {
		n := t.edit.Len()
		out := make([]rune, n)
		for i := range out {
			out[i] = '•'
		}
		return out
	}
	return []rune(t.edit.Value())
}

func (t *TextField) ensureCursorVisible() {
	cw := t.contentWidth()
	if cw <= 0 {
		t.viewStart = 0
		return
	}
	cur := t.edit.Cursor()
	if cur < t.viewStart {
		t.viewStart = cur
	}
	runes := t.displayRunes()
	cur = min(cur, len(runes))
	for t.viewStart < cur && rendering.VisibleWidth(string(runes[t.viewStart:cur])) >= cw {
		t.viewStart = rendering.NextGrapheme(runes, t.viewStart)
	}
	if t.viewStart < 0 {
		t.viewStart = 0
	}
	if t.viewStart > len(runes) {
		t.viewStart = len(runes)
	}
}

// Paint renders prompt, value or placeholder, selection, and inverse cursor.
func (t *TextField) Paint(buf *surface.CellBuffer, originX, originY int, ctx PaintContext) {
	r := t.Bounds()
	if r.Empty() {
		return
	}
	st := ResolveControlState(t.disabled, ctx.Focused, false, false, ctx.Hovered)
	fg, bg, _ := cell.NoColor, cell.NoColor, cell.NoColor
	if t.tokens != nil {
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
		FillRect(buf, originX, originY, r, cell.BlankCell(bg))
	}
	x := originX + r.X
	y := originY + r.Y
	promptW := t.promptWidth()
	contentX := x
	if !t.atEnd() {
		contentX = x + promptW
	}

	if promptW > 0 {
		pf := fg
		if t.tokens != nil {
			pf = t.tokens.Color(ColorMuted) // an icon in a field is a hint, not a mark
		}
		buf.WriteString(x+t.promptX(promptW), y, t.visiblePrompt(), pf, bg, 0)
	}

	cw := t.contentWidth()
	if cw <= 0 {
		return
	}
	x = contentX

	// Placeholder when empty and not focused-with-cursor-only display
	if t.edit.Len() == 0 && t.placeholder != "" {
		ph := t.placeholder
		if rendering.VisibleWidth(ph) > cw {
			// crude truncate by runes
			runes := []rune(ph)
			if len(runes) > cw {
				runes = runes[:cw]
			}
			ph = string(runes)
		}
		phFG := fg
		if t.tokens != nil {
			phFG = t.tokens.Color(ColorMuted)
		}
		buf.WriteString(x, y, rendering.TruncateVisual(ph, cw, ""), phFG, bg, 0)
		if ctx.Caret() && t.TextEditable() && t.cursor.Visible(ctx.Frame) {
			PaintBlockCursor(buf, x, y, cursorFG, bg)
		}
		return
	}

	runes := t.displayRunes()
	if rendering.VisibleWidth(string(runes)) < cw {
		t.viewStart = 0
	}
	if t.viewStart > len(runes) {
		t.viewStart = len(runes)
	}
	selA, selB := t.edit.SelectionRange()
	selBG := bg
	if t.tokens != nil {
		selBG = t.tokens.Color(ColorTextSelection)
	}
	col := 0
	pos := t.viewStart
	for pos < len(runes) && col < cw {
		cluster, width := rendering.FirstGrapheme(string(runes[pos:]))
		if cluster == "" || width < 0 || col+width > cw {
			break
		}
		clusterLen := len([]rune(cluster))
		cellFG, cellBG := fg, bg
		inSel := pos < selB && pos+clusterLen > selA && selA != selB
		if inSel {
			cellBG = selBG
			if t.tokens != nil {
				cellFG, cellBG = t.tokens.TextSelectionColors(cellFG)
			}
		}
		buf.WriteLogical(x+col, y, cluster, cellFG, cellBG, 0)
		col += width
		pos += clusterLen
	}
	if ctx.Caret() && t.TextEditable() && t.cursor.Visible(ctx.Frame) {
		cur := min(t.edit.Cursor(), len(runes))
		cx := rendering.VisibleWidth(string(runes[t.viewStart:cur]))
		if cx >= 0 && cx < cw {
			PaintBlockCursor(buf, x+cx, y, cursorFG, bg)
		}
	}
	// The window was painted in logical order with its selection and
	// caret; arranging it moves them with their characters.
	buf.ApplyLine(x, y, t.windowLine(runes))
}

// valueBidi returns the bidirectional layout of the value. A field is one
// paragraph with an automatic direction; masked values are never arranged.
func (t *TextField) valueBidi(runes []rune) textLineBidi {
	if t.password {
		return textLineBidi{}
	}
	value, generation := string(runes), bidi.Generation()
	if t.bidi.generation != generation || t.bidi.value != value {
		t.bidi = textFieldBidi{value: value, generation: generation, line: analyzeTextLine(runes, 0, nil, false)}
	}
	return t.bidi.line
}

// windowLine arranges the visible window of the value: the graphemes from
// viewStart that fit the content width.
func (t *TextField) windowLine(runes []rune) *bidi.Line {
	lb := t.valueBidi(runes)
	if lb.layout == nil || t.viewStart > len(runes) {
		return nil
	}
	cw := t.contentWidth()
	end := t.viewStart
	for col := 0; end < len(runes); {
		cluster, width := rendering.FirstGrapheme(string(runes[end:]))
		if cluster == "" || col+width > cw {
			break
		}
		col += width
		end += len([]rune(cluster))
	}
	return lb.line(t.viewStart, end-t.viewStart, cw)
}

// stepOnScreen moves the caret one cell left or right on an arranged
// window. It reports false when the value paints as written or the caret
// is at the window's edge; the caller then moves in text order.
func (t *TextField) stepOnScreen(ln *bidi.Line, right, extend bool) bool {
	if ln == nil || !bidi.VisualCaret() {
		return false
	}
	runes := t.displayRunes()
	cur := min(t.edit.Cursor(), len(runes))
	if cur < t.viewStart {
		return false
	}
	next, ok := ln.Step(rendering.VisibleWidth(string(runes[t.viewStart:cur])), right)
	if !ok {
		return false
	}
	t.edit.SetCursor(t.viewStart+rendering.ColToRuneIdx(runes[t.viewStart:], next), extend)
	return true
}

// Handle implements keyboard and paste editing.
func (t *TextField) Handle(ctx EventContext, evt Event) EventResult {
	if t.disabled {
		return EventResult{}
	}
	// Any user interaction hands the viewport back to the cursor.
	t.viewReset = false
	switch evt.Kind {
	case EventKey:
		t.CancelPointerCapture()
		t.lastClickTime = time.Time{}
		result := t.handleKey(ctx, evt.Key)
		if result.Handled {
			t.cursor.MarkActivity()
		}
		return result
	case EventCustom:
		if paste, ok := evt.Custom.(tea.PasteMsg); ok {
			t.CancelPointerCapture()
			t.lastClickTime = time.Time{}
			if t.readOnly {
				return EventResult{Handled: true}
			}
			t.edit.InsertRunes(paste.Content)
			t.cursor.MarkActivity()
			t.ensureCursorVisible()
			return EventResult{Handled: true, Invalidate: InvalidatePaint}
		}
	case EventMouseClick:
		if evt.MouseClick.Button != tea.MouseLeft {
			return EventResult{}
		}
		if t.canClearQuery() {
			width := t.promptWidth()
			x := t.promptX(width)
			if ctx.LocalX >= x && ctx.LocalX < x+width && ctx.LocalY == 0 {
				t.lastClickTime = time.Time{}
				t.ClearWithHistory()
				return EventResult{Handled: true, Invalidate: InvalidateLayout | InvalidatePaint}
			}
		}
		lx := ctx.LocalX - t.contentX()
		if t.atEnd() && t.promptWidth() > 0 && ctx.LocalX >= t.Bounds().W-t.promptWidth() {
			lx = t.contentWidth()
		}
		if lx < 0 {
			lx = 0
		}
		idx := t.indexAtContentX(lx)
		now := time.Now()
		if now.Sub(t.lastClickTime) <= 500*time.Millisecond && intAbs(ctx.LocalX-t.lastClickX) <= 1 {
			t.clickCount++
		} else {
			t.clickCount = 1
		}
		t.lastClickTime, t.lastClickX = now, ctx.LocalX
		t.pressX = ctx.LocalX
		unit := textSelectionCharacter
		switch {
		case evt.MouseClick.Mod.Contains(tea.ModShift):
			t.edit.SetCursor(idx, true)
			unit = textSelectionCaret
		case t.clickCount >= 3:
			t.edit.SelectAll()
			t.clickCount = 0
			unit = textSelectionLine
		case t.clickCount == 2:
			t.edit.SelectWordAt(idx)
			unit = textSelectionWord
		default:
			t.edit.SetCursor(idx, false)
			t.edit.SetCursor(idx, true)
		}
		start, end := idx, rendering.NextGrapheme(t.edit.runes, idx)
		if unit == textSelectionCaret {
			start, end = t.edit.selAnchor, t.edit.selAnchor
		} else if unit != textSelectionCharacter {
			start, end = t.edit.SelectionRange()
		}
		t.pointer = textSelectionGesture{active: true, unit: unit, start: start, end: end}
		t.cursor.MarkActivity()
		t.ensureCursorVisible()
		return EventResult{Handled: true, Action: &Action{ID: "ui.capture"}, Invalidate: InvalidatePaint | InvalidateFocus}
	case EventMouseMotion:
		if !t.IsSelecting() {
			return EventResult{}
		}
		t.pointer.moved = true
		lx := ctx.LocalX - t.contentX()
		if lx < 0 && t.viewStart > 0 {
			t.viewStart = rendering.PreviousGrapheme(t.displayRunes(), t.viewStart)
			lx = 0
		} else if lx >= t.contentWidth() && t.viewStart < t.edit.Len() {
			t.viewStart = rendering.NextGrapheme(t.displayRunes(), t.viewStart)
			lx = max(0, t.contentWidth()-1)
		}
		t.projectPointer(t.indexAtContentX(lx))
		t.ensureCursorVisible()
		return EventResult{Handled: true, Invalidate: InvalidatePaint}
	case EventMouseRelease:
		if evt.MouseRelease.Button != tea.MouseLeft {
			return EventResult{}
		}
		if !t.IsSelecting() {
			return EventResult{}
		}
		if t.pointer.moved || ctx.LocalX != t.pressX {
			t.projectPointer(t.indexAtContentX(max(0, ctx.LocalX-t.contentX())))
		}
		t.CancelPointerCapture()
		return EventResult{Handled: true, Invalidate: InvalidatePaint}
	}
	return EventResult{}
}

func (t *TextField) projectPointer(pos int) {
	start, end := pos, pos
	switch t.pointer.unit {
	case textSelectionWord:
		start, end = textWordRange(t.edit.runes, pos)
	case textSelectionLine:
		start, end = 0, t.edit.Len()
	}
	t.edit.selAnchor, t.edit.cursor = t.pointer.project(start, end)
	t.edit.selActive = true
}

// TextValue returns the entire value (TextClipboardTarget).
func (t *TextField) TextValue() string { return t.edit.Value() }

// TextEditable reports whether edits are allowed (TextClipboardTarget).
func (t *TextField) TextEditable() bool { return !t.readOnly && !t.disabled }

// TextSecret reports a masked field. It accepts paste but refuses copy and cut.
func (t *TextField) TextSecret() bool { return t.password }

// ReplaceTextValue replaces the entire value, parking the cursor at the end
// (TextClipboardTarget). Read-only and disabled fields ignore the call.
func (t *TextField) ReplaceTextValue(v string) {
	if !t.TextEditable() {
		return
	}
	t.SetValue(v)
}

// TextSelection returns the active selected text (TextClipboardTarget).
func (t *TextField) TextSelection() (string, bool) {
	if !t.edit.HasSelection() {
		return "", false
	}
	return t.edit.SelectedText(), true
}

// ClearTextSelection drops the selection without touching the text
// (TextClipboardTarget).
func (t *TextField) ClearTextSelection() { t.CancelPointerCapture(); t.edit.ClearSelection() }

// DeleteTextSelection deletes the active selection and reports whether
// anything was deleted (TextClipboardTarget).
func (t *TextField) DeleteTextSelection() bool {
	t.CancelPointerCapture()
	if !t.TextEditable() || !t.edit.DeleteSelection() {
		return false
	}
	t.ensureCursorVisible()
	return true
}

// SetClipboardCopy overrides how copy commands are built (tests inject a
// recorder; hosts may route copies through their own write path). Passing nil
// restores the host clipboard writer.
func (t *TextField) SetClipboardCopy(fn func(string) tea.Cmd) {
	t.clipboardCopy = fn
}

// clipboardCopyFn returns the active clipboard writer.
func (t *TextField) clipboardCopyFn(ctx EventContext) func(string) tea.Cmd {
	if t.clipboardCopy == nil {
		return ctx.CopyText
	}
	return t.clipboardCopy
}

func (t *TextField) indexAtContentX(x int) int {
	x = max(0, x)
	runes := t.displayRunes()
	if t.viewStart >= len(runes) {
		return t.edit.Len()
	}
	x = t.windowLine(runes).Logical(x)
	return min(t.edit.Len(), t.viewStart+rendering.ColToRuneIdx(runes[t.viewStart:], x))
}

func (t *TextField) handleKey(ctx EventContext, m tea.KeyPressMsg) EventResult {
	extend := m.Mod.Contains(tea.ModShift)
	primary := m.Mod.Contains(tea.ModCtrl) || m.Mod.Contains(tea.ModSuper)
	word := primary || m.Mod.Contains(tea.ModAlt)

	if res, handled := textClipboardChord(t, t.clipboardCopyFn(ctx), m); handled {
		t.cursor.MarkActivity()
		return res
	}
	// A clipboard chord that fell through (Ctrl+C with nothing selected) stays
	// unhandled so the host owns the next rung of its ladder.
	if ClipboardChordFor(m) != ClipboardChordNone {
		return EventResult{}
	}
	if IsPasteChord(m) {
		if t.readOnly {
			return EventResult{Handled: true}
		}
		return EventResult{Handled: true, Action: &Action{ID: ActionTextPaste, Payload: ClipboardPasteTarget(t)}}
	}
	if primary {
		switch m.Code {
		case 'z':
			if t.readOnly {
				return EventResult{Handled: true}
			}
			if extend {
				t.edit.Redo()
			} else {
				t.edit.Undo()
			}
			t.ensureCursorVisible()
			return EventResult{Handled: true, Invalidate: InvalidatePaint}
		case 'y':
			if !t.readOnly {
				t.edit.Redo()
				t.ensureCursorVisible()
			}
			return EventResult{Handled: true, Invalidate: InvalidatePaint}
		}
	}

	switch m.Code {
	case tea.KeyEnter:
		if t.submitID == "" {
			return EventResult{Handled: true}
		}
		return EventResult{
			Handled:    true,
			Action:     &Action{ID: t.submitID, Payload: t.edit.Value()},
			Invalidate: InvalidatePaint,
		}
	case tea.KeyEsc:
		// An active selection was already dropped by the shared chord
		// handler; Esc is otherwise the host's key (popups close, forms
		// cancel, the chat composer clears its draft).
		return EventResult{}
	case tea.KeyLeft, tea.KeyRight:
		// On an arranged value a plain arrow moves on screen; words, the
		// window edge and a selection collapse follow text order, with the
		// arrows pointing the other way in right-to-left text.
		ln := t.windowLine(t.displayRunes())
		forward := bidi.ArrowForward(m.Code == tea.KeyRight, ln)
		switch {
		case !word && (extend || !t.edit.HasSelection()) && t.stepOnScreen(ln, m.Code == tea.KeyRight, extend):
		case word && forward:
			t.edit.MoveWordRight(extend)
		case word:
			t.edit.MoveWordLeft(extend)
		case forward:
			t.edit.MoveRight(extend)
		default:
			t.edit.MoveLeft(extend)
		}
	case tea.KeyHome:
		t.edit.MoveHome(extend)
	case tea.KeyEnd:
		t.edit.MoveEnd(extend)
	case tea.KeyBackspace:
		if t.readOnly {
			return EventResult{Handled: true}
		}
		if word {
			t.edit.DeleteWordBack()
		} else {
			t.edit.Backspace()
		}
	case tea.KeyDelete:
		if t.readOnly {
			return EventResult{Handled: true}
		}
		if word {
			t.edit.DeleteWordForward()
		} else {
			t.edit.Delete()
		}
	default:
		if primary {
			switch m.Code {
			case 'a':
				t.edit.SelectAll()
			case 'u':
				if !t.readOnly {
					t.edit.DeleteToLineStart()
				}
			case 'k':
				if !t.readOnly {
					t.edit.DeleteToLineEnd()
				}
			case 'w':
				if !t.readOnly {
					t.edit.DeleteWordBack()
				}
			default:
				return EventResult{}
			}
		} else if m.Text != "" && !t.readOnly {
			t.edit.InsertRunes(m.Text)
		} else {
			return EventResult{}
		}
	}
	t.ensureCursorVisible()
	return EventResult{Handled: true, Invalidate: InvalidatePaint}
}

// AcceptsText is true while the person can type into the field.
func (t *TextField) AcceptsText() bool { return !t.readOnly && !t.disabled }

func (t *TextField) Semantics() Semantics {
	var value string
	if !t.password {
		value = t.edit.Value()
	}
	return Semantics{
		Role:     RoleTextInput,
		Label:    t.placeholder,
		Value:    value,
		Disabled: t.disabled,
	}
}

var _ Component = (*TextField)(nil)
var _ TextClipboardTarget = (*TextField)(nil)
