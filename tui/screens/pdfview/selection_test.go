package pdfview

import (
	"image"
	"image/color"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"

	"crude/internal/testpdf"
	"crude/tui/pdfdoc"
)

// Loose character bounds in joined scripts overlap and do not have a
// common height. Keep the text in logical order and lay it out right to left.
func joinedText(lines, columns int) *pdfdoc.PageText {
	t := &pdfdoc.PageText{}
	word := []rune("یاخته\u200cهای عصبی ")
	for y := range lines {
		if y > 0 {
			t.Text = append(t.Text, '\n')
			t.Boxes = append(t.Boxes, pdfdoc.Box{})
		}
		for i := range columns {
			x := float64((columns - 1 - i) * 6)
			top := float64(y * 16)
			t.Text = append(t.Text, word[i%len(word)])
			t.Boxes = append(t.Boxes, pdfdoc.Box{X0: x, X1: x + 7.5, Y0: top + float64(i%2), Y1: top + 14})
		}
	}
	return t
}

func TestJoinedSelectionHasOneTintPerLine(t *testing.T) {
	text := joinedText(4, 80)
	boxes := runBoxes(text, 3, len(text.Text)-4)
	if len(boxes) != 4 {
		t.Errorf("a four-line selection produced %d separate rectangles", len(boxes))
	}
	img := image.NewRGBA(image.Rect(0, 0, 483, 64))
	fill(img, img.Rect, paper)
	clean := image.NewRGBA(img.Rect)
	copy(clean.Pix, img.Pix)
	tint := color.RGBA{103, 134, 180, 255}
	for _, b := range boxes {
		highlight(img, clean, image.Point{}, image.Rect(int(b.X0), int(b.Y0), int(b.X1), int(b.Y1)), tint, false)
	}
	for x := range 480 {
		if c := img.RGBAAt(x, 21); c != tint {
			t.Fatalf("vertical stripe at x=%d: %v, want %v", x, c, tint)
		}
	}
	if img.RGBAAt(478, 6) != paper || img.RGBAAt(10, 52) != paper {
		t.Fatal("selection extended beyond its logical endpoints")
	}
}

func TestSelectionDoesNotBridgeColumns(t *testing.T) {
	p := &pdfdoc.PageText{Text: []rune("abcd"), Boxes: []pdfdoc.Box{
		{X0: 0, X1: 6, Y1: 12}, {X0: 7, X1: 12, Y1: 12},
		{X0: 180, X1: 186, Y1: 12}, {X0: 187, X1: 194, Y1: 12},
	}}
	if boxes := runBoxes(p, 0, 4); len(boxes) != 2 || boxes[0].X1 != 12 || boxes[1].X0 != 180 {
		t.Fatalf("selection crossed the gutter: %+v", boxes)
	}
}

func TestOverlappingHighlightsAlwaysReadCleanPixels(t *testing.T) {
	for _, dark := range []bool{false, true} {
		clean := image.NewRGBA(image.Rect(0, 0, 64, 32))
		fill(clean, clean.Rect, color.RGBA{128, 130, 120, 255})
		img := image.NewRGBA(image.Rect(0, 0, 36, 16))
		for _, x := range []int{0, 11, 12, 16} {
			highlight(img, clean, image.Pt(4, 8), image.Rect(x, 0, x+20, 16), color.RGBA{80, 110, 142, 255}, dark)
		}
		for x := range 36 {
			if img.RGBAAt(x, 5) != img.RGBAAt(0, 5) || img.RGBAAt(x, 5).R == 128 {
				t.Fatalf("dark=%v: stacked tint at x=%d", dark, x)
			}
		}
	}
}

func TestPageDragOffTextPansHorizontally(t *testing.T) {
	doc := testpdf.Document{Pages: []testpdf.Page{testpdf.Lines(450, 600, "A short heading")}}
	h := mount(t, doc.Bytes(), 90, 30)
	s := h.s
	s.SetImageGraphics(tea.ImageSixel, 10, 20)
	h.opened()
	h.key("+")
	h.key("+")
	h.until("zoomed page", func() bool { return h.visibleTilesDrawn() && s.texts[0] != nil })
	h.paint()
	x, y := s.viewport.X+s.viewport.W/2, s.viewport.Y+10
	before, _ := s.view()
	h.send(tea.MouseClickMsg{X: x, Y: y, Button: tea.MouseLeft})
	h.send(tea.MouseMotionMsg{X: x - 5, Y: y, Button: tea.MouseLeft})
	h.send(tea.MouseReleaseMsg{X: x - 9, Y: y, Button: tea.MouseLeft})
	if after, _ := s.view(); after != before+90 || s.hasSel || h.host.HasPointerCapture() {
		t.Fatalf("drag moved page by %d px, want 90; selected=%v", after-before, s.hasSel)
	}
}

func TestHandToolAndColorProofKeepPageAndSelection(t *testing.T) {
	h := mount(t, testpdf.Book(1).Bytes(), 86, 28)
	s := h.s
	s.SetImageGraphics(tea.ImageSixel, 10, 20)
	h.opened()
	h.key("+")
	h.until("page and text", func() bool { return h.visibleTilesDrawn() && s.texts[0] != nil })
	h.paint()
	pos := func(i int) (int, int) {
		box := s.texts[0].text.Boxes[i]
		px, py := s.layout.toDoc(0, (box.X0+box.X1)/2, (box.Y0+box.Y1)/2)
		x, y := s.view()
		return s.viewport.X + (int(px)-x)/10, s.viewport.Y + (int(py)-y)/20
	}
	start := strings.Index(string(s.texts[0].text.Text), "quick brown fox")
	if start < 0 {
		t.Fatal("fixture text missing")
	}
	x, y := pos(start)
	end, _ := pos(start + 14)
	h.send(tea.MouseClickMsg{X: x, Y: y, Button: tea.MouseLeft})
	h.send(tea.MouseReleaseMsg{X: end, Y: y, Button: tea.MouseLeft})
	selected := s.selectedText()
	if !strings.Contains(selected, "brown") {
		t.Fatalf("release without motion selected %q", selected)
	}
	tap := func(b *viewerButton) {
		p := b.Bounds()
		h.send(tea.MouseClickMsg{X: p.X + 1, Y: p.Y, Button: tea.MouseLeft})
		h.send(tea.MouseReleaseMsg{X: p.X + 1, Y: p.Y, Button: tea.MouseLeft})
	}
	tap(s.panTool)
	before, top := s.view()
	h.send(tea.MouseClickMsg{X: x, Y: y, Button: tea.MouseLeft})
	h.send(tea.MouseReleaseMsg{X: x - 4, Y: y, Button: tea.MouseLeft})
	if after, sy := s.view(); after != before+40 || sy != top || s.selectedText() != selected || !strings.Contains(s.Status(), "Pan") {
		t.Fatalf("drag over text moved by %d,%d, selection=%q, %s", after-before, sy-top, s.selectedText(), s.Status())
	}
	h.key("esc")
	if s.hand || !s.hasSel {
		t.Fatal("leaving the hand tool discarded the selection")
	}
	h.until("panned page", h.visibleTilesDrawn)
	h.paint()
	paperAt := func() color.RGBA {
		p := s.layout.pages[0]
		return s.shownTile(0, 0).pixels.RGBAAt(p.x+8, p.y+8)
	}
	night := paperAt()
	x, y = s.view()
	scale := s.scale
	tap(s.inspectTool)
	h.paint()
	if s.loading {
		t.Fatal("color comparison replaced the page with a loading pattern")
	}
	h.until("original colors", h.visibleTilesDrawn)
	if !s.inspect || night == paper || paperAt() != paper {
		t.Fatal("the pane did not show the original paper")
	}
	h.key("i")
	h.until("theme colors", h.visibleTilesDrawn)
	if left, top := s.view(); s.inspect || paperAt() != night || left != x || top != y || s.scale != scale || s.selectedText() != selected {
		t.Fatal("color comparison changed the reading position, selected text or theme")
	}
}

func TestSelectionBothDirectionsAndMixedRuns(t *testing.T) {
	pt := &pageText{text: joinedText(1, 16)}
	pt.indexBoxes()
	s := &Screen{texts: map[int]*pageText{0: pt}, clicks: 1}
	for _, pair := range [][2]int{{1, 11}, {11, 1}} {
		hit := func(i int) textPos {
			b := pt.text.Boxes[i]
			return textPos{0, pt.hit((b.X0+b.X1)/2, 6, 0, 0)}
		}
		s.anchor = hit(pair[0])
		s.extendSelection(hit(pair[1]))
		if got := s.selectedText(); got != string(pt.text.Text[1:12]) {
			t.Fatalf("logical copy changed with drag direction %v: %q", pair, got)
		}
	}
	p := pt.text
	p.Boxes[2], p.Boxes[5] = p.Boxes[5], p.Boxes[2]
	if got := runBoxes(p, 0, 16); len(got) != 1 {
		t.Fatalf("mixed visual order left gaps: %v", got)
	}
}

func TestHighlightBandsReuseUnchangedRows(t *testing.T) {
	for _, protocol := range []tea.ImageProtocol{tea.ImageKitty, tea.ImageSixel} {
		h := mount(t, testpdf.Book(1).Bytes(), 100, 36)
		s := h.s
		s.SetImageGraphics(protocol, 10, 20)
		h.opened()
		h.until("text", func() bool { return s.texts[0] != nil && h.visibleTilesDrawn() })
		end := strings.Index(string(s.texts[0].text.Text), "Line 5")
		if end < 0 {
			t.Fatal("fixture has no fifth line")
		}
		extend := func(i int) *tile {
			s.extendSelection(textPos{0, i})
			s.marksVersion++
			s.request()
			h.until("selected", func() bool { return s.shownTile(0, 0).key.marks == s.shownMarks(0, 0) })
			h.paint()
			if s.loading {
				t.Fatal("selection flashed a loading tile")
			}
			return s.shownTile(0, 0)
		}
		first, next := extend(end+3), extend(end+16)
		if len(first.patches) < 2 || len(next.patches) != len(first.patches) || first.clean != next.clean ||
			next.patches[0].image != first.patches[0].image || next.patches[len(next.patches)-1].image == first.patches[len(first.patches)-1].image {
			t.Fatal("extending the last line did not reuse the completed rows or update the endpoint")
		}
		for i, band := range next.patches {
			if i > 0 && band.offset.Y < next.patches[i-1].offset.Y+next.patches[i-1].pixels.Rect.Dy()/20 {
				t.Fatal("highlight resources overlap")
			}
		}
		h.key("esc")
		if s.shownTile(0, 0) != first.clean || s.HasActiveSelection() {
			t.Fatal("clearing the selection did not restore the clean picture")
		}
		s.Close()
	}
}

// Includes geometry, mark hashing and tile clipping on a dense page.
// The native worker's raster and encoding costs are in BenchmarkSixelHighlight.
func BenchmarkJoinedSelection(b *testing.B) {
	p := joinedText(65, 110)
	rect := image.Rect(0, 320, 680, 620)
	var checksum uint64
	b.ReportAllocs()
	for i := 0; b.Loop(); i++ {
		boxes := runBoxes(p, 0, len(p.Text)-i%110)
		var marks []mark
		for _, box := range boxes {
			r := image.Rect(int(box.X0), int(box.Y0), int(box.X1), int(box.Y1))
			if r.Overlaps(rect) {
				marks = append(marks, mark{r.Min.X, r.Min.Y, r.Max.X, r.Max.Y, markSelection, nil, 0})
			}
		}
		checksum += hashMarks(marks)
	}
	if checksum == 0 {
		b.Fatal("selection missed the tile")
	}
}
