package viewmodel

import (
	"strings"

	tea "charm.land/bubbletea/v2"

	"crude/tui/screens/activitylist"
	"crude/tui/ui"
	"crude/tui/window"
)

// Each empty pane browses the same chats as the sidebar, with its own cursor,
// scroll position and search.
type paneAgentPicker struct {
	list *activitylist.Screen
	rows chatRowsCache
}

func (m *App) openRestoreAgentForGroup(group window.GroupID) {
	if !m.Win.HasGroup(group) || m.Win.GroupActiveTab(group) != nil || m.mainAreaEmpty() {
		return
	}
	m.focusMainGroup(group)
	g := m.ensureMainPanes().group(group)
	if g.restore == nil {
		g.restore = &paneAgentPicker{list: activitylist.NewPicker(m.Theme, ui.NewID(g.ID(), "restore"))}
		g.restore.list.SetHeading("Chats")
		g.restore.list.SetKeepGroupSpacing(true)
	}
	m.mainHost().MarkLayout()
	m.forceFrame()
}

func (m *App) configurePaneRestore(g *mainPaneGroup, body ui.Rect) {
	p := g.restore
	p.list.SetTokens(m.rootHost.Tokens())
	p.list.SetPickerFocus(m.Win.ActiveGroup() == g.id && m.focusTarget() == FocusInput)
	p.list.SetEmpty(ui.EmptyState{Icon: m.rootHost.Tokens().ChatIcon(), Title: "No chats yet"})
	if p.list.SetItems(m.chatRows(&p.rows, p.list.Filtering())) {
		m.mainHost().MarkLayout()
	}
	g.add(p.list, body)
}

func (p *paneAgentPicker) filterID() ui.ComponentID { return ui.NewID(p.list.ID(), "filter") }

func (p *paneAgentPicker) focus(current ui.ComponentID) ui.ComponentID {
	if strings.HasPrefix(string(current), string(p.list.ID())+"/") {
		return current
	}
	return p.filterID()
}

func (p *paneAgentPicker) routeKey(host *ui.Host, msg tea.KeyPressMsg) bool {
	if msg.Code == tea.KeyTab && (msg.Mod == 0 || msg.Mod == tea.ModShift) {
		if host.Focused() == p.filterID() {
			host.Focus(ui.NewID(p.list.ID(), "list"))
		} else {
			host.Focus(p.filterID())
		}
		return true
	}
	if msg.Text != "" || msg.Code == tea.KeyBackspace || msg.Code == tea.KeyEsc {
		host.Focus(p.filterID())
	}
	return false
}

type paneRestoreChoice struct {
	group  window.GroupID
	action ui.Action
}

func (p *paneAgentPicker) handleAction(group window.GroupID, a ui.Action) ui.EventResult {
	switch a.ID {
	case activitylist.ActionBack, activitylist.ActionActivate, activitylist.ActionToggleFold:
		return ui.EventResult{Handled: true, Action: &ui.Action{ID: "pane.restore-choice", Payload: paneRestoreChoice{group, a}}}
	}
	return ui.EventResult{}
}

func (m *App) applyPaneRestoreChoice(choice paneRestoreChoice) tea.Cmd {
	if !m.Win.HasGroup(choice.group) || m.Win.GroupActiveTab(choice.group) != nil {
		return nil
	}
	g := m.ensureMainPanes().group(choice.group)
	p := g.restore
	if p == nil {
		return nil
	}
	a := choice.action
	item, _ := a.Payload.(ui.ListItem)
	switch a.ID {
	case activitylist.ActionBack:
		g.restore = nil
	case activitylist.ActionToggleFold:
		if item.Foldable {
			m.toggleAgentFold(item.ID)
		}
	case activitylist.ActionActivate:
		m.focusMainGroup(g.id)
		if cmd := m.activateChatRow(item, m.openPreviousAgent); cmd != nil {
			return cmd
		}
	}
	m.mainHost().MarkLayout()
	m.forceFrame()
	return nil
}
