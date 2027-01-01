package ui

import (
	"crude/tui/cell"
	"crude/tui/fileicons"
	"crude/tui/rendering"
	"crude/tui/surface"
)

// RailColumns is the width of a rail button. The icon starts in the middle
// column, and most fonts draw it one and a half cells wide, so it stands in the
// middle of the rail between the edge of the window and the border.
const RailColumns = 5

// RailIconColumn is the common glyph origin for destinations and rail tools.
const RailIconColumn = RailColumns / 2

// RailStride is the distance between two icons of a rail: the row of the icon
// and one row of space.
const RailStride = 2

// RailButton is a navigation button: its icon and nothing else. A count has no
// room beside it, and the view that it opens says the number. Accent ink marks
// the open view, as in a tab bar. A rail has no fill and no edge mark. It uses
// ordinary Button activation and Host focus and hover.
type RailButton struct {
	*Button
	icon    string
	iconRow int
	shift   int
	active  bool
	open    bool
	ink     SemanticColor
}

// NewRailButton creates a navigation button with a separate readable label.
func NewRailButton(id ComponentID, label, action string) *RailButton {
	return &RailButton{Button: NewButton(id, label, action), ink: ColorMuted}
}

// SetDisplay sets the view's visual state without changing the action.
func (b *RailButton) SetDisplay(icon string, active, open bool) {
	b.icon, b.active, b.open = icon, active, open
	b.SetSelected(active && open)
}

// SetInk sets the ink of the icon at rest. It is quiet at first.
func (b *RailButton) SetInk(role SemanticColor) { b.ink = role }

// SetIconRow moves the icon down in the button. The last button of a rail has
// its icon on the last row and takes the clicks of the row above it.
func (b *RailButton) SetIconRow(row int) { b.iconRow = row }

// Tooltip names the button, which shows no word (TooltipSource).
func (b *RailButton) Tooltip() (string, Rect, bool) {
	r := b.Bounds()
	return b.label, Rect{W: r.W, H: r.H}, !r.Empty()
}

// SetShift moves the icon to the right, on a rail whose terminal keeps blank
// room beside it.
func (b *RailButton) SetShift(columns int) { b.shift = columns }

// Paint draws the icon.
func (b *RailButton) Paint(buf *surface.CellBuffer, ox, oy int, ctx PaintContext) {
	r := b.Bounds()
	if r.Empty() {
		return
	}
	t := b.tokenSet()
	bg, fg, attr := t.Color(ColorBg), t.Color(b.ink), cell.Attrs(0)
	switch {
	case ctx.Focused:
		bg = t.Color(ColorSelection)
		fg, attr = cell.ContrastInk(bg), cell.AttrUnderline
	case b.active && b.open:
		fg = t.Color(ColorAccent)
	case b.active, ctx.Hovered:
		fg = t.Color(ColorFg)
	}
	x, y := ox+r.X, oy+r.Y+min(b.iconRow, r.H-1)
	if ctx.Focused {
		FillRect(buf, x, y, Rect{W: r.W, H: 1}, cell.BlankCell(bg))
	}
	column := b.iconColumn()
	buf.WriteString(x+column, y, rendering.TruncateVisual(b.icon, r.W-column, ""), fg, bg, attr)
}

// iconColumn is the first column of the icon in the button.
func (b *RailButton) iconColumn() int {
	r := b.Bounds()
	column := min(RailIconColumn, max(0, r.W/2))
	if logo := rendering.VisibleWidth(b.icon); logo > 1 {
		column = max(0, (r.W-logo+1)/2)
	}
	return column + b.shift
}

// meterColumns is the width of the line of PaintMeter: a logo, or an icon that
// the font draws over the next cell.
const meterColumns = 2

// lowMeter is the percentage at which a meter warns.
const lowMeter = 20

// PaintMeter draws a thin line on row y of buf below the icon: percent of it in
// the ink of the icon, the rest quiet. A cell that is used in part has an ink
// between the two.
func (b *RailButton) PaintMeter(buf *surface.CellBuffer, ox, y, percent int) {
	t := b.tokenSet()
	bg, track, ink := t.Color(ColorBg), t.Color(ColorBorder), t.Color(b.ink)
	switch {
	case percent <= 0:
		track = t.Color(ColorError)
	case percent <= lowMeter:
		ink = t.Color(ColorWarning)
	}
	PaintMeter(buf, ox+b.Bounds().X+b.iconColumn(), y, meterColumns, percent, ink, track, bg, t)
}

// PaintMeter fills a fraction of a thin track, blending the last partial cell.
// Below an icon the line is at the top of its row, and beside text it is in the
// middle, as a progress bar is.
func PaintMeter(buf *surface.CellBuffer, x, y, width, percent int, ink, track, bg cell.Color, t *TokenSet) {
	for i := range width {
		part, line := min(1, max(0, float32(percent*width-i*100)/100)), t.Glyphs().ProgressBar
		switch {
		case width != meterColumns:
		case t.CrudeFont():
			line = string(fileicons.MeterCell(i))
		default:
			line = "▔"
		}
		buf.WriteString(x+i, y, line, track.Blend(ink, part), bg, 0)
	}
}
