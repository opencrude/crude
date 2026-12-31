package viewmodel

import (
	"context"
	"fmt"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"

	"crude/agent/sessiondb"
	"crude/core/shellport"
	"crude/internal/damagedsession"
	"crude/tui/rendering"
	"crude/tui/screens/workspacehub"
	"crude/tui/ui"
	"crude/types/statuscenter"
	"crude/workspace/agentstate"
	"crude/workspace/projectstore"
)

// workspaceAgentDetail is the agent that the Agents page shows in detail.
// The report is read from the agent's whole saved conversation, so a
// subagent shows its root conversation's numbers.
type workspaceAgentDetail struct {
	item      ui.ListItem
	sessionID string
	sequence  uint64
	loading   bool
	problem   string
	report    projectstore.AgentReport
	read      time.Time
}

// workspaceAgentReportMsg is one finished read of an agent's report.
type workspaceAgentReportMsg struct {
	target     *workspaceAgentDetail
	owner      shellport.Workspace
	generation uint64
	sequence   uint64
	sessionID  string
	report     projectstore.AgentReport
	err        error
}

// workspaceAgentMenu is a row's menu on the Agents page: Details first, then
// the sidebar's actions. A selection of several rows gets the group menu.
func (m *App) workspaceAgentMenu(item ui.ListItem, valid func() bool) *ui.ContextMenuState {
	p := m.hub.agents
	menu := m.resourceRowMenu(p.list, item, m.agentItemMenu(item, true), valid)
	if rows, _ := p.list.ActionRows(item.ID); menu == nil || len(rows) > 1 || m.agentSessionOf(item) == "" {
		return menu
	}
	details := ui.ContextMenuItem{Label: "Details", Action: func() {
		if valid() {
			m.runDetachedAsyncCmd(m.openWorkspaceAgentDetails(item))
		}
	}}
	menu.Sections = append([]ui.ContextMenuSection{{Items: []ui.ContextMenuItem{details}}}, menu.Sections...)
	return menu
}

// workspaceAgentsMenuAt opens the menu of the Agents page row under the
// pointer.
func (m *App) workspaceAgentsMenuAt(mouse tea.Mouse) *ui.ContextMenuState {
	p := m.hub.agents
	if p == nil || p.detail != nil || !m.workspacePageShown(workspacehub.TabAgents) {
		return nil
	}
	rect, mounted := m.mountedRowRect(p.list)
	if !mounted || !rect.Contains(mouse.X, mouse.Y) {
		return nil
	}
	item, ok := p.list.ItemAtLocalY(mouse.Y - rect.Y)
	if !ok || item.Header || item.Disabled {
		return nil
	}
	owner, gen := m.ws, m.workspaces.switchGen.Load()
	return m.workspaceAgentMenu(item, func() bool {
		return m.ws == owner && gen == m.workspaces.switchGen.Load() && m.workspacePageShown(workspacehub.TabAgents)
	})
}

// agentSessionOf is the saved conversation of a row: an open agent's root
// session, a saved agent, or a saved subagent's root conversation.
func (m *App) agentSessionOf(item ui.ListItem) string {
	if target, ok := item.Payload.(previousChildTarget); ok {
		return target.rootSession
	}
	if id, ok := strings.CutPrefix(item.ID, sidebarItemPreviousPrefix); ok {
		return id
	}
	if id, ok := strings.CutPrefix(item.ID, "agent:"); ok && m.ws != nil && m.ws.AgentMgr() != nil {
		node := m.ws.AgentMgr().Node(id)
		for node != nil && node.Parent != nil {
			node = node.Parent
		}
		if node != nil {
			if session := m.ws.SessionsByAgent()[node.ID]; session != nil {
				return session.SessionID
			}
		}
	}
	return ""
}

// showAgentDetails routes a header action straight to the existing Agents
// page. The agent need not be visible in the filtered or folded list.
func (m *App) showAgentDetails(id string) tea.Cmd {
	node := m.ws.AgentMgr().Node(id)
	p := m.hub.agents
	if node == nil || p == nil {
		return nil
	}
	item := ui.ListItem{ID: "agent:" + id, Label: m.agentLabel(node)}
	if m.agentSessionOf(item) == "" {
		return nil
	}
	if p.detail != nil && p.detail.item.ID != item.ID {
		m.closeWorkspaceAgentDetails()
	}
	open := m.openWorkspaceHub(workspacehub.TabAgents)
	if p.detail != nil {
		return open
	}
	return tea.Batch(open, m.openWorkspaceAgentDetails(item))
}

// openWorkspaceAgentDetails shows one agent in place of the list and reads
// its report.
func (m *App) openWorkspaceAgentDetails(item ui.ListItem) tea.Cmd {
	p := m.hub.agents
	session := m.agentSessionOf(item)
	if p == nil || session == "" {
		return nil
	}
	p.detail = &workspaceAgentDetail{item: item, sessionID: session}
	p.details.Start()
	read := m.readWorkspaceAgentReport()
	if host := m.hostOf(p.ID()); host != nil {
		host.MarkLayout()
		host.Layout()
		host.Focus(p.details.PreferredFocus())
	}
	m.forceFrame()
	return read
}

// closeWorkspaceAgentDetails returns to the list. The list kept its cursor
// while the details were shown.
func (m *App) closeWorkspaceAgentDetails() {
	p := m.hub.agents
	if p == nil || p.detail == nil {
		return
	}
	p.detail = nil
	if host := m.hostOf(p.ID()); host != nil {
		host.MarkLayout()
		host.Layout()
		host.Focus(ui.NewID(p.list.ID(), "list"))
	}
	m.forceFrame()
}

func (m *App) readWorkspaceAgentReport() tea.Cmd {
	p := m.hub.agents
	if p == nil || p.detail == nil {
		return nil
	}
	detail := p.detail
	data, ok := m.workspaceData()
	if !ok {
		detail.problem = "Agent history is available when Crude runs with its background service."
		m.syncWorkspaceAgentDetails()
		return nil
	}
	detail.sequence++
	detail.loading = true
	m.syncWorkspaceAgentDetails()
	owner, generation, sequence, session := m.ws, m.workspaces.switchGen.Load(), detail.sequence, detail.sessionID
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	return m.clientIOCommand(ctx, func(ctx context.Context) tea.Msg {
		defer cancel()
		report, err := data.AgentReport(ctx, session)
		return workspaceAgentReportMsg{target: detail, owner: owner, generation: generation, sequence: sequence, sessionID: session, report: report, err: err}
	})
}

// applyWorkspaceAgentReport keeps only the newest read of the open agent.
func (m *App) applyWorkspaceAgentReport(msg workspaceAgentReportMsg) {
	p := m.hub.agents
	if p == nil || p.detail == nil || msg.target != p.detail || msg.owner != m.ws || msg.generation != m.workspaces.switchGen.Load() ||
		msg.sessionID != p.detail.sessionID || msg.sequence != p.detail.sequence {
		return
	}
	detail := p.detail
	detail.loading = false
	if msg.err != nil {
		detail.problem = "Crude could not read this agent's history. " + capitalizeFirst(msg.err.Error()) + "."
	} else {
		detail.problem, detail.report, detail.read = "", msg.report, time.Now()
	}
	m.syncWorkspaceAgentDetails()
	if host := m.hostOf(p.ID()); host != nil {
		host.MarkLayout()
	}
	m.forceFrame()
}

// syncWorkspaceAgentDetails publishes the open agent's current facts.
func (m *App) syncWorkspaceAgentDetails() {
	p := m.hub.agents
	if p == nil || p.detail == nil {
		return
	}
	detail := p.detail
	data := workspacehub.AgentDetailsData{
		Title: detail.item.Label, Loading: detail.loading, Problem: detail.problem,
		Report: detail.report, Read: detail.read,
	}
	if id, ok := strings.CutPrefix(detail.item.ID, "agent:"); ok && m.ws.AgentMgr().Node(id) != nil {
		node := m.ws.AgentMgr().Node(id)
		state := m.liveAgentState(node)
		data.Title = firstNonempty(m.agentLabel(node), detail.item.Label)
		data.Icon, data.IconRole = state.icon, state.tone
		data.State = firstNonempty(state.word, "Idle")
		m.fillLiveAgentFacts(&data, node)
	} else if meta, found := m.savedSession(detail.sessionID); found {
		state := savedAgentState(meta.HistoryOutcome)
		if id, child := strings.CutPrefix(detail.item.ID, sidebarItemSavedChildPrefix); child {
			for _, saved := range meta.HistoryChildren {
				if saved.ID == id {
					data.Title = firstNonempty(agentLine(saved.Name), detail.item.Label)
					break
				}
			}
		} else {
			data.Title = firstNonempty(agentLine(meta.AgentName.String), agentLine(meta.HistoryTitle), detail.item.Label)
		}
		data.Icon, data.IconRole, data.State = state.icon, state.tone, firstNonempty(state.word, "Saved")
		data.Facts = savedAgentFacts(meta, data.Title)
		data.Subtitle = agentLine(meta.Model)
		if meta.Damaged {
			data.State = "Cannot open"
			data.Problem = damagedsession.Err.UserText()
		}
	}
	data.CanDelete = m.agentDeleteSession(detail.item) != ""
	p.details.SetData(data)
}

// Keep current activity near the name and the detailed usage after the charts.
func (m *App) fillLiveAgentFacts(data *workspacehub.AgentDetailsData, node *agentstate.Node) {
	state, found := m.ws.Status().Agent(node.ID)
	if !found {
		state = statuscenter.AgentStatusSnapshot{Phase: statuscenter.AgentIdle, Detail: "Idle", ModelID: node.Model}
	}
	agentUsage, hasUsage := m.ws.UsageSummary(node.ID, statuscenter.UsageThisAgent)
	identity := m.ws.AgentModelIdentity(node.ID)
	model := firstNonempty(modelWithEffort(identity), "Model unavailable")
	subtitle := model
	provider := identity.ProviderID
	if provider != "" {
		subtitle = displayProvider(provider) + " / " + model
	}
	lines := []workspacehub.DetailFact{{Label: "Activity", Value: firstNonempty(state.Detail, string(state.Phase)), Role: ui.ColorMuted}}
	if state.CheckpointDetail != "" {
		lines = append(lines, workspacehub.DetailFact{Label: "Context summary", Value: state.CheckpointDetail, Role: ui.ColorMuted})
	}
	activity := m.ws.AgentActivity(node.ID)
	if activity.Summary != "" {
		lines = append(lines, workspacehub.DetailFact{Label: "Session", Value: activity.Summary, Role: ui.ColorMuted})
	}
	if node.IsActive() && state.ModelID != "" && state.ModelID != identity.ModelID {
		lines = append(lines, workspacehub.DetailFact{Label: "Active request", Value: state.ModelID + " / " + state.ProviderID, Role: ui.ColorMuted})
	}
	if activity.PendingModel != "" {
		lines = append(lines, workspacehub.DetailFact{Label: "Next model", Value: activity.PendingModel + " after this step", Role: ui.ColorMuted})
	}
	if agentUsage.ContextCheckpoint {
		lines = append(lines, workspacehub.DetailFact{Label: "Compacted context", Value: formatContext(contextForRoute(agentUsage, identity)), Role: ui.ColorMuted})
	} else if hasUsage {
		lines = append(lines, workspacehub.DetailFact{Label: "Last context", Value: formatContext(agentUsage) + " / " + agentUsage.ModelID, Role: contextRole(agentUsage)})
		lines = append(lines, workspacehub.DetailFact{Label: "Last request", Value: agentUsage.MeasuredAt.Local().Format("2006-01-02 15:04:05"), Role: ui.ColorMuted})
	}
	if state.TotalBytes > 0 {
		lines = append(lines, workspacehub.DetailFact{Label: "Request size", Value: rendering.FormatBytes(state.TotalBytes), Role: ui.ColorMuted})
	}
	if m.AgentView.IsHidden(node.ID) {
		lines = append(lines, workspacehub.DetailFact{Label: "Visibility", Value: "Minimized", Role: ui.ColorMuted})
	}
	if state.ReadOnly {
		lines = append(lines, workspacehub.DetailFact{Label: "Access", Value: "Read only", Role: ui.ColorMuted})
	}
	compact := ""
	if hasUsage {
		compact = usageTurns(agentUsage.Turns, agentUsage.TurnsKnown)
		compact += " · " + rendering.FormatUsageCost(agentUsage.Cost)
		if len(agentUsage.Models) > 1 {
			compact = fmt.Sprintf("%d models · %s", len(agentUsage.Models), compact)
		}
	}
	data.Subtitle = subtitle
	if summary := formatAgentState(state); summary != "" && !strings.EqualFold(summary, data.State) && !strings.EqualFold(summary, state.Detail) {
		data.Facts = append(data.Facts, workspacehub.DetailFact{Label: "State", Value: summary, Role: ui.ColorFg})
	}
	if compact != "" {
		data.Facts = append(data.Facts, workspacehub.DetailFact{Label: "Use", Value: compact, Role: ui.ColorFg})
	}
	data.Facts = append(data.Facts, lines...)
	data.Usage = m.agentUsageFacts(node.ID)
}

func (m *App) agentUsageFacts(agentID string) []workspacehub.DetailFact {
	var facts []workspacehub.DetailFact
	var previous statuscenter.UsageSummary
	for _, scope := range []statuscenter.UsageScope{statuscenter.UsageThisAgent, statuscenter.UsageSubtree, statuscenter.UsageSession} {
		summary, ok := m.ws.UsageSummary(agentID, scope)
		if !ok {
			continue
		}
		if len(facts) > 0 && usageEquivalent(previous, summary) {
			continue
		}
		lines := []workspacehub.DetailFact{
			{Label: "Turns", Value: usageTurns(summary.Turns, summary.TurnsKnown) + " (successful API calls)", Role: ui.ColorMuted},
			{Label: "Input", Value: formatUsageValue(summary.InputTotal), Role: ui.ColorFg},
			{Label: "Output", Value: formatUsageValue(summary.Output), Role: ui.ColorFg},
			{Label: "Cost", Value: formatCost(summary.Cost), Role: ui.ColorFg},
			{Label: "Requests", Value: fmt.Sprintf("%d", summary.Requests), Role: ui.ColorMuted},
			{Label: "Not from cache", Value: formatUsageValue(summary.UncachedInput), Role: ui.ColorMuted},
			{Label: "Cache read", Value: formatUsageValue(summary.CacheRead), Role: ui.ColorMuted},
			{Label: "Cache write", Value: formatUsageValue(summary.CacheWrite), Role: ui.ColorMuted},
		}
		if scope == statuscenter.UsageThisAgent && summary.LatestCache.Present {
			lines = append(lines, workspacehub.DetailFact{Label: "Last request cache", Value: firstNonempty(latestCacheRate(summary.LatestCache), "Not reported"), Role: ui.ColorMuted})
		}
		if summary.Reasoning.Known {
			lines = append(lines, workspacehub.DetailFact{Label: "Reasoning", Value: formatReasoning(summary), Role: ui.ColorMuted})
		}
		if len(summary.Models) > 0 {
			lines = append(lines, workspacehub.DetailFact{Value: "Usage by model", Heading: true})
			for _, model := range summary.Models {
				identity := firstNonempty(model.ModelID, "Unknown model")
				if model.ProviderID != "" {
					identity += " / " + model.ProviderID
				}
				if model.AccountID != "" {
					identity += " / " + m.ws.AccountName(model.AccountID)
				}
				lines = append(lines, workspacehub.DetailFact{Value: identity, Role: ui.ColorFg}, workspacehub.DetailFact{Value: usageTurns(model.Turns, model.TurnsKnown) + " · " + usageCount(model.Requests, "request") + " · " + formatCost(model.Cost), Role: ui.ColorMuted})
			}
		}
		facts = append(facts, workspacehub.DetailFact{Value: usageScopeLabel(scope), Heading: true})
		facts = append(facts, lines...)
		previous = summary
	}
	return facts
}

// savedAgentFacts are the committed facts of a saved conversation.
func savedAgentFacts(meta sessiondb.SessionMeta, title string) []workspacehub.DetailFact {
	var facts []workspacehub.DetailFact
	add := func(label, value string, role ui.SemanticColor) {
		if value != "" {
			facts = append(facts, workspacehub.DetailFact{Label: label, Value: value, Role: role})
		}
	}
	if subject := agentLine(meta.HistoryTitle); subject != title {
		add("Title", subject, ui.ColorFg)
	}
	add("Summary", strings.TrimSpace(rendering.SanitizeForTerminal(meta.HistorySummary)), ui.ColorFg)
	if meta.TurnCount > 0 {
		add("Prompts", countNoun(meta.TurnCount, "prompt"), ui.ColorMuted)
	}
	if count := len(meta.HistoryChildren); count > 0 {
		add("Subagents", countNoun(count, "subagent"), ui.ColorMuted)
	}
	if meta.CreatedAt > 0 {
		add("Started", time.Unix(0, meta.CreatedAt).Format("Jan 2, 2006 15:04"), ui.ColorMuted)
	}
	if meta.LastUsedAt > 0 {
		add("Last used", time.Unix(0, meta.LastUsedAt).Format("Jan 2, 2006 15:04"), ui.ColorMuted)
	}
	add("First prompt preview", strings.TrimSpace(rendering.SanitizeForTerminal(meta.FirstPrompt.String)), ui.ColorFg)
	return facts
}
