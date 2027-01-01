package viewmodel

import (
	"slices"

	"crude/tui/filetree"
	"crude/tui/viewstate"

	"crude/tui/screens/activitybar"
	"crude/tui/ui"
)

func (m *App) captureToolView() {
	if m.Tree == nil {
		return
	}
	if m.activity.toolLayout.Views == nil {
		m.activity.toolLayout.Views = make(map[string]viewstate.ToolViewState)
	}
	state := viewstate.ToolViewState{Width: m.Tree.Width}
	if state.Width == m.activity.width && m.activity.view != activitySettings {
		state.Width = 0 // not dragged: it follows Settings
	}
	if m.activity.list != nil && m.activity.view != activityFiles {
		list := m.activity.list.ViewState()
		state.Filter, state.Selection, state.Offset = list.Filter, list.Selection, list.Offset
	}
	m.activity.toolLayout.Views[m.activity.view.ID()] = state
}

// applySidebarWidth uses the width that the person chose in Settings. A new
// choice replaces the widths that they dragged before.
func (m *App) applySidebarWidth(width int) {
	if m.Tree == nil || width <= 0 || width == m.activity.width {
		return
	}
	if m.activity.width != 0 {
		for id, state := range m.activity.toolLayout.Views {
			if id != activitySettings.ID() {
				state.Width = 0
				m.activity.toolLayout.Views[id] = state
			}
		}
		m.savedViews.version++
	}
	m.activity.width = width
	if m.activity.view != activitySettings && m.activity.toolLayout.Views[m.activity.view.ID()].Width == 0 {
		m.setTreeWidth(width)
	}
}

func (m *App) setTreeWidth(width int) {
	m.Tree.Width = width
	if m.Tree.Model != nil {
		m.Tree.Model.Update(filetree.TreeWidthMsg{Width: width})
	}
}

func (m *App) navigationActions(view activitybar.View) ui.ContextMenuSection {
	if view == activityWorkspaces || view == activityRemotes {
		return ui.ContextMenuSection{SectionLabel: "Navigation", Items: []ui.ContextMenuItem{{Label: "Reset navigation", Action: m.resetToolLayout}}}
	}
	pinned := slices.Contains(m.activity.toolLayout.Rail, view.ID())
	if m.activity.toolLayout.Rail == nil {
		pinned = true
	}
	label := "Unpin shortcut"
	if !pinned {
		label = "Pin shortcut"
	}
	return ui.ContextMenuSection{SectionLabel: "Navigation", Items: []ui.ContextMenuItem{
		{Label: label, Action: func() { m.changeNavigation(view, 0) }},
		{Label: "Move up", Disabled: !pinned, Action: func() { m.changeNavigation(view, -1) }},
		{Label: "Move down", Disabled: !pinned, Action: func() { m.changeNavigation(view, 1) }},
		{Label: "Reset navigation", Action: m.resetToolLayout},
	}}
}

func (m *App) changeNavigation(view activitybar.View, direction int) {
	if m.activity.toolLayout.Rail == nil {
		m.activity.toolLayout.Rail = viewstate.DefaultToolLayout().Rail
	}
	index := slices.Index(m.activity.toolLayout.Rail, view.ID())
	if direction == 0 {
		if index < 0 {
			m.activity.toolLayout.Rail = append(m.activity.toolLayout.Rail, view.ID())
		} else {
			m.activity.toolLayout.Rail = slices.Delete(m.activity.toolLayout.Rail, index, index+1)
		}
	} else if index >= 0 {
		next := min(len(m.activity.toolLayout.Rail)-1, max(0, index+direction))
		m.activity.toolLayout.Rail[index], m.activity.toolLayout.Rail[next] = m.activity.toolLayout.Rail[next], m.activity.toolLayout.Rail[index]
	}
	m.activity.bar.SetOrder(m.activity.toolLayout.Rail)
	m.savedViews.version++
	m.startSourceControlMutation(m.queueViewMemorySave())
}

func (m *App) resetToolLayout() {
	m.details.width = 0
	m.activity.toolLayout = viewstate.DefaultToolLayout()
	m.hub.heights = make(map[string]int)
	m.terminals.dockHeight = defaultTermDockHeight
	m.activity.bar.SetOrder(m.activity.toolLayout.Rail)
	m.savedViews.version++
	m.startSourceControlMutation(m.queueViewMemorySave())
}
