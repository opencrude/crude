package ui

import (
	"strconv"
	"strings"

	"crude/tui/cell"
	"crude/tui/rendering"
	"crude/tui/surface"
)

// SpanStyle keeps the required chrome when a control sits in a fitted status
// strip. Hover and focus still belong to the same mounted native button.
type SpanStyle struct {
	Ink, Surface            SemanticColor
	Fill                    SemanticColor
	Pill, Active, Attention bool
	Bold                    bool
	PadLeft                 int
	TideWidth               int
	AccentSuffix            string
	SuffixInk               SemanticColor
}

// ActionSpans mounts controls alongside passive text in a projected strip.
// The parent decides what fits and places each control once in layout.
type ActionSpans struct {
	owner   ComponentID
	tokens  *TokenSet
	all     []*actionSpan
	visible []Component
	next    uint64
}

type actionSpan struct {
	*Button
	target string
	style  SpanStyle
	used   bool
	tide   TextTideMotion
}

// Begin starts a new strip layout while keeping retained control identities.
func (s *ActionSpans) Begin(owner ComponentID, tokens *TokenSet) {
	s.owner, s.tokens = owner, tokens
	s.visible = s.visible[:0]
	for _, control := range s.all {
		control.used = false
	}
}

// Place mounts one action with the bounds supplied by the containing layout.
func (s *ActionSpans) Place(ctx LayoutContext, r Rect, text, action, target string, style SpanStyle) {
	if r.Empty() || action == "" || text == "" {
		return
	}
	style.PadLeft = min(max(0, style.PadLeft), r.W)
	if rendering.VisibleWidth(text) > r.W-style.PadLeft {
		text = rendering.TruncateLine(text, r.W-style.PadLeft)
		if text == "" {
			return
		}
	}
	var selected *actionSpan
	for _, control := range s.all {
		if !control.used && control.actionID == action && control.target == target {
			selected = control
			break
		}
	}
	if selected == nil {
		s.next++
		id := NewID(s.owner, "action-"+strconv.FormatUint(s.next, 10))
		selected = &actionSpan{Button: NewButton(id, text, action), target: target}
		s.all = append(s.all, selected)
	}
	if selected.style.TideWidth != style.TideWidth {
		selected.tide = TextTideMotion{}
	}
	selected.SetLabel(text)
	selected.SetTokens(s.tokens)
	selected.Layout(ctx, r)
	selected.style, selected.used = style, true
	s.visible = append(s.visible, selected)
}

// End releases controls absent from the new layout, without reusing their IDs.
func (s *ActionSpans) End() {
	n := 0
	for _, control := range s.all {
		if control.used {
			s.all[n] = control
			n++
		}
	}
	clear(s.all[n:])
	s.all = s.all[:n]
}

// Children returns only fitted actions; hidden actions have no hit area.
func (s *ActionSpans) Children() []Component { return s.visible }

// Bounds returns the first mounted instance of an action for popover anchoring.
func (s *ActionSpans) Bounds(action string) (Rect, bool) {
	for _, child := range s.visible {
		c := child.(*actionSpan)
		if c.actionID == action {
			return c.Bounds(), true
		}
	}
	return Rect{}, false
}

func (c *actionSpan) Handle(ctx EventContext, evt Event) EventResult {
	r := c.Button.Handle(ctx, evt)
	if r.Action != nil {
		r.Action.Payload = c.target
	}
	return r
}

func (c *actionSpan) HandleControl(ctx EventContext, op ControlOperation) (EventResult, error) {
	r, err := c.Button.HandleControl(ctx, op)
	if r.Action != nil {
		r.Action.Payload = c.target
	}
	return r, err
}

func (c *actionSpan) Paint(buf *surface.CellBuffer, ox, oy int, ctx PaintContext) {
	r := c.Bounds()
	if r.Empty() {
		return
	}
	t, style := c.tokenSet(), c.style
	fg, bg := t.Color(style.Ink), cell.NoColor
	if style.Surface != 0 {
		bg = t.Color(style.Surface)
	}
	if style.Pill {
		fg, bg = t.StatusStripColors(style.Fill, style.Active, style.Attention)
	}
	var attr cell.Attrs
	if style.Bold || style.Active {
		attr = cell.AttrBold
	}
	switch ResolveControlState(false, ctx.Focused, false, false, ctx.Hovered) {
	case StateFocused:
		bg, attr = t.Color(ColorSelection), attr|cell.AttrUnderline
		fg = cell.ContrastInk(bg)
	case StateHovered:
		bg = t.Color(ColorHover)
		if style.Pill {
			fg = cell.ContrastInk(bg)
		}
	}
	x, y := ox+r.X, oy+r.Y
	text := c.label // the strip has already measured and fitted this exact label
	if style.Pill || ctx.Focused || ctx.Hovered {
		// Include padding in both the paint and the native bounds.
		FillRect(buf, ox, oy, r, cell.NewCell(' ', fg, bg, attr))
	}
	x += min(r.W, style.PadLeft)
	buf.WriteString(x, y, text, fg, bg, attr)
	if style.AccentSuffix != "" && !ctx.Focused && !ctx.Hovered {
		if prefix, ok := strings.CutSuffix(text, style.AccentSuffix); ok {
			buf.WriteString(x+rendering.VisibleWidth(prefix), y, style.AccentSuffix, t.Color(style.SuffixInk), bg, attr)
		}
	}
	if n := min(style.TideWidth, r.W-style.PadLeft); n > 0 {
		center := c.tide.Advance(ctx.Frame, n, true)
		for i := range n {
			cellAt := buf.Get(x+i, y)
			cellAt.FG, cellAt.Attr = TextTide(cellAt.FG, cellAt.Attr, t, center, i)
			buf.Set(x+i, y, cellAt)
		}
	}
}
