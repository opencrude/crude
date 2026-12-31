package viewmodel

import (
	"slices"
	"strconv"
	"strings"

	tea "charm.land/bubbletea/v2"

	"crude/tui/rendering"
	"crude/tui/screens/activitylist"
	"crude/tui/screens/workspacehub"
	"crude/tui/surface"
	"crude/tui/ui"
	"crude/types/statuscenter"
	"crude/workspace/projectstore"
)

// The Workspace panel's Agents page is the sidebar's Agents list at the
// panel's width: the open agents with their subagents, then this workspace's
// saved agents, most recently used first. It has no accordion; two quiet
// headings name the groups. Rows, folds, menus and group operations are the
// sidebar's own; the page only adds cost and prompt counts to the details.
const (
	workspaceAgentsID ui.ComponentID = "workspace-hub/agents"
	// actionWorkspaceAgent carries one of the list's actions to the App, so
	// the sidebar's handlers never act on a row of this page.
	actionWorkspaceAgent       = "workspace.agents.choice"
	workspaceAgentsHeadingOpen = "heading:open"
	workspaceAgentsHeadingSave = "heading:saved"
)

type workspaceAgentsPage struct {
	ui.Base
	list *activitylist.Screen
	// rows caches the saved rows for this page's search state; the folds
	// are the sidebar's.
	rows previousAgentRows
	// details shows one agent in place of the list while detail is set.
	details *workspacehub.AgentDetails
	detail  *workspaceAgentDetail
}

func (m *App) newWorkspaceAgentsPage() *workspaceAgentsPage {
	p := &workspaceAgentsPage{Base: ui.NewBase(workspaceAgentsID)}
	p.list = activitylist.NewPanel(m.Theme, ui.NewID(workspaceAgentsID, "list"))
	p.list.SetKeepGroupSpacing(true)
	p.details = workspacehub.NewAgentDetails(ui.NewTokenSet(m.Theme))
	p.list.SetHeading("Agents")
	// One click on a row opens its details, as Enter does. The details
	// page and the row menu open the agent itself.
	p.list.SetActivateOnClick(true)
	p.list.EnableRowActions(true)
	selection := ui.NewSelectionBar(ui.NewID(workspaceAgentsID, "selection"), ui.NewTokenSet(m.Theme))
	p.list.SetSelectionBar(selection, func(rows []ui.ListItem) []ui.ActionBarButton {
		ops := m.resourceGroupOps(rows)
		buttons := make([]ui.ActionBarButton, 0, len(ops)+1)
		for _, op := range ops {
			buttons = append(buttons, ui.SelectionButton(op.id, op.label))
		}
		return append(buttons, ui.SelectionButton(ui.SelectionClear, "Deselect all"))
	})
	return p
}

func (p *workspaceAgentsPage) filterID() ui.ComponentID { return ui.NewID(p.list.ID(), "filter") }

// PreferredFocus is the search field, as on the other pages, or the open
// details.
func (p *workspaceAgentsPage) PreferredFocus() ui.ComponentID {
	if p.detail != nil {
		return p.details.PreferredFocus()
	}
	return p.filterID()
}

// FocusOrder visits the search, then the list; or the details.
func (p *workspaceAgentsPage) FocusOrder() []ui.ComponentID {
	if p.detail != nil {
		return p.details.FocusOrder()
	}
	return []ui.ComponentID{p.filterID(), ui.NewID(p.list.ID(), "list")}
}

func (p *workspaceAgentsPage) SetTokens(tokens *ui.TokenSet) {
	p.list.SetTokens(tokens)
	p.details.SetTokens(tokens)
}

func (p *workspaceAgentsPage) Children() []ui.Component {
	if p.detail != nil {
		return []ui.Component{p.details}
	}
	return []ui.Component{p.list}
}

func (p *workspaceAgentsPage) Measure(_ ui.LayoutContext, cs ui.Constraints) ui.Size {
	return cs.ClampSize(ui.Size{W: cs.MaxW, H: cs.MaxH})
}

func (p *workspaceAgentsPage) Layout(ctx ui.LayoutContext, r ui.Rect) {
	p.SetBounds(r)
	if p.detail != nil {
		p.list.Layout(ctx, ui.Rect{})
		p.details.Layout(ctx, ui.Rect{W: r.W, H: r.H})
		return
	}
	p.details.Layout(ctx, ui.Rect{})
	p.list.Layout(ctx, ui.Rect{W: r.W, H: r.H})
}

func (p *workspaceAgentsPage) Paint(*surface.CellBuffer, int, int, ui.PaintContext) {}

func (p *workspaceAgentsPage) HandleAction(_ ui.EventContext, a ui.Action) ui.EventResult {
	switch {
	case a.ID == ui.SelectionClear:
		return p.list.ClearMarks()
	case a.ID == activitylist.ActionActivate, a.ID == activitylist.ActionRowMenu, a.ID == activitylist.ActionToggleFold,
		a.ID == ui.SelectionMore, strings.HasPrefix(a.ID, resourceGroupPrefix),
		a.ID == workspacehub.ActionAgentDetailsBack, a.ID == workspacehub.ActionAgentDetailsOpen,
		a.ID == workspacehub.ActionAgentDetailsDelete:
		return ui.EventResult{Handled: true, Action: &ui.Action{ID: actionWorkspaceAgent, Payload: a}}
	}
	return ui.EventResult{Action: &a}
}

// PhoneTitle names the open agent, or is empty on the list
// (workspacehub.PhonePage).
func (p *workspaceAgentsPage) PhoneTitle() string {
	if p.detail == nil {
		return ""
	}
	return p.details.Data().Title
}

func (p *workspaceAgentsPage) Semantics() ui.Semantics {
	return ui.Semantics{Role: ui.RoleGroup, Label: "Agents"}
}

// syncWorkspaceAgents publishes the page's rows from the sidebar's
// projections. It runs when the panel refreshes, not every frame.
func (m *App) syncWorkspaceAgents() {
	p := m.hub.agents
	if p == nil {
		return
	}
	p.list.SetTokens(m.rootHost.Tokens())
	if p.list.SetItems(m.workspaceAgentItems()) {
		if host := m.hostOf(p.list.ID()); host != nil {
			host.MarkComponentPaint(p.list.ID())
		}
	}
	if p.detail != nil {
		p.details.SetTokens(m.rootHost.Tokens())
		before := p.details.Data()
		m.syncWorkspaceAgentDetails()
		if host := m.hostOf(p.details.ID()); host != nil {
			after := p.details.Data()
			if before.Title != after.Title || before.State != after.State || before.Subtitle != after.Subtitle ||
				before.Icon != after.Icon || !slices.Equal(before.Facts, after.Facts) || !slices.Equal(before.Usage, after.Usage) {
				host.MarkLayout()
			} else {
				host.MarkComponentPaint(p.details.ID())
			}
		}
	}
}

func (m *App) workspaceAgentItems() []ui.ListItem {
	p := m.hub.agents
	searching := p.list.Filtering()
	live := m.agentTreeItems(searching)
	saved, empty := m.savedAgentRows(&p.rows, &m.agents.accordion, searching)
	costs := make(map[string]projectstore.SessionCost, len(m.hub.reads.usage.Sessions))
	for _, cost := range m.hub.reads.usage.Sessions {
		costs[cost.SessionID] = cost
	}
	// Headings count main agents; subagents nest.
	heading := func(id, label string, rows []ui.ListItem) ui.ListItem {
		roots := 0
		for _, row := range rows {
			if row.Depth == 0 {
				roots++
			}
		}
		return ui.ListItem{ID: id, Label: label, Detail: strconv.Itoa(roots), Header: true}
	}
	items := make([]ui.ListItem, 0, len(live)+len(saved)+3)
	if len(live) > 0 {
		items = append(items, heading(workspaceAgentsHeadingOpen, "Current agents", live))
		for _, item := range live {
			items = append(items, m.withAgentFacts(item, costs))
		}
		if !m.phoneChrome() { // a touch row has its own space
			items = append(items, ui.ListItem{Spacer: true})
		}
	}
	items = append(items, heading(workspaceAgentsHeadingSave, "Previous agents", saved))
	if len(saved) == 0 {
		items = append(items, ui.ListItem{ID: "saved-empty", Label: empty, Disabled: true})
	}
	for _, item := range saved {
		items = append(items, m.withAgentFacts(item, costs))
	}
	// The details page has every fact, so a hover names only the agent and
	// its state.
	for i := range items {
		items[i].Tooltip = shortAgentTooltip(items[i].Tooltip)
	}
	return items
}

// shortAgentTooltip keeps the first line of a row's hover text and its
// state word, and says what a click and a right-click do.
func shortAgentTooltip(text string) string {
	if text == "" {
		return ""
	}
	first, _, _ := strings.Cut(text, "\n")
	return first + "\nClick for details. Right-click for actions."
}

// withAgentFacts adds what the panel has room for to a main agent's row:
// the prompt count and the cost of its whole conversation, subagents
// included, before the state or age the sidebar shows.
func (m *App) withAgentFacts(item ui.ListItem, costs map[string]projectstore.SessionCost) ui.ListItem {
	var facts []string
	if id, ok := strings.CutPrefix(item.ID, "agent:"); ok && item.Depth == 0 {
		if usage, found := m.ws.UsageSummary(id, statuscenter.UsageSession); found && usage.Cost.Known {
			facts = append(facts, rendering.FormatUsageCost(usage.Cost))
		}
	} else if id, ok := strings.CutPrefix(item.ID, sidebarItemPreviousPrefix); ok {
		if meta, found := m.savedSession(id); found && meta.TurnCount > 0 {
			facts = append(facts, countNoun(meta.TurnCount, "prompt"))
		}
		if cost, priced := costs[id]; priced && cost.CostUSD > 0 {
			facts = append(facts, workspacehub.USD(cost.CostUSD))
		}
	}
	if len(facts) == 0 {
		return item
	}
	if item.Detail != "" {
		facts = append(facts, item.Detail)
	}
	item.Detail = strings.Join(facts, " · ")
	return item
}

// handleWorkspaceAgentChoice runs a row action of the Agents page through
// the sidebar's owners. A click or Enter on a row opens its details; Open
// agent there, or in the row menu, opens the agent and returns the keyboard
// to its composer.
func (m *App) handleWorkspaceAgentChoice(a ui.Action) tea.Cmd {
	p := m.hub.agents
	if p == nil {
		return nil
	}
	item, _ := a.Payload.(ui.ListItem)
	owner, gen := m.ws, m.workspaces.switchGen.Load()
	valid := func() bool {
		return m.ws == owner && gen == m.workspaces.switchGen.Load() && m.workspacePageShown(workspacehub.TabAgents)
	}
	switch {
	case a.ID == activitylist.ActionActivate:
		if m.agentSessionOf(item) != "" {
			return m.openWorkspaceAgentDetails(item)
		}
		return m.activateAgentRow(item, m.openWorkspaceAgent)
	case a.ID == activitylist.ActionToggleFold:
		if item.Foldable {
			m.toggleAgentFold(item.ID)
			m.syncWorkspaceAgents()
		}
	case a.ID == activitylist.ActionRowMenu:
		rect, _ := m.mountedRowRect(p.list)
		return m.openRowMenu(rect, func(y int) bool {
			row, ok := p.list.ItemAtLocalY(y)
			return ok && row.ID == item.ID
		}, m.workspaceAgentMenu(item, valid))
	case a.ID == workspacehub.ActionAgentDetailsBack:
		m.closeWorkspaceAgentDetails()
	case a.ID == workspacehub.ActionAgentDetailsOpen:
		if detail := p.detail; detail != nil {
			return m.activateAgentRow(detail.item, m.openWorkspaceAgent)
		}
	case a.ID == workspacehub.ActionAgentDetailsDelete:
		// The review names what goes; the details close when it is gone.
		if detail := p.detail; detail != nil {
			if session := m.agentDeleteSession(detail.item); session != "" {
				return m.previewSessionClear(session)
			}
		}
	case a.ID == ui.SelectionMore:
		rows := p.list.MarkedItems()
		anchor, ok := m.screenRectOf(ui.NewID(workspaceAgentsID, "selection"))
		if len(rows) > 0 && ok {
			return m.openMenuFor(anchor, m.resourceGroupMenu(rows, valid))
		}
	case strings.HasPrefix(a.ID, resourceGroupPrefix):
		cmd := m.runResourceGroupOp(a.ID, p.list.MarkedItems())
		m.syncWorkspaceAgents()
		m.forceFrame()
		return cmd
	}
	m.forceFrame()
	return nil
}
