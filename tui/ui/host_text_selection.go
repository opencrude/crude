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
	return text, text != ""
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
	r := h.screen[id]
	if r.Empty() || !source.PointerTextSelectable(m.X-r.X, m.Y-r.Y) {
		return false
	}
	wasFocused := !h.inactive && h.focused == id
	h.ResetWheelGesture()
	h.CancelPointerCapture()
	h.Focus(id)
	owner := h.registry[id]
	h.textDrag = hostTextDrag{active: true, wasFocused: wasFocused, row: pointerRow(owner, m.Y-r.Y),
		target: id, owner: owner, press: m, clip: r, anchorX: m.X, anchorY: m.Y, headX: m.X, headY: m.Y}
	h.captured, h.captureBtn = id, tea.MouseLeft
	return true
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
		h.screen[target] == held.clip && pointerRow(held.owner, m.Y-held.clip.Y) == held.row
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
