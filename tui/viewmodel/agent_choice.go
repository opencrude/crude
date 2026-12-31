package viewmodel

import (
	"context"
	"strings"
	"unicode"

	tea "charm.land/bubbletea/v2"

	"crude/agent/provider"
	"crude/agent/session"
	"crude/core/shellport"
	"crude/tui/rendering"
	"crude/tui/screens/sessionsettings"
	settingsui "crude/tui/screens/settingspages"
	"crude/tui/ui"
	"crude/tui/window"
	"crude/types/setting"
	"crude/types/usertext"
	"crude/workspace"
)

// An agent is one of Crude's: the main agent, a role or a profile of Settings. It
// runs on an account or on an ACP program, with one of its models. A list of
// agents opens these two choices behind each row, one level each.

// sessionLead is the agent that leads a new session. The zero value is the main
// agent as Settings has it.
type sessionLead struct {
	role string // a role or profile of Settings
	name string
	// account and model are the person's choice for this session. They are
	// empty while the agent runs on what Settings has.
	account, model string
}

func (lead sessionLead) selection() workspace.InvocationSelection {
	return workspace.InvocationSelection{MainAgent: lead.role, AccountID: lead.account, Model: lead.model}
}

func (lead sessionLead) id() string { return "agent-role/" + firstNonempty(lead.role, "default") }

// leadRows lists every agent that can lead a session with its account and model.
// The arrow of a row opens the accounts and ACP programs, and there the models.
// pick is what a choice does. current is the agent that a list marks, if any.
func (m *App) leadRows(current *sessionLead, pick func(sessionLead) func()) []ui.ContextMenuItem {
	accounts, agents := m.ws.AllAccounts(), m.ws.LoadAppSettings().Agents
	var items []ui.ContextMenuItem
	for _, option := range sessionsettings.MainAgentOptions(agents, "") {
		// The workspace has exactly one Errand. Never start another.
		if option.ID == setting.ErrandRoleID {
			continue
		}
		lead := sessionLead{role: option.ID, name: option.Label}
		if lead.role == "default" {
			lead.role = ""
		}
		used := lead
		used.account, used.model = roleModel(agents, option.ID)
		item := ui.ContextMenuItem{ID: lead.id(), Label: option.Label, SearchText: option.Detail, Disabled: option.Disabled, Action: pick(lead)}
		if current != nil && current.role == lead.role {
			item.Checked = true
			if current.account != "" {
				used, item.Action = *current, pick(*current)
			}
		}
		item.Detail = leadFacts(accounts, used)
		item.Submenu = &ui.ContextMenuState{Title: lead.name, SearchPlaceholder: "Find an account", Lazy: true, Prepare: func(menu *ui.ContextMenuState) {
			menu.Sections = []ui.ContextMenuSection{{SectionLabel: lead.name + " on", Searchable: true, Items: m.leadAccountRows(used, pick)}}
		}}
		item.Mark = m.menuMark(ui.ActionIcon{Nerd: m.modelIcon(used.account, used.model)})
		items = append(items, item)
	}
	return items
}

// leadFacts are the account and the model of an agent, for a list.
func leadFacts(accounts map[string]provider.Account, lead sessionLead) string {
	account, known := accounts[lead.account]
	if !known {
		return lead.model
	}
	name := rendering.SanitizeForTerminal(setting.AccountName(accounts, lead.account))
	switch {
	case lead.model == "", account.Connection.APIStandard == provider.AgentProtocolID && lead.model == session.AgentDefaultModel:
		return name
	}
	return name + " · " + lead.model
}

// leadAccountRows lists the accounts and the ACP programs that the agent of lead
// can run on, each with its models. lead has the account and model in use.
func (m *App) leadAccountRows(lead sessionLead, pick func(sessionLead) func()) []ui.ContextMenuItem {
	accounts, tokens := m.ws.AllAccounts(), m.rootHost.Tokens()
	var items, programs []ui.ContextMenuItem
	for _, id := range settingsui.AccountOrder(accounts) {
		account := accounts[id]
		if account.Connection.APIStandard == provider.DrivenProtocolID {
			continue // it drives agents, and has no model
		}
		item := ui.ContextMenuItem{ID: "agent-account/" + id, Label: rendering.SanitizeForTerminal(setting.AccountName(accounts, id)), SearchText: account.ProviderID,
			Mark: tokens.AgentLogo(settingsui.AccountAgent(account)), Checked: id == lead.account}
		if item.Mark == "" {
			item.Mark = m.menuMark(ui.PersonIcon)
		}
		current := ""
		if item.Checked {
			item.Detail, current = lead.model, lead.model
		}
		program := account.Connection.APIStandard == provider.AgentProtocolID
		if program && current == session.AgentDefaultModel {
			item.Detail = ""
		}
		item.Submenu = m.modelsMenu(id, current, program, func(model string) func() {
			chosen := lead
			chosen.account, chosen.model = id, model
			return pick(chosen)
		})
		if program {
			programs = append(programs, item)
		} else {
			items = append(items, item)
		}
	}
	items = append(items, programs...)
	if len(items) == 0 {
		items = append(items, ui.ContextMenuItem{Label: "Add an account…", Mark: m.menuMark(ui.AddIcon), Action: m.openApplicationAccounts})
	}
	return items
}

// startLead starts request with the agent that a person picks.
func (m *App) startLead(group window.GroupID, request newAgentRequest) func(sessionLead) func() {
	fence := m.agentMenuFence(group)
	return func(lead sessionLead) func() {
		next := request
		next.lead = lead
		return fence(func() { m.runDetachedAsyncCmd(m.startNewAgent(next)) })
	}
}

// newAgentWithMenu starts a new session with an agent of the person's choice. A
// click on an agent takes it as it is.
func (m *App) newAgentWithMenu(group window.GroupID) *ui.ContextMenuState {
	return &ui.ContextMenuState{Title: "New chat with", SearchPlaceholder: "Search agents", Prepare: func(menu *ui.ContextMenuState) {
		menu.Sections = []ui.ContextMenuSection{{Searchable: true, Items: m.leadRows(nil, m.startLead(group, newAgentRequest{}))}}
	}}
}

// chooseAgentAccount asks what a new agent runs on while the main agent has no
// account or model. The choice of the main agent for later is the last row.
func (m *App) chooseAgentAccount(request newAgentRequest) (tea.Cmd, bool) {
	if request.lead.role != "" || request.lead.account != "" || len(m.ws.AllAccounts()) == 0 {
		return nil, false
	}
	setup := m.withMenuIcon(ui.SettingsIcon, ui.ContextMenuItem{Label: "Choose for every new chat…", Action: func() { m.runDetachedAsyncCmd(m.openApplicationMainAgent()) }})
	menu := &ui.ContextMenuState{Title: "Start the chat on", SearchPlaceholder: "Find an account", Sections: []ui.ContextMenuSection{
		{SectionLabel: "Start the chat on", Searchable: true, Items: m.leadAccountRows(request.lead, m.startLead(0, request))}, {Items: []ui.ContextMenuItem{setup}},
	}}
	return m.openMenuFor(ui.Rect{}, menu), true
}

// modelsMenu lists the models of an account. The last answer of its service shows
// at once, and a new one replaces it.
func (m *App) modelsMenu(account, current string, program bool, pick func(model string) func(), more ...ui.ContextMenuSection) *ui.ContextMenuState {
	return &ui.ContextMenuState{Title: "Model", SearchPlaceholder: "Find a model", Lazy: true, Prepare: func(menu *ui.ContextMenuState) {
		name := m.ws.AccountName(account)
		// note are the rows in place of the models while there are none.
		fill := func(models []setting.ModelEntry, note ...ui.ContextMenuItem) {
			var items []ui.ContextMenuItem
			if program {
				items = append(items, ui.ContextMenuItem{ID: "model-own", Label: "Its own model", Checked: current == session.AgentDefaultModel, Action: pick(session.AgentDefaultModel)})
			}
			for _, option := range ui.ModelOptions(models) {
				if option.ID == "" || program && option.ID == session.AgentDefaultModel {
					continue
				}
				item := option.ModelMenuItem()
				item.Checked, item.Action = option.ID == current, pick(option.ID)
				items = append(items, item)
			}
			if len(models) == 0 {
				items = append(items, note...)
			}
			enter := ui.ContextMenuItem{Label: "Enter model ID…", Action: func() { m.enterModelID(name, pick) }}
			menu.Sections = append([]ui.ContextMenuSection{{SectionLabel: name, Searchable: true, Items: items}, {Items: []ui.ContextMenuItem{enter}}}, more...)
		}
		var load func()
		load = func() {
			fill(m.agents.models[account], ui.ContextMenuItem{Label: "Loading models…", Disabled: true})
			request := menuModelsMsg{owner: m.ws, account: account, menu: menu, fill: fill}
			request.retry = func() {
				load()
				m.refreshMenuLevel(menu, false)
			}
			fetch := m.ws.PrepareAccountModels(m.ws.AllAccounts()[account].ProviderID, account, "", "")
			m.runDetachedAsyncCmd(m.clientIOCommand(context.Background(), func(ctx context.Context) tea.Msg {
				request.models, request.err = fetch(ctx)
				return request
			}))
		}
		load()
	}}
}

// enterModelID asks for a model that the list does not have.
func (m *App) enterModelID(account string, pick func(model string) func()) {
	owner, generation := m.ws, m.workspaces.switchGen.Load()
	prompt := ui.NewTextPromptState(ui.TextPromptGeneric, "Model for "+account, "Model ID", "")
	prompt.HumanOnly, prompt.SubmitLabel = true, "Use model"
	prompt.SubmitCommand = func(value string) (tea.Cmd, error) {
		value = strings.TrimSpace(value)
		if value == "" || strings.IndexFunc(value, unicode.IsControl) >= 0 {
			return nil, usertext.InputError("Enter a model ID on one line.")
		}
		if m.ws != owner || generation != m.workspaces.switchGen.Load() {
			return nil, usertext.InputError("The workspace changed. Open the model menu again.")
		}
		pick(value)()
		command := m.menus.command
		m.menus.command = nil
		return command, nil
	}
	m.mountTextPrompt(prompt)
}

type menuModelsMsg struct {
	owner   shellport.Workspace
	account string
	menu    *ui.ContextMenuState
	fill    func([]setting.ModelEntry, ...ui.ContextMenuItem)
	retry   func()
	models  []setting.ModelEntry
	err     error
}

func (m *App) applyMenuModels(msg menuModelsMsg) {
	if msg.owner != m.ws {
		return
	}
	known := len(m.agents.models[msg.account]) > 0
	note := []ui.ContextMenuItem{{Label: "No models found", Disabled: true}}
	if msg.err != nil {
		note = []ui.ContextMenuItem{{Label: "Cannot load models", Disabled: true}, {Label: "Try again", KeepOpen: true, Action: msg.retry}}
		msg.models = m.agents.models[msg.account]
	} else {
		if m.agents.models == nil {
			m.agents.models = make(map[string][]setting.ModelEntry)
		}
		m.agents.models[msg.account] = msg.models
	}
	msg.fill(msg.models, note...)
	m.refreshMenuLevel(msg.menu, !known)
}

// refreshMenuLevel shows the new rows of an open menu, at any level. The search,
// the scroll position and the row of the cursor stay. first is true for the first
// rows of a level that had none: the cursor then goes to the choice in use.
func (m *App) refreshMenuLevel(menu *ui.ContextMenuState, first bool) {
	if menu == m.LastContextMenu {
		m.refreshHeaderMenu(menu)
		return
	}
	for depth := 1; depth <= len(m.menus.levels); depth++ {
		if st, _, frame := m.contextMenuLevel(depth); st == menu && frame != nil {
			ui.SyncContextMenuCursor(frame, menu)
			menu.Build()
			ui.RefreshContextMenu(frame)
			if first && ui.ContextMenuQuery(frame) == "" && m.menus.active == depth {
				menu.SelectChecked()
				ui.ApplyContextMenuCursor(frame, menu)
			}
			m.fitContextMenuResults(depth)
			m.forceFrame()
			return
		}
	}
}

// roleModel is the account and the model that a role or profile works with. A role
// without its own choice follows the main agent.
func roleModel(agents setting.Agents, id string) (account, model string) {
	main := agents.Categories["default"]
	model, account = agents.Categories[id].Model, agents.Categories[id].AccountID
	if name, ok := strings.CutPrefix(id, "profile/"); ok {
		profile := agents.AgentProfiles[name]
		category := agents.Categories[profile.Category]
		model, account = firstNonempty(profile.Model, category.Model), firstNonempty(profile.AccountID, category.AccountID)
	}
	if model == "" {
		model, account = main.Model, main.AccountID
	}
	return firstNonempty(account, main.AccountID), model
}
