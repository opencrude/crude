package ui

import (
	"crude/tui/rendering"
	"crude/tui/surface"
	"strings"
)

// PickBar has the commands for text that a finger selected: a rounded bar in
// one row, as phone apps show it beside a selection. The last command, More,
// is an icon. The shell runs the command that a tap hits (CommandAt).
type PickBar struct {
	Base
	commands []PickCommand
	tokens   *TokenSet
}

// PickCommand is one command of a PickBar.
type PickCommand struct {
	Label string
	Icon  ActionIcon // instead of the label, with its name in Label
	Run   func()
}

// NewPickBar returns a bar with commands.
func NewPickBar(id ComponentID, commands []PickCommand) *PickBar {
	return &PickBar{Base: NewBase(id), commands: commands}
}

// SetTokens sets the colors.
func (p *PickBar) SetTokens(tokens *TokenSet) { p.tokens = tokens }

// Width is the width of the bar: room for a finger on each command.
func (p *PickBar) Width() int {
	width := 0
	for _, c := range p.commands {
		width += c.width()
	}
	return width
}

func (c PickCommand) width() int {
	if c.Icon != (ActionIcon{}) {
		return PhoneIconCols + 1
	}
	return rendering.VisibleWidth(c.Label) + 2*snackbarPad + 1
}

// CommandAt is the command at a column of the bar.
func (p *PickBar) CommandAt(x int) (PickCommand, bool) {
	for _, c := range p.commands {
		if x -= c.width(); x < 0 {
			return c, true
		}
	}
	return PickCommand{}, false
}

// Measure reports the size of the bar.
func (p *PickBar) Measure(_ LayoutContext, cs Constraints) Size {
	return cs.ClampSize(Size{W: p.Width(), H: PhoneTargetRows})
}

// Layout places the bar in r.
func (p *PickBar) Layout(_ LayoutContext, r Rect) { p.SetBounds(r) }

// Paint draws the bar in the colors of a notice, so that it stands apart from
// the text under it.
func (p *PickBar) Paint(buf *surface.CellBuffer, ox, oy int, _ PaintContext) {
	r := p.Bounds()
	if r.Empty() || p.tokens == nil {
		return
	}
	fill, ink, behind := floatingBarFill(p.tokens), p.tokens.Color(ColorFg), p.tokens.Color(ColorBg)
	PaintRoundedRect(buf, ox, oy, r, fill, behind, p.tokens)
	x, y := ox+r.X, oy+r.Y+r.H/2
	for _, c := range p.commands {
		if icon := c.Icon.ForFont(p.tokens.NerdFont()); icon != "" {
			PaintIcon(buf, x+(c.width()-LargeIconCols)/2, y, icon, ink, fill, true, false)
		} else {
			buf.WriteString(x+(c.width()-rendering.VisibleWidth(c.Label))/2, y, c.Label, ink, fill, 0)
		}
		x += c.width()
	}
}

// Handle does nothing: the window that shows the bar takes its taps.
func (p *PickBar) Handle(EventContext, Event) EventResult { return EventResult{} }

// Semantics names the bar with its commands.
func (p *PickBar) Semantics() Semantics {
	labels := make([]string, len(p.commands))
	for i, c := range p.commands {
		labels[i] = c.Label
	}
	return Semantics{Role: RoleGroup, Label: "Selected text", Value: strings.Join(labels, ", ")}
}
