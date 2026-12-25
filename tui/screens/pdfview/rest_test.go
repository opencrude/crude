package pdfview

import (
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"

	"crude/internal/testpdf"
	"crude/tui/ui"
)

// A busy shell draws many frames while finished tiles wait for it. Each frame
// asks for what is missing, but nothing is drawn twice.
func TestFramesDoNotOrderTilesThatAreOnTheirWay(t *testing.T) {
	h := mount(t, testpdf.Book(12).Bytes(), 160, 50)
	h.s.SetImageGraphics(tea.ImageKitty, 10, 20)
	h.opened()
	var waiting []Msg
	seen := map[any]int{}
	quiet := time.Now()
	for time.Since(quiet) < 400*time.Millisecond {
		h.s.request() // a frame
		select {
		case msg := <-h.in:
			if m, ok := msg.(Msg); ok && m.job != nil {
				if seen[m.job]++; seen[m.job] > 1 {
					t.Fatalf("%v was made %d times for one view", m.job, seen[m.job])
				}
				waiting, quiet = append(waiting, m), time.Now()
			}
		case <-time.After(time.Millisecond):
		}
	}
	if len(waiting) == 0 {
		t.Fatal("no tiles")
	}
	for _, m := range waiting {
		h.s.Apply(m)
	}
	h.until("the page", h.visibleTilesDrawn)
}

// A view that has what it wants rests, wherever the reader went before. It does
// not drop a tile to keep its budget and order the same one again.
func TestAPageThatIsDrawnStaysDrawn(t *testing.T) {
	h := mount(t, testpdf.Book(30).Bytes(), 200, 58)
	h.s.SetImageGraphics(tea.ImageKitty, 12, 26)
	h.opened()
	rows, _ := h.s.visibleSpans()
	for i, y := range []float64{900, 1800, 2700, 1500, 5200, 4300, 0, 2600} {
		h.s.scrollTo(0, y, false)
		h.s.request()
		h.until("the page", h.visibleTilesDrawn)
		h.drain()
		made := 0
		for range 40 { // frames without an input
			h.s.request()
			select {
			case msg := <-h.in:
				if m, ok := msg.(Msg); ok {
					made++
					h.s.Apply(m)
				}
			case <-time.After(5 * time.Millisecond):
			}
		}
		if made > 0 {
			t.Fatalf("place %d, %d tile rows in view: a drawn page made %d more pictures", i, len(rows), made)
		}
		if most := tileBudget + 2*h.s.tileCost(); h.s.PictureBytes() > most {
			t.Fatalf("the pane keeps %d MB", h.s.PictureBytes()>>20)
		}
	}
}

// A view that nobody sees gives its pictures back and draws them again when it
// is on the screen, at the same place and with the same selection.
func TestARestingViewComesBackAsItWas(t *testing.T) {
	h := mount(t, testpdf.Book(12).Bytes(), 100, 40)
	h.s.SetImageGraphics(tea.ImageKitty, 8, 16)
	h.opened()
	h.until("the text", func() bool { return h.s.texts[0] != nil && h.visibleTilesDrawn() })
	h.s.zoomTo(h.s.scale*1.5, 10, 10)
	h.s.scrollTo(0, 700, false)
	h.s.selFrom, h.s.selTo, h.s.hasSel = textPos{0, 2}, textPos{0, 9}, true
	h.s.moved()
	h.until("the pages", h.visibleTilesDrawn)
	x, y, scale := h.s.scrollX, h.s.scrollY, h.s.scale
	h.s.Rest()
	h.drain()
	if h.s.PictureBytes() != 0 || len(h.s.AppendImagePlacements(nil)) != 0 {
		t.Fatalf("a resting view keeps %d bytes and %d pictures", h.s.PictureBytes(), len(h.s.AppendImagePlacements(nil)))
	}
	h.s.Show()
	h.until("the pages again", h.visibleTilesDrawn)
	if h.s.scrollX != x || h.s.scrollY != y || h.s.scale != scale || !h.s.hasSel {
		t.Fatal("the view came back at another place")
	}
}

// phoneBook is a PDF on the page of a browser on a phone.
func phoneBook(t *testing.T) *harness {
	h := mount(t, testpdf.Book(12).Bytes(), 45, 34)
	h.s.SetImageGraphics(tea.ImageKitty, 23, 42)
	h.host.SetPhoneScreen(true)
	h.host.SetCoarsePointer(true)
	h.host.SetViewer(true)
	h.host.Layout()
	h.opened()
	h.until("the pages", h.visibleTilesDrawn)
	h.paint()
	h.s.AppendImagePlacements(nil)
	return h
}

// under is the place on a page, in points, under a cell of the view as the
// screen shows it.
func (h *harness) under(x, y float64) (page int, px, py float64) {
	vx, vy := h.s.view()
	page, px, py, _ = h.s.layout.toPage(float64(vx)+x*float64(h.s.layout.cellW), float64(vy)+y*float64(h.s.layout.cellH))
	return page, px, py
}

// What was between two fingers when they came down is between them when they
// let go, at any size, with the fingers moved too. Only an edge stops it.
func TestAPinchEndsWhereTheFingersAre(t *testing.T) {
	h := phoneBook(t)
	s := h.s
	s.scrollTo(0, 1500, false)
	s.moved()
	s.TouchSettled()
	for _, step := range []struct{ factor, x, y, columns, rows float64 }{
		{2.4, 20.3, 12.7, -3.2, 2.6}, {1.6, 31.1, 20.2, 4.4, -6.1}, {.7, 12.5, 9.5, 2.5, 3.5}, {1, 20, 15, -4.3, 5.7},
	} {
		page, px, py := h.under(step.x-float64(s.viewport.X), step.y-float64(s.viewport.Y))
		s.TouchPinch(step.factor, step.x, step.y, step.columns, step.rows)
		s.TouchSettled()
		at, qx, qy := h.under(step.x+step.columns-float64(s.viewport.X), step.y+step.rows-float64(s.viewport.Y))
		// A view shows whole cells: half of one each way.
		if dx, dy := (qx-px)*s.scale, (qy-py)*s.scale; at != page || dx > 12 || dx < -12 || dy > 22 || dy < -22 {
			t.Fatalf("%+v: page %d (%.1f, %.1f) became page %d (%.1f, %.1f), %.1f by %.1f pixels away", step, page, px, py, at, qx, qy, dx, dy)
		}
	}
	// Near the width of the view a zoom ends on it.
	s.TouchPinch(s.widthScale()*1.03/s.scale, 20, 15, 0, 0)
	if !s.TouchSettled() || s.mode != fitWidth || s.scale != s.widthScale() {
		t.Fatalf("a zoom to 103%% of the width stays at %.3f of %.3f", s.scale, s.widthScale())
	}
}

// The viewer knows every picture that it has and where it lies. A look at
// another place brings the pictures of that place and moves nothing.
func TestAPlaneHasThePicturesThatFingersNeed(t *testing.T) {
	h := phoneBook(t)
	s := h.s
	s.TouchPinch(2, 20, 15, 0, 0)
	s.TouchSettled()
	h.until("the zoomed pages", h.visibleTilesDrawn)
	frame := func() ui.TouchPlane {
		h.paint()
		s.AppendImagePlacements(nil)
		p, ok := s.TouchPlane()
		if !ok {
			t.Fatal("no plane")
		}
		return p
	}
	covers := func(p ui.TouchPlane, x, y, w, h float64) bool {
		for py := y + .5; py < min(y+h, p.H); py++ {
			for px := x + .5; px < min(x+w, p.W); px++ {
				found := false
				for _, pic := range p.Pictures {
					found = found || px >= pic.X && px < pic.X+pic.W && py >= pic.Y && py < pic.Y+pic.H
				}
				if !found {
					return false
				}
			}
		}
		return true
	}
	p := frame()
	if !p.Ready || !covers(p, p.X, p.Y, float64(s.viewport.W), float64(s.viewport.H)) {
		t.Fatalf("the view is not on the plane: ready %v, %d pictures", p.Ready, len(p.Pictures))
	}
	x, y := s.scrollX, s.scrollY
	const columns, rows = 14, -30
	s.TouchLook(1, 20, 15, columns, rows)
	want := func(p ui.TouchPlane) bool {
		return covers(p, max(0, p.X-columns), p.Y-rows, float64(s.viewport.W), float64(s.viewport.H))
	}
	h.until("the pictures of the look", func() bool { return want(frame()) })
	if s.scrollX != x || s.scrollY != y {
		t.Fatal("a look moved the pages")
	}
	if s.PictureBytes() > s.budget()+2*s.tileCost() {
		t.Fatalf("a look keeps %d MB", s.PictureBytes()>>20)
	}
	// A smaller size shows more pages, so the look gets more of them.
	before := len(frame().Pictures)
	s.TouchLook(.4, 20, 15, 0, 0)
	h.until("the pages around", func() bool { return len(frame().Pictures) > before })
}
