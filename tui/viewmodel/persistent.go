package viewmodel

import (
	"context"

	tea "charm.land/bubbletea/v2"

	"crude/agent/provider"
	"crude/tui/screens/shellheader"
	"crude/tui/ui"
	"crude/types/conversation"
	"crude/types/setting"
	"crude/workspace"
)

const persistentAction = "agent.persistent"

func persistentSelected(owner *workspace.Session, identity conversation.TurnIdentity) bool {
	if owner == nil || owner.Settings == nil {
		return false
	}
	pin := owner.Settings.Overrides[rootChoiceKey(owner)].PersistentFor
	return pin != "" && pin == provider.PersistentRoute(identity.AccountID, identity.ModelID)
}

// Persistent is an effort choice, not an access level. Never infer support
// from a model suffix or assume that a different account offers the model.
func (c *agentHeaderMenu) persistent(m *App, account string) tea.Cmd {
	if c.node.Parent != nil {
		m.Feedback.NotifyInfo("Select the main agent to use Persistent mode.")
		return nil
	}
	if persistentSelected(c.owner, c.identity) {
		return m.editRootChoice(c.owner, func(o *setting.Category) { o.PersistentFor = "" }, func(setting.Settings) string { return "Persistent mode is off." })
	}
	a := m.ws.AllAccounts()[account]
	if !a.HasModelAPI() || c.identity.ModelID == "" {
		return c.show(m, ui.QuickMenu("Persistent mode",
			ui.ContextMenuItem{Label: "Choose a model account first.", Disabled: true},
			ui.ContextMenuItem{Label: "Choose account", Action: c.follow(m, shellheader.AccountAction, "")}), nil)
	}
	if !provider.IsCodexAccount(a) {
		// This is a Crude setting, not a request for a provider-specific effort.
		// Keep the connection inherited and bind only this mode to today's route.
		return m.editRootChoice(c.owner, func(o *setting.Category) {
			o.PersistentFor = provider.PersistentRoute(account, c.identity.ModelID)
		}, func(setting.Settings) string { return "Persistent mode is on. Crude will keep your reasoning effort." })
	}
	menu := ui.QuickMenu("Persistent mode", ui.ContextMenuItem{Label: "Checking available models…", Disabled: true})
	menu.Sections[0].SectionLabel = "Persistent uses more tokens"
	ctx, cancel := context.WithCancel(context.Background())
	open := c.show(m, menu, cancel)
	fetch := m.ws.PrepareAccountModels(a.ProviderID, account, "", "")
	return tea.Batch(open, m.clientIOCommand(ctx, func(ctx context.Context) tea.Msg {
		models, err := fetch(ctx)
		if ctx.Err() != nil {
			return nil
		}
		return persistentModelsMsg{target: c, menu: menu, account: account, models: models, err: err}
	}))
}

type persistentModelsMsg struct {
	target  *agentHeaderMenu
	menu    *ui.ContextMenuState
	account string
	models  []setting.ModelEntry
	err     error
}

func (m *App) applyPersistentModels(msg persistentModelsMsg) {
	if c := msg.target; c == nil || c != m.agents.headerMenu || msg.menu != m.LastContextMenu || !c.current(m) {
		return
	}
	c := msg.target
	var choices []ui.ContextMenuItem
	if msg.err == nil {
		for _, entry := range msg.models {
			if !entry.Persistent || entry.ID == "" {
				continue
			}
			id := entry.ID
			account := msg.account
			label := id
			detail := "Switch and enable"
			if account == c.identity.AccountID && id == c.identity.ModelID {
				detail = "Enable"
			}
			choices = append(choices, ui.ContextMenuItem{ID: id, Label: label, Detail: detail, Action: func() {
				if !c.current(m) {
					return
				}
				m.menus.command = m.editRootChoice(c.owner, func(o *setting.Category) {
					if id != c.identity.ModelID || account != c.identity.AccountID {
						o.AccountID, o.Model, o.Inherit = account, id, ""
					}
					o.PersistentFor = provider.PersistentRoute(account, id)
				}, func(setting.Settings) string {
					return "Persistent mode is on."
				})
			}})
		}
	}
	if len(choices) == 0 {
		reason := "No models support Persistent mode on this account."
		if msg.err != nil {
			reason = "Could not check the model list."
		}
		choices = []ui.ContextMenuItem{{Label: reason, Disabled: true}, {Label: "Try again", Action: c.follow(m, persistentAction, msg.account)}, {Label: "Choose account", Action: c.follow(m, shellheader.AccountAction, "")}}
	}
	msg.menu.Sections[0].Items = choices
	m.refreshHeaderMenu(msg.menu)
}
