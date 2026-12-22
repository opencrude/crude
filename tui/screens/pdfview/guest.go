package pdfview

import (
	"image"
	"math"
	"time"

	tea "charm.land/bubbletea/v2"

	"crude/tui/pdfdoc"
	"crude/tui/ui"
)

// An agent that works in the document is a guest: thin corners frame the
// place where it works, and the pages follow it there while the reader rests.
// The shell names the guest in a note over the page. A guest never moves the
// pages under a reader who scrolls, types, selects or draws.

const guestRest = 5 * time.Second

type guestPlace struct {
	page int // from zero
	box  pdfdoc.Box
	on   bool
}

// SetGuest frames the place where an agent works. The empty area is the
// whole page, which needs no frame. Page zero ends the visit.
func (s *Screen) SetGuest(page int, area Area) {
	next := guestPlace{}
	if page > 0 && page <= len(s.info.Pages) && area != (Area{}) {
		// A comment or a text box is a point: frame what it shows there.
		next = guestPlace{page: page - 1, on: true, box: s.clip(page-1,
			pdfdoc.Box{X0: area[0], Y0: area[1], X1: max(area[2], area[0]+36), Y1: max(area[3], area[1]+18)})}
		next.on = !next.box.Empty()
	}
	if next != s.guest {
		s.guest = next
		s.request()
	}
}

// Follow brings a place into view if the reader rests and does not see it.
func (s *Screen) Follow(page int, area Area) tea.Cmd {
	p := page - 1
	if p < 0 || p >= len(s.layout.pages) || s.busy() || s.Sees(page, area) {
		return nil
	}
	s.reveal(p, area, true)
	s.request()
	s.refreshStatus()
	return s.animationCmd()
}

// busy reports that the reader is doing something in this view.
func (s *Screen) busy() bool {
	return s.now().Sub(s.touched) < guestRest || s.entryRow() || s.outlineOpen || s.ink.on || s.placing != "" ||
		s.selecting || s.panning || s.HasActiveSelection()
}

// Sees reports whether the view shows a place well enough to watch it: the
// whole area, most of the view, or the page that the reader is on.
func (s *Screen) Sees(page int, area Area) bool {
	p := page - 1
	if p < 0 || p >= len(s.layout.pages) || s.viewport.Empty() {
		return false
	}
	l := s.layout
	if area == (Area{}) || s.reading.page != nil { // the text view shows one page
		return l.currentPage(s.scrollY) == p
	}
	_, y0 := l.toDoc(p, area[0], area[1])
	_, y1 := l.toDoc(p, area[2], area[3])
	shown := min(y1, s.scrollY+float64(l.viewH)) - max(y0, s.scrollY)
	return shown >= min(y1-y0, float64(l.viewH)*.6)-float64(l.cellH)
}

// Stage is the part of the view that shows pages, for a note over them.
func (s *Screen) Stage() ui.Rect {
	if s.doc == nil || len(s.info.Pages) == 0 {
		return ui.Rect{}
	}
	v := s.viewport
	if s.outlineOpen {
		if s.outlineCovers() {
			return ui.Rect{}
		}
		cut := s.outlineRect.X + s.outlineRect.W - v.X
		v.X, v.W = v.X+cut, max(0, v.W-cut)
	}
	return v
}

// reveal scrolls to a place: the start of a page, or an area, which is
// centered when it fits.
func (s *Screen) reveal(p int, area Area, animate bool) {
	if area == (Area{}) {
		s.goToPage(p, animate)
		return
	}
	l := s.layout
	x0, y0 := l.toDoc(p, area[0], area[1])
	x1, y1 := l.toDoc(p, max(area[0], area[2]), max(area[1], area[3]))
	// Center a small place; show the start of one larger than the view.
	x := min(x0-float64(l.cellW), (x0+x1-float64(l.viewW))/2)
	if x1-x0 > float64(l.viewW) {
		x = x0 - float64(l.cellW)
	}
	y := (y0 + y1 - float64(l.viewH)) / 2
	if y1-y0 > float64(l.viewH) {
		y = y0 - float64(l.cellH)
	}
	s.scrollTo(x, y, animate)
}

// guestMarks are the corners of the guest's frame in document pixels. They
// stand a little outside the place, so they never cover its ink.
func (s *Screen) guestMarks() []mark {
	g := s.guest
	if !g.on || g.page >= len(s.layout.pages) {
		return nil
	}
	x0, y0 := s.layout.toDoc(g.page, g.box.X0, g.box.Y0)
	x1, y1 := s.layout.toDoc(g.page, g.box.X1, g.box.Y1)
	line := max(1, s.layout.cellH/9)
	pad := 3 * line
	page := s.layout.pages[g.page]
	r := image.Rect(int(math.Floor(x0))-pad, int(math.Floor(y0))-pad, int(math.Ceil(x1))+pad, int(math.Ceil(y1))+pad).
		Intersect(image.Rect(page.x, page.y, page.x+page.w, page.y+page.h))
	if r.Dx() < 4*line || r.Dy() < 4*line {
		return nil
	}
	w, h := min(3*s.layout.cellH/2, r.Dx()/3), min(3*s.layout.cellH/2, r.Dy()/3)
	out := make([]mark, 0, 8)
	add := func(x0, y0, x1, y1 int) { out = append(out, mark{x0, y0, x1, y1, markGuest, nil, 0}) }
	for _, y := range []int{r.Min.Y, r.Max.Y - line} {
		add(r.Min.X, y, r.Min.X+w, y+line)
		add(r.Max.X-w, y, r.Max.X, y+line)
	}
	for _, x := range []int{r.Min.X, r.Max.X - line} {
		add(x, r.Min.Y+line, x+line, r.Min.Y+h)
		add(x, r.Max.Y-h, x+line, r.Max.Y-line)
	}
	return out
}
