package viewmodel

import (
	"context"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"

	"crude/agent/sessiondb"
	"crude/core/shellport"
	"crude/tui/rendering"
	"crude/tui/screens/statusoverview"
	"crude/tui/screens/workspacehub"
	"crude/tui/ui"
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

// openWorkspaceAgentDetails shows one agent in place of the list and reads
// its report.
func (m *App) openWorkspaceAgentDetails(item ui.ListItem) tea.Cmd {
	p := m.hub.agents
	session := m.agentSessionOf(item)
	if p == nil || session == "" {
		return nil
	}
	p.detail = &workspaceAgentDetail{item: item, sessionID: session}
	m.syncWorkspaceAgentDetails()
	if host := m.hostOf(p.ID()); host != nil {
		host.MarkLayout()
		host.Layout()
		host.Focus(p.details.PreferredFocus())
	}
	m.forceFrame()
	return m.readWorkspaceAgentReport()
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
		return workspaceAgentReportMsg{owner: owner, generation: generation, sequence: sequence, sessionID: session, report: report, err: err}
	})
}

// applyWorkspaceAgentReport keeps only the newest read of the open agent.
func (m *App) applyWorkspaceAgentReport(msg workspaceAgentReportMsg) {
	p := m.hub.agents
	if p == nil || p.detail == nil || msg.owner != m.ws || msg.generation != m.workspaces.switchGen.Load() ||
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
	nerd := m.rootHost != nil && m.rootHost.Tokens().NerdFont()
	if id, ok := strings.CutPrefix(detail.item.ID, "agent:"); ok && m.ws.AgentMgr().Node(id) != nil {
		node := m.ws.AgentMgr().Node(id)
		state := m.liveAgentState(node)
		data.Title = firstNonempty(m.agentLabel(node), detail.item.Label)
		data.Icon, data.IconRole = state.icon, state.tone
		data.State = firstNonempty(state.word, "Idle")
		data.Facts = m.liveAgentFacts(node)
		if len(data.Facts) > 0 && data.Facts[0].Label == "Model" {
			data.Subtitle = data.Facts[0].Value
		}
	} else if meta, found := m.savedSession(detail.sessionID); found {
		state := savedAgentState(meta.HistoryOutcome)
		if _, child := detail.item.Payload.(previousChildTarget); !child {
			data.Title = firstNonempty(agentLine(meta.AgentName.String), agentLine(meta.HistoryTitle), detail.item.Label)
		}
		data.Icon, data.IconRole, data.State = state.icon, state.tone, firstNonempty(state.word, "Saved")
		data.Facts = savedAgentFacts(meta)
		data.Subtitle = agentLine(meta.Model)
	}
	if !nerd {
		data.Icon.Nerd = ""
	}
	p.details.SetData(data)
}

// liveAgentFacts are the facts that the Tabs page shows for an open agent,
// with its usage by scope.
func (m *App) liveAgentFacts(node *agentstate.Node) []workspacehub.DetailFact {
	var facts []workspacehub.DetailFact
	for _, item := range m.statusTabItems() {
		if item.ID != "agent:"+node.ID {
			continue
		}
		facts = append(facts, workspacehub.DetailFact{Label: "Model", Value: item.Subtitle, Role: ui.ColorFg})
		if item.Summary != "" {
			facts = append(facts, workspacehub.DetailFact{Label: "State", Value: item.Summary, Role: ui.ColorFg})
		}
		if item.Compact != "" {
			facts = append(facts, workspacehub.DetailFact{Label: "Use", Value: item.Compact, Role: ui.ColorFg})
		}
		facts = append(facts, detailFacts(item.Lines)...)
		for _, section := range item.Usage {
			facts = append(facts, workspacehub.DetailFact{Value: section.Label})
			facts = append(facts, detailFacts(section.Lines)...)
		}
		break
	}
	return facts
}

func detailFacts(lines []statusoverview.DetailLine) []workspacehub.DetailFact {
	facts := make([]workspacehub.DetailFact, 0, len(lines))
	for _, line := range lines {
		switch {
		case line.Blank:
		case line.Label == "":
			facts = append(facts, workspacehub.DetailFact{Label: " ", Value: line.Value, Role: line.Role})
		default:
			facts = append(facts, workspacehub.DetailFact{Label: line.Label, Value: line.Value, Role: line.Role})
		}
	}
	return facts
}

// savedAgentFacts are the committed facts of a saved conversation.
func savedAgentFacts(meta sessiondb.SessionMeta) []workspacehub.DetailFact {
	var facts []workspacehub.DetailFact
	add := func(label, value string, role ui.SemanticColor) {
		if value != "" {
			facts = append(facts, workspacehub.DetailFact{Label: label, Value: value, Role: role})
		}
	}
	add("Title", agentLine(meta.HistoryTitle), ui.ColorFg)
	add("Summary", strings.TrimSpace(rendering.SanitizeForTerminal(meta.HistorySummary)), ui.ColorFg)
	add("Outcome", savedAgentState(meta.HistoryOutcome).word, ui.ColorFg)
	add("Model", agentLine(meta.Model), ui.ColorFg)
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
	add("First prompt", rendering.TruncateVisual(promptLine(meta.FirstPrompt.String), 400, "…"), ui.ColorMuted)
	return facts
}
