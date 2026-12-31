package agentrail

import (
	"slices"
	"strings"
	"unicode/utf8"

	"crude/tui/surface"
	"crude/tui/ui"
)

// Width is the rail in cells: a logo of two cells below the end of the header,
// and the gap that the navigation rail has at the other side.
const Width = 5

const (
	// ScreenID names the bar in the component tree.
	ScreenID ui.ComponentID = "agent-rail"

	// ActionStart starts an agent. Its payload is the ID of the account.
	ActionStart = "agent-rail.start"
	// ActionMore lists the accounts that have no room in a low window.
	ActionMore = "agent-rail.more"
)

// Agent is one signed-in account.
type Agent struct {
	ID string
	// Provider names the logo.
	Provider string
	Name     string
	// Note stands after the name in the tooltip: how much of the plan is left.
	Note string
}

// Screen is the rail.
type Screen struct {
	ui.Base
	tokens  *ui.TokenSet
	agents  []Agent
	buttons []*agentButton
	more    *ui.RailButton
	shown   int
}

// New creates an empty rail.
func New(tokens *ui.TokenSet) *Screen {
	return &Screen{Base: ui.NewBase(ScreenID), tokens: tokens, more: ui.NewRailButton(ui.NewID(ScreenID, "more"), "More agents", ActionMore)}
}

// SetTokens applies a theme.
func (s *Screen) SetTokens(tokens *ui.TokenSet) { s.tokens = tokens }

// Agents returns the accounts in their order.
func (s *Screen) Agents() []Agent { return s.agents }

// SetAgents replaces the accounts and reports a change.
func (s *Screen) SetAgents(agents []Agent) bool {
	if slices.Equal(s.agents, agents) {
		return false
	}
	s.agents = slices.Clone(agents)
	s.buttons = s.buttons[:0]
	for _, agent := range s.agents {
		s.buttons = append(s.buttons, &agentButton{RailButton: ui.NewRailButton(ui.NewID(ScreenID, agent.ID), "New agent · "+agent.Name, ActionStart), agent: agent})
	}
	return true
}

// AgentAt returns the account at a row of the rail.
func (s *Screen) AgentAt(row int) (Agent, bool) {
	if i := row / ui.RailStride; row >= 0 && i < s.shown {
		return s.agents[i], true
	}
	return Agent{}, false
}

// Children implements ui.Parent.
func (s *Screen) Children() []ui.Component {
	out := make([]ui.Component, 0, s.shown+1)
	for _, button := range s.buttons[:s.shown] {
		out = append(out, button)
	}
	if s.shown < len(s.buttons) && !s.more.Bounds().Empty() {
		out = append(out, s.more)
	}
	return out
}

// Measure implements ui.Component.
func (s *Screen) Measure(_ ui.LayoutContext, cs ui.Constraints) ui.Size {
	return cs.ClampSize(ui.Size{W: Width, H: cs.MaxH})
}

// Layout puts the logos on the rows of the navigation rail at the other side.
func (s *Screen) Layout(ctx ui.LayoutContext, r ui.Rect) {
	s.SetBounds(r)
	rows := (r.H + ui.RailStride - 1) / ui.RailStride
	s.shown = min(len(s.buttons), rows)
	if s.shown < len(s.buttons) {
		s.shown = max(0, rows-1)
	}
	place := func(button *ui.RailButton, i int, icon string) {
		button.SetTokens(s.tokens)
		button.SetDisplay(icon, false, false)
		button.SetShift(s.tokens.Gutter())
		button.Layout(ctx, ui.Rect{Y: i * ui.RailStride, W: r.W, H: min(ui.RailStride, r.H-i*ui.RailStride)})
	}
	for i, button := range s.buttons[:s.shown] {
		place(button.RailButton, i, s.mark(button.agent))
	}
	s.more.Layout(ctx, ui.Rect{})
	if s.shown < len(s.buttons) && s.shown < rows {
		place(s.more, s.shown, "…")
	}
}

// mark is the logo of an account. Without one it is the robot of an agent, on
// the axis of the logos, or in plain text the first letter of the name.
func (s *Screen) mark(agent Agent) string {
	if logo := s.tokens.AgentLogo(agent.Provider); logo != "" {
		return logo
	}
	if s.tokens.NerdFont() {
		return ui.AgentIcon.Nerd
	}
	first, _ := utf8.DecodeRuneInString(strings.ToUpper(strings.TrimSpace(agent.Name)))
	if first == utf8.RuneError {
		return "?"
	}
	return string(first)
}

// Paint implements ui.Component: the frame of the shell is the background.
func (s *Screen) Paint(*surface.CellBuffer, int, int, ui.PaintContext) {}

// Handle implements ui.Component.
func (s *Screen) Handle(ui.EventContext, ui.Event) ui.EventResult { return ui.EventResult{} }

// Semantics implements ui.Component.
func (s *Screen) Semantics() ui.Semantics {
	return ui.Semantics{Role: ui.RoleGroup, Label: "Signed-in agents"}
}

type agentButton struct {
	*ui.RailButton
	agent Agent
}

// Tooltip implements ui.TooltipSource: the account and what is left of its plan.
func (b *agentButton) Tooltip() (string, ui.Rect, bool) {
	text, anchor, ok := b.RailButton.Tooltip()
	if ok && b.agent.Note != "" {
		text += " · " + b.agent.Note
	}
	return text, anchor, ok
}

func (b *agentButton) Handle(ctx ui.EventContext, event ui.Event) ui.EventResult {
	result := b.RailButton.Handle(ctx, event)
	if result.Action != nil {
		result.Action.Payload = b.agent.ID
	}
	return result
}

func (b *agentButton) HandleControl(ctx ui.EventContext, op ui.ControlOperation) (ui.EventResult, error) {
	result, err := b.RailButton.HandleControl(ctx, op)
	if result.Action != nil {
		result.Action.Payload = b.agent.ID
	}
	return result, err
}
