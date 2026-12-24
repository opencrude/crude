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
	// AgentDetailsActionsID is the page's footer bar: Back, Open agent and
	// Delete, docked at the bottom as on the Memory details.
	AgentDetailsActionsID ui.ComponentID = "workspace-hub/agents/details/actions"
	// ActionAgentDetailsBack returns from the details to the list.
	ActionAgentDetailsBack = "workspacehub.agent-details.back"
	// ActionAgentDetailsOpen opens the agent in a tab.
	ActionAgentDetailsOpen = "workspacehub.agent-details.open"
	// ActionAgentDetailsDelete reviews deleting the agent's conversation.
	ActionAgentDetailsDelete = "workspacehub.agent-details.delete"
)

// DetailFact is a labelled value, a full-width line or a section heading.
type DetailFact struct {
	Label, Value string
	Role         ui.SemanticColor
	Heading      bool
}

// AgentDetailsData is what the details page of one agent shows. The live
// facts come from the selected agent; Report is read from the saved
// conversation. Problem explains a report that could not be read.
type AgentDetailsData struct {
	Title    string
	Icon     ui.ActionIcon
	IconRole ui.SemanticColor
	State    string
	Subtitle string
	Facts    []DetailFact
	Usage    []DetailFact
	Loading  bool
	Problem  string
	Report   projectstore.AgentReport
	Read     time.Time
	// CanDelete enables Delete: a saved agent, or an open main agent that
	// is not Errand or Incognito.
	CanDelete bool
}

// AgentDetails shows the conversation, its activity and its usage by scope.
type AgentDetails struct {
	ui.Base
	tokens  *ui.TokenSet
	data    AgentDetailsData
	actions *ui.ActionBar
	scroll  pageScroll
	phone   bool // the app bar has the title and Back
	now     func() time.Time
}

// NewAgentDetails builds an empty details page.
func NewAgentDetails(tokens *ui.TokenSet) *AgentDetails {
	d := &AgentDetails{Base: ui.NewBase(AgentDetailsID), tokens: tokens, now: time.Now}
	d.actions = ui.NewDockedActionBar(AgentDetailsActionsID, tokens)
	d.actions.SetWrap(true)
	d.actions.SetBubbleTab(true)
	d.actions.SetCancelAction(ActionAgentDetailsBack)
	d.scroll = newPageScroll(AgentDetailsID, tokens)
	d.SetTokens(tokens)
	d.syncActions()
	return d
}

// syncActions publishes the footer: Back, Open agent, then Delete.
func (d *AgentDetails) syncActions() {
	button := func(label, action string, variant ui.ButtonVariant, enabled bool) ui.ActionBarButton {
		return ui.ActionBarButton{ID: ui.NewID(AgentDetailsActionsID, action), Label: label, Action: action, Variant: variant, Enabled: enabled}
	}
	buttons := []ui.ActionBarButton{
		button("Back", ActionAgentDetailsBack, ui.VariantSecondary, true),
		button("Open agent", ActionAgentDetailsOpen, ui.VariantPrimary, true),
		button("Delete", ActionAgentDetailsDelete, ui.VariantSecondary, d.data.CanDelete),
	}
	if d.phone {
		buttons = buttons[1:] // Back is in the app bar
	}
	d.actions.SetButtons(buttons...)
}

// SetTokens applies a theme.
func (d *AgentDetails) SetTokens(tokens *ui.TokenSet) {
	if tokens == nil {
		return
	}
	d.tokens = tokens
	d.actions.SetTokens(tokens)
	d.scroll.bar.SetTokens(tokens)
	d.scroll.bar.SetSurfaceBackground(ui.ColorBg)
}

// SetData updates the report without moving the reader when a title changes.
func (d *AgentDetails) SetData(data AgentDetailsData) {
	changed := data.CanDelete != d.data.CanDelete
	d.data = data
	if changed {
		d.syncActions()
	}
}

// Start returns to the first line when the user opens a row.
func (d *AgentDetails) Start() { d.scroll.model.ScrollTo(0) }

// Data is what the page shows now.
func (d *AgentDetails) Data() AgentDetailsData { return d.data }

// PreferredFocus is the page itself, so the keyboard can scroll it.
func (d *AgentDetails) PreferredFocus() ui.ComponentID { return AgentDetailsID }

// FocusOrder is the page, then its footer.
func (d *AgentDetails) FocusOrder() []ui.ComponentID {
	return []ui.ComponentID{AgentDetailsID, AgentDetailsActionsID}
}

// Children are the footer and the scrollbar.
func (d *AgentDetails) Children() []ui.Component {
	children := []ui.Component{d.actions}
	if !d.scroll.bar.Bounds().Empty() {
		children = append(children, d.scroll.bar)
	}
	return children
}

// Measure fills the space it is given.
func (d *AgentDetails) Measure(_ ui.LayoutContext, constraints ui.Constraints) ui.Size {
	return constraints.ClampSize(ui.Size{W: constraints.MaxW, H: constraints.MaxH})
}

// Layout scrolls the page above a footer that stays at the bottom, as on
// the Memory details. A narrow page wraps the footer onto more rows.
func (d *AgentDetails) Layout(ctx ui.LayoutContext, bounds ui.Rect) {
	d.SetBounds(bounds)
	d.scroll.bar.Layout(ctx, ui.Rect{})
	if bounds.Empty() {
		d.actions.Layout(ctx, ui.Rect{})
		return
	}
	if d.phone != ctx.Phone() {
		d.phone = ctx.Phone()
		d.actions.SetShowRule(!d.phone)
		d.syncActions()
	}
	if d.phone {
		footer := min(bounds.H, d.actions.HeightAt(ctx, bounds.W, bounds.H))
		top := max(0, bounds.H-1-footer)
		d.actions.Layout(ctx, ui.Rect{Y: top, W: bounds.W, H: footer})
		d.scroll.layout(ctx, ui.Rect{W: bounds.W, H: max(0, top-1)}, d.contentHeight)
		return
	}
	footer := min(bounds.H, d.actions.PreferredHeightAtWidth(bounds.W))
	d.actions.SetRuleBleed(ctx.DockRule(bounds.W))
	d.actions.Layout(ctx, ui.Rect{Y: bounds.H - footer, W: bounds.W, H: footer})
	d.scroll.layout(ctx, ui.Rect{W: bounds.W, H: bounds.H - footer}, d.contentHeight)
}

func (d *AgentDetails) contentHeight(width int) int {
	return d.paint(pen{width: width})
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
