package viewmodel

import (
	"encoding/json"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"

	"crude/agent/provider"
	"crude/agent/session"
	"crude/core/shellport"
	"crude/tui/rendering"
	"crude/tui/screens/agentrail"
	settingsui "crude/tui/screens/settingspages"
	"crude/tui/screens/workspacehub"
	"crude/tui/ui"
	"crude/tui/window"
	"crude/types/setting"
)

// agentRail is the roster of the signed-in agents at the right edge. The
// accounts come from the application settings, which a change marks stale.
type agentRail struct {
	accounts []agentrail.Agent
	hidden   bool
	// used is the last work of an agent on each account, by its ID.
	used map[string]accountWork
	// agents are the settings of the roles, for the model of the one that leads
	// from the start page.
	agents setting.Agents
	// known is false after a change of the settings, of the saved agents or of
	// a usage reading.
	known bool
}

// accountWork is when an agent last worked on an account, and with which model.
type accountWork struct {
	at    int64
	model string
}

// agentRailShell is the narrowest shell that has room for the rail.
const agentRailShell = 110

// agentRailWidth is the width of the rail, or 0 when the window is narrow or
// the person hides it.
func (m *App) agentRailWidth() int {
	if !m.framed() || m.width < agentRailShell || m.activity.agents.hidden {
		return 0
	}
	return agentrail.Width
}

// syncAgentRail brings the roster and the usage of the plans to the rail. A
// frame costs nothing while no setting and no reading changes.
func (m *App) syncAgentRail() {
	rail := &m.activity.agents
	if m.ws == nil {
		return
	}
	if rail.known {
		m.syncRailPlaces()
		return
	}
	defaults := m.ws.AppDefaults()
	rail.used, rail.agents = m.accountUse(), m.ws.LoadAppSettings().Agents
	rail.known = true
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
	m.syncRailPlaces()
}

// syncRailPlaces puts MCP servers, background jobs and Notices at the lower end
// of the rail. An icon has color while something runs or is unread there, and
// its tooltip has the number. The footer has the counts without the rail.
func (m *App) syncRailPlaces() {
	if m.activity.rail == nil || m.agentRailWidth() == 0 {
		return
	}
	unread, running := m.workspaceCounts()
	nerd := m.rootHost.Tokens().NerdFont()
	place := func(tab workspacehub.Tab, icon ui.ActionIcon, name string, count int, state string, ink ui.SemanticColor) agentrail.Place {
		label := name
		if count > 0 {
			label += " · " + strconv.Itoa(count) + " " + state
		} else {
			ink = ui.ColorMuted
		}
		return agentrail.Place{ID: string(tab), Label: label, Icon: icon.ForFont(nerd), Ink: ink, Open: m.workspacePageShown(tab)}
	}
	if m.activity.rail.SetPlaces([]agentrail.Place{
		place(workspacehub.TabTools, ui.ActionIcon{Text: "M", Nerd: ui.ConnectIcon.Nerd}, "MCP servers", len(m.capabilities.activity.servers), "connected", ui.ColorFg),
		place(workspacehub.TabJobs, ui.ActionIcon{Text: "J", Nerd: ui.JobsIcon.Nerd}, "Background jobs", running, "running", ui.ColorSuccess),
		place(workspacehub.TabNotices, ui.ActionIcon{Text: "N", Nerd: "\uf0f3"}, "Notices", unread, "new", ui.ColorAccent2),
	}) {
		m.rootHost.MarkLayout()
	}
}

// accountUse is the last work of this workspace on each account.
func (m *App) accountUse() map[string]accountWork {
	m.refreshWorkspaceSessions(false)
	used := make(map[string]accountWork)
	for _, meta := range m.workspaces.sessions.sessions {
		if at, last := max(meta.LastUsedAt, meta.CreatedAt), used[meta.AccountID]; at >= last.at {
			used[meta.AccountID] = accountWork{at: at, model: firstNonempty(meta.Model, last.model)}
		}
	}
	return used
}

// accountModel names the model of a new agent on an account, as
// workspace.NewAccountSession chooses it: the one of the main agent on its own
// account, else the one of the last work there.
func (m *App) accountModel(id string, defaults setting.App) string {
	main, account := defaults.Agents.Categories["default"], defaults.Accounts[id]
	last := m.activity.agents.used[id].model
	switch {
	case main.AccountID == id && main.Model != "":
		return main.Model
	case account.Connection.APIStandard == provider.AgentProtocolID:
		if last == session.AgentDefaultModel {
			return "" // the program does not say which one it is
		}
		return last
	case last == "" && account.ProviderID == defaults.Accounts[main.AccountID].ProviderID:
		return main.Model
	}
	return last
}

// usageOnRail reports that the logos at the right edge show the plans. The
// Errand icon shows a plan only while they do not.
func (m *App) usageOnRail() bool { return m.agentRailWidth() > 0 }

// signedInAgents lists the accounts that can lead an agent: agent programs
// first, because they are agents of their own.
func (m *App) signedInAgents(defaults setting.App) []agentrail.Agent {
	var programs, others []agentrail.Agent
	for _, id := range settingsui.AccountOrder(defaults.Accounts) {
		account := defaults.Accounts[id]
		if account.Connection.APIStandard == provider.DrivenProtocolID {
			continue // it drives agents, and has no model
		}
		agent := agentrail.Agent{ID: id, Provider: settingsui.AccountAgent(account), Name: rendering.SanitizeForTerminal(setting.AccountName(defaults.Accounts, id)), Note: m.planNote(id), Model: m.accountModel(id, defaults), Used: m.activity.agents.used[id].at}
		agent.Left, agent.Metered = m.planLeft(id)
		if account.Connection.APIStandard != provider.AgentProtocolID {
			others = append(others, agent)
			continue
		}
		agent.Program = true
		programs = append(programs, agent)
	}
	return append(programs, others...)
}

// accountFacts are the words after an account in a list: its model and, when its
// service tells it, how much of the plan is left.
func accountFacts(agent agentrail.Agent) string {
	facts := []string{firstNonempty(agent.Model, "Choose a model")}
	if agent.Model == "" && agent.Program {
		facts[0] = "Its own model"
	}
	if agent.Metered {
		facts = append(facts, fmt.Sprintf("%d%% left", agent.Left))
	}
	return strings.Join(facts, " · ")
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

// planNote is the last known usage of an account, or "" when its service told
// nothing: beside a name, "Unavailable" would speak about the agent. It never
// reads the usage.
func (m *App) planNote(id string) string {
	for _, account := range m.errand.usage.accounts {
		if account.id == id && account.supported && !account.read.IsZero() && m.planKnown(id) {
			return account.detail
		}
	}
	return ""
}

// planLeft is the percentage that is left of the plan of an account. It never
// reads the usage.
func (m *App) planLeft(id string) (percent int, known bool) {
	for _, account := range m.errand.usage.accounts {
		if account.id == id && account.supported && !account.read.IsZero() {
			return account.remaining, account.remaining >= 0
		}
	}
	return 0, false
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

// startOn returns the action that starts the agent of request on an account, in
// the pane of group.
func (m *App) startOn(group window.GroupID, request newAgentRequest) func(agentrail.Agent) func() {
	fence := m.agentMenuFence(group)
	return func(agent agentrail.Agent) func() {
		start := request
		start.account = agent.ID
		return fence(func() { m.runDetachedAsyncCmd(m.startNewAgent(start)) })
	}
}

// accountItems lists every signed-in account and agent program. pick is what a
// row does with its account.
func (m *App) accountItems(pick func(agentrail.Agent) func()) []ui.ContextMenuItem {
	return m.agentItems(m.signedInAgents(m.ws.AppDefaults()), pick)
}

// agentItems lists agents with their logos. The accounts of one service stand
// together, because the logo is all that tells the service.
func (m *App) agentItems(agents []agentrail.Agent, pick func(agentrail.Agent) func()) []ui.ContextMenuItem {
	tokens := m.rootHost.Tokens()
	items := make([]ui.ContextMenuItem, 0, len(agents))
	for i, agent := range agents {
		first := slices.IndexFunc(agents, func(other agentrail.Agent) bool { return other.Provider == agent.Provider })
		if first != i {
			continue // it stands below the first one
		}
		for _, agent := range agents[i:] {
			if agent.Provider != agents[i].Provider {
				continue
			}
			mark := tokens.AgentLogo(agent.Provider)
			if mark == "" && tokens.NerdFont() {
				mark = activityAgents.Icon(true)
			}
			items = append(items, ui.ContextMenuItem{ID: "agent-account/" + agent.ID, Label: agent.Name, Detail: accountFacts(agent),
				SearchText: agent.Provider + " " + agent.Model, Mark: mark, Action: pick(agent)})
		}
	}
	return items
}

// accountAgentMenu lists the accounts that have no room on the rail.
func (m *App) accountAgentMenu(group window.GroupID) *ui.ContextMenuState {
	return &ui.ContextMenuState{Title: "New agent", SearchPlaceholder: "Find an account", Sections: []ui.ContextMenuSection{{Searchable: true, Items: m.accountItems(m.startOn(group, newAgentRequest{}))}}}
}

// chooseRailAccount asks which account of a logo starts an agent. The one used
// last is the first row, so a second click or Enter starts it.
func (m *App) chooseRailAccount(agents []agentrail.Agent) tea.Cmd {
	if len(agents) == 0 {
		return nil
	}
	var anchor ui.Rect
	for row := 0; ; row += ui.RailStride {
		at := m.activity.rail.AgentsAt(row)
		if len(at) == 0 {
			break
		}
		if at[0].ID == agents[0].ID {
			rail, _ := m.screenRectOf(agentrail.ScreenID)
			anchor = ui.Rect{X: rail.X, Y: rail.Y + row, W: rail.W, H: 1}
		}
	}
	return m.openMenuFor(anchor, &ui.ContextMenuState{Title: "New agent on", Sections: []ui.ContextMenuSection{
		{SectionLabel: "New agent on", Items: m.agentItems(agents, m.startOn(0, newAgentRequest{}))},
	}})
}

// chooseAgentAccount asks which account starts a new agent while the main agent
// has none. The choice of the main agent for later is the last row.
func (m *App) chooseAgentAccount(request newAgentRequest) (tea.Cmd, bool) {
	accounts := m.accountItems(m.startOn(0, request))
	if request.role != "" || request.account != "" || len(accounts) == 0 {
		return nil, false
	}
	setup := m.withMenuIcon(ui.SettingsIcon, ui.ContextMenuItem{Label: "Choose for every new agent…", Action: func() { m.runDetachedAsyncCmd(m.openApplicationMainAgent()) }})
	menu := &ui.ContextMenuState{Title: "Start the agent on", SearchPlaceholder: "Find an account", Sections: []ui.ContextMenuSection{
		{SectionLabel: "Start the agent on", Searchable: true, Items: accounts}, {Items: []ui.ContextMenuItem{setup}},
	}}
	return m.openMenuFor(ui.Rect{}, menu), true
}

// agentRailMenu is the menu of one logo, or of the rail below them.
func (m *App) agentRailMenu(row int) *ui.ContextMenuState {
	fence := m.agentMenuFence(0)
	menu := &ui.ContextMenuState{Title: "Agents"}
	if place, ok := m.activity.rail.PlaceAt(row); ok {
		tab := workspacehub.Tab(place.ID)
		menu.Title = place.Label
		menu.Sections = append(menu.Sections, ui.ContextMenuSection{Items: []ui.ContextMenuItem{
			{Label: "Open", Mark: m.menuMark(ui.OpenFileIcon), Action: fence(func() { m.runDetachedAsyncCmd(m.showWorkspacePage(tab)) })},
			m.withMenuIcon(ui.HideIcon, ui.ContextMenuItem{Label: "Hide this bar", Action: fence(func() { m.runDetachedAsyncCmd(m.hideAgentRail()) })}),
		}})
		return menu
	}
	agents := m.activity.rail.AgentsAt(row)
	switch {
	case len(agents) > 1:
		menu.Sections = append(menu.Sections, m.sharedLogoSections(agents)...)
	case len(agents) == 1:
		agent := agents[0]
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
			m.withMenuIcon(ui.SettingsIcon, ui.ContextMenuItem{Label: "Account settings", Action: fence(settings)}),
		}})
	}
	menu.Sections = append(menu.Sections, ui.ContextMenuSection{Items: []ui.ContextMenuItem{
		m.withMenuIcon(ui.PersonIcon, ui.ContextMenuItem{Label: "Manage accounts", Action: fence(m.openApplicationAccounts)}),
		m.withMenuIcon(ui.HideIcon, ui.ContextMenuItem{Label: "Hide this bar", Action: fence(func() { m.runDetachedAsyncCmd(m.hideAgentRail()) })}),
	}})
	return menu
}

// sharedLogoSections are the rows of a logo with several accounts: each account
// starts an agent, and the other commands ask for the account.
func (m *App) sharedLogoSections(agents []agentrail.Agent) []ui.ContextMenuSection {
	fence := m.agentMenuFence(0)
	_, private := m.ws.(shellport.IncognitoSessions)
	var settings []ui.ContextMenuItem
	for _, agent := range agents {
		settings = append(settings, ui.ContextMenuItem{ID: "account/" + agent.ID, Label: agent.Name, Action: fence(func() { m.openSettingsPage(settingsui.PageAccounts, agent.ID) })})
	}
	choice := func(title string, items []ui.ContextMenuItem) *ui.ContextMenuState {
		return &ui.ContextMenuState{Title: title, Sections: []ui.ContextMenuSection{{Items: items}}}
	}
	return []ui.ContextMenuSection{
		{SectionLabel: "New agent on", Items: m.agentItems(agents, m.startOn(0, newAgentRequest{}))},
		{Items: []ui.ContextMenuItem{
			m.withMenuIcon(ui.IncognitoIcon, ui.ContextMenuItem{Label: "New incognito agent", Disabled: !private, Submenu: choice("New incognito agent", m.agentItems(agents, m.startOn(0, newAgentRequest{incognito: true})))}),
			m.withMenuIcon(ui.SettingsIcon, ui.ContextMenuItem{Label: "Account settings", Submenu: choice("Account settings", settings)}),
		}},
	}
}

// hideAgentRail saves the choice. Settings, Appearance shows the bar again.
func (m *App) hideAgentRail() tea.Cmd {
	hidden, _ := json.Marshal(false)
	return m.saveSettingsShortcut(setting.ScopeApplication, []setting.Edit{{Path: []string{"ui", "show_agent_rail"}, After: hidden}}, "The bar is hidden. Settings, Appearance shows it again.", nil, 0)
}
