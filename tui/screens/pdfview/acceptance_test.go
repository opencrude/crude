package pdfview

import (
	"bytes"
	"context"
	"image"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"

	"crude/internal/testpdf"
	"crude/tui/pdfdoc"
)

func TestRecoveredScanHasPixelsWithoutTextAndPans(t *testing.T) {
	t.Setenv("PATH", t.TempDir())
	h := mount(t, testpdf.Scan(), 60, 20)
	h.s.SetImageGraphics(tea.ImageKitty, 8, 16)
	h.opened()
	if h.s.openErr != nil {
		t.Fatal(h.s.openErr)
	}
	h.until("image-only page", func() bool { return h.visibleTilesDrawn() && h.s.texts[0] != nil })
	tile := h.s.shownTile(0, 0)
	if tile.err != nil || tile.image == nil {
		t.Fatalf("missing scan: %v", tile.err)
	}
	if c := tile.pixels.RGBAAt(60, 40); c.R < 200 || c.B > 40 {
		t.Fatalf("missing red region of scan: %v", c)
	}
	if c := tile.pixels.RGBAAt(390, 40); c.B < 200 || c.R > 40 {
		t.Fatalf("missing blue region of scan: %v", c)
	}
	h.send(tea.MouseClickMsg{X: 19, Y: 13, Button: tea.MouseLeft})
	h.send(tea.MouseMotionMsg{X: 19, Y: 8, Button: tea.MouseLeft})
	h.send(tea.MouseReleaseMsg{X: 19, Y: 8, Button: tea.MouseLeft})
	if h.s.scrollY <= 0 || h.s.hasSel {
		t.Fatal("drag on a scan must pan instead of selecting invisible text")
	}
	h.key("ctrl+f")
	h.typeText("invoice")
	h.until("scan search", func() bool { return h.s.searchDone })
	if !strings.Contains(screenText(h.paint()), "No searchable text") {
		t.Fatal("search implied that the words were not in the scan")
	}
}

func TestRasterReuseAndReplacement(t *testing.T) {
	l := NewLibrary()
	defer l.Close()
	open := func(src []byte) (*pdfdoc.Document, *renderer) {
		doc, key, err := l.open(t.Context(), bytes.NewReader(src), "")
		if err != nil {
			t.Fatal(err)
		}
		r := newRenderer(&Screen{library: l}, doc, nil, key)
		t.Cleanup(doc.Close)
		t.Cleanup(r.close)
		return doc, r
	}
	data := testpdf.Scan()
	a, r := open(data)
	rect := image.Rect(0, 0, 200, 240)
	job := &tileJob{pages: []pagePart{{0, rect}}, rect: rect, scale: 1, protocol: tea.ImageKitty}
	first := r.drawTile(t.Context(), job)
	if first.err != nil || first.image == nil {
		t.Fatalf("first tile: %v", first.err)
	}
	b, other := open(bytes.Clone(data))
	a.Close()
	job.key.layout++
	second := other.drawTile(t.Context(), job)
	if a.Snapshot != b.Snapshot || second.pixels != first.pixels || second.image.ID() == first.image.ID() {
		t.Fatal("identical content must share parse and pixels, not placement IDs")
	}
	job.protocol = tea.ImageSixel
	if tile := other.drawTile(t.Context(), job); tile.pixels != first.pixels || !tile.image.Supports(tea.ImageSixel) {
		t.Fatal("protocol handoff rasterized the page again")
	}
	job.scale = 0.5
	if tile := other.drawTile(t.Context(), job); tile.pixels == first.pixels {
		t.Fatal("scale change retained stale pixels")
	}
	job.scale = 1
	changed := bytes.Replace(data, []byte("FF0000"), []byte("00FF00"), 1)
	_, next := open(changed)
	replaced := next.drawTile(t.Context(), job)
	if c := replaced.pixels.RGBAAt(30, 40); c.G < 200 || c.R > 50 || replaced.pixels == first.pixels {
		t.Fatalf("same-length rewrite returned the old pixels: %v", c)
	}
}

func TestJumpMeasuresDistantRotatedPage(t *testing.T) {
	book := testpdf.Book(250)
	book.Pages[199].Rotate = 90
	h := mount(t, book.Bytes(), 90, 25)
	h.opened()
	if h.s.openErr != nil {
		t.Fatal(h.s.openErr)
	}
	if h.s.info.Pages[199].W != 0 {
		t.Fatal("opening visited offscreen pages")
	}
	h.typeText("210")
	h.send(tea.KeyPressMsg{Code: tea.KeyLeft})
	h.key("backspace")
	h.key("0")
	h.key("enter")
	h.until("page 200", func() bool { return h.s.info.Pages[199].W != 0 && h.visibleTilesDrawn() })
	if p := h.s.info.Pages[199]; p.W != 792 || p.H != 612 || !strings.Contains(h.s.Status(), "Page 200 of 250") {
		t.Fatalf("wrong page: %+v %s", p, h.s.Status())
	}
	if h.s.info.Pages[96].W != 0 {
		t.Fatal("jump read the intervening pages")
	}
}

func TestSupersededOpenCancelsSource(t *testing.T) {
	started, stopped := make(chan struct{}), make(chan struct{})
	in := make(inbox, 128)
	s := New(nil, "reader", "test.pdf", func(ctx context.Context) (pdfdoc.Source, func(), error) {
		close(started)
		<-ctx.Done()
		close(stopped)
		return nil, nil, ctx.Err()
	}, in.post)
	defer s.Close()
	<-started
	s.Reload(bytesOpener(testpdf.Book(2).Bytes()))
	select {
	case <-stopped:
	case <-time.After(2 * time.Second):
		t.Fatal("reload left the original read blocked")
	}
}

func TestDistantPrintedLabelAndTextSelection(t *testing.T) {
	book := testpdf.Book(100)
	book.Labels = 95
	h := mount(t, book.Bytes(), 58, 22)
	h.opened()
	h.typeText(":lxxx")
	h.key("enter")
	h.until("printed page label", func() bool { return strings.Contains(screenText(h.paint()), "Chapter 80") })
	h.key("ctrl+f")
	h.typeText("quick")
	h.until("text selection", func() bool { return h.s.selectedText() == "quick" })
	x, y := h.s.viewport.X+2, h.s.viewport.Y+2
	text, clearSelection := h.host.SelectionForCopyAt(x, y)
	if text != "quick" || clearSelection == nil || !clearSelection() || h.s.HasActiveSelection() {
		t.Fatal("the shared Copy selection action did not clear the text selection")
	}
}

func TestFindWhileOpeningAndTouchControls(t *testing.T) {
	h := mount(t, testpdf.Book(2).Bytes(), 42, 18)
	h.key("ctrl+f")
	h.typeText("quick")
	if !h.s.finding || h.s.find.Value() != "quick" {
		t.Fatal("the PDF lost the query during open")
	}
	h.opened()
	h.until("first result", func() bool { return h.s.current == 0 })
	h.paint()
	for _, button := range []struct {
		id   string
		x, y int
	}{
		{"submit", h.s.submit.Bounds().X, h.s.submit.Bounds().Y},
		{"back", h.s.back.Bounds().X, h.s.back.Bounds().Y},
	} {
		h.send(tea.MouseClickMsg{X: button.x + 1, Y: button.y, Button: tea.MouseLeft})
		h.send(tea.MouseReleaseMsg{X: button.x + 1, Y: button.y, Button: tea.MouseLeft})
		if button.id == "submit" && h.s.current != 1 {
			t.Fatal("tap did not advance to the next result")
		}
	}
	if h.s.finding {
		t.Fatal("tap did not close the search")
	}
}

func TestLongOutlineOpensProgressivelyAndRejectsLateEntries(t *testing.T) {
	h := mount(t, testpdf.Book(240).Bytes(), 90, 28)
	h.opened()
	old := h.s.doc
	if !h.s.info.MoreOutline || len(h.s.info.Outline) != pdfdoc.PageWindow {
		t.Fatal("open waited for the entire outline")
	}
	h.key("o")
	h.key("j")
	if got := screenText(h.paint()); !strings.Contains(got, "Chapter 11") || !strings.Contains(got, "Reading more") {
		t.Fatal(got)
	}
	h.until("all bookmarks", func() bool { return !h.s.info.MoreOutline })
	if len(h.s.info.Outline) != 24 || h.s.outlineSel != 1 || !h.s.outlineOpen {
		t.Fatal("loading reset the selection or lost bookmarks")
	}
	h.key("G")
	h.key("enter")
	if h.s.outlineOpen || !strings.Contains(h.s.Status(), "Page 231 of 240") {
		t.Fatalf("distant bookmark: %s", h.s.Status())
	}
	h.s.Reload(bytesOpener(testpdf.Book(120).Bytes()))
	h.opened()
	if changed, _ := h.s.Apply(Msg{owner: h.s, doc: old, outline: &outlineResult{entries: []pdfdoc.OutlineItem{{Title: "obsolete"}}}}); changed || !h.s.info.MoreOutline {
		t.Fatal("late outline replaced the new document")
	}
	h.until("new bookmarks", func() bool { return !h.s.info.MoreOutline })
	if len(h.s.info.Outline) != 12 || h.s.info.Outline[11].Title != "Chapter 111" {
		t.Fatal("wrong replacement outline")
	}
}

func BenchmarkReopenPDF(b *testing.B) {
	l := NewLibrary()
	defer l.Close()
	data := testpdf.Book(100).Bytes()
	initial, _, err := l.open(b.Context(), bytes.NewReader(data), "")
	if err != nil {
		b.Fatal(err)
	}
	initial.Close()
	for b.Loop() {
		doc, _, err := l.open(b.Context(), bytes.NewReader(data), "")
		if err != nil {
			b.Fatal(err)
		}
		doc.Close()
	}
}
