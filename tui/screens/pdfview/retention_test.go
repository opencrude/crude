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
			// Compare only the pictures in view. The warm placements next
			// to the view change while nearer rows arrive, and that is not
			// a visible picture that blinks.
			ids := func() map[uint32]bool {
				out := map[uint32]bool{}
				rows, cols := h.s.visibleSpans()
				for _, r := range rows {
					for _, c := range cols {
						if t := h.s.shownTile(r.tile, c.tile); t != nil && t.image != nil {
							out[t.image.ID()] = true
						}
					}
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

// A tile can be asked for again while its picture is on its way, so the
// same tile can arrive twice. The second copy must not replace the shown
// picture, or the terminal uploads and draws that tile again.
func TestRepeatedTileKeepsTheShownPicture(t *testing.T) {
	h := mount(t, testpdf.Book(12).Bytes(), 160, 50)
	h.s.SetImageGraphics(tea.ImageKitty, 10, 20)
	h.opened()
	h.s.request()
	h.until("tiles", h.visibleTilesDrawn)
	rows, cols := h.s.visibleSpans()
	shown := h.s.shownTile(rows[0].tile, cols[0].tile)
	var other *tile
	for _, t := range h.s.tiles {
		if t != shown && t.image != nil && t.image.ID() != shown.image.ID() {
			other = t
			break
		}
	}
	if other == nil {
		t.Fatal("no second drawn tile")
	}
	again := *other
	again.key = shown.key
	bytes := h.s.tileBytes
	if paint, _ := h.s.Apply(Msg{owner: h.s, doc: h.s.doc, tile: &again}); paint {
		t.Fatal("a repeated tile asked for a paint")
	}
	if got := h.s.shownTile(rows[0].tile, cols[0].tile); got != shown {
		t.Fatal("a repeated tile replaced the shown picture")
	}
	if h.s.tileBytes != bytes {
		t.Fatalf("tile bytes %d, want %d", h.s.tileBytes, bytes)
	}
}
