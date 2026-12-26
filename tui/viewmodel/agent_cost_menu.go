package viewmodel

import (
	"cmp"
	"slices"
	"strings"

	"crude/tui/rendering"
	"crude/tui/screens/shellheader"
	"crude/tui/ui"
	"crude/types/statuscenter"
	"crude/workspace/agentstate"
)

// familyUsage is what an agent and all its subagents used. For a main agent
// that is its whole session.
func (m *App) familyUsage(node *agentstate.Node) statuscenter.UsageSummary {
	scope := statuscenter.UsageSubtree
	if node.Parent == nil {
		scope = statuscenter.UsageSession
	}
	usage, _ := m.ws.UsageSummary(node.ID, scope)
	return usage
}

// agentCostSegment is the cost in the header, from one cent up. A new agent, a
// free model or an unknown price has nothing to show.
func (m *App) agentCostSegment(node *agentstate.Node, target string) (shellheader.Segment, bool) {
	cost := m.familyUsage(node).Cost
	if cost.USD < 0.01 {
		return shellheader.Segment{}, false
	}
	return shellheader.Segment{Text: rendering.FormatUsageCost(cost), Role: ui.ColorMuted, Action: shellheader.CostAction, TargetID: target,
		Tooltip: "Session cost, with subagents", Priority: 3}, true
}

type agentCost struct {
	node *agentstate.Node
	cost statuscenter.CostValue
}

// familyCosts lists the agents with a cost: first the agent itself, then its
// subagents at any depth, the most expensive first.
func (m *App) familyCosts(node *agentstate.Node) []agentCost {
	var costs []agentCost
	var add func(*agentstate.Node)
	add = func(n *agentstate.Node) {
		if usage, ok := m.ws.UsageSummary(n.ID, statuscenter.UsageThisAgent); ok {
			costs = append(costs, agentCost{n, usage.Cost})
		}
		for _, child := range n.Children {
			add(child)
		}
	}
	add(node)
	first := 0
	if len(costs) > 0 && costs[0].node == node {
		first = 1
	}
	slices.SortStableFunc(costs[first:], func(a, b agentCost) int { return cmp.Compare(b.cost.USD, a.cost.USD) })
	return costs
}

func (c *agentHeaderMenu) costSections(m *App) []ui.ContextMenuSection {
	total := m.familyUsage(c.node)
	row := func(label string, cost statuscenter.CostValue, action func()) ui.ContextMenuItem {
		return ui.ContextMenuItem{Label: rendering.TruncateLine(label, 36), SearchText: label, Detail: rendering.FormatUsageCost(cost), Action: action}
	}
	costs := m.familyCosts(c.node)
	label := "Session total"
	if c.node.Parent != nil {
		label = "Total with subagents"
	}
	sections := []ui.ContextMenuSection{{Items: []ui.ContextMenuItem{row(label, total.Cost, c.details(m))}}}

	agents := make([]ui.ContextMenuItem, 0, len(costs))
	for _, agent := range costs {
		item := row(m.agentLabel(agent.node), agent.cost, func() {
			if c.current(m) {
				m.menus.command = m.showAgentDetails(agent.node.ID)
			}
		})
		item.ID = agent.node.ID
		agents = append(agents, item)
	}
	sections = append(sections, ui.ContextMenuSection{SectionLabel: "By agent", Searchable: len(agents) > costSearchRows, Items: agents})

	if len(total.Models) > 1 {
		models := make([]ui.ContextMenuItem, 0, len(total.Models))
		names := make(map[string]int)
		for _, model := range total.Models {
			names[model.ModelID]++
		}
		byCost := slices.Clone(total.Models)
		slices.SortStableFunc(byCost, func(a, b statuscenter.ModelUsage) int { return cmp.Compare(b.Cost.USD, a.Cost.USD) })
		for _, model := range byCost {
			name := firstNonempty(model.ModelID, "Unknown model")
			if names[model.ModelID] > 1 {
				name += " · " + m.ws.AccountName(model.AccountID)
			}
			models = append(models, row(name, model.Cost, c.details(m)))
		}
		sections = append(sections, ui.ContextMenuSection{SectionLabel: "By model", Items: models})
	}
	return sections
}

// costSearchRows is the longest list of agents without a search field.
const costSearchRows = 12

func (c *agentHeaderMenu) costMenu(m *App) *ui.ContextMenuState {
	menu := &ui.ContextMenuState{Title: "Session cost", Sections: c.costSections(m)}
	if c.node.Parent != nil {
		menu.Title = "Agent cost"
	}
	if menu.Sections[1].Searchable {
		menu.SearchPlaceholder = "Find an agent…"
	}
	shown := costText(menu.Sections)
	c.refresh = func() {
		if now := c.costSections(m); costText(now) != shown {
			shown, menu.Sections = costText(now), now
			if menu.SearchPlaceholder == "" {
				menu.Sections[1].Searchable = false // the open menu has no search field
			}
			m.refreshHeaderMenu(menu)
		}
	}
	return menu
}

// costText is everything that a cost menu shows.
func costText(sections []ui.ContextMenuSection) string {
	var text strings.Builder
	for _, section := range sections {
		for _, item := range section.Items {
			text.WriteString(item.ID)
			text.WriteByte('\x00')
			text.WriteString(item.SearchText)
			text.WriteByte('\x00')
			text.WriteString(item.Detail)
			text.WriteByte('\n')
		}
	}
	return text.String()
}
