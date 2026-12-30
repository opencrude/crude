package ui

import (
	"crude/tui/cell"
	"crude/tui/rendering"
	"crude/tui/surface"
)

// ActionLink is a compact, text-led command. It uses Button's activation and
// disabled semantics without a bracket, border, or permanent filled surface.
// Enabled labels stay underlined, including when neither focused nor hovered.
type ActionLink struct {
	Button
	inline bool
}

func NewActionLink(id ComponentID, label, action string) *ActionLink {
	link := &ActionLink{Button: *NewButton(id, label, action)}
	// Links live on ColorBg, not a popup button fill. PopupButtonFg may
	// intentionally match the shell background and make a text-only action
	// invisible; command links use the shared accent/ghost treatment instead.
	link.SetVariant(VariantGhost)
	return link
}

// SetInline joins a link to surrounding text without adding side padding.
func (l *ActionLink) SetInline(inline bool) { l.inline = inline }

func (l *ActionLink) Measure(_ LayoutContext, cs Constraints) Size {
	width := rendering.VisibleWidth(l.label)
	if !l.inline {
		width += 2
	}
	return cs.ClampSize(Size{W: width, H: 1})
}

func (l *ActionLink) Paint(buf *surface.CellBuffer, ox, oy int, ctx PaintContext) {
	l.paintActionLink(buf, ox, oy, ctx, l.inline)
}

func (b *Button) paintActionLink(buf *surface.CellBuffer, ox, oy int, ctx PaintContext, inline bool) {
	r := b.Bounds()
	if r.Empty() {
		return
	}
	tokens := b.tokenSet()
	pad := min(1, r.W/3)
	if inline {
		pad = 0
	}
	bg := tokens.Color(ColorBg)
	if b.surfaceSet {
		bg = b.surface
	}
	state := ResolveControlState(b.disabled, ctx.Focused, false, false, ctx.Hovered)
	ink := tokens.Color(ColorAccent2)
	if b.variantSet && b.variant == VariantDanger {
		ink = tokens.Color(ColorError)
	}
	paintLink(buf, ox, oy, r, b.label, pad, tokens, ink, bg, state)
}

// RowLink is an inline command link in a virtual row.
type RowLink struct {
	Rect
	Label string
	Ink   SemanticColor
}

// Paint draws the link using the same state colors as ActionLink.
func (l RowLink) Paint(buf *surface.CellBuffer, x, y int, tokens *TokenSet, bg cell.Color, state ControlState) {
	paintLink(buf, x, y, l.Rect, l.Label, 0, tokens, tokens.Color(l.Ink), bg, state)
}

func paintLink(buf *surface.CellBuffer, ox, oy int, r Rect, label string, pad int, tokens *TokenSet, fg, bg cell.Color, state ControlState) {
	if r.Empty() {
		return
	}
	// The color says that it is a link. The line comes with the pointer, and
	// stays in a terminal that has no colors to say it with.
	attr := cell.Attrs(0)
	if state == StateHovered && tokens.Chips() {
		attr, state = cell.AttrUnderline, StateDefault
	} else if tokens.Lines() || !tokens.Chips() {
		attr = cell.AttrUnderline
	}
	fg, bg, attr = LinkStateColors(tokens, fg, bg, attr, state)
	FillRect(buf, ox, oy, r, cell.BlankCell(bg))
	buf.WriteString(ox+r.X+pad, oy+r.Y, rendering.TruncateVisual(label, max(0, r.W-2*pad), "…"), fg, bg, attr)
}

// LinkStateColors shares link feedback with inline controls that paint as
// part of selectable text. Text styling and selection remain with the caller.
func LinkStateColors(tokens *TokenSet, fg, bg cell.Color, attr cell.Attrs, state ControlState) (cell.Color, cell.Color, cell.Attrs) {
	switch state {
	case StateDisabled:
		fg = tokens.Color(ColorMuted)
		attr = 0
	case StateFocused:
		bg, attr = tokens.Color(ColorSelection), attr|cell.AttrBold
	case StateHovered:
		bg = tokens.Color(ColorHover)
	}
	return fg, bg, attr
}
