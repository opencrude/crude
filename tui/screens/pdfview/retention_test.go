package pdfview

import (
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"

	"crude/internal/testpdf"
)

// A settled view on a high-density terminal keeps the pictures it shows.
// The prefetched rows around the view once pushed the visible tiles out of
// the pane's budget, so each frame drew and uploaded them again: the
// pictures blinked without end.
func TestSettledViewKeepsItsPicturesOnLargeCells(t *testing.T) {
	for _, tc := range []struct {
		name         string
		cellW, cellH int
		zoom         int
	}{
		{"hidpi", 18, 36, 0},
		{"zoomed", 10, 20, 3},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := mount(t, testpdf.Book(12).Bytes(), 160, 50)
			h.s.SetImageGraphics(tea.ImageKitty, tc.cellW, tc.cellH)
			h.opened()
			for range tc.zoom {
				h.key("+")
			}
			h.s.request()
			h.until("tiles", h.visibleTilesDrawn)
			ids := func() map[uint32]bool {
				out := map[uint32]bool{}
				for _, p := range h.s.AppendImagePlacements(nil) {
					out[p.Image.ID()] = true
				}
				return out
			}
			// Let the prefetch finish, then run frames: layout, request and
			// paint, as the shell does, applying everything that arrives.
			deadline := time.Now().Add(3 * time.Second)
			settled := ids()
			delivered := 0
			for time.Now().Before(deadline) {
				h.host.Layout()
				h.paint()
				select {
				case msg := <-h.in:
					if m, ok := msg.(Msg); ok {
						if m.tile != nil {
							delivered++
						}
						_, cmd := h.s.Apply(m)
						h.run(cmd)
					}
				case <-time.After(40 * time.Millisecond):
				}
			}
			before := ids()
			for id := range settled {
				if !before[id] {
					t.Fatalf("a visible picture was replaced after it was drawn (%d tiles delivered)", delivered)
				}
			}
			// Once settled, frames ask for nothing new.
			delivered = 0
			for range 30 {
				h.host.Layout()
				h.paint()
				select {
				case msg := <-h.in:
					if m, ok := msg.(Msg); ok && m.tile != nil {
						delivered++
						_, cmd := h.s.Apply(m)
						h.run(cmd)
					}
				case <-time.After(20 * time.Millisecond):
				}
			}
			if delivered != 0 {
				t.Fatalf("a settled view drew %d tiles again", delivered)
			}
			if !h.visibleTilesDrawn() {
				t.Fatal("visible tiles are missing")
			}
		})
	}
}
