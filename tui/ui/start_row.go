package ui

import (
	tea "charm.land/bubbletea/v2"

	"crude/tui/rendering"
	"crude/tui/surface"
)

// StartRow starts something new, such as New chat. It is a plain row on the
// columns of the list below it, with a fill only under the pointer or the keys. A chevron at its end opens the other ways
// to start.
type StartRow struct {
	Base
	tokens         *TokenSet
	icon           ActionIcon
	label, more    string // more names the chevron; "" leaves it out
	action, choose Action
	onMore         bool // the pointer is on the chevron
	quiet          bool // SetQuiet
	up, down       ComponentID
}

// RowIconColumns are the columns from the icon of a row to its label. A folder
// is wider than most icons, and all labels start together.
const RowIconColumns = 3

// startMoreW is the target around the chevron of a start row.
const startMoreW = 3

// NewStartRow creates a row. It emits action, or choose from its chevron, with
// the ID of the row as the payload.
func NewStartRow(id ComponentID, action, choose string, tokens *TokenSet) *StartRow {
	return &StartRow{Base: NewBase(id), tokens: tokens, action: Action{ID: action, Payload: id}, choose: Action{ID: choose, Payload: id}}
}

// SetTokens sets the colors.
func (b *StartRow) SetTokens(tokens *TokenSet) { b.tokens = tokens }

// Set gives the row its words. more names the chevron.
func (b *StartRow) Set(icon ActionIcon, label, more string) {
	b.icon, b.label, b.more = icon, label, more
	b.onMore = b.onMore && more != ""
}

// SetNeighbors names the controls that Up and Down move to.
func (b *StartRow) SetNeighbors(up, down ComponentID) { b.up, b.down = up, down }

// SetQuiet leaves the accent of a phone's screen to its content.
func (b *StartRow) SetQuiet(quiet bool) { b.quiet = quiet }

// FloatWidth is the width of the row as a phone's floating button.
func (b *StartRow) FloatWidth() int { return FABWidth(b.icon.ForFont(b.tokens.NerdFont()), b.label) }

// Label is the text of the row.
func (b *StartRow) Label() string { return b.label }

// MoreRect is the place of the chevron, where its menu opens.
func (b *StartRow) MoreRect() Rect {
	w := b.Bounds().W
	if b.more == "" || w < 4*startMoreW {
		return Rect{}
	}
	return Rect{X: w - startMoreW, W: startMoreW, H: 1}
}

// Measure reports one row of the whole width.
func (b *StartRow) Measure(_ LayoutContext, cs Constraints) Size {
	return cs.ClampSize(Size{W: cs.MaxW, H: 1})
}

// Layout places the row in r. In a touch target it is a floating button.
func (b *StartRow) Layout(_ LayoutContext, r Rect) { b.SetBounds(r) }

// Paint draws the row.
func (b *StartRow) Paint(buf *surface.CellBuffer, ox, oy int, ctx PaintContext) {
	r := b.Bounds()
	if r.Empty() || b.tokens == nil {
		return
	}
	t := b.tokens
	page := t.Color(ColorBg)
	if r.H > 1 {
		PaintFAB(buf, ox, oy, r, b.icon.ForFont(t.NerdFont()), b.label, b.quiet, t, page)
		return
	}
	x, y := ox+r.X, oy+r.Y
	fill, ink, tone, chevron := page, t.Color(ColorFg), t.Color(ColorMuted), t.Color(ColorMuted)
	switch {
	case ctx.Focused:
		fill, ink = t.TreeCursorBg(), t.TreeCursorFg()
		tone, chevron = ink, ink
	case ctx.Hovered:
		fill = t.TreeHoverBg()
		if b.onMore {
			chevron = ink
		}
	}
	if !fill.Equal(page) {
		PaintPlace(buf, Rect{X: x, Y: y, W: r.W, H: 1}, fill, page, t)
	}
	at := x + 1
	if icon := b.icon.ForFont(t.NerdFont()); icon != "" {
		buf.WriteString(at, y, icon, tone, fill, 0)
		at += RowIconColumns // the label column of the rows below
	}
	end := x + r.W - 1
	if more := b.MoreRect(); !more.Empty() {
		end = x + more.X
		buf.WriteString(end+1, y, DropdownChevron(t), chevron, fill, 0)
	}
	buf.WriteString(at, y, rendering.TruncateVisual(b.label, max(0, end-at), "…"), ink, fill, 0)
}

// Handle starts the row or opens its menu.
func (b *StartRow) Handle(ctx EventContext, evt Event) EventResult {
	press := func(more bool) EventResult {
		action := b.action
		if more {
			action = b.choose
		}
		return EventResult{Handled: true, Invalidate: InvalidatePaint, Action: &action}
	}
	move := func(id ComponentID) EventResult {
		return EventResult{Handled: true, Invalidate: InvalidateFocus | InvalidatePaint, Action: &Action{ID: "ui.focus", Payload: id}}
	}
	onMore := b.MoreRect().Contains(ctx.LocalX, ctx.LocalY)
	switch {
	case evt.Kind == EventMouseMotion:
		if onMore == b.onMore {
			return EventResult{Handled: true}
		}
		b.onMore = onMore
		return EventResult{Handled: true, Invalidate: InvalidatePaint}
	case evt.Kind == EventMouseClick && evt.MouseClick.Button == tea.MouseLeft:
		return press(onMore)
	case evt.IsKey() && evt.Key.Mod == 0:
		switch evt.Key.Code {
		case tea.KeyEnter, tea.KeySpace:
			return press(false)
		case tea.KeyUp:
			return move(b.up)
		case tea.KeyDown:
			return move(b.down)
		case tea.KeyRight:
			if !b.MoreRect().Empty() {
				return press(true)
			}
		}
	}
	return EventResult{}
}

// Tooltip names the chevron, which shows no word (TooltipSource).
func (b *StartRow) Tooltip() (string, Rect, bool) {
	more := b.MoreRect()
	return b.more, more, b.onMore && !more.Empty()
}

// Semantics names the row.
func (b *StartRow) Semantics() Semantics { return Semantics{Role: RoleButton, Label: b.label} }
