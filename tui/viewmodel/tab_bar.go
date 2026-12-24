package viewmodel

import (
	"fmt"

	tea "charm.land/bubbletea/v2"

	"crude/tui/ui"
	"crude/tui/window"
)

// A phone names the open tab in its app bar and lists the open tabs in the
// navigation drawer, so it shows no tab strip.
func (m *App) tabBarVisible() bool {
	return m.Win != nil && !m.mainAreaEmpty() && m.Win.Layout() == window.TabHorizontal && !m.phoneChrome()
}

// mainAreaEmpty reports that the docked main area is one group holding no
// tab. Tabs may still live in windows: the main area then shows the
// launcher, exactly as when nothing is open, never an empty pane the user
// did not ask for.
func (m *App) mainAreaEmpty() bool {
	if m.Win == nil {
		return true
	}
	root := m.Win.PaneRoot()
	return root.Split == nil && m.Win.GroupTabCount(root.Group) == 0
}

func (m *App) winTabIndexByID(id string) int {
	for i, tab := range m.Win.Tabs() {
		if uiTabID(tab.ID) == id {
			return i
		}
	}
	return -1
}

func uiTabID(id window.TabID) string {
	return fmt.Sprintf("%d", uint64(id))
}

func (m *App) syncTabBarHost() {
	if m.panes.tabs == nil {
		return
	}
	m.syncEditorTabPresentation()
	barFocused := m.FocusStack != nil && m.FocusStack.Top() == FocusTabBar
	active := window.TabID(0)
	if tab := m.Win.ActiveTab(); tab != nil {
		active = tab.ID
	}
	m.panes.tabs.SetProjectionFromTabs(m.Win.GroupTabs(m.Win.ActiveGroup()), active, barFocused)
}

// releaseTabBarFocus ends a tab operation without disturbing focus owned by a
// sidebar, dock, or modal. The selected content naturally owns the next key.
// Release at the user action, not a later asynchronous save acknowledgement.
func (m *App) releaseTabBarFocus() {
	if m.FocusStack != nil && m.FocusStack.Top() == FocusTabBar {
		m.FocusStack.Pop()
	}
	m.syncRootFocus()
}

func (m *App) handleTabBarHostResult(res ui.EventResult) tea.Cmd {
	if res.Action != nil {
		switch res.Action.ID {
		case "tabs.activate":
			if id, ok := res.Action.Payload.(string); ok {
				if idx := m.winTabIndexByID(id); idx >= 0 {
					m.Win.SwitchTo(idx)
					m.handleTabSwitch()
				}
			}
		case "tabs.close":
			if id, ok := res.Action.Payload.(string); ok {
				if idx := m.winTabIndexByID(id); idx >= 0 {
					return m.handleAgentTabClose(idx)
				}
			}
		case "tabs.enter":
			m.handleTabSwitch()
			m.releaseTabBarFocus()
		case "tabs.new":
			return m.launcherNewSession()
		}
	}
	return res.Cmd
}
