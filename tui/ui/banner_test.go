package ui

import (
	"strings"
	"testing"

	"crude/tui/cell"
	"crude/tui/surface"
	"crude/tui/theme"
)

// The wordmark is the name in dots, from a light to the full accent.
func TestPaintBannerShowsTheName(t *testing.T) {
	tokens := NewTokenSet(theme.DefaultDark())
	buf := surface.NewCellBuffer(60, BannerHeight)
	PaintBanner(buf, 0, 0, 60, tokens, cell.NoColor)
	want := [BannerHeight]string{
		"▄████▄  █████▄  ██  ██  █████▄  ██████",
		"██  ▀▀  ██▄▄██  ██  ██  ██  ██  ██▄▄▄",
		"██  ▄▄  ██▀██   ██  ██  ██  ██  ██▀▀▀",
		"▀████▀  ██  ██  ▀████▀  █████▀  ██████",
	}
	for y := range BannerHeight {
		var got strings.Builder
		for x := range 60 {
			c := buf.Get(x, y)
			switch {
			case c.Char == '▀' && c.BG != cell.NoColor:
				got.WriteRune('█') // both halves are ink
			case c.Char == 0:
				got.WriteRune(' ')
			default:
				got.WriteRune(c.Char)
			}
		}
		if row := strings.TrimRight(got.String(), " "); row != want[y] {
			t.Errorf("row %d = %q, want %q", y, row, want[y])
		}
	}
	accent := tokens.Color(ColorAccent)
	if first, last := buf.Get(2, 0), buf.Get(2, BannerHeight-1); first.FG == accent || last.BG != accent && last.FG != accent {
		t.Errorf("the color does not go to the full accent: %+v, %+v", first, last)
	}
}

// A narrow page has no half of a mark: it names Crude in words.
func TestPaintBannerNamesCrudeInWordsWhenNarrow(t *testing.T) {
	tokens := NewTokenSet(theme.DefaultDark())
	buf := surface.NewCellBuffer(40, BannerHeight)
	PaintBanner(buf, 0, 0, BannerWidth-1, tokens, cell.NoColor)
	var got strings.Builder
	for _, c := range buf.Cells() {
		if c.Char != 0 && c.Char != ' ' {
			got.WriteRune(c.Char)
		}
	}
	if got.String() != "Crude" {
		t.Fatalf("a narrow page shows %q", got.String())
	}
}

func TestPaintBannerSkipsEmptyGeometry(t *testing.T) {
	tokens := NewTokenSet(theme.DefaultDark())
	buf := surface.NewCellBuffer(20, BannerHeight)
	PaintBanner(buf, 0, 0, 0, tokens, cell.NoColor)
	PaintBanner(nil, 0, 0, 20, tokens, cell.NoColor)
	for _, c := range buf.Cells() {
		if c.Char != 0 && c.Char != ' ' {
			t.Fatalf("empty geometry painted %q", string(c.Char))
		}
	}
}
