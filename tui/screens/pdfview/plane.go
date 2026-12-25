package pdfview

import (
	"cmp"
	"fmt"
	"math"
	"slices"

	tea "charm.land/bubbletea/v2"

	"crude/tui/ui"
)

// plane.go gives a touch viewer the pages as pictures on a plane. The viewer
// moves and zooms them under the fingers itself, and the view takes the place
// where the fingers let go.

var _ ui.TouchPlaner = (*Screen)(nil)

// fitSnap is how near to the width of the view a zoom ends that takes it.
const fitSnap = .04

// planeReach is how many views around its goal a finger can see.
const planeReach = 3

// fingers is what a viewer that moves the pages itself said last.
type fingers struct {
	// x and y are where a zoom ended, in cells of the view.
	x, y float64
	// The fingers now show the part from left and top of a layout, and in all
	// w by h document pixels.
	looking         bool
	layout          uint64
	left, top, w, h float64
}

// planar reports that a viewer can move the pages itself.
func (s *Screen) planar() bool {
	return s.layoutCtx.Touch && s.graphics == tea.ImageKitty && s.native() && s.showsPages()
}

// TouchPlane implements ui.TouchPlaner.
func (s *Screen) TouchPlane() (ui.TouchPlane, bool) {
	if !s.planar() {
		return ui.TouchPlane{}, false
	}
	l := s.layout
	cw, ch := float64(l.cellW), float64(l.cellH)
	x, y := s.view()
	p := ui.TouchPlane{Owner: fmt.Sprint(s.openGen, "/", s.version), Layout: fmt.Sprint(s.layoutID),
		Scale: l.scale, Min: min(minScale, l.scale), Max: maxScale, Fit: s.widthScale(),
		X: float64(x) / cw, Y: float64(y) / ch, W: float64(l.width) / cw, H: float64(l.height) / ch,
		Ready: s.presented.complete && !s.holdingPages()}
	for _, pic := range s.presented.pictures {
		p.Ready = p.Ready && s.uploaded[pic.placement.Image]
	}
	near := planeReach * float64(l.viewH)
	first, last := l.visiblePages(max(0, float64(y)-near), float64(y+l.viewH)+near)
	for i := first; i <= last && i < len(l.pages); i++ {
		p.Pages = append(p.Pages, ui.PlanePage{Page: i, Y: float64(l.pages[i].y) / ch, H: float64(l.pages[i].h) / ch})
	}
	p.Pictures = s.softPictures()
	keys := make([]tileKey, 0, len(s.tiles))
	for key, t := range s.tiles {
		if key.layout == s.layoutID && t.image != nil && s.uploaded[t.image] {
			keys = append(keys, key)
		}
	}
	slices.SortFunc(keys, func(a, b tileKey) int { return cmp.Or(a.row-b.row, a.col-b.col) })
	for _, key := range keys {
		tx, ty, _, _ := l.tileRect(s.grid, key.row, key.col)
		add := func(t *tilePixels) {
			p.Pictures = append(p.Pictures, ui.PlanePicture{Image: t.image.ID(),
				X: float64(tx/l.cellW + t.offset.X), Y: float64(ty/l.cellH + t.offset.Y),
				W: float64(t.stride), H: float64(t.pixels.Rect.Dy()) / ch})
		}
		t := s.tiles[key]
		add(&t.tilePixels)
		for i := range t.patches {
			if s.uploaded[t.patches[i].image] {
				add(&t.patches[i])
			}
		}
	}
	return p, true
}

func (s *Screen) widthScale() float64 {
	l := s.layout
	return fitScale(s.info.Pages, fitWidth, l.cellW, l.cellH, l.viewW, l.viewH)
}

// TouchLook implements ui.TouchPlaner. Other sizes use the pictures of this
// size until the fingers let go, so a smaller one needs more of them.
func (s *Screen) TouchLook(factor, x, y, columns, rows float64) {
	if !s.planar() || factor <= 0 {
		return
	}
	l := s.layout
	factor = clampScale(l.scale*factor) / l.scale
	vx, vy := s.view()
	at := func(view int, touched, moved float64, cell, size, all int) (from, length float64) {
		length = float64(size) / factor
		from = float64(view) + touched*float64(cell) - (touched+moved)*float64(cell)/factor
		return max(0, min(from, float64(all)-length)), length
	}
	f := &s.fingers
	f.looking, f.layout = true, s.layoutID
	f.left, f.w = at(vx, x-float64(s.viewport.X), columns, l.cellW, l.viewW, l.width)
	f.top, f.h = at(vy, y-float64(s.viewport.Y), rows, l.cellH, l.viewH, l.height)
	s.request()
}

// TouchSettled implements ui.TouchPlaner. The viewer shows whole cells at
// rest, and the next fingers start from there.
func (s *Screen) TouchSettled() bool {
	if !s.showsPages() {
		return false
	}
	fit, before := s.widthScale(), s.scale
	if s.mode == fitNone && math.Abs(s.scale/fit-1) < fitSnap {
		s.mode = fitWidth
		if s.scale != fit {
			s.relayoutAt(s.fingers.x, s.fingers.y)
		}
	}
	x, y := s.view()
	s.scrollX, s.scrollY = float64(x), float64(y)
	s.clampScroll()
	s.targetX, s.targetY = s.scrollX, s.scrollY
	if before == s.scale {
		return false
	}
	s.moved()
	return true
}

// around returns the tiles that fingers can bring into the view next, the
// closest first and as many as the pane keeps beside the visible ones. It is
// false for pages that only slide up and down as a list (ahead.go).
func (s *Screen) around() (tiles [][2]int, ok bool) {
	f, l, g := s.fingers, s.layout, s.grid
	looking := f.looking && f.layout == s.layoutID
	if !looking && l.width <= l.viewW || !s.planar() {
		return nil, false
	}
	vx, vy := s.view()
	left, top, w, h := float64(vx), float64(vy), float64(l.viewW), float64(l.viewH)
	if looking {
		left, top, w, h = f.left, f.top, f.w, f.h
	}
	rows, cols := s.visibleSpans()
	if len(rows) == 0 || len(cols) == 0 {
		return nil, true
	}
	shown := func(row, col int) bool {
		return row >= rows[0].tile && row <= rows[len(rows)-1].tile && col >= cols[0].tile && col <= cols[len(cols)-1].tile
	}
	room := min(maxShownTiles, s.budget()/s.tileCost()) - len(rows)*len(cols)
	// Far more than the pane keeps is not worth sorting.
	reach := func(from, length float64, view, tile, count int) (first, last int) {
		middle := from + length/2
		half := min(length/2+float64(view)/2, planeReach*float64(view))
		return max(0, int((middle-half)/float64(tile))), min(count-1, int((middle+half)/float64(tile)))
	}
	firstRow, lastRow := reach(top, h, l.viewH, g.h, g.rows)
	firstCol, lastCol := reach(left, w, l.viewW, g.w, g.cols)
	type near struct {
		at              [2]int
		outside, middle float64
	}
	var found []near
	apart := func(from, length float64, at, tile int) (outside, middle float64) {
		a := float64(at * tile)
		b := a + float64(tile)
		return max(0, from-b, a-from-length), math.Abs((a+b)/2 - from - length/2)
	}
	for row := firstRow; row <= lastRow; row++ {
		for col := firstCol; col <= lastCol; col++ {
			if shown(row, col) {
				continue
			}
			oy, my := apart(top, h, row, g.h)
			ox, mx := apart(left, w, col, g.w)
			found = append(found, near{[2]int{row, col}, ox + oy, mx + my})
		}
	}
	slices.SortStableFunc(found, func(a, b near) int {
		return cmp.Or(cmp.Compare(a.outside, b.outside), cmp.Compare(a.middle, b.middle))
	})
	for _, n := range found[:max(0, min(room, len(found)))] {
		tiles = append(tiles, n.at)
	}
	return tiles, true
}

// budget is what the pane keeps in tiles. Fingers see more at once than the
// view: a smaller size, and what they pull in.
func (s *Screen) budget() int {
	if s.layoutCtx.Touch {
		return 2 * tileBudget
	}
	return tileBudget
}

// uploadAround publishes tiles that are not in the view, and those of a view
// that is not complete yet, so that the viewer can show them already.
func (s *Screen) uploadAround(out []tea.ImagePlacement, rows, cols []span, tiles [][2]int) []tea.ImagePlacement {
	add := func(row, col int) {
		t := s.shownTile(row, col)
		if t == nil || t.image == nil {
			return
		}
		out = append(out, s.placement(&t.tilePixels))
		for i := range t.patches {
			out = append(out, s.placement(&t.patches[i]))
		}
	}
	if s.holdingPages() {
		for _, r := range rows {
			for _, c := range cols {
				add(r.tile, c.tile)
			}
		}
	}
	for _, at := range tiles {
		add(at[0], at[1])
	}
	return out
}
