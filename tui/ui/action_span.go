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
	Ink, Surface            SemanticColor
	Fill                    SemanticColor
	Pill, Active, Attention bool
	Blink                   bool // alternate attention and quiet on the shared clock
	Bold, Disabled          bool
	PadLeft                 int
	IconAbove               string // a centred icon over the label in a tall strip
	TideWidth               int
	Level                   Level // a line in the place of the first cells of the label
	AccentSuffix            string
	Tooltip                 string
	TabForward, TabBackward string // optional focus destinations published as actions
	SuffixInk               SemanticColor
	// Rounded paints the Surface as a rounded touch control over Behind,
	// the color around it.
	Rounded bool
	Behind  SemanticColor
	// Halo gives the fill of the pointer or the keys a round end on the blank
	// column at each side, so that it does not cut the words.
	Halo bool
	// Open keeps a quiet fill with round ends: what the control opened is on
	// the screen.
	Open bool
	// Tab paints a phone tab bar destination: IconAbove alone at column
	// TabIcon of the span, on the middle row, with a rounded pill behind
	// it while Active. The label names the control for assistive tools.
	// Badge is a count beside the icon.
	Tab     bool
	TabIcon int
	Badge   string
}

// ChipSpan is the chip of a command on the page, as in the footer. At rest it has
// no hue; hue shows under the pointer.
func ChipSpan(hue SemanticColor, tooltip string) SpanStyle {
	return SpanStyle{Surface: ColorBg, Fill: hue, Pill: true, PadLeft: 1, Tooltip: tooltip}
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
	level          levelMotion
	previousPill   *actionSpan
	pillTokens     *TokenSet
	pillVersion    uint64
	pillPhase      bool
	pillFG, pillBG cell.Color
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
// Without room the action is not shown, but it keeps its control: a page that
// clears its parts before it places them must not get a new control each time,
// for a new identity repaints the whole shell.
func (s *ActionSpans) Place(ctx LayoutContext, r Rect, text, action, target string, style SpanStyle) {
	var selected *actionSpan
	for _, control := range s.all {
		if !control.used && control.actionID == action && control.target == target {
			selected = control
			break
		}
	}
	if r.Empty() || action == "" || text == "" {
		if selected != nil {
			selected.used = true
		}
		return
	}
	style.PadLeft = min(max(0, style.PadLeft), r.W)
	if rendering.VisibleWidth(text) > r.W-style.PadLeft {
		text = rendering.TruncateLine(text, r.W-style.PadLeft)
		if text == "" {
			return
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

// Moving reports whether a level of the strip still moves to its new place.
func (s *ActionSpans) Moving(frame int) bool {
	for _, child := range s.visible {
		if c := child.(*actionSpan); c.style.Level.Cells > 0 && (c.level.moving(frame) || c.level.known && c.level.to != c.style.Level.Full) {
			return true
		}
	}
	return false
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
		phase := BlinkOn(ctx.Frame)
		fg, bg = c.pillColors(t, phase)
		if style.Blink && !phase {
			style.Attention = false
		}
	}
	var attr cell.Attrs
	if style.Bold || style.Active {
		attr = cell.AttrBold
	}
	if style.Open {
		bg = t.Color(ColorPopupSubtleBg)
	}
	switch ResolveControlState(style.Disabled, ctx.Focused, false, false, ctx.Hovered) {
	case StateDisabled:
		fg = t.Color(ColorMuted)
	case StateFocused:
		bg, attr = t.Color(ColorSelection), attr|cell.AttrUnderline
		fg = cell.ContrastInk(bg)
	case StateHovered:
		if style.Pill {
			fg, bg = t.StatusStripHoverColors(style.Fill, style.Active, style.Attention)
		} else {
			bg = t.Color(ColorHover)
		}
	}
	if style.Tab {
		c.paintTab(buf, ox+r.X, oy+r.Y, r, t, bg, style)
		return
	}
	x, y := ox+r.X, oy+r.Y
	text := c.label // the strip has already measured and fitted this exact label
	if style.Rounded && style.Surface != 0 {
		bg = t.Color(style.Surface)
		PaintRoundedRect(buf, ox, oy, r, bg, t.Color(style.Behind), t)
	} else if style.Pill || style.Open || ctx.Focused || ctx.Hovered {
		// Include padding in both the paint and the native bounds.
		FillRect(buf, ox, oy, r, cell.NewCell(' ', fg, bg, attr))
	}
	// Keep the active fill in line mode, but never draw loose end caps.
	filled := style.Pill && (t.Chips() || style.Active && t.NerdFont()) || style.Surface != 0 && !style.Rounded && t.Chips() && (style.Open || ctx.Focused || ctx.Hovered)
	round := t.roundDrops() && filled && style.PadLeft > 0 && r.H == 1 && r.W > style.PadLeft+rendering.VisibleWidth(text)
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
	if style.Halo && t.Chips() && (ctx.Focused || ctx.Hovered) && !bg.IsDefault() {
		attr &^= cell.AttrUnderline
		for _, end := range [2]struct {
			x     int
			right bool
		}{{ox + r.X - 1, false}, {ox + r.X + r.W, true}} {
			if c := buf.Get(end.x, y); end.x >= 0 && end.x < buf.Width() && (c.Char == ' ' || c.Char == 0) {
				shapeDrop.paintEnd(buf, end.x, y, end.right, true, true, bg, c.BG, t)
			}
		}
	}
	x += min(r.W, style.PadLeft)
	buf.WriteString(x, y, text, fg, bg, attr)
	if n := min(style.Level.Cells, r.W-style.PadLeft); n > 0 && !ctx.Focused && !ctx.Hovered {
		level := style.Level
		level.Cells = n
		full := c.level.at(level.Full, ctx.Frame)
		var tide func(int, cell.Color) cell.Color
		if used := int(full*float32(n) + .5); level.Working && used > 0 {
			center := c.tide.Advance(ctx.Frame, used, true)
			tide = func(column int, ink cell.Color) cell.Color {
				ink, _ = TextTide(ink, 0, t, center, column)
				return ink
			}
		}
		paintLevel(buf, x, y, level, full, bg, tide, t)
	}
	if round {
		// The round ends take the blank cells, so the control keeps its columns.
		shapeDrop.paintEnds(buf, ox+r.X, y, r.W, bg, t.Color(style.Surface), t)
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
func (c *actionSpan) pillColors(tokens *TokenSet, phase bool) (fg, bg cell.Color) {
	if c.pillTokens == tokens && c.pillVersion == tokens.ColorVersion && c.pillPhase == phase {
		return c.pillFG, c.pillBG
	}
	previous := cell.NoColor
	// Round ends part two controls. Without them their fills must differ.
	if c.previousPill != nil && !tokens.roundDrops() {
		_, previous = c.previousPill.pillColors(tokens, phase)
	}
	c.pillPhase = phase
	attention := c.style.Attention && (!c.style.Blink || phase)
	bg = tokens.StatusStripFillBeside(c.style.Fill, c.style.Active, attention, previous)
	fg, _ = tokens.StatusStripColors(c.style.Fill, c.style.Active, attention)
	if cell.ContrastRatio(fg, bg) < 4.5 {
		fg = cell.ContrastInk(bg)
	}
	c.pillTokens, c.pillVersion, c.pillFG, c.pillBG = tokens, tokens.ColorVersion, fg, bg
	return fg, bg
}

// paintTab paints one phone tab bar destination: its icon alone, large, on
// the middle row at the column the tab bar chose, so the icons of a bar are
// evenly spaced. The active destination has a pill behind its icon; the
// others are muted. A destination that needs attention has a warning dot,
// and a count sits after the icon. Without icons the label stands in.
// IconAbove is the icon; it is empty without a Nerd Font.
func (c *actionSpan) paintTab(buf *surface.CellBuffer, x, y int, r Rect, t *TokenSet, bg cell.Color, style SpanStyle) {
	if r.W < 1 || r.H < 1 {
		return
	}
	// The tab bar has icons only with a Nerd Font; otherwise the names
	// stand in for them.
	icon, large := style.IconAbove, style.IconAbove != ""
	if !large {
		icon = strings.TrimSpace(c.label)
	}
	iconW := rendering.VisibleWidth(icon)
	if large {
		iconW = LargeIconCols
	}
	iconX := x + min(max(0, style.TabIcon), max(0, r.W-iconW))
	iconY := y + (r.H-1)/2
	ink, fill := t.Color(ColorMuted), bg
	switch {
	case style.Active:
		ink, fill = t.Color(ColorAccent), t.Color(ColorHover)
	case style.Attention:
		ink = t.Color(ColorWarning)
	}
	if large {
		if style.Active && !t.ShapeCells() {
			FillRect(buf, 0, 0, Rect{X: iconX, Y: iconY, W: iconW, H: 1}, cell.BlankCell(fill))
		}
		PaintLargeIcon(buf, iconX, iconY, icon, ink, fill, style.Active && t.ShapeCells())
	} else {
		if style.Active {
			PaintRoundedRect(buf, 0, 0, Rect{X: iconX - 2, Y: iconY, W: iconW + 4, H: 1}, fill, bg, t)
		}
		buf.WriteString(iconX, iconY, icon, ink, fill, 0)
	}
	mark, markInk := style.Badge, t.Color(ColorAccent)
	if mark == "" && style.Attention {
		mark, markInk = "•", t.Color(ColorWarning)
	}
	if large && mark != "" {
		// A native badge on the icon's corner: the count, or a dot.
		count, _ := strconv.Atoi(style.Badge)
		PaintIconBadge(buf, iconX, iconY, count, markInk, bg)
		return
	}
	if mark != "" {
		// Past the end of the active pill, three cells beside the icon.
		at := iconX + iconW + 3
		if at+rendering.VisibleWidth(mark) <= x+r.W {
			buf.WriteString(at, iconY, mark, markInk, bg, cell.AttrBold)
		}
	}
}
