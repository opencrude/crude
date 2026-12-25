package pdfview

import (
	"context"
	"image"
	"os"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"

	"crude/internal/testpdf"
	"crude/tui/pdfdoc"
	"crude/tui/rendering"
	"crude/tui/ui"
)

// Exercise the real high-cost path with a local, image-heavy report.
// The clock includes opening and preparing the entire initial viewport,
// but not engine setup, reading the fixture from disk or terminal output.
func BenchmarkSixelReportOpen(b *testing.B) {
	path := os.Getenv("CRUDE_PDF_REPORT")
	if path == "" {
		b.Skip("set CRUDE_PDF_REPORT to an image-heavy report")
	}
	data, err := os.ReadFile(path)
	if err != nil {
		b.Fatal(err)
	}
	if err := pdfdoc.Warm(b.Context()); err != nil {
		b.Fatal(err)
	}
	b.ReportAllocs()
	for b.Loop() {
		in := make(inbox, 256)
		s := New(nil, "pdf", "report.pdf", bytesOpener(data), in.post)
		host := ui.NewHost(nil, s)
		host.Resize(114, 36)
		host.Layout()
		s.SetImageGraphics(tea.ImageSixel, 10, 20)
		h := harness{s: s}
		for !h.visibleTilesDrawn() {
			msg := (<-in).(Msg)
			s.Apply(msg)
			if s.openErr != nil || s.askPassword || msg.tile != nil && msg.tile.err != nil {
				s.Close()
				b.Fatal("report could not be drawn")
			}
		}
		s.Close()
	}
}

func TestSupersededDecodeCannotRetireReplacement(t *testing.T) {
	r := newRenderer(&Screen{}, nil, nil, "")
	defer r.close()
	// Drive the worker boundary directly, keeping an old decode in
	// flight through a jump away and back to the same tile.
	r.workers = pdfdoc.Workers()
	answer := func() *Msg { return &Msg{tile: &tile{}} }
	tile := job{tile: &tileJob{key: tileKey{layout: 1}}}
	r.want([]job{tile})
	old, first := r.next()
	r.want([]job{tile})
	if first.Err() != nil {
		t.Fatal("repeated request interrupted a still visible tile")
	}
	r.want(nil)
	if first.Err() != context.Canceled {
		t.Fatal("offscreen decode still occupies a worker")
	}
	r.want([]job{tile})
	fresh, second := r.next()
	if r.done(old, answer()) || second.Err() != nil || !r.done(fresh, answer()) {
		t.Fatal("old result replaced the new view")
	}
}

func TestNativePageContinuity(t *testing.T) {
	t.Run("Sixel", func(t *testing.T) { checkPageContinuity(t, tea.ImageSixel) })
	t.Run("Kitty", func(t *testing.T) { checkPageContinuity(t, tea.ImageKitty) })
}

func checkPageContinuity(t *testing.T, protocol tea.ImageProtocol) {
	h := mount(t, testpdf.Book(12).Bytes(), 110, 36)
	s := h.s
	s.SetImageGraphics(protocol, 10, 20)
	h.opened()
	h.until("first page", h.visibleTilesDrawn)
	frame := func() string {
		t.Helper()
		buf := h.paint()
		placements := s.AppendImagePlacements(nil)
		if len(placements) == 0 || s.loading {
			t.Fatal("a completed PDF was replaced by the loading pattern")
		}
		var markers strings.Builder
		for y := range s.viewport.H {
			for x := range s.viewport.W {
				c := buf.Get(s.viewport.X+x, s.viewport.Y+y)
				found := false
				for _, p := range placements {
					if c.FG == rendering.ImagePlaceholderColor(p.Image.ID()) && c.Content != "" {
						found = true
						break
					}
				}
				if !found {
					t.Fatalf("no matching picture at %d,%d", x, y)
				}
				markers.WriteString(c.Content)
			}
		}
		return markers.String()
	}
	before := frame()
	// Withhold worker results across multiple changes. The first ready
	// tile of a new scale must not tear through the old page.
	h.send(tea.KeyPressMsg{Code: tea.KeyEnd})
	if frame() != before {
		t.Fatal("jump lost the last complete page")
	}
	h.key("+")
	h.key("+")
	h.until("zoomed page", func() bool {
		if h.visibleTilesDrawn() {
			return true
		}
		// The zoomed pages have a scrollbar on the last row.
		if !strings.HasPrefix(before, frame()) {
			t.Fatal("mixed two different scales")
		}
		return false
	})
	if frame() == before || !strings.Contains(s.Status(), "Page 12 of 12") {
		t.Fatal("the latest viewport did not replace the old page")
	}
	s.Reload(bytesOpener(testpdf.Book(2).Bytes()))
	h.paint()
	if len(s.AppendImagePlacements(nil)) != 0 {
		t.Fatal("previous file survived reload")
	}
}

func TestNativeHighlightKeepsCleanPage(t *testing.T) {
	t.Run("Sixel", func(t *testing.T) { checkHighlight(t, tea.ImageSixel) })
	t.Run("Kitty", func(t *testing.T) { checkHighlight(t, tea.ImageKitty) })
}

func checkHighlight(t *testing.T, protocol tea.ImageProtocol) {
	h := mount(t, testpdf.Book(3).Bytes(), 110, 36)
	s := h.s
	s.SetImageGraphics(protocol, 10, 20)
	h.opened()
	h.until("page and text", func() bool { return h.visibleTilesDrawn() && s.texts[0] != nil })
	h.paint()
	// Only compare placements with visible markers. Kitty can also
	// pre-upload offscreen rows between these frames.
	visible := func() []tea.ImagePlacement {
		t.Helper()
		return s.AppendImagePlacements(nil)[:len(s.presented.pictures)]
	}
	before := visible()
	h.search(ui.FindQuery{Text: "Chapter 1"})
	h.until("highlight", func() bool {
		h.paint()
		return s.searchDone && len(s.matches) == 1 && s.shownTile(0, 0).key.marks != 0
	})
	after := visible()
	for _, p := range before {
		found := false
		for _, next := range after {
			found = found || next.Image == p.Image
		}
		if !found {
			t.Fatal("highlighting one word replaced a whole page tile")
		}
	}
	if len(after) != len(before)+1 {
		t.Fatalf("expected one highlight, got %d", len(after)-len(before))
	}
	marked := s.shownTile(0, 0)
	if marked.clean == nil || len(marked.patches) != 1 {
		t.Fatal("expected a single overlay on clean paper")
	}
	patch := marked.patches[0]
	if patch.pixels.Rect.Dy() >= marked.clean.pixels.Rect.Dy() {
		t.Fatal("a single line repainted an entire tile")
	}
	box := s.matchBoxes(s.matches[0])[0]
	x, y := s.layout.toDoc(0, (box.X0+box.X1)/2, (box.Y0+box.Y1)/2)
	c, r := int(x-s.scrollX)/10, int(y-s.scrollY)/20
	if got := h.paint().Get(s.viewport.X+c, s.viewport.Y+r); got.FG != rendering.ImagePlaceholderColor(patch.image.ID()) {
		t.Fatal("the patch did not cover the found word")
	}
	start := image.Pt(patch.offset.X*10, patch.offset.Y*20)
	changed := false
	for y := range patch.pixels.Rect.Dy() {
		for x := range patch.pixels.Rect.Dx() {
			changed = changed || patch.pixels.RGBAAt(x, y) != marked.clean.pixels.RGBAAt(start.X+x, start.Y+y)
		}
	}
	if !changed {
		t.Fatal("the word did not change color")
	}
	s.CloseFind()
	s.Apply(Msg{owner: s, doc: s.doc, tile: marked})
	h.paint()
	clear := visible()
	if len(clear) != len(before) || clear[0].Image != before[0].Image {
		t.Fatal("clearing highlights waited for a redraw")
	}
}

func TestSixelScrollAndDragSelection(t *testing.T) {
	h := mount(t, testpdf.Book(4).Bytes(), 110, 36)
	s := h.s
	s.SetImageGraphics(tea.ImageSixel, 10, 20)
	s.SetSixelCopy(true)
	h.opened()
	h.until("page and text", func() bool { return h.visibleTilesDrawn() && s.texts[0] != nil })
	h.paint()
	wheel := tea.MouseWheelMsg{X: 20, Y: 12, Button: tea.MouseWheelDown}
	res := h.host.Handle(wheel)
	if s.scrollY != 20 || res.Cmd == nil {
		t.Fatal("the first scroll did not move one row immediately")
	}
	for range 4 {
		h.host.Handle(wheel)
	}
	want := s.targetY
	if want < 300 || s.targetY-s.scrollY > 40 {
		t.Fatal("wheel input was lost or left a motion backlog")
	}
	h.run(res.Cmd)
	if s.scrollY != want || s.animating {
		t.Fatal("scroll did not settle on the requested row")
	}
	h.until("scroll", h.visibleTilesDrawn)
	h.paint()
	h.send(tea.MouseClickMsg{X: 15, Y: 8, Button: tea.MouseLeft})
	h.send(tea.MouseMotionMsg{X: 48, Y: 8, Button: tea.MouseLeft})
	h.send(tea.MouseReleaseMsg{X: 48, Y: 8, Button: tea.MouseLeft})
	if !s.HasActiveSelection() || s.selectedText() == "" {
		t.Fatal("missing selected text after scroll")
	}
	h.until("selection pixels", func() bool {
		h.paint()
		if s.loading {
			t.Fatal("selection showed loading stripes")
		}
		for _, t := range s.tiles {
			if t.clean != nil {
				return true
			}
		}
		return false
	})
	h.key("esc")
	h.paint()
	for _, tile := range s.tiles {
		if tile.clean != nil {
			t.Fatal("Esc left the highlight on the page")
		}
	}
}

// Measure a drag over one line at a zoom above the page bitmap limit.
// The paper is warm; each step changes the selection's end point.
func BenchmarkSixelHighlight(b *testing.B) {
	in := make(inbox, 256)
	s := New(nil, "pdf", "book.pdf", bytesOpener(testpdf.Book(5).Bytes()), in.post)
	defer s.Close()
	host := ui.NewHost(nil, s)
	host.Resize(150, 40)
	host.Layout()
	s.SetImageGraphics(tea.ImageSixel, 10, 20)
	for s.tiles[tileKey{layout: s.layoutID}] == nil {
		s.Apply((<-in).(Msg))
		if s.openErr != nil {
			b.Fatal(s.openErr)
		}
	}
	var area, i int
	b.ReportAllocs()
	for b.Loop() {
		s.pageMarks = map[int][]mark{0: {{100, 110, 250 + i%400, 140, markSelection, nil, 0}}}
		s.marksAt = [2]uint64{s.layoutID, s.marksVersion}
		job := s.tileJob(0, 0)
		result := s.renderer.drawTile(b.Context(), job)
		if result == nil || result.err != nil {
			b.Fatal("selection was not drawn")
		}
		for _, patch := range result.patches {
			area += patch.pixels.Rect.Dx() * patch.pixels.Rect.Dy()
		}
		i++
	}
	b.ReportMetric(float64(area)/float64(b.N), "pixels/op")
}

// Extend a selection across a fifth line while the previous four lines
// stay selected. Use real page text, raster, mark hashes and Sixel resources.
func BenchmarkSixelMultilineDrag(b *testing.B) {
	in := make(inbox, 256)
	s := New(nil, "pdf", "book.pdf", bytesOpener(testpdf.Book(1).Bytes()), in.post)
	defer s.Close()
	host := ui.NewHost(nil, s)
	host.Resize(150, 40)
	host.Layout()
	s.SetImageGraphics(tea.ImageSixel, 10, 20)
	for s.tiles[tileKey{layout: s.layoutID}] == nil || s.texts[0] == nil {
		s.Apply((<-in).(Msg))
		if s.openErr != nil {
			b.Fatal(s.openErr)
		}
	}
	pt := s.texts[0].text
	start := strings.Index(string(pt.Text), "Line 4")
	if start < 0 {
		b.Fatal("missing fourth line")
	}
	slot := tileKey{layout: s.layoutID}
	s.hasSel = true
	b.ReportAllocs()
	for i := 0; b.Loop(); i++ {
		s.selTo = textPos{0, start + 5 + i%23}
		s.marksVersion++
		job := s.tileJob(0, 0)
		if job == nil {
			b.Fatal("end point did not change")
		}
		result := s.renderer.drawTile(b.Context(), job)
		if result == nil || result.err != nil {
			b.Fatal("selection was not drawn")
		}
		s.tiles[slot] = result
	}
}
