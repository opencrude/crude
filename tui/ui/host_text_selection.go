package ui

import (
	"strings"

	tea "charm.land/bubbletea/v2"

	"crude/tui/cell"
	"crude/tui/surface"
)

// PointerTextSource marks a reading component whose painted text a pointer
// drag may select. Components that own their own text model (TextArea, the
// editor, chat, terminals) or pointer drags (scrollbars, dividers, tabs, trees)
// do not implement it. Local coordinates are relative to the component.
type PointerTextSource interface {
	PointerTextSelectable(localX, localY int) bool
}

// PointerTextArea is a PointerTextSource with parts that are not its text,
// such as a tool rail or a scrollbar. A selection over several rows stays in
// the area, in cells of the component.
type PointerTextArea interface {
	PointerTextArea() Rect
}

// PointerTextCopier is a PointerTextSource that has the source of what it
// paints. PointerText returns the source from the first cell of a selection to
// its last one, in cells of the component: tabs and long lines as they are in
// the file, not as the screen shows them.
type PointerTextCopier interface {
	PointerText(firstX, firstY, lastX, lastY int) string
}

// PaintedTextPicker is a PointerTextSource whose painted text a long press
// selects too. A list is none: a long press on a row opens the row's menu.
type PaintedTextPicker interface {
	Component
	PointerTextSource
	PicksPaintedText()
}

// SelectionCopySource exposes a reader's own selection to shared menus and
// help. Text controls already expose their selection via TextClipboardTarget.
type SelectionCopySource interface {
	HasActiveSelection() bool
	SelectionForCopy(localX, localY int) string
	ClearCopySelection()
}

// hostTextDrag is the Host's one painted-text selection gesture. A plain left
// press on a PointerTextSource is held back: a release on the same cell replays
// it as an ordinary click. Moving instead selects painted cells for explicit
// copy. The press is never delivered for a drag, so it cannot choose a row.
type hostTextDrag struct {
	active     bool
	selecting  bool
	wasFocused bool
	row        pointerTextRow
	target     ComponentID
	owner      Component
	press      tea.MouseClickMsg
	clip       Rect
	anchorX    int
	anchorY    int
	headX      int
	headY      int
	text       string
}

// pointerTextRow is the identity to which a deferred list click can return.
// The ordinal and publication are needed only for a row without an ID.
type pointerTextRow struct {
	id          string
	ordinal     int
	publication uint64
	selectable  bool
	selected    bool
}

type pointerTextRows interface {
	pointerTextRowAt(y int) pointerTextRow
}

func pointerRow(c Component, y int) pointerTextRow {
	if rows, ok := c.(pointerTextRows); ok {
		return rows.pointerTextRowAt(y)
	}
	return pointerTextRow{}
}

// SetPointerTextSelection enables painted-text drag selection for this Host.
// Only Hosts whose owners route the deferred press result on release (the
// shell root, session decks and native window frames) enable it.
func (h *Host) SetPointerTextSelection(enabled bool) {
	if !enabled {
		if h.textDrag.active {
			h.CancelPointerCapture()
		}
		h.endTextDrag()
		h.textBuffer = nil
	}
	h.pointerText = enabled
}

// SetClipboardCopy overrides how mounted text copies are built (tests inject a
// recorder). Passing nil restores the system-clipboard writer.
func (h *Host) SetClipboardCopy(fn func(string) tea.Cmd) { h.copyText = fn }

// PointerTextSelection reports the current painted text range.
func (h *Host) PointerTextSelection() (string, bool) {
	if !h.textDrag.selecting {
		return "", false
	}
	text := h.textDrag.text
	if h.textDrag.active && h.textBuffer != nil {
		text = h.walkTextSelection(h.textBuffer, false)
	}
	if copier, ok := h.textDrag.owner.(PointerTextCopier); ok && text != "" {
		at := h.screen[h.textDrag.target]
		sx, sy, ex, ey := h.textDrag.ordered()
		text = copier.PointerText(sx-at.X, sy-at.Y, ex-at.X, ey-at.Y)
	}
	return text, text != ""
}

// PointerTextSelectionOf returns the released selection of one component.
func (h *Host) PointerTextSelectionOf(id ComponentID) (string, bool) {
	if h == nil || h.textDrag.active || h.textDrag.target != id {
		return "", false
	}
	h.Layout()
	return h.PointerTextSelection()
}

// PointerTextSelectionAt returns a released selection under the given point.
func (h *Host) PointerTextSelectionAt(x, y int) (string, bool) {
	if h == nil {
		return "", false
	}
	h.Layout()
	d := &h.textDrag
	if !d.selecting || d.active || !d.clip.Contains(x, y) || h.resolvePointerTarget(h.HitTest(x, y)) != d.target {
		return "", false
	}
	ax, ay, bx, by := d.ordered()
	if y < ay || y > by || y == ay && x < ax || y == by && x > bx {
		return "", false
	}
	return h.PointerTextSelection()
}

// SelectionForCopyAt returns the exact pointer owner's text and an action
// that clears that selection if it still belongs to the same owner. The
// menu can temporarily take input focus without unmounting the reader.
func (h *Host) SelectionForCopyAt(x, y int) (string, func() bool) {
	if text, ok := h.PointerTextSelectionAt(x, y); ok {
		d := h.textDrag
		return text, func() bool {
			if h.textDrag != d || h.registry[d.target] != d.owner {
				return false
			}
			h.endTextDrag()
			return true
		}
	}
	if h == nil {
		return "", nil
	}
	id := h.resolvePointerTarget(h.HitTest(x, y))
	if h.FocusScopeModal() && !h.FocusWithinScope(id) {
		return "", nil
	}
	component := h.registry[id]
	if source, ok := component.(SelectionCopySource); ok && source.HasActiveSelection() {
		r := h.screen[id]
		if r.Contains(x, y) {
			if text := source.SelectionForCopy(x-r.X, y-r.Y); text != "" {
				return text, func() bool {
					if h.registry[id] != component || !source.HasActiveSelection() ||
						source.SelectionForCopy(x-r.X, y-r.Y) != text {
						return false
					}
					source.ClearCopySelection()
					h.MarkComponentPaint(id)
					return true
				}
			}
		}
	}
	return "", nil
}

// HasCopySelection reports whether the focused or captured control has an
// eligible selection. It does not read or allocate the selected text.
func (h *Host) HasCopySelection() bool {
	if h == nil || h.inactive {
		return false
	}
	id := h.focused
	if h.captured != RootID {
		id = h.captured
	}
	if h.FocusScopeModal() && !h.FocusWithinScope(id) {
		return false
	}
	if d := &h.textDrag; d.target == id && d.selecting {
		return d.active || d.text != ""
	}
	c := h.registry[id]
	if target := TextClipboardTargetIn(c); target != nil {
		if target.TextSecret() {
			return false
		}
		c = target
	}
	s, ok := c.(interface{ HasActiveSelection() bool })
	return ok && s.HasActiveSelection()
}

// HandlePointerTextSelectionKey handles Copy or Esc before a host owner
// routes the key to its usual shortcuts or back action.
func (h *Host) HandlePointerTextSelectionKey(key tea.KeyPressMsg) EventResult {
	if h == nil || !h.textDrag.selecting || key.Code != tea.KeyEsc && !IsCopyChord(key) {
		return EventResult{}
	}
	h.Layout()
	if h.inactive || !h.textDrag.selecting || h.focused != h.textDrag.target ||
		(h.FocusScopeModal() && !h.FocusWithinScope(h.focused)) {
		return EventResult{}
	}
	if key.Code == tea.KeyEsc {
		if h.textDrag.active {
			h.CancelPointerCapture()
		} else {
			h.endTextDrag()
		}
		return EventResult{Handled: true, Invalidate: InvalidatePaint}
	}
	if text, ok := h.PointerTextSelection(); ok {
		return EventResult{Handled: true, Cmd: (EventContext{clipboardCopy: h.copyText}).CopyText(text)}
	}
	return EventResult{Handled: true}
}

func (h *Host) beginTextDrag(m tea.MouseClickMsg) bool {
	if !h.pointerText || m.Button != tea.MouseLeft || m.Mod != 0 {
		return false
	}
	id := h.resolvePointerTarget(h.HitTest(m.X, m.Y))
	source, ok := h.registry[id].(PointerTextSource)
	if !ok || (h.FocusScopeModal() && !h.FocusWithinScope(id)) {
		return false
	}
	r, clip := h.screen[id], h.textClip(id)
	if !clip.Contains(m.X, m.Y) || !source.PointerTextSelectable(m.X-r.X, m.Y-r.Y) {
		return false
	}
	wasFocused := !h.inactive && h.focused == id
	h.ResetWheelGesture()
	h.CancelPointerCapture()
	h.Focus(id)
	owner := h.registry[id]
	h.textDrag = hostTextDrag{active: true, wasFocused: wasFocused, row: pointerRow(owner, m.Y-r.Y),
		target: id, owner: owner, press: m, clip: clip, anchorX: m.X, anchorY: m.Y, headX: m.X, headY: m.Y}
	h.captured, h.captureBtn = id, tea.MouseLeft
	return true
}

// textClip is where the painted text of a component is on the host.
func (h *Host) textClip(id ComponentID) Rect {
	r := h.screen[id]
	if source, ok := h.registry[id].(PointerTextArea); ok {
		area := source.PointerTextArea()
		return intersectRect(r, Rect{X: r.X + area.X, Y: r.Y + area.Y, W: area.W, H: area.H})
	}
	return r
}

func (h *Host) moveTextDrag(m tea.MouseMotionMsg) EventResult {
	// Like every other drag owner, motion is not filtered by its reported
	// button: some terminals omit it while a button is held.
	x, y := m.X, m.Y
	d := &h.textDrag
	if !d.selecting && x == d.anchorX && y == d.anchorY {
		return EventResult{Handled: true}
	}
	d.selecting = true
	d.headX, d.headY = d.clampHead(x, y)
	h.MarkComponentPaint(d.target)
	return EventResult{Handled: true, Invalidate: InvalidatePaint}
}

func (h *Host) releaseTextDrag(m tea.MouseReleaseMsg) EventResult {
	d := &h.textDrag
	if d.selecting || m.X != d.anchorX || m.Y != d.anchorY {
		d.selecting = true
		d.headX, d.headY = d.clampHead(m.X, m.Y)
		if h.textBuffer != nil {
			d.text = h.walkTextSelection(h.textBuffer, false)
		}
		d.active = false
		h.clearPointerCapture()
		return EventResult{Handled: true, Invalidate: InvalidatePaint}
	}
	// A click can only replay onto the component and row that received the
	// press. Layout, scrolling, filtering and live refresh can change them.
	held := *d
	target := h.resolvePointerTarget(h.HitTest(m.X, m.Y))
	current := h.textDrag.active && target == held.target && h.registry[target] == held.owner &&
		h.textClip(target) == held.clip && pointerRow(held.owner, m.Y-h.screen[target].Y) == held.row
	h.clearPointerCapture()
	if !current {
		return EventResult{Handled: true, Invalidate: InvalidatePaint}
	}
	press := h.dispatchPointerPress(target, held.press, held.wasFocused)
	release := h.dispatchPointerRelease(m)
	return mergePointerResults(press, release)
}

func (h *Host) endTextDrag() {
	if h.textDrag.selecting {
		h.MarkComponentPaint(h.textDrag.target)
	}
	h.textDrag = hostTextDrag{}
}

func mergePointerResults(a, b EventResult) EventResult {
	out := a
	out.Handled = true
	out.Invalidate |= b.Invalidate
	if out.Action == nil {
		out.Action = b.Action
	}
	out.Cmd = tea.Batch(a.Cmd, b.Cmd)
	return out
}

// clampHead keeps the selection inside the pressed component. Above it the
// selection reaches the first cell; below it, the last.
func (d *hostTextDrag) clampHead(x, y int) (int, int) {
	c := d.clip
	switch {
	case y < c.Y:
		return c.X, c.Y
	case y >= c.Y+c.H:
		return c.X + c.W - 1, c.Y + c.H - 1
	}
	return min(max(x, c.X), c.X+c.W-1), y
}

func (d *hostTextDrag) ordered() (sx, sy, ex, ey int) {
	if d.headY < d.anchorY || d.headY == d.anchorY && d.headX < d.anchorX {
		return d.headX, d.headY, d.anchorX, d.anchorY
	}
	return d.anchorX, d.anchorY, d.headX, d.headY
}

// paintTextSelection runs only after the selected region paints. A released
// range must not follow different text into the same cells after a refresh.
func (h *Host) paintTextSelection(buf *surface.CellBuffer) {
	d := &h.textDrag
	if !d.selecting || buf == nil {
		return
	}
	if !d.active && h.walkTextSelection(buf, false) != d.text {
		h.textDrag = hostTextDrag{} // the unmarked region has just been repainted
		return
	}
	h.walkTextSelection(buf, true)
}

// walkTextSelection reads the latest painted range or marks it. Changing the
// release endpoint needs no synchronous repaint, even when motion coalesces.
func (h *Host) walkTextSelection(buf *surface.CellBuffer, mark bool) string {
	d := &h.textDrag
	sx, sy, ex, ey := d.ordered()
	left, right := d.clip.X, d.clip.X+d.clip.W-1
	var text strings.Builder
	for y := sy; y <= ey; y++ {
		row := buf.Row(y)
		if row == nil {
			continue
		}
		x0, x1 := left, right
		if y == sy {
			x0 = sx
		}
		if y == ey {
			x1 = ex
		}
		x0, x1 = max(x0, 0), min(x1, len(row)-1)
		// A wide glyph is selected whole when either of its columns is.
		for x0 > left && x0 > 0 && isContinuationCell(row[x0]) {
			x0--
		}
		if mark {
			for x := x0; x <= x1; x++ {
				c := &row[x]
				c.FG, c.BG = h.tokens.TextSelectionColors(c.FG)
			}
			continue
		}
		if y > sy {
			text.WriteByte('\n')
		}
		// Restore arranged right-to-left text to logical order.
		if x0 <= x1 {
			text.WriteString(strings.TrimRight(surface.ReadLogical(row[x0:x1+1]), " "))
		}
	}
	return strings.TrimRight(text.String(), " \n")
}

// isContinuationCell reports the trailing column of a wide glyph.
func isContinuationCell(c cell.Cell) bool {
	return c.Width == 0 && c.Char == 0 && c.Content == ""
}

// paintedText is the painted text of a component for a finger. It is the
// selection that a mouse drags, so copy, paint and the menus are the same. It
// belongs to the cells on screen: scrolled text ends it.
type paintedText struct {
	PaintedTextPicker
	h *Host
}

// PaintedPick reports a picker whose selection ends when its text scrolls.
func PaintedPick(p TextPicker) bool {
	_, painted := p.(paintedText)
	return painted
}

type cellPlace struct{ x, y int }

func cellBefore(a, b cellPlace) bool { return a.y < b.y || a.y == b.y && a.x < b.x }

func (t paintedText) PickText(x, y int) bool {
	at, clip := t.h.screen[t.ID()], t.h.textClip(t.ID())
	if !clip.Contains(at.X+x, at.Y+y) || !t.PointerTextSelectable(x, y) {
		return false
	}
	start, end := t.h.paintedUnit(clip, at.X+x, at.Y+y, true)
	if start == end {
		return false
	}
	t.h.CancelPointerCapture()
	t.h.textDrag = hostTextDrag{selecting: true, target: t.ID(), owner: t.h.registry[t.ID()], clip: clip}
	t.h.Focus(t.ID()) // Copy and Esc go to the text
	t.selectCells(start, end)
	return true
}

func (t paintedText) MovePicked(x, y int, last, words bool) bool {
	if !t.picked() {
		return false
	}
	at, d := t.h.screen[t.ID()], &t.h.textDrag
	hx, hy := d.clampHead(at.X+x, at.Y+y)
	unitStart, unitEnd := t.h.paintedUnit(d.clip, hx, hy, words)
	sx, sy, ex, ey := d.ordered()
	start, end, crossed := MovePick(cellPlace{sx, sy}, cellPlace{ex + 1, ey}, unitStart, unitEnd, last, cellBefore)
	t.selectCells(start, end)
	return crossed
}

// selectCells selects from start up to end. An end before the first column of
// a row takes that row's first cell, which is what a mouse does there.
func (t paintedText) selectCells(start, end cellPlace) {
	d := &t.h.textDrag
	d.anchorX, d.anchorY, d.headX, d.headY = start.x, start.y, max(end.x-1, d.clip.X), end.y
	d.text = t.h.walkTextSelection(t.h.textBuffer, false)
	t.h.MarkComponentPaint(d.target)
}

func (t paintedText) picked() bool {
	d := &t.h.textDrag
	return d.selecting && !d.active && d.target == t.ID() && t.h.textBuffer != nil
}

func (t paintedText) PickedEnds() (PickedEnds, bool) {
	if !t.picked() {
		return PickedEnds{}, false
	}
	at := t.h.screen[t.ID()]
	sx, sy, ex, ey := t.h.textDrag.ordered()
	return PickedEnds{First: PickedEnd{X: sx - at.X, Y: sy - at.Y, Shown: true}, Last: PickedEnd{X: ex + 1 - at.X, Y: ey - at.Y, Shown: true}}, true
}

func (t paintedText) PickedText() string {
	if !t.picked() {
		return ""
	}
	text, _ := t.h.PointerTextSelection()
	return text
}

func (t paintedText) ClearPicked() {
	if t.picked() {
		t.h.endTextDrag()
	}
}

// paintedUnit is the character at a cell inside clip, or its word. Beside the
// text of the row it is an empty place at the closest end.
func (h *Host) paintedUnit(clip Rect, x, y int, words bool) (start, end cellPlace) {
	if h.textBuffer == nil {
		return start, end
	}
	row := h.textBuffer.Row(y)
	left, right := max(0, clip.X), min(clip.X+clip.W, len(row))
	for right > left && WordClass(cellGlyph(row[right-1])) == 0 && !isContinuationCell(row[right-1]) {
		right--
	}
	for left < right && WordClass(cellGlyph(row[left])) == 0 && !isContinuationCell(row[left]) {
		left++
	}
	if x < left {
		return cellPlace{left, y}, cellPlace{left, y}
	}
	if x >= right {
		return cellPlace{right, y}, cellPlace{right, y}
	}
	class := func(x int) int {
		for x > left && isContinuationCell(row[x]) {
			x--
		}
		return WordClass(cellGlyph(row[x]))
	}
	kind := class(x)
	if words && kind == 0 {
		return cellPlace{x, y}, cellPlace{x, y}
	}
	from, to := x, x+1
	for from > left && (isContinuationCell(row[from]) || words && class(from-1) == kind) {
		from--
	}
	for to < right && (isContinuationCell(row[to]) || words && class(to) == kind) {
		to++
	}
	return cellPlace{from, y}, cellPlace{to, y}
}

// cellGlyph is the character of a cell.
func cellGlyph(c cell.Cell) string {
	if c.Content != "" {
		return c.Content
	}
	if c.Char == 0 {
		return ""
	}
	return string(c.Char)
}
