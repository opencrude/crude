package agentrail

import (
	"cmp"
	"slices"
	"strings"
	"unicode/utf8"

	"crude/tui/fileicons"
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
	// ActionChoose asks which account of one logo starts the agent. Its
	// payload is the []Agent of that logo.
	ActionChoose = "agent-rail.choose"
	// ActionMore lists the accounts that have no room in a low window.
	ActionMore = "agent-rail.more"
)

// Agent is one signed-in account.
type Agent struct {
	ID string
	// Provider names the logo.
	Provider string
	Name     string
	// Model is what a new agent on the account works with. Without one, a
	// Program uses its own, and another account needs a choice.
	Model   string
	Program bool
	// Note stands after the name in the tooltip: how much of the plan is left.
	Note string
	// Left is the percentage that is left of the plan, for the line below the
	// logo. Metered is false while the service does not report one.
	Left    int
	Metered bool
	// Used is when an agent last worked on the account.
	Used int64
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

// SetAgents replaces the accounts and reports a change. Accounts with the same
// logo share one button, at the place of the first one: two equal logos would
// not tell which account is which. The account used last leads them.
func (s *Screen) SetAgents(agents []Agent) bool {
	if slices.Equal(s.agents, agents) {
		return false
	}
	s.agents = slices.Clone(agents)
	s.buttons = s.buttons[:0]
	places := make(map[string]*agentButton)
	for _, agent := range s.agents {
		logo := fileicons.AgentLogo(agent.Provider)
		if same := places[logo]; logo != "" && same != nil {
			same.agents = append(same.agents, agent)
			continue
		}
		button := &agentButton{RailButton: ui.NewRailButton(ui.NewID(ScreenID, agent.ID), "", ActionStart), agents: []Agent{agent}}
		places[logo] = button
		s.buttons = append(s.buttons, button)
	}
	for _, button := range s.buttons {
		slices.SortStableFunc(button.agents, func(a, b Agent) int { return cmp.Compare(b.Used, a.Used) })
		button.name()
	}
	return true
}

// AgentsAt returns the accounts of the logo at a row of the rail.
func (s *Screen) AgentsAt(row int) []Agent {
	if i := row / ui.RailStride; row >= 0 && i < s.shown {
		return s.buttons[i].agents
	}
	return nil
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
		place(button.RailButton, i, s.mark(button.agents[0]))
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

// agentButton is one logo with its accounts, the one used last first.
type agentButton struct {
	*ui.RailButton
	agents []Agent
}

// name gives the button its words: what a click does and with which account.
func (b *agentButton) name() {
	if len(b.agents) == 1 {
		b.SetLabel("New agent · " + b.agents[0].title())
		return
	}
	lines := []string{"New agent"}
	for _, agent := range b.agents {
		lines = append(lines, agent.title())
	}
	b.SetLabel(strings.Join(lines, "\n"))
}

func (a Agent) title() string {
	facts := slices.DeleteFunc([]string{a.Name, a.Model, a.Note}, func(fact string) bool { return fact == "" })
	return strings.Join(facts, " · ")
}

// Paint adds the plan below the logo: a line as wide as the logo, in the ink of
// the logo for what is left. The account that a click offers first has it.
func (b *agentButton) Paint(buf *surface.CellBuffer, ox, oy int, ctx ui.PaintContext) {
	b.RailButton.Paint(buf, ox, oy, ctx)
	if r := b.Bounds(); b.agents[0].Metered && r.H >= ui.RailStride {
		b.PaintMeter(buf, ox, oy+r.Y+1, b.agents[0].Left)
	}
}

// choose says what a click does: one account starts, more are a choice.
func (b *agentButton) choose(action *ui.Action) {
	switch {
	case action == nil:
	case len(b.agents) == 1:
		action.Payload = b.agents[0].ID
	default:
		action.ID, action.Payload = ActionChoose, b.agents
	}
}

func (b *agentButton) Handle(ctx ui.EventContext, event ui.Event) ui.EventResult {
	result := b.RailButton.Handle(ctx, event)
	b.choose(result.Action)
	return result
}

func (b *agentButton) HandleControl(ctx ui.EventContext, op ui.ControlOperation) (ui.EventResult, error) {
	result, err := b.RailButton.HandleControl(ctx, op)
	b.choose(result.Action)
	return result, err
}
