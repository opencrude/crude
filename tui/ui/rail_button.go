package ui

import (
	"crude/tui/cell"
	"crude/tui/fileicons"
	"crude/tui/rendering"
	"crude/tui/surface"
)

// RailColumns is the width of a rail button. It is odd, so an icon of one cell
// stands exactly in the middle, with room for the ring of the Errand star.
const RailColumns = 5

// RailIconColumn is the common glyph origin for destinations and rail tools.
const RailIconColumn = RailColumns / 2

// tileEdges are the cells of a tile, row by row: its left cell, the cells
// between and its right cell. The narrow tile ends in the middle of the last
// cell and the wide one at its end.
var tileEdges = [2][3][3]string{
	{{"▗", "▄", "▖"}, {"▐", " ", "▌"}, {"▝", "▀", "▘"}},
	{{"▗", "▄", "▄"}, {"▐", " ", " "}, {"▝", "▀", "▀"}},
}

// PaintTile fills the button r with fill and leaves half a cell of space around
// it, so that three rows of a rail read as one square. behind is the color
// around it. Without the icon font, or in another size, the tile is the whole
// button: such a terminal can lack the quarter blocks.
//
// Most fonts draw an icon wider than its cell, to the right. The wide tile has
// its middle under such an icon. A font that keeps icons inside one cell gets
// the narrow tile.
func PaintTile(buf *surface.CellBuffer, ox, oy int, r Rect, fill, behind cell.Color, icons bool) {
	if !icons || r.H != 3 || r.W < 3 {
		FillRect(buf, ox, oy, r, cell.BlankCell(fill))
		return
	}
	shape := tileEdges[1]
	if center := fileicons.RailIconCenter(); center > 0 && center < .62 {
		shape = tileEdges[0]
	}
	put := func(x, y int, glyph string) {
		if glyph == " " {
			buf.Set(x, y, cell.BlankCell(fill))
		} else {
			buf.WriteString(x, y, glyph, fill, behind, 0)
		}
	}
	for row, edge := range shape {
		put(ox+r.X, oy+r.Y+row, edge[0])
		for x := 1; x < r.W-1; x++ {
			put(ox+r.X+x, oy+r.Y+row, edge[1])
		}
		put(ox+r.X+r.W-1, oy+r.Y+row, edge[2])
	}
}

// RailButton is a navigation button of three rows with its icon in the middle.
// The open view has a tile behind its icon, and a count stands in the top
// corner, never in a cell of the icon. It uses ordinary Button activation and
// Host focus and hover.
type RailButton struct {
	*Button
	icon, badge string
	active      bool
	open        bool
}

// NewRailButton creates a navigation button with a separate readable label.
func NewRailButton(id ComponentID, label, action string) *RailButton {
	return &RailButton{Button: NewButton(id, label, action)}
}

// SetDisplay sets the view's visual state without changing the action.
func (b *RailButton) SetDisplay(icon, badge string, active, open bool) {
	b.icon, b.badge, b.active, b.open = icon, badge, active, open
	b.SetSelected(active && open)
}

// Paint draws the tile, the icon and the count.
func (b *RailButton) Paint(buf *surface.CellBuffer, ox, oy int, ctx PaintContext) {
	r := b.Bounds()
	if r.Empty() {
		return
	}
	t := b.tokenSet()
	behind := t.Color(ColorBg)
	bg, fg := behind, t.Color(ColorMuted)
	FillRect(buf, ox, oy, r, cell.BlankCell(behind))
	switch state := ResolveControlState(false, ctx.Focused, false, false, ctx.Hovered); {
	case state == StateFocused:
		bg = t.Color(ColorSelection)
		fg = cell.ContrastInk(bg)
	case b.active && b.open:
		bg, fg = t.Color(ColorHover), t.Color(ColorAccent)
	case state == StateHovered:
		bg, fg = behind.Blend(t.Color(ColorHover), .6), t.Color(ColorFg)
	case b.active:
		fg = t.Color(ColorFg)
	}
	if !bg.Equal(behind) {
		PaintTile(buf, ox, oy, r, bg, behind, t.NerdFont())
	}
	x, y := ox+r.X, oy+r.Y
	column := min(RailIconColumn, max(0, r.W/2))
	buf.WriteString(x+column, y+r.H/2, rendering.TruncateVisual(b.icon, r.W-column, ""), fg, bg, 0)
	if width := rendering.VisibleWidth(b.badge); width > 0 && width <= r.W && r.H > 1 {
		buf.WriteString(x+r.W-width, y, b.badge, t.Color(ColorAccent), behind, cell.AttrBold)
	}
}
