package pdfview

import (
	"image/color"
	"testing"

	tea "charm.land/bubbletea/v2"

	"crude/internal/testpdf"
	"crude/tui/rendering"
	"crude/tui/ui"
)

// On a dark theme a page made for white paper takes the pane's background
// and its black text the text color, so the page never flashes white.
// Original colors keep the white paper.
func TestDarkThemePagesTakeThePanesColors(t *testing.T) {
	for _, original := range []bool{false, true} {
		h := mount(t, testpdf.Book(3).Bytes(), 90, 40)
		h.s.SetImageGraphics(tea.ImageKitty, 8, 16)
		h.s.SetOriginalColors(original)
		h.opened()
		h.s.request()
		h.until("tiles", h.visibleTilesDrawn)
		bg := rendering.CellPixelColor(h.s.tokens.Color(ui.ColorBg))
		fg := rendering.CellPixelColor(h.s.tokens.Color(ui.ColorFg))
		page := h.s.layout.pages[0]
		rows, cols := h.s.visibleSpans()
		tile := h.s.shownTile(rows[0].tile, cols[0].tile)
		// A point inside the page's top margin is paper.
		x, y := page.x+page.w/2-cols[0].tile*h.s.grid.w, page.y+4-rows[0].tile*h.s.grid.h
		got := tile.pixels.RGBAAt(x, y)
		want := color.RGBA{255, 255, 255, 255}
		if !original {
			want = bg
		}
		if got != want {
			t.Fatalf("original=%v: paper is %v, want %v", original, got, want)
		}
		// The darkest ink of the page is the text color, or black.
		ink := 0
		for i := 0; i < len(tile.pixels.Pix); i += 4 {
			px := color.RGBA{tile.pixels.Pix[i], tile.pixels.Pix[i+1], tile.pixels.Pix[i+2], 255}
			if !original && px == fg || original && px == (color.RGBA{0, 0, 0, 255}) {
				ink++
			}
		}
		if ink == 0 {
			t.Fatalf("original=%v: no text in the page's ink", original)
		}
		h.s.Close()
	}
}
