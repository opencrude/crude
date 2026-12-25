package pdfview

import (
	"image"
	"math"
	"slices"
	"strings"

	"crude/tui/cell"
	"crude/tui/imagepreview"
	"crude/tui/pdfdoc"
	"crude/tui/rendering"
	"crude/tui/surface"
	"crude/tui/ui"
)

func (s *Screen) notesChanged() {
	s.noteMarks = nil
	s.noteHits = nil
	s.noteBoxes = nil
	s.styleNotes()
	s.request()
	s.refreshStatus()
}

// Project only pages requested by the tile scheduler. A transient selection
// never rebuilds these rectangles or invalidates another page's clean tile.
func (s *Screen) savedMarks(page int) []mark {
	if s.notes == nil || len(s.notes.pages[page]) == 0 {
		return nil
	}
	if s.noteLayout != s.layoutID || s.noteMarks == nil {
		s.noteMarks = make(map[int][]mark)
		s.noteLayout = s.layoutID
	}
	if found, ok := s.noteMarks[page]; ok {
		return found
	}
	var out []mark
	for _, n := range s.notes.pages[page] {
		if n.Lost {
			continue
		}
		if n.Kind == drawing {
			left, top := s.layout.toDoc(page, n.X, n.Y)
			out = append(out, placeDrawing(n, left, top, s.layout.scale))
			continue
		}
		for _, box := range n.Boxes {
			left, top := s.layout.toDoc(page, box.X0, box.Y0)
			right, bottom := s.layout.toDoc(page, box.X1, box.Y1)
			out = append(out, mark{int(math.Floor(left)), int(math.Floor(top)), int(math.Ceil(right)), int(math.Ceil(bottom)), markSaved, nil, n.Color})
		}
	}
	s.noteMarks[page] = out
	return out
}

// artwork is a drawing at the current zoom. box is all of it in document
// pixels, even when a mark or a tile shows only a part.
type artwork struct {
	imagepreview.Artwork
	key  string
	box  image.Rectangle
	own  bool // keeps its colors on a dark page
	live bool // changes under the pointer
}

// placeDrawing puts a drawing's corner at a pixel, at scale pixels a point.
func placeDrawing(n *annotation, left, top, scale float64) mark {
	x, y := int(math.Round(left)), int(math.Round(top))
	box := image.Rect(x, y, x+max(1, int(math.Round(n.W*scale))), y+max(1, int(math.Round(n.H*scale))))
	art := &artwork{key: n.art, box: box, own: n.Own}
	art.SVG, art.W, art.H = n.SVG, n.W, n.H
	return mark{box.Min.X, box.Min.Y, box.Max.X, box.Max.Y, markDrawing, art, 0}
}

// drawingAt returns the top drawing under a page point.
func (s *Screen) drawingAt(page int, x, y float64) *annotation {
	if s.notes == nil {
		return nil
	}
	for _, n := range slices.Backward(s.notes.pages[page]) {
		if n.Kind == drawing && x >= n.X && x < n.X+n.W && y >= n.Y && y < n.Y+n.H {
			return n
		}
	}
	return nil
}

// noteAt returns the top drawing or highlight under a page point.
func (s *Screen) noteAt(page int, x, y float64) *annotation {
	if n := s.drawingAt(page, x, y); n != nil || s.notes == nil {
		return n
	}
	for _, n := range slices.Backward(s.notes.pages[page]) {
		if !n.Lost && slices.ContainsFunc(n.Boxes, func(b pdfdoc.Box) bool { return b.Contains(x, y) }) {
			return n
		}
	}
	return nil
}

func (s *Screen) styleNotes() {
	page := s.reading.page
	if page == nil || s.notes == nil {
		return
	}
	var runs []ui.TextStyleRun
	for _, n := range s.notes.pages[page.page] {
		if n.marksText() && !n.Lost {
			runs = append(runs, ui.TextStyleRun{Start: n.Start, End: n.End, Style: ui.TextStyle{Role: ui.ColorBg, BgRole: ui.ColorWarning, BgSet: true, Attr: cell.AttrBold}})
		}
	}
	slices.SortFunc(runs, func(a, b ui.TextStyleRun) int { return a.Start - b.Start })
	merged := runs[:0]
	for _, r := range runs {
		if last := len(merged) - 1; last >= 0 && merged[last].End >= r.Start {
			merged[last].End = max(r.End, merged[last].End)
		} else {
			merged = append(merged, r)
		}
	}
	s.reading.area.SetTextStyles(merged)
}

type boxLayout struct {
	width   int
	profile uint64
	lines   []string
}

// The glyphs are independent of scroll and zoom. Bound retained layouts to
// the current working set and reflow only when the available width changes.
func (s *Screen) boxLines(n *annotation, width int) []string {
	generation := rendering.WidthProfileGeneration()
	if cached, ok := s.noteBoxes[n]; ok && cached.width == width && cached.profile == generation {
		return cached.lines
	}
	if s.noteBoxes == nil || len(s.noteBoxes) >= 128 {
		s.noteBoxes = make(map[*annotation]boxLayout)
	}
	lines := rendering.WrapText(rendering.SanitizeForTerminal(n.Text), max(1, width-2))
	for i, line := range lines {
		if width >= 3 {
			line = " " + line + " "
		}
		lines[i] = rendering.TruncateVisual(line, width, "…")
	}
	s.noteBoxes[n] = boxLayout{width, generation, lines}
	return lines
}

type noteHit struct {
	rect ui.Rect
	note *annotation
}

// Paint text as terminal glyphs over placeholder cells. This keeps the font
// legible at any zoom and avoids rasterizing or uploading a page for a pin.
func (s *Screen) paintNotes(buf *surface.CellBuffer, ox, oy int) {
	s.noteHits = s.noteHits[:0]
	if s.notes == nil || len(s.notes.pages) == 0 || len(s.layout.pages) == 0 || s.holdingPages() {
		return
	}
	vx, vy := s.view()
	v, l := s.viewport, s.layout
	first, last := l.visiblePages(float64(vy), float64(vy+l.viewH))
	for p := first; p <= last; p++ {
		for _, n := range s.notes.pages[p] {
			if n.Lost || n.Kind == bookmark || n.Kind == drawing || n.Kind == highlightNote && n.Text == "" {
				continue
			}
			px, py := l.toDoc(p, n.X, n.Y)
			x, y := v.X+int(math.Floor((px-float64(vx))/float64(l.cellW))), v.Y+int(math.Floor((py-float64(vy))/float64(l.cellH)))
			if x < v.X || x >= v.X+v.W || y >= v.Y+v.H {
				continue
			}
			fg, bg := s.tokens.Color(ui.ColorBg), s.tokens.Color(ui.ColorWarning)
			var lines []string
			if n.Kind == textBox {
				fg, bg = s.tokens.Color(ui.ColorFg), s.tokens.Color(ui.ColorPopupBg)
				width := min(36, v.X+v.W-x)
				lines = s.boxLines(n, width)
			} else {
				pin := (ui.ActionIcon{Text: "C", Nerd: "\uf075"}).ForFont(s.tokens.NerdFont())
				if v.W >= 3 {
					pin = " " + pin + " "
				}
				pin = rendering.TruncateVisual(pin, v.W, "C")
				width := rendering.VisibleWidth(pin)
				if len(n.Boxes) > 0 && x-width >= v.X {
					x -= width
				}
				x = min(x, v.X+v.W-width)
				lines = []string{pin}
			}
			for i := max(0, v.Y-y); i < min(len(lines), v.Y+v.H-y); i++ {
				line := lines[i]
				r := ui.Rect{X: x, Y: y + i, W: rendering.VisibleWidth(line), H: 1}
				ui.FillRect(buf, ox, oy, r, cell.BlankCell(bg))
				buf.WriteString(ox+x, oy+y+i, line, fg, bg, cell.AttrBold)
				s.noteHits = append(s.noteHits, noteHit{r, n})
			}
		}
	}
}

// Convert a reflowed selection back to the original PDFium rune range in a
// single pass. CRLF in the text layer appears as one newline in TextArea.
func flatToPDF(text []rune, pos int) int {
	i := 0
	for ; i < len(text) && pos > 0; pos-- {
		if text[i] == '\r' && i+1 < len(text) && text[i+1] == '\n' {
			i++
		}
		i++
	}
	return i
}

func (s *Screen) selectedNotes() []*annotation {
	if !s.HasActiveSelection() {
		return nil
	}
	from, to := orderPos(s.selFrom, s.selTo)
	if pt := s.reading.page; pt != nil {
		a, b := s.reading.area.SelectionRange()
		from = textPos{pt.page, flatToPDF(pt.text.Text, min(a, b))}
		to = textPos{pt.page, flatToPDF(pt.text.Text, max(a, b))}
	}
	var out []*annotation
	for p := from.page; p <= to.page; p++ {
		pt := s.texts[p]
		if pt == nil || pt.text == nil {
			return nil
		}
		text := pt.text.Text
		start, end := 0, len(text)
		if p == from.page {
			start = from.index
		}
		if p == to.page {
			end = to.index
		}
		if n := highlightRange(p, pt.text, start, end); n != nil {
			out = append(out, n)
		}
	}
	return out
}

// highlightRange marks runes start to end of a page's text, or returns nil
// when they have no place on it.
func highlightRange(page int, t *pdfdoc.PageText, start, end int) *annotation {
	if start < 0 || end > len(t.Text) || start >= end {
		return nil
	}
	boxes := runBoxes(t, start, end)
	if len(boxes) == 0 {
		return nil
	}
	a := start - strings.Count(string(t.Text[:start]), "\r\n")
	z := a + end - start - strings.Count(string(t.Text[start:end]), "\r\n")
	return &annotation{Kind: highlightNote, Page: page, X: boxes[0].X0, Y: boxes[0].Y0, Boxes: boxes, Start: a, End: z,
		Print: textPrint(t.Text[start:end])}
}
