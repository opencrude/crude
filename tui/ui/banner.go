package ui

import (
	"crude/tui/cell"
	"crude/tui/rendering"
	"crude/tui/surface"
)

// bannerDots is the name of the application in square dots. Half a cell is
// about as high as a cell is wide, so two rows of dots make one row of cells.
var bannerDots = [...]string{
	" ####   #####   ##  ##  #####   ###### ",
	"######  ######  ##  ##  ######  ###### ",
	"##  ##  ##  ##  ##  ##  ##  ##  ##     ",
	"##      ######  ##  ##  ##  ##  #####  ",
	"##      #####   ##  ##  ##  ##  #####  ",
	"##  ##  ## ##   ##  ##  ##  ##  ##     ",
	"######  ##  ##  ######  ######  ###### ",
	" ####   ##  ##   ####   #####   ###### ",
}

const (
	// BannerWidth is the width of the wordmark in cells.
	BannerWidth = 38
	// BannerHeight is the height of the wordmark in rows.
	BannerHeight = len(bannerDots) / 2

	// PageWidth is the widest column of a page with the wordmark on top: the
	// start page, the pages before it and the update of the saved data.
	PageWidth = 88
)

// PaintBanner paints the wordmark with its top left corner at (x, y). Every
// page that names the application uses it, so the identity is the same. The
// color goes from a light to the full accent, as in the icon. width is the
// room; a narrower one gets the name as a word.
func PaintBanner(buf *surface.CellBuffer, x, y, width int, tokens *TokenSet, bg cell.Color) {
	if buf == nil || tokens == nil || width <= 0 {
		return
	}
	accent := tokens.Color(ColorAccent)
	if width < BannerWidth {
		buf.WriteString(x, y, rendering.TruncateVisual("Crude", width, "…"), accent, bg, cell.AttrBold)
		return
	}
	page := tokens.Color(ColorBg)
	light := accent.Blend(tokens.Color(ColorFg), .45)
	if cell.RelativeLuminance(page) > .5 {
		light = accent.Blend(page, .4) // a darker ink would be brown
	}
	ink := func(dots int) cell.Color {
		if tokens.Lines() {
			return accent
		}
		return light.Blend(accent, float32(dots)/float32(len(bannerDots)-1))
	}
	for row := range BannerHeight {
		top, bottom := bannerDots[2*row], bannerDots[2*row+1]
		for i := range BannerWidth {
			up, down := top[i] == '#', bottom[i] == '#'
			switch {
			case up && down:
				buf.Set(x+i, y+row, cell.NewCell('▀', ink(2*row), ink(2*row+1), 0))
			case up:
				buf.Set(x+i, y+row, cell.NewCell('▀', ink(2*row), bg, 0))
			case down:
				buf.Set(x+i, y+row, cell.NewCell('▄', ink(2*row+1), bg, 0))
			}
		}
	}
}
