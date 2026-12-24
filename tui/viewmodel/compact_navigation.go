package viewmodel

import (
	"fmt"

	tea "charm.land/bubbletea/v2"

	"crude/tui/screens/activitybar"
	"crude/tui/screens/panelchrome"
	"crude/tui/screens/shellfooter"
	"crude/tui/ui"
	"crude/workspace/docsave"
)

func (m *App) leaveCompactNavigator() {
	if m.compactShell() && m.FocusStack.Top() == FocusTree {
		m.FocusStack.Pop()
		m.forceFrame()
	}
}

// navGroup places a destination in the navigation drawer.
type navGroup uint8

const (
	navPlaces navGroup = iota // the sidebar tools
	navWork                   // terminals, Git and commands
	navPinned                 // Errand and Settings, at the bottom of the drawer
)

// navDestination is one place or action of the shell navigation. The
// desktop rail overflow and the phone drawer show the same list.
type navDestination struct {
	id, label, icon, badge string
	group                  navGroup
	active, danger         bool
	run                    func() tea.Cmd
}

// navigationDestinations lists the places and, for a phone, the actions
// that its narrow screen keeps out of the header and the footer.
func (m *App) navigationDestinations() []navDestination {
	nerdFont := panelchrome.NerdFont(m.Theme)
	icon := func(nerd, plain string) string {
		if nerdFont {
			return nerd
		}
		return plain
	}
	var list []navDestination
	for _, view := range activitybar.Views() {
		d := navDestination{id: fmt.Sprintf("view:%d", view), label: view.Label(), icon: view.Icon(nerdFont),
			active: m.sidebarHostVisible() && m.activity.view == view, run: func() tea.Cmd { return m.toggleActivity(view) }}
		if view == activityFiles && m.compactShell() {
			d.label = "Files"
		}
		if m.activity.bar != nil {
			if n := m.activity.bar.BadgeCount(view); n > 0 {
				d.badge = fmt.Sprint(n)
			}
		}
		if view == activitySettings {
			if style, ok := m.errandStyle(); ok {
				e := navDestination{id: activitybar.ActionErrand, label: "Errand", icon: m.rootHost.Tokens().Glyphs().Errand, group: navPinned, run: m.openErrandMenu, danger: style.Ink == ui.ColorWarning}
				if style.Ring.Known {
					e.badge = fmt.Sprintf("%d%%", style.Ring.Percent)
				}
				list = append(list, e)
			}
			d.group = navPinned
		}
		list = append(list, d)
	}
	if !m.compactShell() {
		return list
	}
	// The narrow header and footer have no room for these.
	work := func(id, label, nerd, plain string, run func() tea.Cmd) navDestination {
		return navDestination{id: id, label: label, icon: icon(nerd, plain), group: navWork, run: func() tea.Cmd {
			m.leaveCompactNavigator()
			return run()
		}}
	}
	git := work("git", "Git", "\ue725", "", m.toggleGitPanel)
	git.active = m.gitPanelOpen()
	if m.git.panel != nil {
		if n := len(m.git.panel.Snapshot().Changes); n > 0 {
			git.badge = fmt.Sprint(n)
		}
	}
	list = append(list,
		work("terminal", "Terminal", "\uf120", "", func() tea.Cmd { m.openTerminalPicker(); return nil }),
		git,
		work("palette", "Command Palette", "\uf0e7", "", func() tea.Cmd { _, cmd := m.toggleCommandPalette(); return cmd }))
	if owner := m.activeSessionDeck(); owner != nil && m.ActiveSession != nil {
		session := work("session-settings", "Session Settings", "\uf1de", "", func() tea.Cmd {
			if owner == m.activeSessionDeck() {
				m.openSessionSettings()
			}
			return nil
		})
		panel := owner.deck.Active()
		session.active = panel != nil && panel.ID == sessionSettingsPanelID && owner.deckFocused && !m.sidebarHostVisible()
		list = append(list, session)
	}
	if len(m.Win.GroupIDs()) > 1 {
		list = append(list, work("panes", "Panes", "\uf0db", "", m.openMainPaneMenu))
	}
	if target := m.currentStopTarget(m.activeAgentTabID()); target.agent != "" {
		stop := work("stop", "Stop current run", "\uf04d", "", func() tea.Cmd {
			if m.currentStopTarget(target.agent) == target {
				m.requestStopAgent(target.agent)
			}
			return nil
		})
		stop.danger = true
		list = append(list, stop)
	}
	return list
}

// openNavigationMenu is Menu: the drawer on a phone, the rail overflow on
// a desktop.
func (m *App) openNavigationMenu() {
	if m.compactShell() {
		m.openNavigationDrawer()
		return
	}
	var tools []ui.ContextMenuItem
	for _, d := range m.navigationDestinations() {
		tools = append(tools, ui.ContextMenuItem{Label: d.label, Checked: d.active, Action: func() { m.runDetachedAsyncCmd(d.run()) }})
	}
	menu := &ui.ContextMenuState{Title: "Navigation", Sections: []ui.ContextMenuSection{{Items: tools}}}
	m.openContextMenuState(tea.Mouse{X: m.frameLeftCol() + m.activityChromeWidth(), Y: m.shellTopRow()}, menu)
}

// compactFooter fits navigation and the primary action into a phone's
// footer. A finger gets a dock: the destinations share the strip evenly, so
// each press area is wide. A mouse gets compact pills. More uses the normal
// footer projection, including panels with urgent notices.
func (m *App) compactFooter(panels []shellfooter.Segment) (dock, right []shellfooter.Segment) {
	pill := func(label, action string) shellfooter.Segment {
		return shellfooter.Segment{Text: label, Action: action, FillRole: ui.ColorDiffHunk, Pill: true}
	}
	// Settings retains its field help and scope. An open dock must keep
	// its own close/toggle action visible.
	if m.activeSettingsPage() != nil && !m.sidebarHostVisible() {
		return nil, panels
	}
	for _, panel := range panels {
		if panel.Active {
			return nil, panels
		}
	}
	more := pill("More", "footer-more")
	more.Priority = -1
	for _, p := range panels {
		if p.Attention {
			more.Attention = true
			more.FillRole = p.FillRole
			break
		}
	}
	if m.touchViewer() {
		nerdFont := panelchrome.NerdFont(m.Theme)
		place := func(label, action, icon string, active bool) shellfooter.Segment {
			s := shellfooter.Segment{Text: label, Action: action, Role: ui.ColorFg, Active: active}
			if nerdFont {
				s.Icon = icon
			}
			return s
		}
		shown := func(view activitybar.View) bool { return m.sidebarHostVisible() && m.activity.view == view }
		dock = []shellfooter.Segment{
			place("Files", "phone.files", activityFiles.Icon(true), shown(activityFiles)),
			place("Agents", "phone.agents", activityAgents.Icon(true), shown(activityAgents)),
			place("More", "footer-more", "\uf141", false),
		}
		dock[len(dock)-1].Attention = more.Attention
		for _, p := range panels {
			if p.Indicator != "" {
				dock = append(dock, p)
			}
		}
		if path := m.EditorState.ActiveView; path != "" && !m.sidebarHostVisible() && !m.termDockOwnsKeys() && !m.sessionDeckCapturesInput() {
			edit, save := place("Edit", "phone.edit", "\uf040", false), place("Save", "phone.save", "\uf0c7", false)
			edit.TargetID, save.TargetID = path, path
			save.Role = ui.ColorAccent
			dock = append(dock, edit, save)
		}
		return dock, nil // Send and Stop belong to the composer, not the dock.
	}
	right = make([]shellfooter.Segment, 0, 8)
	if m.usableWidth() >= 40 {
		right = append(right, pill("Files", "phone.files"), pill("Agents", "phone.agents"))
	}
	right = append(right, more)
	for _, p := range panels {
		if p.Indicator != "" {
			right = append(right, p)
		}
	}
	if m.sidebarHostVisible() || m.termDockOwnsKeys() || m.sessionDeckCapturesInput() {
		return dock, right
	}
	if m.EditorState.ActiveView != "" {
		edit := pill("Edit", "phone.edit")
		edit.TargetID = m.EditorState.ActiveView
		edit.Priority = -1
		right = append(right, edit)
	}
	if primary := m.compactPrimary(); primary.Text != "" {
		if primary.Compact != "" && (m.usableWidth() < 40 || len(right) > 3) {
			primary.Text = primary.Compact
		}
		right = append(right, primary)
	}
	return dock, right
}

func (m *App) compactPrimary() shellfooter.Segment {
	s := shellfooter.Segment{FillRole: ui.ColorAccent, Pill: true, Attention: true, Priority: -1}
	if path := m.EditorState.ActiveView; path != "" {
		s.Text, s.Action, s.TargetID = "Save", "phone.save", path
		return s
	}
	id := m.activeAgentTabID()
	if id == "" {
		return shellfooter.Segment{}
	}
	node := m.AgentView.ActiveNode()
	steering, blocked, _ := m.composerRunMode(node)
	draft := m.composer.input
	s.Text = "Send"
	if !draft.HasDraftText() {
		if node != nil && node.State != nil && node.State.Cancelling {
			s.Text = "Stopping…"
		} else if target := m.currentStopTarget(id); target.agent != "" {
			s.Text, s.Action, s.FillRole = "Stop", "phone.stop", ui.ColorError
			s.TargetID = target.key()
			return s
		}
	} else if !blocked && !draft.Sending() && !draft.SlashActive() && !draft.MentionActive() {
		if steering {
			s.Text, s.Compact = "Send follow-up", "Note"
		}
		s.Action = "phone.send"
		s.TargetID = fmt.Sprintf("%d:%q:%d:%d:%t:%s", m.workspaces.switchGen.Load(), id, draft.DraftEpoch(), draft.DraftRevision(), steering, m.currentStopTarget(id).key())
		return s
	}
	s.Role = ui.ColorMuted
	return s
}

// The posted action must still belong to the same draft, file, or exact run.
func (m *App) runCompactAction(action, target string) tea.Cmd {
	if !m.compactShell() && action != "phone.send" || m.compactShell() && m.sidebarHostVisible() || m.focusedPopup() != nil || m.termDockOwnsKeys() || m.sessionDeckCapturesInput() {
		return nil
	}
	if action == "phone.edit" {
		if target == m.EditorState.ActiveView {
			return m.openEditorActions()
		}
		return nil
	}
	s := m.compactPrimary()
	if s.Action != action || s.TargetID != target {
		return nil
	}
	switch action {
	case "phone.save":
		return m.requestActiveEditorSave(docsave.Manual)
	case "phone.stop":
		m.requestStopAgent(m.activeAgentTabID())
	case "phone.send":
		var cmds []tea.Cmd
		_, cmd := m.dispatchChatKey(tea.KeyPressMsg{Code: tea.KeyEnter}, &cmds)
		return cmd
	}
	return nil
}
