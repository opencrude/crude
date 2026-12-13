package notebookview

import (
	"slices"
	"strings"

	"crude/text/nbformat"
	"crude/tui/screens/panelchrome"
	"crude/tui/ui"
)

// Layout limits.
const (
	// narrowWidth is the content width below which the gutter shows only
	// "[n]".
	narrowWidth = 48
	// renderBudget is how many cells out of view a layout renders, so the
	// estimated heights become exact over a few layouts.
	renderBudget = 6
	// popupRows is the most rows of the completion list.
	popupRows = 8
)

// cellBox is the place of one cell in the scrolled list. top counts rows
// from the top of the list.
type cellBox struct {
	top, height int
	rendered    bool
}

// visibleCell is a cell in view. y is the body row of its first row; it is
// negative when the cell starts above the body.
type visibleCell struct {
	index  int
	render *cellRender
	y      int
}

// clickPoint is a click in the editor rectangle, in body coordinates.
type clickPoint struct{ x, y int }

// Children returns the toolbar, the scrollbar and the controls in view.
func (s *Screen) Children() []ui.Component { return s.children }

// Measure fills the space it is given.
func (s *Screen) Measure(_ ui.LayoutContext, cs ui.Constraints) ui.Size {
	return cs.ClampSize(ui.Size{W: cs.MaxW, H: cs.MaxH})
}

// Layout places the toolbar, the message line and the cells in view. It
// renders only the cells in view; other cells keep an estimated height until
// they are rendered.
func (s *Screen) Layout(ctx ui.LayoutContext, r ui.Rect) {
	r.W, r.H = max(0, r.W), max(0, r.H)
	s.SetBounds(r)
	s.dirty = false
	s.layoutSeq++
	pad, inner := ui.ContentInset(r.W, s.tokens.PadLR())
	s.toolbarRow = ui.Rect{X: pad, W: inner, H: min(1, r.H)}
	buttons := s.layoutButtons(ctx, pad, inner)
	top := min(1, r.H)
	s.messageRow = ui.Rect{}
	if s.messageText() != "" && r.H > 3 {
		s.messageRow = ui.Rect{X: pad, Y: top, W: inner, H: 1}
		top++
	}
	s.body = ui.Rect{Y: top, W: r.W, H: max(0, r.H-top)}
	s.layoutGutter(pad, inner)

	s.children = s.children[:0]
	s.children = append(s.children, buttons...)
	s.placed = s.placed[:0]
	clear(s.native)
	s.visible = s.visible[:0]
	if s.nb == nil || s.body.Empty() {
		s.boxes = s.boxes[:0]
		s.layoutPopups()
		return
	}
	s.syncLanguage()
	s.dirty = false
	s.pruneMeta()
	s.layoutCells()
	s.layoutControls()
	s.pruneSources()
	s.layoutPopups()
	s.pruneScenes(func(o *nbformat.Output) bool { return s.outVerKnown(o) })
}

// buttonPriority is the order in which toolbar buttons get room.
// Commands comes early: its list holds every command, so a narrow pane
// still reaches them.
var buttonPriority = []int{runButton, commandsButton, kernelButton, interruptButton, restartButton, runAllButton,
	clearButton}

// minStatusRoom is the room the kernel status keeps beside the toolbar.
const minStatusRoom = 20

// layoutButtons places the toolbar buttons that fit beside the status, in
// priority order, and hides the rest.
func (s *Screen) layoutButtons(ctx ui.LayoutContext, pad, inner int) []ui.Component {
	// Keep Commands reachable by touch even in a short, narrow split.
	primary := s.buttons[runButton].Measure(ctx, ui.Loose(inner, 1)).W + 1 + s.buttons[commandsButton].Measure(ctx, ui.Loose(inner, 1)).W
	room := max(inner-minStatusRoom-1, min(primary, inner))
	shown := make([]bool, len(s.buttons))
	used := 0
	for _, i := range buttonPriority {
		w := s.buttons[i].Measure(ctx, ui.Loose(inner, 1)).W
		if used > 0 {
			w++
		}
		if used+w > room {
			break
		}
		used += w
		shown[i] = true
	}
	var buttons []ui.Component
	for i, b := range s.buttons {
		if shown[i] {
			buttons = append(buttons, b)
		} else {
			b.Layout(ctx, ui.Rect{})
		}
	}
	if len(buttons) > 0 {
		panelchrome.LayoutViewerActions(ctx, ui.Rect{X: pad + inner - used, W: used, H: s.toolbarRow.H}, buttons)
	}
	return buttons
}

// outVerKnown reports that o is still an output of the notebook.
func (s *Screen) outVerKnown(o *nbformat.Output) bool {
	for _, c := range s.nb.Cells {
		if slices.Contains(c.Outputs, o) {
			return true
		}
	}
	return false
}

// layoutGutter sizes the gutter for the largest execution count.
func (s *Screen) layoutGutter(pad, inner int) {
	most := 9
	if s.nb != nil {
		for _, c := range s.nb.Cells {
			if c.ExecutionCount != nil && *c.ExecutionCount > most {
				most = *c.ExecutionCount
			}
		}
	}
	digits := len(itoa(most))
	s.narrow = inner < narrowWidth
	label := len("Out []:") + digits
	if s.narrow {
		label = len("[]") + digits
	}
	s.gutter = 2 + label + 1
	s.contentX = pad + s.gutter
	s.contentW = max(1, pad+inner-s.contentX-1)
}

// messageText is the line under the toolbar.
func (s *Screen) messageText() string {
	if s.confirm && s.confirmRunAll {
		return "Restart the kernel and run all cells? All variables go away. Press Enter to continue or Esc to cancel."
	}
	if s.confirm {
		return "Restart the kernel? All variables go away. Press Enter to restart or Esc to cancel."
	}
	return s.message
}

// editorRows is the height of the editor: its text, at most the body less
// two rows.
func (s *Screen) editorRows() int {
	limit := max(1, s.body.H-2)
	return max(1, min(limit, s.editor.doc.InlineRows(s.srcWidth(), limit)))
}

// estimate returns a cell's height before it is rendered.
func (s *Screen) estimate(c *nbformat.Cell, m *cellMeta, key renderKey) int {
	if m.estOK && m.estKey == key {
		return m.est
	}
	h := 0
	switch {
	case key.editing:
		h = key.editRows
	case key.inputHidden:
		h = 1
	case c.Type == nbformat.CellMarkdown:
		h = max(1, textRows(c.Source(), s.contentW)+strings.Count(c.Source(), "\n\n"))
	default:
		h = max(1, textRows(c.Source(), s.srcWidth()))
	}
	if c.Type == nbformat.CellCode {
		if key.stale {
			h++
		}
		if key.collapsed && len(c.Outputs) > 0 {
			h++
		} else {
			for _, o := range c.Outputs {
				h += s.estimateOutput(o, key.sceneRows)
			}
		}
		if key.inputSet {
			h += 2
		}
	}
	m.est, m.estKey, m.estOK = h, key, true
	return h
}

func (s *Screen) estimateOutput(o *nbformat.Output, sceneRows int) int {
	switch o.Type {
	case nbformat.OutputStream:
		return min(maxOutputLines+1, textRows(o.Text, s.contentW))
	case nbformat.OutputError:
		return 1 + min(maxOutputLines+1, textRows(strings.Join(o.Traceback, "\n"), s.contentW))
	}
	types := o.MIMETypes()
	for _, mime := range types {
		switch {
		case mime == "application/vnd.plotly.v1+json":
			return sceneRows
		case slices.Contains(attachmentImages, mime):
			return 12
		}
	}
	if text, ok := o.DataText(mimePlain); ok {
		return min(maxOutputLines+1, textRows(text, s.contentW))
	}
	return 1
}

// textRows estimates the rows of wrapped text. It counts at most
// maxOutputLines+1 lines.
func textRows(text string, width int) int {
	text = strings.TrimSuffix(text, "\n")
	width = max(1, width)
	rows, lines := 0, 0
	for lines <= maxOutputLines {
		line, rest, more := strings.Cut(text, "\n")
		rows += max(1, (len(line)+width-1)/width)
		lines++
		if !more {
			break
		}
		text = rest
	}
	return rows
}

// measureBoxes sets each cell's height, exact when it is rendered, and its
// top. It returns the height of the whole list.
func (s *Screen) measureBoxes() int {
	cells := s.nb.Cells
	if cap(s.boxes) < len(cells) {
		s.boxes = make([]cellBox, len(cells))
	}
	s.boxes = s.boxes[:len(cells)]
	top := 0
	for i, c := range cells {
		m := s.metaFor(c)
		key := s.keyFor(c, m)
		b := cellBox{top: top}
		if m.render.valid(key, s.mediaGen) {
			b.height, b.rendered = len(m.render.rows), true
		} else {
			b.height = s.estimate(c, m, key)
		}
		b.height = max(1, b.height)
		s.boxes[i] = b
		top += b.height + 1
	}
	return max(0, top-1)
}

// cellAt returns the index of the cell at list row y, or of the gap below
// it.
func (s *Screen) cellAt(y int) int {
	lo, hi := 0, len(s.boxes)-1
	for lo < hi {
		mid := (lo + hi + 1) / 2
		if s.boxes[mid].top <= y {
			lo = mid
		} else {
			hi = mid - 1
		}
	}
	return lo
}

// offset returns the scroll offset that the anchor gives.
func (s *Screen) offset(total int) int {
	if len(s.boxes) == 0 {
		return 0
	}
	s.anchor = max(0, min(s.anchor, len(s.boxes)-1))
	off := s.boxes[s.anchor].top + s.anchorRow
	return max(0, min(off, total-s.body.H))
}

// setOffset moves the anchor to list row off.
func (s *Screen) setOffset(off int) {
	if len(s.boxes) == 0 {
		s.anchor, s.anchorRow = 0, 0
		return
	}
	off = max(0, off)
	s.anchor = s.cellAt(off)
	s.anchorRow = off - s.boxes[s.anchor].top
}

// scrollToOffset scrolls the list to a row, as the scrollbar asks.
func (s *Screen) scrollToOffset(off int) {
	s.setOffset(off)
	s.dirty = true
}

// scrollBy scrolls the list by delta rows.
func (s *Screen) scrollBy(delta int) {
	if len(s.boxes) == 0 {
		return
	}
	total := 0
	if n := len(s.boxes); n > 0 {
		total = s.boxes[n-1].top + s.boxes[n-1].height
	}
	off := s.offset(total) + delta
	s.setOffset(max(0, min(off, total-s.body.H)))
	s.dirty = true
}

// revealSelected scrolls the selected cell into view at the next layout.
func (s *Screen) revealSelected() {
	s.revealSel = true
	s.dirty = true
}

// layoutCells renders the cells in view and sets the scroll position.
func (s *Screen) layoutCells() {
	cells := s.nb.Cells
	if len(cells) == 0 {
		s.boxes = s.boxes[:0]
		s.scroll.SetContent(0)
		s.scroll.SetViewport(s.body.H)
		return
	}
	sel := s.cellIndex(s.selected)
	if s.revealInput && s.input != nil {
		if i := s.cellIndex(s.input.cellKey); i >= 0 {
			rendered := s.renderCell(cells[i])
			s.measureBoxes()
			b := s.boxes[i]
			if bottom := b.top + rendered.inputRow + 1; bottom > s.scroll.Offset()+s.body.H || bottom-2 < s.scroll.Offset() {
				s.setOffset(max(0, bottom-s.body.H))
			}
			s.revealSel, s.reveal = false, false
		}
	}
	s.revealInput = false
	reveal := (s.revealSel || s.reveal) && sel >= 0
	if reveal {
		s.renderCell(cells[sel])
	}
	total := s.measureBoxes()
	off := s.offset(total)
	if reveal {
		off = s.revealOffset(sel, off, total)
		s.setOffset(off)
	}
	for range 4 {
		changed := false
		first := s.cellAt(off)
		for i := first; i < len(cells) && s.boxes[i].top < off+s.body.H; i++ {
			if !s.boxes[i].rendered {
				s.renderCell(cells[i])
				changed = true
			}
		}
		if !changed {
			break
		}
		total = s.measureBoxes()
		off = s.offset(total)
		if reveal {
			off = s.revealOffset(sel, off, total)
			s.setOffset(off)
		}
	}
	// Render a few cells next to the view, so their heights are exact
	// before they scroll in.
	budget := renderBudget
	first, last := s.cellAt(off), s.cellAt(off+s.body.H)
	for d := 1; budget > 0 && (last+d < len(cells) || first-d >= 0); d++ {
		for _, i := range [2]int{last + d, first - d} {
			if i >= 0 && i < len(cells) && !s.boxes[i].rendered && budget > 0 {
				s.renderCell(cells[i])
				budget--
			}
		}
	}
	total = s.measureBoxes()
	off = s.offset(total)
	s.setOffset(off)
	s.revealSel, s.reveal = false, false
	s.scroll.SetContent(total)
	s.scroll.SetViewport(s.body.H)
	s.scroll.ScrollTo(off)
	first = s.cellAt(off)
	for i := first; i < len(cells) && s.boxes[i].top < off+s.body.H; i++ {
		r := s.renderCell(cells[i])
		s.visible = append(s.visible, visibleCell{index: i, render: r, y: s.boxes[i].top - off})
	}
}

// revealOffset returns an offset that shows the selected cell, or in edit
// mode the editor.
func (s *Screen) revealOffset(sel, off, total int) int {
	b := s.boxes[sel]
	bottom := b.top + b.height
	if s.mode == editMode && s.reveal {
		bottom = b.top + s.editorRows()
	}
	if bottom > off+s.body.H {
		off = bottom - s.body.H
	}
	if b.top < off {
		off = b.top
	}
	return max(0, min(off, total-s.body.H))
}

// layoutControls places the editor, the embedded 3D figures, the stdin
// field, the scrollbar and the pictures in view.
func (s *Screen) layoutControls() {
	r := s.Bounds()
	total := s.scroll.Content()
	s.scrollShown = total > s.body.H
	if s.scrollShown {
		s.scrollbar.Layout(ui.LayoutContext{}, ui.Rect{X: r.W - 1, Y: s.body.Y, W: 1, H: s.body.H})
		s.children = append(s.children, s.scrollbar)
	}
	for _, slot := range s.scenes {
		slot.mounted = false
	}
	editorPlaced := false
	for _, vc := range s.visible {
		cr := vc.render
		for row, pr := range cr.rows {
			y := vc.y + row
			if p, prow, _ := pr.line.Picture(); p != nil && prow == 0 {
				if y < s.body.H && y+p.Rows > 0 && !s.native[p] && s.graphics.Native(p) {
					s.native[p] = true
					s.placed = append(s.placed, p)
				}
			}
			if pr.scene != nil && pr.sceneRow == 0 {
				h := cr.key.sceneRows
				if start, end := max(y, 0), min(y+h, s.body.H); start < end {
					pr.scene.mounted = true
					pr.scene.lastUse = s.layoutSeq
					pr.scene.LayoutSlice(ui.LayoutContext{}, ui.Rect{X: s.contentX, Y: s.body.Y + start, W: s.contentW, H: end - start}, start-y, h)
					s.children = append(s.children, pr.scene)
				}
			}
		}
		if cr.srcRows > 0 && !cr.key.inputHidden {
			view := s.sourceFor(s.nb.Cells[vc.index])
			first, end := max(0, -vc.y), min(cr.srcRows, s.body.H-vc.y)
			rect := ui.Rect{X: s.contentX + 1, Y: s.body.Y + vc.y + first, W: s.srcWidth(), H: max(0, end-first)}
			view.Layout(ui.LayoutContext{}, rect)
			view.doc.InlineRows(rect.W, rect.H)
			if cr.key.editing {
				editorPlaced = true
				if s.clickAt != nil && !rect.Empty() {
					if pos, ok := view.doc.PositionAt(s.clickAt.x-rect.X, s.clickAt.y-rect.Y); ok {
						view.doc.SetCursorPosition(pos.Line, pos.Col)
					}
					s.clickAt = nil
				}
			} else {
				view.doc.SetInlineSlice(first)
			}
		}
		if cr.inputRow >= 0 {
			y := vc.y + cr.inputRow
			if y >= 0 && y < s.body.H {
				width := s.contentW
				button := s.send.Measure(ui.LayoutContext{}, ui.Loose(width, 1)).W
				if width >= button+5 {
					width -= button + 1
					s.send.SetDisabled(s.input.sending)
					s.send.Layout(ui.LayoutContext{}, ui.Rect{X: s.contentX + width + 1, Y: s.body.Y + y, W: button, H: 1})
					s.children = append(s.children, s.send)
				}
				s.field.SetReadOnly(s.input.sending)
				s.field.Layout(ui.LayoutContext{}, ui.Rect{X: s.contentX, Y: s.body.Y + y, W: width, H: 1})
				s.children = append(s.children, s.field)
			}
		}
	}
	if s.mode == editMode {
		if !editorPlaced {
			s.editor.Layout(ui.LayoutContext{}, ui.Rect{})
		}
		s.children = append(s.children, s.editor)
	}
}

// layoutPopups uses the same framed, scrollable list for all three menus.
// A completion follows the wrapped caret and never covers its row.
func (s *Screen) layoutPopups() {
	r := s.Bounds()
	if r.H < 2 || r.W == 0 {
		return
	}
	var list *ui.List
	var title string
	anchor := s.buttons[commandsButton].Bounds()
	limit := r.H - 1
	switch {
	case s.chooserOpen:
		list, title = s.chooser, "Choose kernel"
		if kernel := s.buttons[kernelButton].Bounds(); !kernel.Empty() {
			anchor = kernel
		}
	case s.commandsOpen:
		list, title = s.commands, "Notebook commands"
	case s.completion != nil && s.mode == editMode:
		ed := s.editor.Bounds()
		if ed.Empty() {
			return
		}
		list, title = s.completions, "Completions"
		col, line := s.editor.doc.CursorScreenPosition(0, 0)
		anchor = ui.Rect{X: ed.X + col, Y: ed.Y + line, W: 1, H: 1}
		limit = min(popupRows+2, max(anchor.Y, r.H-anchor.Y-1))
	default:
		return
	}
	border := 2
	if limit < 3 || r.W < 12 {
		border = 0
	}
	size := list.ContentSize(ui.Loose(r.W-border, limit-border), limit-border)
	w, h := size.W+border, size.H+border
	if h <= border {
		return
	}
	x, y := anchor.X+anchor.W-w, 1
	if list == s.completions {
		x, y = anchor.X-border/2, anchor.Y+1
		if y+h > r.H {
			y = anchor.Y - h
		}
	} else if anchor.Empty() {
		x = r.W - w
	}
	rect := ui.Rect{X: max(0, min(x, r.W-w)), Y: max(0, min(y, r.H-h)), W: w, H: h}
	var popup ui.Component = list
	if border > 0 {
		s.popup.SetTitle(title)
		s.popup.SetContent(list)
		popup = s.popup
	}
	popup.Layout(ui.LayoutContext{}, rect)
	s.children = append(s.children, popup)
}
