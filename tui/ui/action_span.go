package ui

import (
	"strconv"
	"strings"

	tea "charm.land/bubbletea/v2"

	"crude/tui/cell"
	"crude/tui/rendering"
	"crude/tui/surface"
)

// SpanStyle keeps the required chrome when a control sits in a fitted status
// strip. Hover and focus still belong to the same mounted native button.
type SpanStyle struct {
	Ring                    ProgressRing
	Ink, Surface            SemanticColor
	Fill                    SemanticColor
	Pill, Active, Attention bool
	Bold, Disabled          bool
	PadLeft                 int
	IconAbove               string // a centred icon over the label in a tall strip
	TideWidth               int
	AccentSuffix            string
	ActivityText            string // equal-width alternate label on the shared activity clock
	Tooltip                 string
	TabForward, TabBackward string // optional focus destinations published as actions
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
	target         string
	style          SpanStyle
	used           bool
	tide           TextTideMotion
	previousPill   *actionSpan
	pillTokens     *TokenSet
	pillVersion    uint64
	pillFG, pillBG cell.Color
	ringPicture    *Picture
	ringGraphics   ImageGraphics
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
	selected.SetDisabled(style.Disabled)
	selected.SetTokens(s.tokens)
	selected.Layout(ctx, r)
	selected.style, selected.used = style, true
	selected.pillTokens, selected.previousPill = nil, nil
	if n := len(s.visible); style.Pill && n > 0 {
		previous := s.visible[n-1].(*actionSpan)
		if bounds := previous.Bounds(); previous.style.Pill && bounds.Y == r.Y && bounds.X+bounds.W == r.X {
			selected.previousPill = previous
		}
	}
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
	if evt.Kind == EventKey && evt.Key.Code == tea.KeyTab {
		action := c.style.TabForward
		if evt.Key.Mod.Contains(tea.ModShift) {
			action = c.style.TabBackward
		}
		if action != "" {
			return EventResult{Handled: true, Action: &Action{ID: action}}
		}
	}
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

func (c *actionSpan) Tooltip() (string, Rect, bool) {
	r := c.Bounds()
	return c.style.Tooltip, Rect{W: r.W, H: r.H}, c.style.Tooltip != "" && !r.Empty()
}

func (c *actionSpan) Semantics() Semantics {
	sem := c.Button.Semantics()
	if c.style.Tooltip != "" {
		sem.Label = c.style.Tooltip
	}
	return sem
}

// AppendImagePlacements publishes only the picture in the retained cells,
// never a later cache result or an unpainted phase of the activity clock.
func (c *actionSpan) AppendImagePlacements(out []tea.ImagePlacement) []tea.ImagePlacement {
	if c.ringPicture != nil {
		out = append(out, c.ringGraphics.Placement(c.ringPicture))
	}
	return out
}

func (c *actionSpan) Paint(buf *surface.CellBuffer, ox, oy int, ctx PaintContext) {
	c.ringPicture = nil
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
		fg, bg = c.pillColors(t)
	}
	var attr cell.Attrs
	if style.Bold || style.Active {
		attr = cell.AttrBold
	}
	switch ResolveControlState(style.Disabled, ctx.Focused, false, false, ctx.Hovered) {
	case StateDisabled:
		fg = t.Color(ColorMuted)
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
	if style.ActivityText != "" && !BlinkOn(ctx.Frame) {
		text = style.ActivityText
	}
	if style.Pill || ctx.Focused || ctx.Hovered {
		// Include padding in both the paint and the native bounds.
		FillRect(buf, ox, oy, r, cell.NewCell(' ', fg, bg, attr))
	}
	if icon := style.IconAbove; icon != "" && r.H >= 2 {
		// The tall dock uses the top of the tap area for its selection mark.
		if r.H >= 3 && style.Active && r.W >= 3 {
			buf.WriteString(x+(r.W-3)/2, y, strings.Repeat(t.Glyphs().ProgressBar, 3), fg, bg, 0)
		}
		y += r.H - 2
		if width := rendering.VisibleWidth(icon); width <= r.W {
			buf.WriteString(x+(r.W-width)/2, y, icon, fg, bg, attr)
		}
		y++
	} else {
		y += (r.H - 1) / 2
	}
	x += min(r.W, style.PadLeft)
	buf.WriteString(x, y, text, fg, bg, attr)
	if style.Ring.Known && strings.HasPrefix(text, " ") && strings.HasSuffix(text, " ") {
		outline := text == style.ActivityText
		width := min(r.W-style.PadLeft, rendering.VisibleWidth(text))
		c.ringGraphics = ctx.Images
		c.ringPicture = style.Ring.paint(buf, x, y, width, Size{W: r.W - style.PadLeft, H: r.H}, t, fg, bg, attr, outline, ctx)
	}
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

// Resolve colors against the current theme without recalculating hit geometry.
func (c *actionSpan) pillColors(tokens *TokenSet) (fg, bg cell.Color) {
	if c.pillTokens == tokens && c.pillVersion == tokens.ColorVersion {
		return c.pillFG, c.pillBG
	}
	previous := cell.NoColor
	if c.previousPill != nil {
		_, previous = c.previousPill.pillColors(tokens)
	}
	bg = tokens.StatusStripFillBeside(c.style.Fill, c.style.Active, c.style.Attention, previous)
	fg = cell.ContrastInk(bg)
	c.pillTokens, c.pillVersion, c.pillFG, c.pillBG = tokens, tokens.ColorVersion, fg, bg
	return fg, bg
}
