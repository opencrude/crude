package ui

import (
	"strings"

	"crude/tui/cell"
	"crude/tui/rendering"
	"crude/tui/surface"
)

// MatchCode is the short code that two screens show for a person to compare:
// a few pictures, each with its name, because two devices draw the same
// picture differently.
type MatchCode struct {
	Symbols, Names []string
	// Large draws the pictures at twice the size, in a terminal that can.
	Large bool
}

const (
	matchTileWidth = 11 // the longest name inside its tile
	matchMaxTile   = 14
	matchTileGap   = 1
	fullTextSize   = 15 // a glyph over two rows (cell.Cell.TextSize)
)

// MatchCodeWidth is the least width that shows count pictures as tiles, each
// with its name.
func MatchCodeWidth(count int) int { return count*(matchTileWidth+matchTileGap) - matchTileGap }

// Empty reports a code with nothing to compare.
func (m MatchCode) Empty() bool { return len(m.Symbols) == 0 }

func (m MatchCode) pictureRows() int {
	if m.Large {
		return 2
	}
	return 1
}

// tiles reports whether each name fits below its picture.
func (m MatchCode) tiles(width int) bool {
	return len(m.Names) == len(m.Symbols) && width >= MatchCodeWidth(len(m.Symbols))
}

func (m MatchCode) nameLines(width int) []string {
	return rendering.WordWrap(strings.Join(m.Names, ", "), max(1, width))
}

// Rows is the height of the code at a width.
func (m MatchCode) Rows(width int) int {
	if m.Empty() {
		return 0
	}
	if m.tiles(width) {
		return m.pictureRows() + 3 // the name and a row of the tile around them
	}
	return m.pictureRows() + len(m.nameLines(width))
}

// Paint draws the code from the left edge of r, in order: tiles with the
// picture above its name, or in a narrow place the pictures and then the names.
func (m MatchCode) Paint(buf *surface.CellBuffer, x, y int, r Rect, tokens *TokenSet, bg cell.Color) {
	if m.Empty() || r.Empty() {
		return
	}
	fg, muted := tokens.Color(ColorFg), tokens.Color(ColorMuted)
	x, y = x+r.X, y+r.Y
	picture := func(x, y int, symbol string, bg cell.Color) {
		if m.Large {
			paintLargeGlyph(buf, x, y, symbol, fg, bg)
		} else {
			buf.WriteString(x, y, symbol, fg, bg, 0)
		}
	}
	if m.tiles(r.W) && r.H >= m.Rows(r.W) {
		tile, fill := min(matchMaxTile, (r.W+matchTileGap)/len(m.Symbols)-matchTileGap), FilterSurface(tokens)
		for i, symbol := range m.Symbols {
			left, w := x+i*(tile+matchTileGap), rendering.VisibleWidth(symbol)*m.pictureRows()
			FillRect(buf, 0, 0, Rect{X: left, Y: y, W: tile, H: m.Rows(r.W)}, cell.BlankCell(fill))
			picture(left+(tile-w)/2, y+1, symbol, fill)
			name := rendering.TruncateVisual(m.Names[i], tile, "…")
			buf.WriteString(left+(tile-rendering.VisibleWidth(name))/2, y+1+m.pictureRows(), name, muted, fill, 0)
		}
		return
	}
	step := min(6, r.W/len(m.Symbols))
	if m.Large && r.H < 2 {
		return
	}
	for i, symbol := range m.Symbols {
		picture(x+i*step, y, symbol, bg)
	}
	for i, line := range m.nameLines(r.W) {
		if row := m.pictureRows() + i; row < r.H {
			buf.WriteString(x, y+row, line, muted, bg, 0)
		}
	}
}

// paintLargeGlyph writes one grapheme over two rows and twice its columns.
func paintLargeGlyph(buf *surface.CellBuffer, x, y int, text string, fg, bg cell.Color) {
	w := rendering.VisibleWidth(text)
	glyph := cell.NewClusterCell(text, w, fg, bg, 0)
	glyph.TextSize = fullTextSize
	buf.Set(x, y, glyph)
	fill := cell.BlankCell(bg)
	fill.TextSize = cell.TextFill
	for i := range 2 * w {
		if i >= w {
			buf.Set(x+i, y, fill)
		}
		buf.Set(x+i, y+1, fill)
	}
}
