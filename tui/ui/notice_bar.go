package ui

import (
	"crude/tui/cell"
	"crude/tui/rendering"
	"crude/tui/surface"
)

// NoticeBar shows persistent state above the content it belongs to, with the
// actions that settle it: for example an editor whose file changed on disk.
// It is state, not a notification: it stays while the state lasts and goes
// when the state ends. Its buttons are the shared ActionBar; an action leaves
// the bar with the owner's payload, so one handler serves every view.
type NoticeBar struct {
	Base
	tokens  *TokenSet
	message string
	mark    string
	role    SemanticColor
	payload any
	actions *ActionBar
	textW   int
}

func NewNoticeBar(id ComponentID, tokens *TokenSet) *NoticeBar {
	b := &NoticeBar{Base: NewBase(id), tokens: tokens, role: ColorWarning, actions: NewActionBar(NewID(id, "actions"), tokens)}
	b.actions.links, b.actions.gap = true, 1
	b.actions.SetSurfaceBackground(ColorPopupBg)
	return b
}

// Set shows message in role ink with buttons; payload goes with every action.
func (b *NoticeBar) Set(message string, role SemanticColor, payload any, buttons ...ActionBarButton) {
	b.message, b.role, b.payload = message, role, payload
	b.actions.SetButtons(buttons...)
}

func (b *NoticeBar) Message() string { return b.message }

// SetMark supplies a one-cell mark for a mode or heading. Warnings use
// the shared font-aware warning icon instead.
func (b *NoticeBar) SetMark(mark string) {
	if mark == "" || rendering.VisibleWidth(mark) == 1 {
		b.mark = mark
	}
}

func (b *NoticeBar) SetTokens(t *TokenSet) {
	if t == nil {
		return
	}
	b.tokens = t
	b.actions.SetTokens(t)
}

func (b *NoticeBar) Children() []Component { return []Component{b.actions} }

func (b *NoticeBar) icon() string {
	if b.role == ColorWarning {
		return WarningIcon.ForFont(b.tokens.NerdFont())
	}
	return b.mark
}

func (b *NoticeBar) leadingWidth() int {
	if mark := b.icon(); mark != "" {
		return 4 + rendering.VisibleWidth(mark)
	}
	return 2
}

// Measure reserves a second row only when the message and actions cannot
// share the first row and the parent has room.
func (b *NoticeBar) Measure(ctx LayoutContext, cs Constraints) Size {
	h := 1
	if !b.actions.Empty() && cs.MaxH > 1 {
		actions := b.actions.Measure(ctx, Constraints{MaxW: cs.MaxW, MaxH: 1}).W
		if b.leadingWidth()+rendering.VisibleWidth(b.message)+2+actions > cs.MaxW {
			h++
		}
	}
	return cs.ClampSize(Size{W: cs.MaxW, H: h})
}

// Layout keeps the action group at the trailing edge. Let it move to a
// second row before cutting the message, but never displace the editor.
func (b *NoticeBar) Layout(ctx LayoutContext, r Rect) {
	b.SetBounds(r)
	h := b.Measure(ctx, Constraints{MaxW: r.W, MaxH: r.H}).H
	w := b.actions.Measure(ctx, Constraints{MaxW: r.W, MaxH: 1}).W
	end := r.W - 1
	x := max(0, r.W-w-1)
	if h < 2 && w > 0 {
		end = x - 1
	}
	b.textW = max(0, end-b.leadingWidth())
	b.actions.Layout(ctx, Rect{X: x, Y: max(0, h-1), W: w, H: min(1, h)})
}

func (b *NoticeBar) Paint(buf *surface.CellBuffer, ox, oy int, _ PaintContext) {
	r := b.Bounds()
	if r.Empty() || b.tokens == nil {
		return
	}
	bg := b.tokens.Color(ColorPopupBg)
	x, y := ox+r.X, oy+r.Y
	FillRect(buf, ox, oy, r, cell.BlankCell(bg))
	if mark := b.icon(); mark != "" && b.leadingWidth() <= r.W && (b.textW > 0 || b.actions.Empty()) {
		buf.WriteString(x+2, y, mark, b.tokens.Color(b.role), bg, cell.AttrBold)
	}
	if b.textW > 0 {
		buf.WriteString(x+b.leadingWidth(), y, rendering.TruncateVisual(b.message, b.textW, "…"), b.tokens.Color(ColorFg), bg, 0)
	}
}

// HandleAction sends a button's action on with the owner's payload. A
// button's own payload is its label, which names nothing to the owner.
func (b *NoticeBar) HandleAction(_ EventContext, a Action) EventResult {
	a.Payload = b.payload
	return EventResult{Handled: true, Action: &a, Invalidate: InvalidatePaint}
}

func (b *NoticeBar) Semantics() Semantics {
	return Semantics{Role: RoleGroup, Label: "Notice", Value: b.message}
}
