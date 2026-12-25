package pdfview

import (
	tea "charm.land/bubbletea/v2"

	"crude/tui/surface"
	"crude/tui/ui"
)

// ahead.go gives a touch viewer the pages around the view as cells of their
// tiles, so that a page follows the finger itself.

var _ ui.AheadPainter = (*Screen)(nil)

// aheadTileRows is how far from the view tiles are uploaded for a finger, in
// rows of the screen.
const aheadTileRows = 96

// slides reports pages that a finger only moves up and down.
func (s *Screen) slides() bool {
	across, _ := s.layout.maxScroll()
	return s.showsPages() && s.graphics == tea.ImageKitty && across <= 0 && !s.TouchDraws() && s.layout.cellH > 0
}

// AheadScroll implements ui.AheadPainter.
func (s *Screen) AheadScroll() (*ui.ScrollModel, ui.Rect) {
	if !s.slides() {
		return nil, ui.Rect{}
	}
	_, y := s.view()
	ch := s.layout.cellH
	s.aheadScroll.SetViewport(s.viewport.H)
	s.aheadScroll.SetContent((s.layout.height + ch - 1) / ch)
	s.aheadScroll.ScrollTo(y / ch)
	return &s.aheadScroll, s.viewport
}

// AheadReady implements ui.AheadPainter: the pictures of the row were uploaded.
func (s *Screen) AheadReady(row int) bool {
	y := row * s.layout.cellH
	if row < 0 || y >= s.layout.height || s.holdingPages() {
		return false
	}
	_, cols := s.visibleSpans()
	for _, c := range cols {
		t := s.shownTile(y/s.grid.h, c.tile)
		if t == nil || t.image == nil || !s.uploaded[t.image] {
			return false
		}
		for i := range t.patches {
			if !s.uploaded[t.patches[i].image] {
				return false
			}
		}
	}
	return len(cols) > 0
}

// PaintAhead implements ui.AheadPainter with a copy that looks at other rows.
func (s *Screen) PaintAhead(buf *surface.CellBuffer, first, rows, width int, ctx ui.PaintContext) {
	at := *s
	at.viewport = ui.Rect{W: width, H: rows}
	at.scrollY = float64(first * s.layout.cellH)
	at.layout.viewH = rows * s.layout.cellH
	at.presented, at.rowSpans, at.colSpans, at.noteHits = pageFrame{}, nil, nil, nil
	at.paintPages(buf, 0, 0, ctx.Frame)
	at.paintNotes(buf, 0, 0)
}

// ScrollAhead puts a row of the pages at the top of the view.
func (s *Screen) ScrollAhead(row int) tea.Cmd {
	s.animating = false
	s.scrollTo(s.scrollX, float64(row*s.layout.cellH), false)
	return s.moved().Cmd
}

// noteUploads remembers which pictures the viewer has.
func (s *Screen) noteUploads(out []tea.ImagePlacement) {
	if s.uploaded == nil {
		s.uploaded = make(map[*tea.TerminalImage]bool)
	}
	clear(s.uploaded)
	for _, p := range out {
		s.uploaded[p.Image] = true
	}
}

// warmTiles are the tile rows to upload next to the view, the closest first.
func (s *Screen) warmTiles(rows []span) (order []int, most int) {
	reach, most := 2, warmPlacements
	if s.layoutCtx.Touch {
		reach = max(reach, (aheadTileRows*s.layout.cellH+s.grid.h-1)/s.grid.h)
		most = 4 * warmPlacements
	}
	for d := 1; d <= reach; d++ {
		order = append(order, rows[len(rows)-1].tile+d, rows[0].tile-d)
	}
	return order, most
}
