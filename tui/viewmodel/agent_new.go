package viewmodel

import (
	"context"
	"errors"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"

	"crude/core/shellport"
	"crude/tui/screens/sessionsettings"
	"crude/tui/ui"
	"crude/tui/window"
	"crude/types/setting"
	"crude/types/statuscenter"
	"crude/types/usertext"
	"crude/workspace"
)

// newAgentRequest is one explicit request for a new root agent from the
// palette, the tab rail, an empty pane or the Agents view.
type newAgentRequest struct {
	// role roots the session in a built-in role or "profile/<name>", as the
	// session settings' Default agent does. Empty uses this window's choice.
	role string
	// incognito turns Incognito on before the agent appears, so a first
	// prompt can never reach the saved history.
	incognito bool
}

// startNewAgent creates a root agent; the focused pane shows it.
func (m *App) startNewAgent(r newAgentRequest) tea.Cmd {
	if _, connected := m.ws.(shellport.Replica); connected {
		return m.remoteLifecycleCommand("", r)
	}
	if m.ws.Logger() != nil {
		m.ws.Logger().Info("SESSION", "new_session_from_launcher")
	}
	var result *workspace.NewSessionResult
	if r.role != "" {
		result = m.ws.NewAgentSessionAs(r.role)
	} else {
		result = m.ws.NewAgentSession()
	}
	if result != nil && result.Error != "" {
		if result.NeedsAccount {
			return m.openAISetup()
		}
		if result.NeedsModel {
			return m.openApplicationMainAgent()
		}
		m.showOperationFailure("Session could not be created", result.Error)
		return nil
	}
	var privacyErr error
	if result != nil && r.incognito {
		privacyErr = setNewAgentIncognito(m.ws, result.SessionID)
	}
	if result != nil {
		m.AddOrchestrator(result.OrchID)
	}
	if err := m.ws.LastRegistryError(); err != nil && m.Feedback != nil {
		m.Feedback.NotifyErrorDetail(usertext.Join("The session is open. Crude could not add it to the session list", usertext.Reason(err)), usertext.Detail(err))
	}
	if r.incognito {
		m.reportNewIncognito(privacyErr)
	}
	return nil
}

// setNewAgentIncognito runs before the new agent is shown. The core accepts
// it only while the session is still empty.
func setNewAgentIncognito(owner shellport.Workspace, sessionID string) error {
	service, ok := owner.(shellport.IncognitoSessions)
	if !ok || sessionID == "" {
		return errors.New("this connection cannot start an Incognito agent")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	return service.SetIncognito(ctx, sessionID, true)
}

func (m *App) reportNewIncognito(err error) {
	if m.Feedback == nil {
		return
	}
	if err != nil {
		m.showOperationError("Could not turn on Incognito. This agent saves its chat", err)
		return
	}
	m.Feedback.NotifyInfo("Incognito: chat clears on disconnect.")
}

// agentMenuFence keeps a menu action to the workspace that built the menu.
// A non-zero group is focused first, so the agent opens in that pane.
func (m *App) agentMenuFence(group window.GroupID) func(func()) func() {
	owner, generation := m.ws, m.workspaces.switchGen.Load()
	return func(action func()) func() {
		return func() {
			if m.ws != owner || generation != m.workspaces.switchGen.Load() {
				return
			}
			if group != 0 && m.Win != nil && m.Win.HasGroup(group) {
				m.focusMainGroup(group)
			}
			action()
		}
	}
}

// newAgentItems are the shared commands that start an agent: the tab rail,
// an empty pane and the Agents view show the same rows.
func (m *App) newAgentItems(group window.GroupID) []ui.ContextMenuItem {
	fence := m.agentMenuFence(group)
	start := func(r newAgentRequest) func() {
		return fence(func() { m.runDetachedAsyncCmd(m.startNewAgent(r)) })
	}
	_, private := m.ws.(shellport.IncognitoSessions)
	return []ui.ContextMenuItem{
		{Label: "New agent", Detail: m.menuShortcut("pane.new-session"), Action: start(newAgentRequest{})},
		{Label: "New incognito agent", Disabled: !private, Action: start(newAgentRequest{incognito: true})},
		{Label: "New agent with", Submenu: m.newAgentWithMenu(group)},
	}
}

// newAgentWithMenu lists the roles and profiles that can lead a new session:
// the choices of the session settings' Default agent, except Errand.
func (m *App) newAgentWithMenu(group window.GroupID) *ui.ContextMenuState {
	fence := m.agentMenuFence(group)
	return &ui.ContextMenuState{Title: "New agent with", SearchPlaceholder: "Find an agent", Prepare: func(menu *ui.ContextMenuState) {
		agents := m.ws.LoadAppSettings().Agents
		var items []ui.ContextMenuItem
		for _, option := range sessionsettings.MainAgentOptions(agents, "") {
			// The workspace has exactly one Errand. Never start another.
			if option.ID == setting.ErrandRoleID {
				continue
			}
			role := option.ID
			if role == "default" {
				role = ""
			}
			items = append(items, ui.ContextMenuItem{
				ID: "agent-role/" + option.ID, Label: option.Label, Detail: roleModel(agents, option.ID),
				SearchText: option.Detail, Disabled: option.Disabled,
				Action: fence(func() { m.runDetachedAsyncCmd(m.startNewAgent(newAgentRequest{role: role})) }),
			})
		}
		menu.Sections = []ui.ContextMenuSection{{Searchable: true, Items: items}}
	}}
}

// roleModel is the model a role or profile starts with, when it names one.
func roleModel(agents setting.Agents, id string) string {
	if name, ok := strings.CutPrefix(id, "profile/"); ok {
		profile := agents.AgentProfiles[name]
		return firstNonempty(profile.Model, agents.Categories[profile.Category].Model)
	}
	return agents.Categories[id].Model
}

// restoreAgentItem opens minimized and earlier agents. It is disabled, not a
// dead end, when there is nothing to restore; Detail is for shortcuts only.
func (m *App) restoreAgentItem(group window.GroupID) ui.ContextMenuItem {
	if group != 0 && m.Win.HasGroup(group) && m.Win.GroupActiveTab(group) == nil && !m.mainAreaEmpty() {
		return ui.ContextMenuItem{Label: "Restore agent", Action: m.agentMenuFence(group)(func() { m.openRestoreAgentForGroup(group) })}
	}
	menu := m.restoreAgentMenu(group)
	if !menu.HasRows() {
		return ui.ContextMenuItem{Label: "Restore agent", Disabled: true}
	}
	return ui.ContextMenuItem{Label: "Restore agent", Submenu: menu}
}

func (m *App) minimizedAgentItems() []ui.ListItem {
	nerd := m.rootHost.Tokens().NerdFont()
	var minimized []ui.ListItem
	if manager := m.ws.AgentMgr(); manager != nil {
		sessions := m.ws.SessionsByAgent()
		for _, root := range manager.Orchestrators() {
			if workspace.SessionIsErrand(sessions[root.ID]) || !m.AgentView.IsMinimized(root) {
				continue
			}
			id := root.ID
			// The section says Minimized; the row says what the agent does.
			state, mark, tone := "Idle", ui.MinimizedIcon.ForFont(nerd), ui.ColorMuted
			status, _ := m.ws.Status().Agent(id)
			switch {
			case root.IsActive():
				state, mark, tone = "Running", "●", ui.ColorSuccess
			case status.Phase == statuscenter.AgentBackground:
				state, mark, tone = "Background", ui.TerminalIcon.ForFont(nerd), ui.ColorAccent
			case root.IsCompleted():
				state, mark, tone = "Finished", ui.SuccessIcon.ForFont(nerd), ui.ColorSuccess
			}
			minimized = append(minimized, ui.ListItem{
				ID: "agent:" + id, Label: m.agentLabel(root), Detail: state, Icon: mark, IconTone: tone,
				SearchText: root.Model,
			})
		}
	}
	return minimized
}

// restoreAgentMenu lists minimized agents, then saved agents newest first,
// each with its state. One search filters both lists.
func (m *App) restoreAgentMenu(group window.GroupID) *ui.ContextMenuState {
	fence := m.agentMenuFence(group)
	nerd := m.rootHost.Tokens().NerdFont()
	menu := &ui.ContextMenuState{Title: "Restore agent", SearchPlaceholder: "Find an agent"}
	var minimized, previous []ui.ContextMenuItem
	for _, row := range m.minimizedAgentItems() {
		id := strings.TrimPrefix(row.ID, "agent:")
		minimized = append(minimized, ui.ContextMenuItem{ID: row.ID, Label: row.Label, Detail: row.Detail, Mark: row.Icon, MarkTone: row.IconTone,
			SearchText: row.SearchText, Action: fence(func() { m.restoreAgent(id) })})
	}
	m.refreshWorkspaceSessions(false)
	open := m.ws.SessionsByID()
	now := time.Now()
	for _, meta := range m.workspaces.sessions.sessions {
		if open[meta.ID] != nil || meta.TurnCount == 0 && meta.MessageCount == 0 && strings.TrimSpace(meta.FirstPrompt.String) == "" {
			continue
		}
		row, id := previousAgentItem(meta, now, nerd), meta.ID
		previous = append(previous, ui.ContextMenuItem{
			ID: row.ID, Label: row.Label, Detail: row.Detail, Mark: row.Icon, MarkTone: row.IconTone,
			SearchText: strings.TrimSpace(row.LabelSuffix + " " + row.SearchText),
			Action:     fence(func() { m.runDetachedAsyncCmd(m.openPreviousAgent(id)) }),
		})
	}
	if len(minimized) > 0 {
		menu.Sections = append(menu.Sections, ui.ContextMenuSection{SectionLabel: "Minimized", Searchable: true, Items: minimized})
	}
	if len(previous) > 0 {
		menu.Sections = append(menu.Sections, ui.ContextMenuSection{SectionLabel: "Previous", Searchable: true, Items: previous})
	}
	return menu
}

// openAgentChoice opens a palette-launched agent menu near the top center.
func (m *App) openAgentChoice(menu *ui.ContextMenuState) tea.Cmd {
	if !menu.HasRows() && menu.Prepare == nil {
		m.Feedback.NotifyInfo("No agents to restore.")
		return nil
	}
	return m.openContextMenuState(tea.Mouse{X: max(0, m.width/2-26), Y: m.shellTopRow()}, menu)
}
