package viewmodel

import (
	"strconv"

	"crude/tui/rendering"
	"crude/tui/ui"
	"crude/types/statuscenter"
)

func (c *agentHeaderMenu) readUsage(m *App) statuscenter.UsageSummary {
	usage, _ := m.ws.UsageSummary(c.node.ID, statuscenter.UsageThisAgent)
	return contextForRoute(usage, m.ws.AgentModelIdentity(c.node.ID))
}

// Use the same scoped totals as Agent details. Do not mix in the costs of
// children or apply the cumulative cache ratio to the latest request.
func (c *agentHeaderMenu) usageSections(m *App, u statuscenter.UsageSummary) []ui.ContextMenuSection {
	details := c.details(m)
	row := func(label, value string) ui.ContextMenuItem {
		return ui.ContextMenuItem{Label: label, Detail: value, Action: details}
	}
	var sections []ui.ContextMenuSection
	var current []ui.ContextMenuItem
	if u.ContextUsed.Known {
		current = append(current, row("Context", headerContextReport(u)))
		if u.ContextLimit.Known && u.ContextLimit.Value > 0 {
			left := u.ContextUsed
			left.Value = max(0, u.ContextLimit.Value-left.Value)
			current = append(current, row("Remaining", preciseUsageValue(left)))
		}
	}
	if u.LatestCache.Present {
		current = append(current, row("Latest cache", firstNonempty(latestCacheRate(u.LatestCache), "Not reported")))
	}
	if len(current) > 0 {
		sections = append(sections, ui.ContextMenuSection{Items: current})
	}
	if u.Requests > 0 {
		totals := []ui.ContextMenuItem{
			row("Output tokens", formatUsageValue(u.Output)),
			row("Cost", rendering.FormatUsageCost(u.Cost)),
			row("Input tokens", formatUsageValue(u.InputTotal)),
		}
		for _, metric := range []struct {
			label string
			value statuscenter.UsageValue
		}{
			{"Cache read", u.CacheRead}, {"Cache write", u.CacheWrite}, {"Not from cache", u.UncachedInput},
		} {
			if metric.value.Known {
				totals = append(totals, row(metric.label, formatUsageValue(metric.value)))
			}
		}
		if u.Reasoning.Known {
			label := "Reasoning tokens"
			if u.ReasoningInOut {
				label = "Reasoning in output"
			}
			totals = append(totals, row(label, formatUsageValue(u.Reasoning)))
		}
		totals = append(totals, row("Requests", strconv.Itoa(u.Requests)))
		if u.AgentTurns > 0 {
			totals = append(totals, row("Agent turns", strconv.Itoa(u.AgentTurns)))
		}
		sections = append(sections, ui.ContextMenuSection{SectionLabel: "Agent totals", Items: totals})
	}
	var last []ui.ContextMenuItem
	if u.ContextUsed.Known && m.canCompactDetails(c.node) {
		last = append(last, ui.ContextMenuItem{Label: "Compact now", Mark: c.mark(m, ui.CompactIcon.Nerd), Action: func() {
			if c.current(m) && m.canCompactDetails(c.node) {
				m.menus.command = m.executeSlashCommandWithRefs("/compact", nil)
			}
		}})
	}
	return append(sections, ui.ContextMenuSection{Items: append(last, row("Agent details", ""))})
}

// A streaming request or a late price can change totals without changing the
// header text. Rebuild only the open menu, and only for the fields it shows.
func (c *agentHeaderMenu) refreshUsage(m *App) {
	before, now := *c.usage, c.readUsage(m)
	if usageEquivalent(before, now) && before.ContextUsed == now.ContextUsed && before.ContextLimit == now.ContextLimit &&
		before.LatestCache == now.LatestCache && before.UncachedInput == now.UncachedInput && before.AgentTurns == now.AgentTurns && before.ReasoningInOut == now.ReasoningInOut {
		return
	}
	*c.usage = now
	c.menu.Sections = c.usageSections(m, now)
	m.refreshHeaderMenu(c.menu)
}
