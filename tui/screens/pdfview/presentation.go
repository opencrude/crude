package pdfview

import (
	"image"

	tea "charm.land/bubbletea/v2"

	"crude/tui/cell"
	"crude/tui/rendering"
	"crude/tui/surface"
)

// pageFrame holds only the visible pictures and their marker windows, not
// the whole layout or the paper cache. Input and requests always advance.
type pageFrame struct {
	pictures []pagePicture
	layout   uint64
	x, y     int
	complete bool
}

type pagePicture struct {
	placement tea.ImagePlacement
	markers   []string
	at        image.Point
	source    image.Rectangle
}

// presentPages commits a consistent set of marker cells and resources.
// On first open, paint progressively. Once a full view exists, replace it
// as a unit rather than showing loading stripes or mixing zoom levels.
func (s *Screen) presentPages(rows, cols []span, x, y int) {
	f := &s.presented
	missing, failed := false, false
	for _, r := range rows {
		for _, c := range cols {
			t := s.shownTile(r.tile, c.tile)
			missing = missing || t == nil
			failed = failed || t != nil && t.image == nil
		}
	}
	if missing && !failed && f.complete {
		return
	}
	clear(f.pictures)
	*f = pageFrame{pictures: f.pictures[:0], layout: s.layoutID, x: x, y: y, complete: !missing && !failed}
	for _, r := range rows {
		for _, c := range cols {
			t := s.shownTile(r.tile, c.tile)
			if t == nil || t.image == nil {
				continue
			}
			f.pictures = append(f.pictures, s.picture(&t.tilePixels, r, c))
			for i := range t.patches {
				if pic := s.picture(&t.patches[i], r, c); !pic.source.Empty() {
					f.pictures = append(f.pictures, pic)
				}
			}
		}
	}
}

func (s *Screen) placement(t *tilePixels) tea.ImagePlacement {
	return tea.ImagePlacement{KeepUpload: true, Image: t.image, Columns: t.stride, Rows: t.pixels.Rect.Dy() / s.cellHeight,
		Protocol: s.graphics, CellWidth: s.cellWidth, CellHeight: s.cellHeight}
}

func (s *Screen) picture(t *tilePixels, row, col span) pagePicture {
	cw, ch := s.cellWidth, s.cellHeight
	size := image.Pt(t.stride, t.pixels.Rect.Dy()/ch)
	start := image.Pt(col.offset/cw, row.offset/ch).Sub(t.offset)
	src := image.Rectangle{Min: start, Max: start.Add(image.Pt(col.count, row.count))}.Intersect(image.Rectangle{Max: size})
	return pagePicture{
		placement: s.placement(t),
		markers:   t.markers, source: src, at: image.Pt(col.first, row.first).Add(src.Min.Sub(start)),
	}
}

func (p pagePicture) paint(buf *surface.CellBuffer, x, y int, bg cell.Color) {
	fg := rendering.ImagePlaceholderColor(p.placement.Image.ID())
	for i := range p.source.Dy() {
		start := (p.source.Min.Y+i)*p.placement.Columns + p.source.Min.X
		for j := range p.source.Dx() {
			buf.Set(x+p.at.X+j, y+p.at.Y+i, cell.NewClusterCell(p.markers[start+j], 1, fg, bg, 0))
		}
	}
}

// A click must never follow an unseen link while a new view is drawing.
func (s *Screen) holdingPages() bool {
	f := &s.presented
	x, y := s.view()
	return f.complete && (f.layout != s.layoutID || f.x != x || f.y != y)
}
