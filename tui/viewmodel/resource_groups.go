package viewmodel

import (
	"fmt"
	"strings"

	tea "charm.land/bubbletea/v2"

	"crude/core/remoteconn"
	"crude/tui/screens/launcher"
	"crude/tui/ui"
	"crude/workspace/projectstore"
)

// openRowMenu uses the same visible-row hit map as right-click. Resolve the
// exact identity after delivery, so filtering, scrolling or unmounting cannot
// redirect a delayed menu. Only the visible part of the list is visited.
func (m *App) openRowMenu(bounds ui.Rect, matches func(int) bool, menu *ui.ContextMenuState) tea.Cmd {
	if menu == nil || bounds.Empty() {
		return nil
	}
	for y := range bounds.H {
		if matches(y) {
			return m.openMenuFor(ui.Rect{X: bounds.X + max(0, bounds.W-2), Y: bounds.Y + y, W: 1, H: 1}, menu)
		}
	}
	return nil
}

func (m *App) openListRowMenu(list *ui.List, id string, menu *ui.ContextMenuState) tea.Cmd {
	if list == nil {
		return nil
	}
	rect, ok := m.screenRectOf(list.ID())
	if !ok {
		return nil
	}
	return m.openRowMenu(rect, func(y int) bool { row, ok := list.ItemAtRow(y); return ok && row.ID == id }, menu)
}

func (m *App) launcherWorkspaceMenu(path string) *ui.ContextMenuState {
	if m.launcher.screen == nil {
		return nil
	}
	entries, selection := m.launcher.screen.ActionRows(path)
	return m.workspaceSelectionMenu(entries, selection)
}

func (m *App) workspaceSelectionMenu(entries []launcher.WorkspaceEntry, selection []ui.ContextMenuItem) *ui.ContextMenuState {
	if len(entries) == 0 {
		return nil
	}
	menu := m.workspaceResourceMenu(entries[0])
	if len(entries) > 1 {
		var paths []string
		var removable []launcher.WorkspaceEntry
		for _, entry := range entries {
			paths = append(paths, entry.Path)
			if !m.workspaceRootMatches(entry.Path) {
				removable = append(removable, entry)
			}
		}
		owner, gen := m.ws, m.workspaces.switchGen.Load()
		menu = ui.QuickMenu(fmt.Sprintf("%d workspaces", len(entries)), ui.ContextMenuItem{Label: "Copy paths", Action: func() { m.copyToClipboard(strings.Join(paths, "\n")) }}, ui.ContextMenuItem{Label: fmt.Sprintf("Review deletion of %d workspaces…", len(removable)), Disabled: len(removable) == 0, Action: func() {
			if owner == m.ws && gen == m.workspaces.switchGen.Load() && len(removable) > 0 {
				m.openWorkspaceDelete(removable[0], removable[1:]...)
			}
		}})
	}
	menu.Sections = append(menu.Sections, ui.ContextMenuSection{Items: selection})
	return menu
}

// sidebarItemMenu is shared by the resource's menu button, Shift+F10 and
// right-click. Resolve the section first, before consulting any current tab.
func (m *App) sidebarItemMenu(item ui.ListItem) *ui.ContextMenuState {
	if m.activity.list == nil {
		return nil
	}
	rows, selection := m.activity.list.ActionRows(item.ID)
	var menu *ui.ContextMenuState
	switch m.activity.view {
	case activityWorkspaces:
		catalog := make(map[string]projectstore.Info, len(m.workspaces.infos))
		for _, info := range m.workspaces.infos {
			catalog[sidebarItemWorkspacePrefix+info.ProjectDir] = info
		}
		var entries []launcher.WorkspaceEntry
		for _, row := range rows {
			info, ok := catalog[row.ID]
			if !ok {
				return nil
			}
			entries = append(entries, launcher.WorkspaceEntry{ID: info.ID, Name: projectstore.DisplayName(info), Path: info.ProjectDir, SessionCount: info.SessionCount})
		}
		return m.workspaceSelectionMenu(entries, selection)
	case activityAgents:
		menu = m.agentItemMenu(item, true)
	case activityRemotes:
		menu = m.remoteItemMenu(item)
	default:
		return nil
	}
	if len(rows) > 1 {
		menu = m.sidebarGroupMenu(rows)
	}
	if menu != nil && len(selection) > 0 {
		menu.Sections = append(menu.Sections, ui.ContextMenuSection{Items: selection})
	}
	return menu
}
func (m *App) sidebarGroupMenu(rows []ui.ListItem) *ui.ContextMenuState {
	var names, agents, sessions []string
	var tests []func()
	for _, row := range rows {
		names = append(names, row.Label)
		if id, ok := strings.CutPrefix(row.ID, "agent:"); ok {
			agents = append(agents, id)
		}
		if id, ok := strings.CutPrefix(row.ID, sidebarItemPreviousPrefix); ok {
			sessions = append(sessions, id)
		}
		if a, ok := row.Payload.(remoteSidebarAction); ok && a.id != "" && a.id != remoteconn.Local {
			tests = append(tests, m.remoteMenuAction(remoteSidebarAction{id: a.id, action: "test"}))
		}
	}
	owner, gen, view := m.ws, m.workspaces.switchGen.Load(), m.activity.view
	var items []ui.ContextMenuItem
	add := func(label string, fn func()) {
		items = append(items, ui.ContextMenuItem{Label: label, Action: func() {
			if m.ws == owner && gen == m.workspaces.switchGen.Load() && view == m.activity.view {
				fn()
			}
		}})
	}
	if len(agents) == len(rows) {
		add("Minimize agents", func() {
			for _, id := range agents {
				if m.ws.AgentMgr().Node(id) != nil && !m.AgentView.IsHidden(id) {
					m.minimizeAgent(id)
				}
			}
		})
		add("Restore agents", func() {
			for _, id := range agents {
				if m.ws.AgentMgr().Node(id) != nil && m.AgentView.IsHidden(id) {
					m.restoreAgent(id)
				}
			}
		})
	}
	if len(sessions) == len(rows) {
		add("Clear sessions…", func() { m.runDetachedAsyncCmd(m.previewSessionClear(sessions...)) })
	}
	if len(tests) > 0 {
		add("Test connections", func() {
			for _, test := range tests {
				test()
			}
		})
	}
	add("Copy names", func() { m.copyToClipboard(strings.Join(names, "\n")) })
	return ui.QuickMenu(fmt.Sprintf("%d selected", len(rows)), items...)
}
