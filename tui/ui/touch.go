package ui

import (
	"sort"
	"strings"
	"unicode"
	"unicode/utf8"

	"crude/tui/rendering"
)

// Fingers have no buttons and no pointer, so content says what they do in it.
// A tap is a press of the mouse and a finger up or down is its wheel. The
// contracts here are for the rest: a finger that moves sideways, a page that
// follows fingers any way, and a long press on text.

// SideScroller is a control whose content follows a finger sideways.
type SideScroller interface {
	Component
	// GrabSideways starts a drag to columns away from the press. It is false
	// when nothing can move that way, so the finger moves something else.
	GrabSideways(columns int) bool
	// DragSideways keeps the content under the finger that grabbed it, now
	// columns away from there. It reports whether the content moved.
	DragSideways(columns int) bool
}

// TouchSurface is a page, picture or scene that follows one finger and that
// two fingers zoom, both by parts of cells.
type TouchSurface interface {
	Component
	// TouchArea is the part that follows fingers, relative to the component,
	// and the ways that one finger moves it. A finger the other way, or
	// without an area, does what it does elsewhere.
	TouchArea() (area Rect, columns, rows bool)
	// TouchMove moves the content with one finger, right and down positive.
	// It reports whether it moved.
	TouchMove(columns, rows float64) bool
	// TouchPinch makes the content larger by factor and moves what is at
	// (x, y), in cells of the component, with the two fingers around it.
	TouchPinch(factor, x, y, columns, rows float64) bool
}

// TouchCanvas is a TouchSurface that one finger can draw on, or mark a part
// of. Two fingers still move and zoom it.
type TouchCanvas interface {
	TouchSurface
	// TouchDraws reports that one finger draws now.
	TouchDraws() bool
	// TouchDraw follows that finger. It is at (x, y), in cells of the
	// component and parts of them. A cancelled stroke leaves nothing.
	TouchDraw(x, y float64, step DrawStep)
}

// DrawStep is a step of a stroke that a finger draws.
type DrawStep uint8

// The steps of a stroke.
const (
	DrawStart DrawStep = iota
	DrawMove
	DrawEnd
	DrawCancel
)

func touchDraws(s TouchSurface) bool {
	canvas, ok := s.(TouchCanvas)
	return ok && canvas.TouchDraws()
}

// TextPicker is a component with text that a finger selects.
type TextPicker interface {
	Component
	PickableText
}

// PickableText is text that a finger selects. A long press takes the word
// under it, and then a finger on an end of the selection moves that end. Cells
// are relative to the component. A mouse selects through Handle.
type PickableText interface {
	// PickText selects the word at a cell. It is false, and changes nothing,
	// where there is no text.
	PickText(x, y int) bool
	// PickedEnds is where the selection starts and ends on screen. It is
	// false when nothing is selected.
	PickedEnds() (PickedEnds, bool)
	// MovePicked moves one end of the selection, the last or the first, to
	// the character at a cell, or to its word. A selection never gets empty.
	// An end that passes the other one becomes that end: crossed is true.
	MovePicked(x, y int, last, words bool) (crossed bool)
	// PickedText is the selected text, and ClearPicked ends the selection.
	PickedText() string
	ClearPicked()
}

// PickableTextProvider is a component around text in the same cells, such as a
// composer around its draft. It returns nil without text.
type PickableTextProvider interface {
	PickableText() PickableText
}

// innerText is text that the host does not see: the field of a search bar, or
// a field of a form. It answers in cells of the component that the host knows.
type innerText struct {
	Component
	text PickableText
	// at has the parts between the component and the text, outside first.
	at []Component
}

func (t innerText) place() (x, y int) {
	for _, part := range t.at {
		x, y = x+part.Bounds().X, y+part.Bounds().Y
	}
	return x, y
}

func (t innerText) PickText(x, y int) bool {
	dx, dy := t.place()
	return t.text.PickText(x-dx, y-dy)
}

func (t innerText) MovePicked(x, y int, last, words bool) bool {
	dx, dy := t.place()
	return t.text.MovePicked(x-dx, y-dy, last, words)
}

func (t innerText) PickedEnds() (PickedEnds, bool) {
	ends, ok := t.text.PickedEnds()
	return ends.Moved(t.place()), ok
}

func (t innerText) PickedText() string { return t.text.PickedText() }
func (t innerText) ClearPicked()       { t.text.ClearPicked() }

// textPickerIn returns the text of c at a cell of it, or nil.
func textPickerIn(c Component, x, y int) TextPicker {
	switch c := c.(type) {
	case TextPicker:
		return c
	case PickableTextProvider:
		if text := c.PickableText(); text != nil {
			return innerText{Component: c.(Component), text: text}
		}
	case TextControlAtProvider:
		owner := c.TextControlAt(x, y)
		if editor, ok := TextClipboardTargetIn(owner).(TextPicker); ok {
			return innerText{c.(Component), editor, []Component{owner, editor}}
		}
	case TextEditorProvider:
		if editor, ok := c.TextEditor().(TextPicker); ok {
			return innerText{c.(Component), editor, []Component{editor}}
		}
	}
	return nil
}

// TextOwner is the component of the host that has the text of a picker.
func TextOwner(p TextPicker) Component {
	switch p := p.(type) {
	case innerText:
		return p.Component
	case paintedText:
		return p.PaintedTextPicker
	}
	return p
}

// WordClass sorts a character for the selection of words: 0 is space, 1 a
// word and 2 another sign. Characters of one class in a row are one unit.
func WordClass(text string) int {
	r, size := utf8.DecodeRuneInString(text)
	switch {
	case size == 0 || unicode.IsSpace(r):
		return 0
	case unicode.IsLetter(r) || unicode.IsDigit(r) || r == '_':
		return 1
	}
	return 2
}

// PickedEnds has the cell of the first selected character and the cell after
// the last one, in the row of that character.
type PickedEnds struct{ First, Last PickedEnd }

// PickedEnd is one end of a selection. It is not Shown while it is scrolled
// out of view.
type PickedEnd struct {
	X, Y  int
	Shown bool
}

// MovePick moves an end of the selection from start up to end, so that it takes or
// gives back everything up to a unit of text: the character or word from
// unitStart up to unitEnd. See TextPicker.MovePicked.
func MovePick[T comparable](start, end, unitStart, unitEnd T, last bool, before func(a, b T) bool) (newStart, newEnd T, crossed bool) {
	switch {
	case last && before(start, unitEnd):
		return start, unitEnd, false
	case last && before(unitStart, start):
		return unitStart, start, true
	case !last && before(unitStart, end):
		return unitStart, end, false
	case !last && before(end, unitEnd):
		return end, unitEnd, true
	}
	return start, end, false // an empty place at the other end
}

// upFrom returns the component at (x, y), or the closest one around it, that
// accept takes, and where it is on the host.
func upFrom[T Component](h *Host, x, y int, accept func(T, Rect) bool) (found T, at Rect, ok bool) {
	if h == nil {
		return found, at, false
	}
	id := h.touchSlop(h.HitTest(x, y), x, y)
	for range len(h.parent) + 1 {
		if id == "" || id == RootID {
			break
		}
		if c, is := h.registry[id].(T); is && accept(c, h.screen[id]) {
			return c, h.screen[id], true
		}
		parent, has := h.parent[id]
		if !has || parent == id {
			break
		}
		id = parent
	}
	return found, at, false
}

// SideScrollerAt is the control under a finger that pressed at (x, y) and that
// follows the finger to columns away from there, or nil.
func (h *Host) SideScrollerAt(x, y, columns int) SideScroller {
	scroller, _, _ := upFrom(h, x, y, func(s SideScroller, _ Rect) bool { return s.GrabSideways(columns) })
	return scroller
}

// PickTextAt selects the word at (x, y) and returns the text that has it, or
// nil where there is no text.
func (h *Host) PickTextAt(x, y int) TextPicker {
	return h.textPickerAt(x, y, func(p TextPicker, x, y int) bool { return p.PickText(x, y) })
}

// PickedTextAt is the text at (x, y) that already has a selection, or nil.
func (h *Host) PickedTextAt(x, y int) TextPicker {
	return h.textPickerAt(x, y, func(p TextPicker, _, _ int) bool {
		_, picked := p.PickedEnds()
		return picked
	})
}

func (h *Host) textPickerAt(x, y int, accept func(p TextPicker, x, y int) bool) (picker TextPicker) {
	upFrom(h, x, y, func(c Component, at Rect) bool {
		if p := textPickerIn(c, x-at.X, y-at.Y); p != nil && accept(p, x-at.X, y-at.Y) {
			picker = p
			return true
		}
		if painted, ok := c.(PaintedTextPicker); ok && h.pointerText {
			if p := (paintedText{painted, h}); accept(p, x-at.X, y-at.Y) {
				picker = p
				return true
			}
		}
		return false
	})
	return picker
}

// Shows reports that the text of a picker is still on the host.
func (h *Host) Shows(p TextPicker) bool {
	return h != nil && p != nil && h.registry[p.ID()] == TextOwner(p)
}

// TouchSurfaceAt is the content at (x, y) that follows fingers, or nil, with
// its place on the host.
func (h *Host) TouchSurfaceAt(x, y int) (TouchSurface, Rect) {
	surface, at, _ := upFrom(h, x, y, func(s TouchSurface, at Rect) bool {
		area, _, _ := s.TouchArea()
		return area.Contains(x-at.X, y-at.Y)
	})
	return surface, at
}

// TouchCanvasAt is the content at (x, y) that one finger draws on now, or nil.
func (h *Host) TouchCanvasAt(x, y int) TouchCanvas {
	surface, _ := h.TouchSurfaceAt(x, y)
	if !touchDraws(surface) {
		return nil
	}
	return surface.(TouchCanvas)
}

// TouchSurfaces calls yield for each mounted surface that fingers move, zoom
// or draw on now, with its area on the host.
func (h *Host) TouchSurfaces(yield func(area Rect, s TouchSurface, columns, rows, draws bool)) {
	if h == nil {
		return
	}
	for _, s := range h.touchSurfaces {
		area, columns, rows := s.TouchArea()
		at := h.screen[s.ID()]
		if area = intersectRect(Rect{X: at.X + area.X, Y: at.Y + area.Y, W: area.W, H: area.H}, at); !area.Empty() {
			yield(area, s, columns, rows, touchDraws(s))
		}
	}
}

// scrollTrack is a mounted scrollbar. Its rows are the rows that scroll, and
// it shows the position bleed columns beside it.
type scrollTrack interface {
	Component
	scrollTrack() (scroll *ScrollModel, bleed int)
}

func (s *ScrollbarControl) scrollTrack() (*ScrollModel, int) {
	if s.direction != Vertical {
		return nil, 0
	}
	if !s.phone {
		return s.scroll, 0
	}
	return s.scroll, s.bleed
}

// ScrollArea is a part of the screen whose content a finger scrolls. Offset, its
// largest value Max and Content are screen rows, and Step is how many of them
// move together. Bar is the column of its scroll position.
type ScrollArea struct {
	Area                       Rect
	Offset, Max, Content, Step int
	Bar                        int
}

// ScrollAreas calls yield for each ScrollArea of the host. The columns end with
// that of the scrollbar: a touch viewer draws the bar itself, and a phone's
// rows use the column.
func (h *Host) ScrollAreas(yield func(ScrollArea)) {
	if h == nil {
		return
	}
	for _, track := range h.scrollTracks {
		scroll, bleed := track.scrollTrack()
		bar := h.screen[track.ID()]
		if scroll == nil || scroll.MaxOffset() == 0 {
			continue
		}
		owner := Rect{}
		if parent, ok := h.parent[track.ID()]; ok {
			owner = h.screen[parent]
		} else {
			owner = h.screen[h.root.ID()]
		}
		if area := intersectRect(Rect{X: owner.X, Y: bar.Y, W: bar.X + bar.W - owner.X, H: bar.H}, owner); !area.Empty() {
			step := scroll.Step()
			yield(ScrollArea{Area: area, Offset: scroll.Offset() * step, Max: scroll.MaxOffset() * step, Content: (scroll.MaxOffset() + scroll.Viewport()) * step, Step: step,
				Bar: bar.X + bar.W - 1 + bleed})
		}
	}
}

// Moved is the same ends in a component that shows the text at (dx, dy).
func (p PickedEnds) Moved(dx, dy int) PickedEnds {
	p.First.X, p.First.Y = p.First.X+dx, p.First.Y+dy
	p.Last.X, p.Last.Y = p.Last.X+dx, p.Last.Y+dy
	return p
}

func intBefore(a, b int) bool { return a < b }

var (
	_ TextPicker = (*TextArea)(nil)
	_ TextPicker = (*TextField)(nil)
)

// PickText implements TextPicker.
func (t *TextArea) PickText(x, y int) bool {
	start, end := t.pickUnit(x, y, true)
	if strings.TrimSpace(t.edit.textBetween(start, end)) == "" {
		return false
	}
	t.selectPicked(start, end)
	return true
}

// MovePicked implements TextPicker.
func (t *TextArea) MovePicked(x, y int, last, words bool) bool {
	start, end := t.edit.SelectionRange()
	unitStart, unitEnd := t.pickUnit(x, y, words)
	start, end, crossed := MovePick(start, end, unitStart, unitEnd, last, intBefore)
	t.selectPicked(start, end)
	return crossed
}

// pickUnit is the character at a cell, or its word. It is empty past the end
// of a line.
func (t *TextArea) pickUnit(x, y int, words bool) (start, end int) {
	pos := t.edit.pointerPosition(t.MouseToFlatPos(x, max(0, min(y, t.viewH-1))))
	if end = t.edit.pointerUnitEnd(pos); words && end > pos {
		return t.edit.wordAt(pos)
	}
	return pos, end
}

// PickedText implements TextPicker.
func (t *TextArea) PickedText() string { return t.SelectedText() }

// ClearPicked implements TextPicker.
func (t *TextArea) ClearPicked() { t.ClearSelection() }

func (t *TextArea) selectPicked(start, end int) {
	t.SetSelection(start, end)
	t.edit.setCursorFlat(end)
}

// PickedEnds implements TextPicker.
func (t *TextArea) PickedEnds() (PickedEnds, bool) {
	start, end := t.edit.SelectionRange()
	if start == end || t.textWidth < 1 {
		return PickedEnds{}, false
	}
	at := func(pos int, after bool) PickedEnd {
		row, col, width := t.edit.cellOf(pos)
		if after {
			col += width
		}
		row -= t.ScrollOffset()
		return PickedEnd{X: t.promptPrefixWidth() + col, Y: row, Shown: row >= 0 && row < t.viewH}
	}
	return PickedEnds{First: at(start, false), Last: at(t.edit.before(end), true)}, true
}

func (e *textAreaEngine) textBetween(start, end int) string {
	line, col := e.flatToLineCol(start)
	return string(e.buf[line][col:min(len(e.buf[line]), col+end-start)])
}

// before is the start of the character, or chip, that ends at pos.
func (e *textAreaEngine) before(pos int) int {
	line, col := e.flatToLineCol(pos)
	if col == 0 {
		return max(0, pos-1) // the end of the line above
	}
	return e.pointerPosition(e.lineColToFlat(line, rendering.PreviousGrapheme(e.buf[line], col)))
}

// cellOf is the painted row and column of the character at pos, and its width.
func (e *textAreaEngine) cellOf(pos int) (row, col, width int) {
	li, c := e.flatToLineCol(pos)
	line := e.wrapped(e.textWidth).lines[li]
	i := max(0, sort.Search(len(line.rows), func(i int) bool { return line.rows[i].Start > c })-1)
	r, runes := line.rows[i], e.buf[li]
	c = min(c, r.End)
	col = rendering.RuneIdxToCol(runes[r.Start:r.End], c-r.Start)
	if next := e.pointerUnitEnd(pos); next > pos {
		width = max(1, rendering.VisibleWidth(string(runes[c:min(r.End, c+next-pos)])))
	}
	return line.first + i, e.rowLine(li, r.Start, r.End-r.Start).Visual(col), width
}

// PickText implements TextPicker. A password shows no words to pick.
func (t *TextField) PickText(x, _ int) bool {
	if t.password || t.disabled || x < t.contentX() {
		return false
	}
	start, end := t.pickUnit(x, true)
	if strings.TrimSpace(string(t.edit.runes[start:end])) == "" {
		return false
	}
	t.selectPicked(start, end)
	return true
}

// MovePicked implements TextPicker. A finger past the edge scrolls the text.
func (t *TextField) MovePicked(x, _ int, last, words bool) bool {
	start, end := t.edit.SelectionRange()
	unitStart, unitEnd := t.pickUnit(x, words)
	start, end, crossed := MovePick(start, end, unitStart, unitEnd, last, intBefore)
	t.selectPicked(start, end)
	return crossed
}

func (t *TextField) pickUnit(x int, words bool) (start, end int) {
	pos := t.indexAtContentX(min(max(0, x-t.contentX()), max(0, t.contentWidth()-1)))
	switch {
	case pos >= t.edit.Len():
		return pos, pos
	case words:
		return textWordRange(t.edit.runes, pos)
	}
	return pos, rendering.NextGrapheme(t.edit.runes, pos)
}

// PickedText implements TextPicker.
func (t *TextField) PickedText() string { return t.SelectedText() }

// ClearPicked implements TextPicker.
func (t *TextField) ClearPicked() { t.ClearTextSelection() }

func (t *TextField) selectPicked(start, end int) {
	t.CancelPointerCapture()
	t.edit.selAnchor, t.edit.cursor, t.edit.selActive = start, end, true
}

// PickedEnds implements TextPicker.
func (t *TextField) PickedEnds() (PickedEnds, bool) {
	start, end := t.edit.SelectionRange()
	if start == end || t.password {
		return PickedEnds{}, false
	}
	runes, width := t.displayRunes(), t.contentWidth()
	at := func(pos int, after bool) PickedEnd {
		next := rendering.NextGrapheme(runes, pos)
		if pos < t.viewStart {
			return PickedEnd{}
		}
		col := t.windowLine(runes).Visual(rendering.VisibleWidth(string(runes[t.viewStart:pos])))
		if after {
			col += rendering.VisibleWidth(string(runes[pos:next]))
		}
		return PickedEnd{X: t.contentX() + col, Y: max(0, t.Bounds().H-1) / 2, Shown: col <= width}
	}
	return PickedEnds{First: at(start, false), Last: at(rendering.PreviousGrapheme(runes, end), true)}, true
}
