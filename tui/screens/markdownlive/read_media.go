package markdownlive

import (
	"crude/tui/bidi"
	"crude/tui/cell"
	"crude/tui/surface"
	"crude/tui/ui"
)

// ReadMedia carries only the additional paint data of a rich row. Its text,
// links and selection still belong to ordinary transcript spans.
type ReadMedia struct {
	// Block is the same document ordinal as CopyText.Block, including on
	// picture rows that have no copyable text.
	Block   int
	heading *headingLine
	columns []int
	parts   []readPart
}

type readPart struct {
	picture       *ui.Picture
	row, x, width int
	loading       bool
}

// LowerHalf reports the second row of a large heading. The row above it owns
// the text: pointer hits, selection, links and marks of this row are the ones
// of that row, at the same columns.
func (m *ReadMedia) LowerHalf() bool { return m.heading != nil && m.heading.lower }

func headingArrangement(r *row) *bidi.Line {
	if len(r.segs) == 0 {
		return nil
	}
	h := r.heading
	if h.size == 0 && h.pic == nil {
		return r.segs[0].line
	}
	units := make([]bidi.Unit, len(r.cells))
	col := 0
	for i, c := range r.cells {
		left := r.unscaledCol(col)
		w := (left+int(c.width))*h.scale/100 - left*h.scale/100
		units[i] = bidi.Unit{Text: c.text, Width: w}
		col += int(c.width)
	}
	dir := bidi.LeftToRight
	if r.rtl {
		dir = bidi.RightToLeft
	}
	layout := bidi.AnalyzePixels(units, dir)
	if layout == nil {
		return nil
	}
	return layout.Line(0, layout.Width(), r.segs[0].line.Span()*h.scale/100)
}

// Paint applies only the native parts of a composed row. Preserve the
// selection, hover and search colors painted by the transcript.
func (m *ReadMedia) Paint(buf *surface.CellBuffer, x, y, width int, ctx ui.PaintContext, tokens *ui.TokenSet, bg cell.Color) {
	if h := m.heading; h != nil {
		if h.size != 0 {
			for _, col := range m.columns {
				if col >= width {
					continue
				}
				g := buf.Get(x+col, y)
				if h.lower {
					g.TextSize = cell.TextFill
				} else {
					g.TextSize = h.size
				}
				buf.Set(x+col, y, g)
				if h.lower {
					continue
				}
				for i := int(g.Width); i < 2*int(g.Width) && col+i < width; i++ {
					f := buf.Get(x+col+i, y)
					f.TextSize = cell.TextFill
					buf.Set(x+col+i, y, f)
				}
			}
		} else if pic := h.pic.Visible(); ctx.Images.Native(pic) {
			k := 0
			if h.lower {
				k = 1
			}
			for j := range min(pic.Cols, width) {
				g := buf.Get(x+j, y)
				pic.PaintCell(buf, x+j, y, j, k, g.BG, g.Link)
			}
			if !h.lower {
				for _, missing := range h.missing {
					if missing.col+missing.width <= width {
						old := buf.Get(x+missing.col, y)
						g := cell.NewClusterCell(missing.text, missing.width, tokens.Color(ui.ColorFg), old.BG, cell.AttrBold)
						g.Link = old.Link
						buf.Set(x+missing.col, y, g)
					}
				}
			}
		}
	}
	for _, part := range m.parts {
		w := min(part.width, width-part.x)
		if w <= 0 {
			continue
		}
		if part.loading {
			paintTide(buf, x+part.x, y, w, bg, tokens, ctx.Frame)
			continue
		}
		pic := part.picture.Visible()
		if ctx.Images.Native(pic) {
			for j := range w {
				col := x + part.x + j
				g := buf.Get(col, y)
				pic.PaintCell(buf, col, y, j, part.row, g.BG, g.Link)
			}
		} else {
			pic.PaintRow(buf, x+part.x, y, part.row, w, false, bg)
		}
	}
}

// Pictures visits the placements actually used in this row.
func (m *ReadMedia) Pictures(visit func(*ui.Picture)) {
	if m.heading != nil {
		if pic := m.heading.pic.Visible(); pic != nil {
			visit(pic)
		}
	}
	for _, p := range m.parts {
		if !p.loading {
			if pic := p.picture.Visible(); pic != nil {
				visit(pic)
			}
		}
	}
}

// Loading reports a visible block placeholder that needs animation.
func (m *ReadMedia) Loading() bool {
	for _, part := range m.parts {
		if part.loading {
			return true
		}
	}
	return false
}
