package ui

import (
	"crude/tui/cell"
	"crude/tui/surface"
)

// PaintOutline draws a rounded one-cell border without changing its interior.
func PaintOutline(buf *surface.CellBuffer, panel Rect, tokens *TokenSet, borderFG, bg cell.Color) {
	if panel.W < 2 || panel.H < 2 {
		return
	}
	g := DefaultGlyphsFromTokens(tokens)
	set := func(px, py int, ch rune) {
		buf.Set(panel.X+px, panel.Y+py, cell.NewCell(ch, borderFG, bg, 0))
	}
	set(0, 0, FirstRune(g.CornerTL, '╭'))
	set(panel.W-1, 0, FirstRune(g.CornerTR, '╮'))
	set(0, panel.H-1, FirstRune(g.CornerBL, '╰'))
	set(panel.W-1, panel.H-1, FirstRune(g.CornerBR, '╯'))
	hBorder := FirstRune(g.BorderH, '─')
	vBorder := FirstRune(g.BorderV, '│')
	for col := 1; col < panel.W-1; col++ {
		set(col, 0, hBorder)
		set(col, panel.H-1, hBorder)
	}
	for row := 1; row < panel.H-1; row++ {
		set(0, row, vBorder)
		set(panel.W-1, row, vBorder)
	}
}
