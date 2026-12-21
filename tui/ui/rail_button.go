package ui

import (
	"crude/tui/cell"
	"crude/tui/rendering"
	"crude/tui/surface"
)

// RailIconColumn is the common glyph origin for destinations and rail tools.
const RailIconColumn = 3

// RailButton is a multi-row navigation button with a centered icon, a
// count and an edge for the open view. It uses ordinary Button
// activation and Host focus and hover.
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

// Paint draws the full navigation band.
func (b *RailButton) Paint(buf *surface.CellBuffer, ox, oy int, ctx PaintContext) {
	r := b.Bounds()
	if r.Empty() {
		return
	}
	const inset, badgeCol = 1, 5
	t := b.tokenSet()
	bg, fg := t.Color(ColorBg), t.Color(ColorMuted)
	accent := t.Color(ColorAccent)
	FillRect(buf, ox, oy, r, cell.BlankCell(bg))
	if b.active || ctx.Hovered || ctx.Focused {
		fg = t.Color(ColorFg)
	}
	switch ResolveControlState(false, ctx.Focused, false, false, ctx.Hovered) {
	case StateFocused:
		bg, fg = t.Color(ColorSelection), cell.ContrastInk(t.Color(ColorSelection))
	case StateHovered:
		bg = t.Color(ColorHover)
	}
	x, y := ox+r.X, oy+r.Y
	if ctx.Hovered || ctx.Focused {
		FillRect(buf, x, y, Rect{X: inset, W: max(0, r.W-inset), H: r.H}, cell.BlankCell(bg))
	}
	if b.active && b.open && r.W > inset {
		for dy := range r.H {
			buf.WriteString(x+inset, y+dy, DefaultGlyphsFromTokens(t).FocusEdge, accent, bg, 0)
		}
	}
	iconEnd := RailIconColumn
	if r.W > RailIconColumn {
		icon := rendering.TruncateVisual(b.icon, r.W-RailIconColumn, "")
		iconEnd = buf.WriteString(x+RailIconColumn, y+r.H/2, icon, fg, bg, 0) - x
	}
	if b.badge == "" {
		return
	}
	start, width := max(badgeCol, iconEnd), rendering.VisibleWidth(b.badge)
	if width > 1 && start+width > r.W {
		start = r.W - width
	}
	if start >= badgeCol-1 && start+width <= r.W {
		buf.WriteString(x+start, y, b.badge, accent, bg, cell.AttrBold)
	}
}
