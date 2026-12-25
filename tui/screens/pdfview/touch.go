package pdfview

import (
	"math"
	"strings"

	tea "charm.land/bubbletea/v2"

	"crude/tui/ui"
)

var (
	_ ui.TextPicker  = (*Screen)(nil)
	_ ui.TouchCanvas = (*Screen)(nil)
)

// showsPages reports that the pages are on screen and nothing covers them.
func (s *Screen) showsPages() bool {
	return s.doc != nil && len(s.layout.pages) > 0 && !s.viewport.Empty() && s.reading.page == nil && !s.outlineCovers()
}

// TouchArea implements ui.TouchSurface: a finger moves pages that are wider
// than the view any way. Others only go up and down, as every list does, so the
// viewer slides them itself (ahead.go).
func (s *Screen) TouchArea() (area ui.Rect, columns, rows bool) {
	if s.doc == nil && s.openErr == nil && !s.askPassword {
		return s.viewport, false, false // two fingers are for the page that loads
	}
	if !s.showsPages() {
		return ui.Rect{}, false, false
	}
	across, _ := s.layout.maxScroll()
	return s.viewport, across > 0, !s.slides()
}

// TouchDraws implements ui.TouchCanvas: the pen is out, or the user marks the
// part of a page to ask about.
func (s *Screen) TouchDraws() bool { return s.ink.on || s.placing == askArea }

// TouchDraw implements ui.TouchCanvas. A stroke follows the finger itself. What
// the pointer does by cells, such as the marker over words, stays by cells.
func (s *Screen) TouchDraw(x, y float64, step ui.DrawStep) {
	ctx := ui.EventContext{LocalX: int(math.Floor(x)), LocalY: int(math.Floor(y))}
	px, py := s.viewPixel(x, y)
	switch step {
	case ui.DrawStart:
		if s.holdingPages() {
			return // the page under the finger is not the one on screen
		}
		if s.placing != askArea && s.editing == nil {
			if _, done := s.inkPress(px, py); done {
				return
			}
		}
		s.handleClick(ctx, tea.MouseClickMsg{Button: tea.MouseLeft})
	case ui.DrawMove:
		if s.ink.drawing() {
			s.inkMove(px, py)
		} else {
			s.handleMotion(ctx)
		}
	case ui.DrawEnd:
		if s.ink.drawing() {
			s.inkEnd()
		} else {
			s.handleRelease(ctx)
		}
	case ui.DrawCancel:
		s.CancelPointerCapture()
		s.moved()
	}
}

// TouchMove implements ui.TouchSurface.
func (s *Screen) TouchMove(columns, rows float64) bool {
	s.fingers.looking = false
	x, y := s.scrollX, s.scrollY
	s.scrollBy(-columns*float64(s.layout.cellW), -rows*float64(s.layout.cellH), false)
	if x == s.scrollX && y == s.scrollY {
		return false
	}
	s.moved()
	return true
}

// TouchPinch implements ui.TouchSurface. Size and place change together, so only
// the end can meet an edge of the document.
func (s *Screen) TouchPinch(factor, x, y, columns, rows float64) bool {
	ax, ay := x-float64(s.viewport.X), y-float64(s.viewport.Y)
	s.fingers = fingers{x: ax + columns, y: ay + rows}
	scale := clampScale(s.scale * factor)
	if factor == 1 || scale == s.scale || !s.showsPages() {
		return s.TouchMove(columns, rows)
	}
	s.mode, s.scale = fitNone, scale
	s.relayoutFrom(ax, ay, ax+columns, ay+rows)
	s.moved()
	return true
}

// PickText implements ui.TextPicker. The page's text can be a little beside
// the finger; a figure has none.
func (s *Screen) PickText(x, y int) bool {
	if s.reading.page != nil {
		r := s.reading.area.Bounds()
		return r.Contains(x, y) && s.reading.area.PickText(x-r.X, y-r.Y)
	}
	if !s.showsPages() || s.ink.on || !s.viewport.Contains(x, y) {
		return false
	}
	from, to, ok := s.pickUnit(x, y, true, 1.5*float64(s.layout.cellW)/s.scale, .75*float64(s.layout.cellH)/s.scale)
	if !ok || strings.TrimSpace(string(s.texts[from.page].text.Text[from.index:to.index])) == "" {
		return false
	}
	s.selectPicked(from, to)
	return true
}

// MovePicked implements ui.TextPicker.
func (s *Screen) MovePicked(x, y int, last, words bool) bool {
	if s.reading.page != nil {
		r := s.reading.area.Bounds()
		return s.reading.area.MovePicked(x-r.X, y-r.Y, last, words)
	}
	v := s.viewport
	if !s.hasSel || !s.showsPages() {
		return false
	}
	x, y = min(max(x, v.X), v.X+v.W-1), min(max(y, v.Y), v.Y+v.H-1)
	unitFrom, unitTo, ok := s.pickUnit(x, y, words, math.Inf(1), math.Inf(1))
	if !ok {
		return false
	}
	from, to := orderPos(s.selFrom, s.selTo)
	from, to, crossed := ui.MovePick(from, to, unitFrom, unitTo, last, func(a, b textPos) bool {
		return a.page < b.page || a.page == b.page && a.index < b.index
	})
	s.selectPicked(from, to)
	return crossed
}

// pickUnit is the character of a page at a cell, or its word, at most reachX
// and reachY points away.
func (s *Screen) pickUnit(x, y int, words bool, reachX, reachY float64) (from, to textPos, ok bool) {
	px, py := s.viewPoint(x, y)
	page, ux, uy, _ := s.layout.toPage(px, py)
	i := s.texts[page].hit(ux, uy, reachX, reachY)
	if i < 0 {
		return from, to, false
	}
	a, b := i, i+1
	if words {
		a, b = wordAround(s.texts[page].text.Text, i)
	}
	return textPos{page, a}, textPos{page, b}, true
}

func (s *Screen) selectPicked(from, to textPos) {
	s.CancelPointerCapture()
	s.selFrom, s.selTo, s.hasSel = from, to, true
	s.marksVersion++
	s.refreshMarks()
	s.updateTools()
	s.moved()
}

// PickedEnds implements ui.TextPicker.
func (s *Screen) PickedEnds() (ui.PickedEnds, bool) {
	if s.reading.page != nil {
		r := s.reading.area.Bounds()
		ends, ok := s.reading.area.PickedEnds()
		return ends.Moved(r.X, r.Y), ok
	}
	if !s.hasSel || !s.showsPages() {
		return ui.PickedEnds{}, false
	}
	from, to := orderPos(s.selFrom, s.selTo)
	return ui.PickedEnds{First: s.pickedEnd(from, 1), Last: s.pickedEnd(textPos{to.page, to.index - 1}, -1)}, true
}

// pickedEnd is where the first drawn character from a place on is, or with
// step -1 the edge after the last one up to it.
func (s *Screen) pickedEnd(at textPos, step int) ui.PickedEnd {
	pt := s.texts[at.page]
	if pt == nil || pt.text == nil {
		return ui.PickedEnd{}
	}
	for i := at.index; i >= 0 && i < len(pt.text.Boxes); i += step {
		b := pt.text.Boxes[i]
		if b.Empty() {
			continue
		}
		edge := b.X0
		if step < 0 {
			edge = b.X1
		}
		x, y := s.layout.toDoc(at.page, edge, b.Y1)
		sx, sy := s.view()
		col := s.viewport.X + int(math.Round((x-float64(sx))/float64(s.layout.cellW)))
		row := s.viewport.Y + int(math.Ceil((y-float64(sy))/float64(s.layout.cellH))) - 1
		shown := col >= s.viewport.X && col <= s.viewport.X+s.viewport.W && row >= s.viewport.Y && row < s.viewport.Y+s.viewport.H
		return ui.PickedEnd{X: col, Y: row, Shown: shown}
	}
	return ui.PickedEnd{}
}

// PickedText implements ui.TextPicker.
func (s *Screen) PickedText() string { return s.selectedText() }

// ClearPicked implements ui.TextPicker.
func (s *Screen) ClearPicked() { s.ClearCopySelection() }
