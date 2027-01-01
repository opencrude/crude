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

// Width is the rail in cells, the same as the navigation rail at the other side:
// its icons have the same room before and after them. A terminal that keeps blank
// columns at its right side (gutter) gives a part of that room itself.
func Width(gutter int) int { return max(ui.RailColumns, ui.RailColumns+1-gutter) }

const (
	// DetailsID identifies the first rail control.
	DetailsID ui.ComponentID = "agent-rail/details"
	// ActionDetails opens or closes the details panel.
	ActionDetails = "details.toggle"
)

// DetailsLabel describes what the next press does.
func DetailsLabel(open bool) string {
	if open {
		return "Hide details"
	}
	return "Show details"
}

const (
	// ScreenID names the bar in the component tree.
	ScreenID ui.ComponentID = "agent-rail"

	// ActionStart starts an agent. Its payload is the ID of its program.
	ActionStart = "agent-rail.start"
	// ActionOpen opens the menu of a logo that does not start one agent: the
	// usage of an account, or the choice between programs with one logo. Its
	// payload is the ID of the first account.
	ActionOpen = "agent-rail.open"
	// ActionPlace opens one of the places below the accounts. Its payload is
	// the ID of the place.
	ActionPlace = "agent-rail.place"
	// ActionMore lists the accounts that have no room in a low window.
	ActionMore = "agent-rail.more"
)

// Agent is an agent program that starts an agent, or an account that shows how
// much is left of its plan.
type Agent struct {
	ID string
	// Provider names the logo.
	Provider string
	Name     string
	// Model is what a new agent on a Program works with. Without one, it uses
	// its own.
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

// Place is a page that the rail opens from its lower end.
type Place struct {
	ID string
	// Label names the page and what is new there, for the tooltip.
	Label string
	Icon  string
	// Ink is quiet while nothing waits or runs there.
	Ink ui.SemanticColor
	// Open is the page that is on the screen.
	Open bool
}

type placeButton struct {
	*ui.RailButton
	place Place
}

func (b *placeButton) choose(action *ui.Action) {
	if action != nil {
		action.Payload = b.place.ID
	}
}

func (b *placeButton) Handle(ctx ui.EventContext, event ui.Event) ui.EventResult {
	result := b.RailButton.Handle(ctx, event)
	b.choose(result.Action)
	return result
}

func (b *placeButton) HandleControl(ctx ui.EventContext, op ui.ControlOperation) (ui.EventResult, error) {
	result, err := b.RailButton.HandleControl(ctx, op)
	b.choose(result.Action)
	return result, err
}

// Screen is the rail.
type Screen struct {
	ui.Base
	tokens  *ui.TokenSet
	agents  []Agent
	buttons []*agentButton
	places  []*placeButton
	details *ui.RailButton
	more    *ui.RailButton
	shown   int
}

// New creates an empty rail.
func New(tokens *ui.TokenSet) *Screen {
	return &Screen{Base: ui.NewBase(ScreenID), tokens: tokens, more: ui.NewRailButton(ui.NewID(ScreenID, "more"), "More agents", ActionMore)}
}

// SetDetails reserves the first position for the panel toggle.
func (s *Screen) SetDetails(open bool) {
	if s.details == nil {
		s.details = ui.NewRailButton(DetailsID, "", ActionDetails)
	}
	s.details.SetLabel(DetailsLabel(open))
	s.details.SetTokens(s.tokens)
	s.details.SetDisplay(ui.DetailsIcon.ForFont(s.tokens.NerdFont()), open, open)
}

func (s *Screen) top() int {
	if s.details != nil {
		return ui.RailStride
	}
	return 0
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
	type place struct {
		logo    string
		program bool
	}
	places := make(map[place]*agentButton)
	for _, agent := range s.agents {
		logo := place{fileicons.AgentLogo(agent.Provider), agent.Program}
		if same := places[logo]; logo.logo != "" && same != nil {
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

// SetPlaces replaces the pages at the lower end, top to bottom, and reports a
// change.
func (s *Screen) SetPlaces(places []Place) bool {
	if slices.EqualFunc(s.places, places, func(b *placeButton, place Place) bool { return b.place == place }) {
		return false
	}
	if len(s.places) != len(places) {
		s.places = make([]*placeButton, len(places))
		for i, place := range places {
			s.places[i] = &placeButton{RailButton: ui.NewRailButton(ui.NewID(ScreenID, place.ID), "", ActionPlace)}
		}
	}
	for i, place := range places {
		s.places[i].place = place
		s.places[i].SetLabel(place.Label)
	}
	return true
}

// PlaceAt returns the page at a row of the rail.
func (s *Screen) PlaceAt(row int) (Place, bool) {
	for _, button := range s.places {
		if b := button.Bounds(); row >= b.Y && row < b.Y+b.H {
			return button.place, true
		}
	}
	return Place{}, false
}

// AgentsAt returns the accounts of the logo at a row of the rail.
func (s *Screen) AgentsAt(row int) []Agent {
	row -= s.top()
	if i := row / ui.RailStride; row >= 0 && i < s.shown {
		return s.buttons[i].agents
	}
	return nil
}

// Children implements ui.Parent.
func (s *Screen) Children() []ui.Component {
	out := make([]ui.Component, 0, s.shown+2+len(s.places))
	if s.details != nil {
		out = append(out, s.details)
	}
	for _, button := range s.buttons[:s.shown] {
		out = append(out, button)
	}
	if s.shown < len(s.buttons) && !s.more.Bounds().Empty() {
		out = append(out, s.more)
	}
	for _, button := range s.places {
		out = append(out, button)
	}
	return out
}

// Measure implements ui.Component.
func (s *Screen) Measure(_ ui.LayoutContext, cs ui.Constraints) ui.Size {
	return cs.ClampSize(ui.Size{W: Width(s.tokens.Gutter()), H: cs.MaxH})
}

// Layout puts the logos on the rows of the navigation rail at the other side.
func (s *Screen) Layout(ctx ui.LayoutContext, r ui.Rect) {
	s.SetBounds(r)
	// The places have the rows of Errand and Settings at the other side: the
	// last icon stands on the last row.
	top := min(r.H, s.top())
	if s.details != nil {
		s.details.Layout(ctx, ui.Rect{W: r.W, H: top})
	}
	free := max(0, r.H-top-ui.RailStride*len(s.places))
	rows := (free + ui.RailStride - 1) / ui.RailStride
	s.shown = min(len(s.buttons), rows)
	if s.shown < len(s.buttons) {
		s.shown = max(0, rows-1)
	}
	place := func(button *ui.RailButton, i int, icon string) {
		button.SetTokens(s.tokens)
		button.SetDisplay(icon, false, false)
		button.Layout(ctx, ui.Rect{Y: top + i*ui.RailStride, W: r.W, H: min(ui.RailStride, free-i*ui.RailStride)})
	}
	for i, button := range s.buttons[:s.shown] {
		place(button.RailButton, i, s.mark(button.agents[0]))
	}
	s.more.Layout(ctx, ui.Rect{})
	if s.shown < len(s.buttons) && s.shown < rows {
		place(s.more, s.shown, "…")
	}
	for i, button := range s.places {
		button.SetTokens(s.tokens)
		button.SetInk(button.place.Ink)
		button.SetDisplay(button.place.Icon, button.place.Open, button.place.Open)
		button.SetIconRow(ui.RailStride - 1)
		y := r.H - ui.RailStride*(len(s.places)-i)
		button.Layout(ctx, ui.Rect{Y: max(top, y), W: r.W, H: max(0, y+ui.RailStride-max(top, y))})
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
	return ui.Semantics{Role: ui.RoleGroup, Label: "Agents and activity"}
}

// agentButton is one logo with its accounts, the one used last first.
type agentButton struct {
	*ui.RailButton
	agents []Agent
}

// name gives the button its words: the agent that a click starts, or the
// accounts with what is left of their plans.
func (b *agentButton) name() {
	var lines []string
	for _, agent := range b.agents {
		lines = append(lines, agent.title())
	}
	switch {
	case !b.agents[0].Program:
	case len(lines) == 1:
		lines[0] = "New chat · " + lines[0]
	default:
		lines = append([]string{"New chat"}, lines...)
	}
	b.SetLabel(strings.Join(lines, "\n"))
}

func (a Agent) title() string {
	facts := []string{a.Name, a.Model, a.Note}
	if !a.Program {
		facts[1] = ""
	}
	return strings.Join(slices.DeleteFunc(facts, func(fact string) bool { return fact == "" }), " · ")
}

// Paint adds the plan below the logo: a line as wide as the logo, in the ink of
// the logo for what is left. The account that a click offers first has it.
func (b *agentButton) Paint(buf *surface.CellBuffer, ox, oy int, ctx ui.PaintContext) {
	b.RailButton.Paint(buf, ox, oy, ctx)
	if r := b.Bounds(); b.agents[0].Metered && r.H >= ui.RailStride {
		b.PaintMeter(buf, ox, oy+r.Y+1, b.agents[0].Left)
	}
}

// choose says what a click does: one program starts, all else opens a menu.
func (b *agentButton) choose(action *ui.Action) {
	if action == nil {
		return
	}
	action.Payload = b.agents[0].ID
	if len(b.agents) > 1 || !b.agents[0].Program {
		action.ID = ActionOpen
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
