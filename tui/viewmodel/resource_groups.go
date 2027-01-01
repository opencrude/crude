package viewmodel

import (
	"fmt"
	"strings"

	tea "charm.land/bubbletea/v2"

	"crude/core/remoteconn"
	"crude/tui/screens/activitylist"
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
	if press := m.placement.press; press.Button != tea.MouseNone && bounds.Contains(press.X, press.Y) && matches(press.Y-bounds.Y) {
		return m.openContextMenuState(press, menu)
	}
	for y := range bounds.H {
		if matches(y) {
			return m.openMenuFor(ui.Rect{X: bounds.X + min(1, bounds.W-1), Y: bounds.Y + y, W: 1, H: 1}, menu)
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
		menu = ui.QuickMenu(fmt.Sprintf("%d workspaces", len(entries)), ui.ContextMenuItem{Label: "Copy paths", Mark: m.menuMark(ui.CopyIcon), Action: func() { m.copyToClipboard(strings.Join(paths, "\n")) }}, ui.ContextMenuItem{Label: fmt.Sprintf("Review deletion of %d workspaces…", len(removable)), Mark: m.menuMark(ui.TrashIcon), Danger: true, Disabled: len(removable) == 0, Action: func() {
			if owner == m.ws && gen == m.workspaces.switchGen.Load() && len(removable) > 0 {
				m.openWorkspaceDelete(removable[0], removable[1:]...)
			}
		}})
	}
	menu.Sections = append(menu.Sections, m.selectionSection(selection))
	return menu
}

// selectionSection holds the selection commands of a list with their icons.
func (m *App) selectionSection(items []ui.ContextMenuItem) ui.ContextMenuSection {
	for i := range items {
		switch items[i].ID {
		case ui.SelectionRow:
			items[i].Mark = m.menuMark(ui.SelectRowIcon)
		case ui.SelectionAll:
			items[i].Mark = m.menuMark(ui.SelectRowsIcon)
		case ui.SelectionClear:
			items[i].Mark = m.menuMark(ui.CloseIcon)
		}
	}
	return ui.ContextMenuSection{Items: items}
}

// sidebarItemMenu is shared by the resource's menu button, Shift+F10 and
// right-click. Resolve the section first, before consulting any current tab.
func (m *App) sidebarItemMenu(item ui.ListItem) *ui.ContextMenuState {
	if m.activity.list == nil {
		return nil
	}
	switch m.activity.view {
	case activityWorkspaces:
		rows, selection := m.activity.list.ActionRows(item.ID)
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
		menu, valid := m.agentItemMenu(item, true), m.sidebarFence()
		if choice, ok := m.chatDetailsItem(item, valid); ok && menu != nil && len(menu.Sections) > 0 {
			menu.Sections[0].Items = append(menu.Sections[0].Items, choice)
		}
		return m.resourceRowMenu(m.activity.list, item, menu, valid)
	case activityRemotes:
		return m.resourceRowMenu(m.activity.list, item, m.remoteItemMenu(item), m.sidebarFence())
	}
	return nil
}

// sidebarFence keeps a delayed group action from running after the
// workspace or the sidebar view changed.
func (m *App) sidebarFence() func() bool {
	owner, gen, view := m.ws, m.workspaces.switchGen.Load(), m.activity.view
	return func() bool { return m.ws == owner && gen == m.workspaces.switchGen.Load() && view == m.activity.view }
}

// resourceRowMenu is the menu of one row of a resource list: the row's own
// menu, or the group menu while the row is one of several checked rows.
// Either way it ends with the list's selection commands.
func (m *App) resourceRowMenu(list *activitylist.Screen, item ui.ListItem, single *ui.ContextMenuState, valid func() bool) *ui.ContextMenuState {
	rows, selection := list.ActionRows(item.ID)
	menu := single
	if len(rows) > 1 {
		menu = m.resourceGroupMenu(rows, valid)
	}
	if menu != nil && len(selection) > 0 {
		menu.Sections = append(menu.Sections, m.selectionSection(selection))
	}
	return menu
}

// resourceGroupOp is one operation on several checked rows. A list's group
// menu and its selection bar run the same operations.
type resourceGroupOp struct {
	id, label string
	icon      ui.ActionIcon
	run       func() tea.Cmd
}

// resourceGroupPrefix starts the action ID of every group operation.
const resourceGroupPrefix = "group."

// resourceGroupOps are the operations on the checked rows. An operation that
// not every row supports says how many rows it takes.
func (m *App) resourceGroupOps(rows []ui.ListItem) []resourceGroupOp {
	var names, working, ending, shown, minimized, sessions []string
	var tests []func()
	for _, row := range rows {
		names = append(names, row.Label)
		if id, ok := strings.CutPrefix(row.ID, "agent:"); ok && m.ws.AgentMgr().Node(id) != nil {
			if m.canCancelAgent(id) {
				working = append(working, id)
			}
			if m.canEndAgent(id) {
				ending = append(ending, id)
			}
			if m.AgentView.IsHidden(id) {
				minimized = append(minimized, id)
			} else {
				shown = append(shown, id)
			}
		}
		if id := m.agentDeleteSession(row); id != "" {
			sessions = append(sessions, id)
		}
		if a, ok := row.Payload.(remoteSidebarAction); ok && a.id != "" && a.id != remoteconn.Local {
			tests = append(tests, m.remoteMenuAction(remoteSidebarAction{id: a.id, action: "test"}))
		}
	}
	var ops []resourceGroupOp
	group := func(id, verb, noun, end string, icon ui.ActionIcon, ids []string, run func(...string) tea.Cmd) {
		if len(ids) > 0 {
			ops = append(ops, resourceGroupOp{resourceGroupPrefix + id, verb + " " + countNoun(len(ids), noun) + end, icon, func() tea.Cmd { return run(ids...) }})
		}
	}
	each := func(apply func(string)) func(...string) tea.Cmd {
		return func(ids ...string) tea.Cmd {
			for _, id := range ids {
				if m.ws.AgentMgr().Node(id) != nil {
					apply(id)
				}
			}
			return nil
		}
	}
	group("stop", "Stop", "agent", "", ui.StopIcon, working, m.stopAgents)
	group("end", "End", "agent", "", ui.PowerIcon, ending, m.endAgents)
	group("minimize", "Minimize", "chat", "", ui.MinimizedIcon, shown, each(m.minimizeAgent))
	group("restore", "Open", "chat", "", m.rootHost.Tokens().ChatIcon(), minimized, each(m.restoreAgent))
	// Delete acts on the main agents of a mixed selection, open or saved.
	// Subagents, Errand and Incognito agents stay as they are.
	pin, unpin := m.splitPinned(sessions)
	group("pin", "Pin", "chat", "", ui.PinIcon, pin, func(ids ...string) tea.Cmd { return m.pinChats(true, ids...) })
	group("unpin", "Unpin", "chat", "", ui.PinnedIcon, unpin, func(ids ...string) tea.Cmd { return m.pinChats(false, ids...) })
	group("delete", "Delete", "chat", "…", ui.TrashIcon, sessions, m.previewSessionClear)
	if len(tests) > 0 {
		ops = append(ops, resourceGroupOp{resourceGroupPrefix + "test", "Test " + countNoun(len(tests), "connection"), ui.ConnectIcon, func() tea.Cmd {
			for _, test := range tests {
				test()
			}
			return nil
		}})
	}
	return append(ops, resourceGroupOp{resourceGroupPrefix + "copy", "Copy names", ui.CopyIcon, func() tea.Cmd {
		m.copyToClipboard(strings.Join(names, "\n"))
		return nil
	}})
}

// resourceGroupMenu lists the group operations of the checked rows.
func (m *App) resourceGroupMenu(rows []ui.ListItem, valid func() bool) *ui.ContextMenuState {
	ops := m.resourceGroupOps(rows)
	items := make([]ui.ContextMenuItem, 0, len(ops))
	for _, op := range ops {
		items = append(items, ui.ContextMenuItem{Label: op.label, Mark: m.menuMark(op.icon), Danger: op.id == resourceGroupPrefix+"delete", Action: func() {
			if valid() {
				m.runDetachedAsyncCmd(op.run())
			}
		}})
	}
	return ui.QuickMenu(fmt.Sprintf("%d selected", len(rows)), items...)
}

// runResourceGroupOp runs the operation with id on rows, if they all still
// support it.
func (m *App) runResourceGroupOp(id string, rows []ui.ListItem) tea.Cmd {
	for _, op := range m.resourceGroupOps(rows) {
		if op.id == id {
			return op.run()
		}
	}
	return nil
}
