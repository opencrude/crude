package viewmodel

import (
	"encoding/json"
	"time"

	tea "charm.land/bubbletea/v2"

	"crude/agent/provider"
	"crude/core/shellport"
	"crude/tui/rendering"
	"crude/tui/screens/agentrail"
	settingsui "crude/tui/screens/settingspages"
	"crude/tui/ui"
	"crude/tui/window"
	"crude/types/setting"
)

// agentRail is the roster of the signed-in agents at the right edge. The
// accounts come from the application settings, which a change marks stale.
type agentRail struct {
	accounts []agentrail.Agent
	hidden   bool
	// known is false after a change of the settings or of a usage reading.
	known bool
}

// agentRailShell is the narrowest shell that has room for the rail.
const agentRailShell = 110

// agentRailWidth is the width of the rail, or 0 when nobody is signed in, the
// window is narrow or the person hides it.
func (m *App) agentRailWidth() int {
	if !m.framed() || m.width < agentRailShell || m.activity.agents.hidden || len(m.activity.agents.accounts) == 0 {
		return 0
	}
	return agentrail.Width
}

// syncAgentRail brings the roster and the usage of the plans to the rail. A
// frame costs nothing while no setting and no reading changes.
func (m *App) syncAgentRail() {
	rail := &m.activity.agents
	if m.ws == nil || rail.known {
		return
	}
	rail.known = true
	defaults := m.ws.AppDefaults()
	rail.hidden = !defaults.UI.ShowAgentRailOrDefault()
	rail.accounts = m.signedInAgents(defaults)
	if m.activity.rail == nil {
		m.activity.rail = agentrail.New(m.rootHost.Tokens())
		m.shell.SetScreen(shellAgentRailSlot, m.activity.rail)
	}
	m.activity.rail.SetTokens(m.rootHost.Tokens())
	if m.activity.rail.SetAgents(rail.accounts) {
		m.rootHost.MarkLayout()
	}
}

// signedInAgents lists the accounts that can lead an agent: agent programs
// first, because they are agents of their own.
func (m *App) signedInAgents(defaults setting.App) []agentrail.Agent {
	var programs, others []agentrail.Agent
	for _, id := range settingsui.AccountOrder(defaults.Accounts) {
		account := defaults.Accounts[id]
		if account.Connection.APIStandard == provider.DrivenProtocolID {
			continue // it drives agents, and has no model
		}
		agent := agentrail.Agent{ID: id, Provider: settingsui.AccountAgent(account), Name: rendering.SanitizeForTerminal(setting.AccountName(defaults.Accounts, id)), Note: m.planNote(id)}
		if account.Connection.APIStandard != provider.AgentProtocolID {
			others = append(others, agent)
			continue
		}
		programs = append(programs, agent)
	}
	return append(programs, others...)
}

// agentLogo is the logo of the account that an agent works with, or "" when
// the terminal or the account has none.
func (m *App) agentLogo(agentID string) string {
	session := m.ws.SessionForAgent(agentID)
	if session == nil || session.Incognito || session.Settings == nil {
		return ""
	}
	account := session.Settings.Effective.AccountID
	for _, agent := range m.activity.agents.accounts {
		if agent.ID == account {
			return m.rootHost.Tokens().AgentLogo(agent.Provider)
		}
	}
	return ""
}

// planNote is the last known usage of an account. It never reads the usage.
func (m *App) planNote(id string) string {
	for _, account := range m.errand.usage.accounts {
		if account.id == id && account.supported && !account.read.IsZero() {
			return account.detail
		}
	}
	return ""
}

// planKnown reports that the service named what is left of an account.
func (m *App) planKnown(id string) bool {
	for _, account := range m.errand.usage.accounts {
		if account.id == id {
			return account.remaining >= 0 || account.detail != usageUnavailable && account.detail != usageNotReported
		}
	}
	return false
}

// planRows are the limits of an account as its service last reported them: how
// much is left and when it is free again. They never read the usage.
func (m *App) planRows(agent agentrail.Agent, open func()) []ui.ContextMenuItem {
	var rows []ui.ContextMenuItem
	for _, account := range m.errand.usage.accounts {
		if account.id != agent.ID || !account.supported || account.read.IsZero() {
			continue
		}
		for _, window := range account.plan.Windows {
			rows = append(rows, ui.ContextMenuItem{Label: settingsui.PlanWindowName(window.Minutes), Detail: settingsui.PlanWindowValue(window, time.Now()), Action: open})
		}
	}
	if len(rows) == 0 && agent.Note != "" && m.planKnown(agent.ID) {
		rows = append(rows, ui.ContextMenuItem{Label: "Left", Detail: agent.Note, Action: open})
	}
	return rows
}

// accountAgentItems start the agent of request on one of the accounts, in the
// pane of group.
func (m *App) accountAgentItems(group window.GroupID, request newAgentRequest) []ui.ContextMenuItem {
	fence, tokens := m.agentMenuFence(group), m.rootHost.Tokens()
	agents := m.signedInAgents(m.ws.AppDefaults())
	items := make([]ui.ContextMenuItem, 0, len(agents))
	for _, agent := range agents {
		request.account = agent.ID
		start := request
		item := ui.ContextMenuItem{ID: "agent-account/" + agent.ID, Label: agent.Name, Detail: agent.Note, Mark: tokens.AgentLogo(agent.Provider),
			Action: fence(func() { m.runDetachedAsyncCmd(m.startNewAgent(start)) })}
		if item.Mark == "" && tokens.NerdFont() {
			item.Mark = activityAgents.Icon(true)
		}
		items = append(items, item)
	}
	return items
}

// accountAgentMenu lists the accounts that have no room on the rail.
func (m *App) accountAgentMenu(group window.GroupID) *ui.ContextMenuState {
	return &ui.ContextMenuState{Title: "New agent", SearchPlaceholder: "Find an account", Sections: []ui.ContextMenuSection{{Searchable: true, Items: m.accountAgentItems(group, newAgentRequest{})}}}
}

// chooseAgentAccount asks which account starts a new agent while the main agent
// has none. The choice of the main agent for later is the last row.
func (m *App) chooseAgentAccount(request newAgentRequest) (tea.Cmd, bool) {
	accounts := m.accountAgentItems(0, request)
	if request.role != "" || request.account != "" || len(accounts) == 0 {
		return nil, false
	}
	setup := m.withMenuIcon(ui.ActionIcon{Nerd: "\uf013"}, ui.ContextMenuItem{Label: "Choose for every new agent…", Action: func() { m.runDetachedAsyncCmd(m.openApplicationMainAgent()) }})
	menu := &ui.ContextMenuState{Title: "Start the agent on", SearchPlaceholder: "Find an account", Sections: []ui.ContextMenuSection{
		{SectionLabel: "Start the agent on", Searchable: true, Items: accounts}, {Items: []ui.ContextMenuItem{setup}},
	}}
	return m.openMenuFor(ui.Rect{}, menu), true
}

// agentRailMenu is the menu of one logo, or of the rail below them.
func (m *App) agentRailMenu(row int) *ui.ContextMenuState {
	fence := m.agentMenuFence(0)
	menu := &ui.ContextMenuState{Title: "Agents"}
	if agent, ok := m.activity.rail.AgentAt(row); ok {
		_, private := m.ws.(shellport.IncognitoSessions)
		start := func(request newAgentRequest) func() {
			return fence(func() { m.runDetachedAsyncCmd(m.startNewAgent(request)) })
		}
		settings := func() { m.openSettingsPage(settingsui.PageAccounts, agent.ID) }
		menu.Title = agent.Name
		if logo := m.rootHost.Tokens().AgentLogo(agent.Provider); logo != "" {
			menu.Title = logo + " " + agent.Name
		}
		menu.Sections = append(menu.Sections, ui.ContextMenuSection{Items: []ui.ContextMenuItem{
			m.withMenuIcon(ui.AgentIcon, ui.ContextMenuItem{Label: "New agent", Action: start(newAgentRequest{account: agent.ID})}),
			m.withMenuIcon(ui.IncognitoIcon, ui.ContextMenuItem{Label: "New incognito agent", Disabled: !private, Action: start(newAgentRequest{account: agent.ID, incognito: true})}),
		}})
		if usage := m.planRows(agent, fence(settings)); len(usage) > 0 {
			menu.Sections = append(menu.Sections, ui.ContextMenuSection{SectionLabel: usageSectionLabel, Items: usage})
		}
		menu.Sections = append(menu.Sections, ui.ContextMenuSection{Items: []ui.ContextMenuItem{
			m.withMenuIcon(ui.ActionIcon{Nerd: "\uf013"}, ui.ContextMenuItem{Label: "Account settings", Action: fence(settings)}),
		}})
	}
	menu.Sections = append(menu.Sections, ui.ContextMenuSection{Items: []ui.ContextMenuItem{
		m.withMenuIcon(ui.PersonIcon, ui.ContextMenuItem{Label: "Manage accounts", Action: fence(m.openApplicationAccounts)}),
		m.withMenuIcon(ui.HideIcon, ui.ContextMenuItem{Label: "Hide this bar", Action: fence(func() { m.runDetachedAsyncCmd(m.hideAgentRail()) })}),
	}})
	return menu
}

// hideAgentRail saves the choice. Settings, Appearance shows the bar again.
func (m *App) hideAgentRail() tea.Cmd {
	hidden, _ := json.Marshal(false)
	return m.saveSettingsShortcut(setting.ScopeApplication, []setting.Edit{{Path: []string{"ui", "show_agent_rail"}, After: hidden}}, "The agents are hidden. Settings, Appearance shows them again.", nil, 0)
}
