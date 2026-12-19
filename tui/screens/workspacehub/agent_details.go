package workspacehub

import (
	"time"

	"crude/workspace/projectstore"

	"crude/tui/cell"
	"crude/tui/surface"
	"crude/tui/ui"
)

const (
	// AgentDetailsID is the details page of one agent on the Agents tab.
	AgentDetailsID ui.ComponentID = "workspace-hub/agents/details"
	agentBackID    ui.ComponentID = "workspace-hub/agents/details/back"
	agentOpenID    ui.ComponentID = "workspace-hub/agents/details/open"
	// ActionAgentDetailsBack returns from the details to the list.
	ActionAgentDetailsBack = "workspacehub.agent-details.back"
	// ActionAgentDetailsOpen opens the agent in a tab.
	ActionAgentDetailsOpen = "workspacehub.agent-details.open"
)

// DetailFact is one labelled value. A fact with no label is a heading.
type DetailFact struct {
	Label, Value string
	Role         ui.SemanticColor
}

// AgentDetailsData is what the details page of one agent shows. The live
// facts are the ones the Tabs page shows; Report is read from the saved
// conversation. Problem explains a report that could not be read.
type AgentDetailsData struct {
	Title    string
	Icon     ui.ActionIcon
	IconRole ui.SemanticColor
	State    string
	Subtitle string
	Facts    []DetailFact
	Loading  bool
	Problem  string
	Report   projectstore.AgentReport
	Read     time.Time
}

// AgentDetails shows one agent: headline numbers, charts of its spend,
// context use, disk use, events and how the person steered it, its tools
// and models, then every fact the Tabs page shows.
type AgentDetails struct {
	ui.Base
	tokens *ui.TokenSet
	data   AgentDetailsData
	back   *ui.Button
	open   *ui.Button
	scroll pageScroll
	now    func() time.Time
}

// NewAgentDetails builds an empty details page.
func NewAgentDetails(tokens *ui.TokenSet) *AgentDetails {
	d := &AgentDetails{Base: ui.NewBase(AgentDetailsID), tokens: tokens, now: time.Now}
	d.back = ui.NewButton(agentBackID, "Back", ActionAgentDetailsBack)
	d.back.SetVariant(ui.VariantSecondary)
	d.back.SetWheelTarget(AgentDetailsID)
	d.open = ui.NewButton(agentOpenID, "Open agent", ActionAgentDetailsOpen)
	d.open.SetVariant(ui.VariantPrimary)
	d.open.SetWheelTarget(AgentDetailsID)
	d.scroll = newPageScroll(AgentDetailsID, tokens)
	d.SetTokens(tokens)
	return d
}

// SetTokens applies a theme.
func (d *AgentDetails) SetTokens(tokens *ui.TokenSet) {
	if tokens == nil {
		return
	}
	d.tokens = tokens
	for _, button := range []*ui.Button{d.back, d.open} {
		button.SetTokens(tokens)
		button.SetSurfaceBackground(tokens.Color(ui.ColorBg))
	}
	d.scroll.bar.SetTokens(tokens)
	d.scroll.bar.SetSurfaceBackground(ui.ColorBg)
}

// SetData replaces what the page shows. A new agent starts at the top.
func (d *AgentDetails) SetData(data AgentDetailsData) {
	if data.Title != d.data.Title {
		d.scroll.model.ScrollTo(0)
	}
	d.data = data
}

// Data is what the page shows now.
func (d *AgentDetails) Data() AgentDetailsData { return d.data }

// PreferredFocus is the page itself, so the keyboard can scroll it.
func (d *AgentDetails) PreferredFocus() ui.ComponentID { return AgentDetailsID }

// FocusOrder is the page, Back, then Open agent.
func (d *AgentDetails) FocusOrder() []ui.ComponentID {
	return []ui.ComponentID{AgentDetailsID, agentBackID, agentOpenID}
}

// Children are the two buttons and the scrollbar.
func (d *AgentDetails) Children() []ui.Component {
	children := []ui.Component{d.back, d.open}
	if !d.scroll.bar.Bounds().Empty() {
		children = append(children, d.scroll.bar)
	}
	return children
}

// Measure fills the space it is given.
func (d *AgentDetails) Measure(_ ui.LayoutContext, constraints ui.Constraints) ui.Size {
	return constraints.ClampSize(ui.Size{W: constraints.MaxW, H: constraints.MaxH})
}

// Layout puts Back at the start of the first row and Open agent at its end.
func (d *AgentDetails) Layout(ctx ui.LayoutContext, bounds ui.Rect) {
	d.SetBounds(bounds)
	d.back.Layout(ctx, ui.Rect{})
	d.open.Layout(ctx, ui.Rect{})
	d.scroll.bar.Layout(ctx, ui.Rect{})
	if bounds.Empty() {
		return
	}
	d.scroll.layout(ctx, bounds, d.contentHeight)
	if d.scroll.model.Offset() == 0 {
		w := d.back.Measure(ctx, ui.Loose(d.scroll.width, 1)).W
		d.back.Layout(ctx, ui.Rect{W: min(w, d.scroll.width), H: 1})
		d.scroll.placeAction(ctx, d.open, 0, w+1)
	}
}

func (d *AgentDetails) contentHeight(width int) int {
	return d.paint(pen{width: width}) + 1
}

// Paint draws the page.
func (d *AgentDetails) Paint(buf *surface.CellBuffer, originX, originY int, _ ui.PaintContext) {
	bounds := d.Bounds()
	ui.FillRect(buf, originX, originY, bounds, cell.BlankCell(d.tokens.Color(ui.ColorBg)))
	d.paint(d.scroll.pen(buf, d.tokens, originX+bounds.X, originY+bounds.Y))
}

// Handle scrolls the page. Escape goes back to the list.
func (d *AgentDetails) Handle(_ ui.EventContext, evt ui.Event) ui.EventResult {
	if evt.IsKey() && evt.Key.String() == "esc" {
		return ui.EventResult{Handled: true, Action: &ui.Action{ID: ActionAgentDetailsBack}}
	}
	if d.scroll.handle(evt) {
		return ui.EventResult{Handled: true, Invalidate: ui.InvalidateLayout | ui.InvalidatePaint}
	}
	return ui.EventResult{}
}

// Semantics describes the page.
func (d *AgentDetails) Semantics() ui.Semantics {
	return ui.Semantics{Role: ui.RoleGroup, Label: "Agent details", Description: d.data.Title}
}

var _ ui.Parent = (*AgentDetails)(nil)
