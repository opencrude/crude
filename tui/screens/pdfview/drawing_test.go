package pdfview

import (
	"encoding/json"
	"image"
	"testing"

	tea "charm.land/bubbletea/v2"

	"crude/internal/testpdf"
	"crude/tui/imagepreview"
)

func testDrawingNote(t *testing.T, x, y, w float64) *annotation {
	t.Helper()
	art, err := imagepreview.NewArtwork(t.Context(), `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 100 50"><rect width="100" height="50" fill="#c02020"/></svg>`)
	if err != nil {
		t.Fatal(err)
	}
	width, height := art.Fit(w, 0)
	return &annotation{Kind: drawing, X: x, Y: y, W: width, H: height, SVG: art.SVG, Text: "Red box"}
}

// shownPixel reads the document pixel that the view shows, with patches.
func shownPixel(s *Screen, x, y int) (r, g, b uint8, ok bool) {
	t := s.shownTile(y/s.grid.h, x/s.grid.w)
	if t == nil || t.pixels == nil {
		return 0, 0, 0, false
	}
	at := image.Pt(x%s.grid.w, y%s.grid.h)
	c := t.pixels.RGBAAt(at.X, at.Y)
	for _, p := range t.patches {
		in := at.Sub(image.Pt(p.offset.X*s.layout.cellW, p.offset.Y*s.layout.cellH))
		if in.In(p.pixels.Rect) {
			c = p.pixels.RGBAAt(in.X, in.Y)
		}
	}
	return c.R, c.G, c.B, true
}

func TestDrawingShowsMovesAndUndoes(t *testing.T) {
	for _, protocol := range []tea.ImageProtocol{tea.ImageKitty, tea.ImageSixel} {
		h := mount(t, testpdf.Book(3).Bytes(), 92, 32)
		s := h.s
		s.SetOriginalColors(true)
		s.SetImageGraphics(protocol, 9, 18)
		h.opened()
		h.until("page", h.visibleTilesDrawn)
		n := testDrawingNote(t, 60, 80, 200)
		red := func(x, y float64) bool {
			dx, dy := s.layout.toDoc(0, x, y)
			r, g, b, ok := shownPixel(s, int(dx), int(dy))
			return ok && r > 150 && g < 80 && b < 80
		}
		if red(150, 120) {
			t.Fatal("the page is already red")
		}
		before := s.shownTile(0, 0)
		s.notes.change(nil, n)
		if n.ID == "" || s.shownTile(0, 0) != before {
			t.Fatal("the page went blank while the drawing was prepared")
		}
		h.until("drawing", func() bool { return red(62, 82) && red(150, 120) && red(257, 177) })
		if red(50, 120) || red(270, 120) {
			t.Fatal("the drawing left its box")
		}

		// A click opens the drawing's menu. A drag over it moves the page.
		h.paint()
		dx, dy := s.layout.toDoc(0, 150, 170)
		vx, vy := s.view()
		x, y := s.viewport.X+(int(dx)-vx)/s.layout.cellW, s.viewport.Y+(int(dy)-vy)/s.layout.cellH
		s.texts[0] = &pageText{page: 0} // nothing to select under the pointer
		h.send(tea.MouseClickMsg{X: x, Y: y, Button: tea.MouseLeft})
		res := h.send(tea.MouseReleaseMsg{X: x, Y: y, Button: tea.MouseLeft})
		if res.Action == nil {
			t.Fatal("a click on the drawing did nothing")
		}
		menu := res.Action.Payload.(NotesMenu)
		labels := map[string]func(){}
		for _, section := range menu.Menu.Sections {
			for _, item := range section.Items {
				labels[item.Label] = item.Action
			}
		}
		if labels["Move"] == nil || labels["Delete"] == nil || labels["Rename"] == nil {
			t.Fatalf("menu cannot manage the drawing: %v", labels)
		}
		h.send(tea.MouseClickMsg{X: x, Y: y, Button: tea.MouseLeft})
		h.send(tea.MouseMotionMsg{X: x, Y: y - 2, Button: tea.MouseLeft})
		if res := h.send(tea.MouseReleaseMsg{X: x, Y: y - 2, Button: tea.MouseLeft}); res.Action != nil && res.Action.ID == NotesAction {
			t.Fatal("a drag opened the menu")
		}

		h.until("settled view", func() bool { h.paint(); return h.visibleTilesDrawn() && !s.holdingPages() })
		s.placeNote(drawing, n)
		s.dropNote(s.viewport.X+s.viewport.W/2, s.viewport.Y+s.viewport.H/2)
		moved := s.notes.items[0]
		if moved == n || moved.ID != n.ID || moved.SVG != n.SVG || moved.W != n.W || moved.Text != "Red box" {
			t.Fatalf("a move lost part of the drawing: %+v", moved)
		}
		s.notes.history(false)
		s.notes.history(false)
		h.until("undo", func() bool { return len(s.notes.items) == 0 && h.visibleTilesDrawn() && !red(150, 120) })
	}
}

// Saved data keeps the finished picture, and damaged data is refused.
func TestDrawingSurvivesStorage(t *testing.T) {
	b := &notebook{pages: map[int][]*annotation{}}
	b.name(&annotation{ID: "n7", Kind: bookmark})
	n := testDrawingNote(t, 1, 2, 30)
	b.name(n)
	if n.ID != "n8" || n.art == "" {
		t.Fatalf("identity %q, picture %q", n.ID, n.art)
	}
	data, err := json.Marshal([]*annotation{n})
	if err != nil {
		t.Fatal(err)
	}
	var back []*annotation
	if err := json.Unmarshal(data, &back); err != nil || !back[0].valid() || back[0].SVG != n.SVG || back[0].ID != n.ID {
		t.Fatalf("lost in storage: %v", err)
	}
	for _, bad := range []annotation{{Kind: drawing, SVG: n.SVG}, {Kind: drawing, W: 1, H: 1}, {Kind: comment, SVG: n.SVG}, {Kind: "Other"}} {
		if bad.valid() {
			t.Errorf("accepted %+v", bad.Kind)
		}
	}
}
