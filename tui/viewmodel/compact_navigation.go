package viewmodel

import (
	"fmt"

	tea "charm.land/bubbletea/v2"

	"crude/tui/screens/activitybar"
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

// The desktop rail overflow and the compact Menu share one destination list.
func (m *App) openNavigationMenu() {
	menu := &ui.ContextMenuState{Title: "Navigation"}
	var tools []ui.ContextMenuItem
	for _, view := range activitybar.Views() {
		label := view.Label()
		if m.compactShell() && view == activityFiles {
			label = "Files"
		}
		tools = append(tools, ui.ContextMenuItem{Label: label, Checked: m.sidebarHostVisible() && m.activity.view == view, Action: func() { m.runDetachedAsyncCmd(m.toggleActivity(view)) }})
	}
	menu.Sections = []ui.ContextMenuSection{{Items: tools}}
	if m.compactShell() {
		item := func(label string, open func() tea.Cmd) ui.ContextMenuItem {
			return ui.ContextMenuItem{Label: label, Action: func() { m.leaveCompactNavigator(); m.runDetachedAsyncCmd(open()) }}
		}
		items := []ui.ContextMenuItem{
			item("Open tabs", func() tea.Cmd { return m.openWorkspaceTabs("") }),
			item("Terminal", func() tea.Cmd { m.openTerminalPicker(); return nil }),
			item("Git", m.toggleGitPanel),
			item("Command Palette", func() tea.Cmd { _, cmd := m.toggleCommandPalette(); return cmd }),
		}
		if len(m.Win.GroupIDs()) > 1 {
			items = append(items, item("Panes", m.openMainPaneMenu))
		}
		if target := m.currentStopTarget(m.activeAgentTabID()); target.agent != "" {
			items = append(items, item("Stop current run", func() tea.Cmd {
				if m.currentStopTarget(target.agent) == target {
					m.requestStopAgent(target.agent)
				}
				return nil
			}))
		}
		menu.Sections = append(menu.Sections, ui.ContextMenuSection{Items: items})
		m.openHeaderPopup(menu)
		return
	}
	m.openContextMenuState(tea.Mouse{X: m.frameLeftCol() + m.activityChromeWidth(), Y: m.shellTopRow()}, menu)
}

// Keep the primary action at the right edge, close to the soft keyboard.
// More uses the normal footer projection, including panels with urgent notices.
func (m *App) compactFooter(panels []shellfooter.Segment) []shellfooter.Segment {
	pill := func(label, action string) shellfooter.Segment {
		return shellfooter.Segment{Text: label, Action: action, FillRole: ui.ColorDiffHunk, Pill: true}
	}
	// Settings retains its field help and scope. An open dock must keep
	// its own close/toggle action visible.
	if m.activeSettingsPage() != nil && !m.sidebarHostVisible() {
		return panels
	}
	for _, panel := range panels {
		if panel.Active {
			return panels
		}
	}
	items := make([]shellfooter.Segment, 0, 6)
	if m.usableWidth() >= 40 {
		items = append(items, pill("Files", "phone.files"), pill("Agents", "phone.agents"))
	}
	items = append(items, pill("Tabs", "phone.tabs"))
	more := pill("More", "footer-more")
	more.Priority = -1
	for _, p := range panels {
		if p.Attention {
			more.Attention = true
			more.FillRole = p.FillRole
			break
		}
	}
	items = append(items, more)
	if m.sidebarHostVisible() || m.termDockOwnsKeys() || m.sessionDeckCapturesInput() {
		return items
	}
	if m.EditorState.ActiveView != "" {
		edit := pill("Edit", "phone.edit")
		edit.TargetID = m.EditorState.ActiveView
		edit.Priority = -1
		items = append(items, edit)
	}
	if primary := m.compactPrimary(); primary.Text != "" {
		items = append(items, primary)
	}
	return items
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
			s.TargetID = fmt.Sprintf("%d:%d:%d:%q:%q:%q:%q", target.workspace, target.turn, target.recovery, target.agent, target.operation, target.incident, target.block)
			return s
		}
	} else if !blocked && !draft.Sending() {
		if steering {
			s.Text = "Send follow-up"
		}
		s.Action = "phone.send"
		s.TargetID = fmt.Sprintf("%s:%d:%d:%t", id, draft.DraftEpoch(), draft.DraftRevision(), steering)
		return s
	}
	s.Role = ui.ColorMuted
	return s
}

// The posted action must still belong to the same draft, file, or exact run.
func (m *App) runCompactAction(msg shellfooter.ActionMsg) tea.Cmd {
	if !m.compactShell() || m.sidebarHostVisible() || m.focusedPopup() != nil || m.termDockOwnsKeys() || m.sessionDeckCapturesInput() {
		return nil
	}
	if msg.Action == "phone.edit" {
		if msg.TargetID == m.EditorState.ActiveView {
			return m.openEditorActions()
		}
		return nil
	}
	s := m.compactPrimary()
	if s.Action != msg.Action || s.TargetID != msg.TargetID {
		return nil
	}
	switch msg.Action {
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
