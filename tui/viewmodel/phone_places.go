package viewmodel

import (
	tea "charm.land/bubbletea/v2"

	"crude/tui/screens/activitybar"
	"crude/tui/screens/termdock"
	"crude/tui/window"
)

// On a phone a file, a picture or a review is a page that the person looks at
// and leaves. Back lets it go and returns to the place it was opened from: a
// list, a chat, Problems. Only unsaved work stays open, in the drawer. A
// desktop has tabs for this, with a cross on each.

// phonePlace is what takes the phone's screen: a panel, a tab's list, or else
// the open tab.
type phonePlace struct {
	panel string
	list  activitybar.View
	lists bool // list is meant
	tab   window.TabID
}

// phoneTrail remembers where each page was opened from, for the tabs of win.
type phoneTrail struct {
	win     *window.Window
	at      phonePlace
	origins map[window.TabID]phonePlace
	// opening reports a file on its way. The tab that shows meanwhile is not
	// where the person went, so it does not count as a place.
	opening bool
}

func (m *App) currentPhonePlace() phonePlace {
	if panel := m.phonePanel(); panel != "" {
		return phonePlace{panel: panel}
	}
	if m.sidebarHostVisible() {
		return phonePlace{lists: true, list: m.activity.view}
	}
	if tab := m.Win.ActiveTab(); tab != nil && !m.mainAreaEmpty() {
		return phonePlace{tab: tab.ID}
	}
	return phonePlace{}
}

// observePhonePlace runs after every update, as the navigation history does.
func (m *App) observePhonePlace() {
	if m.Win == nil || !m.phoneChrome() {
		m.places.phone = phoneTrail{}
		return
	}
	trail, now := &m.places.phone, m.currentPhonePlace()
	if trail.win != m.Win {
		*trail = phoneTrail{win: m.Win} // another workspace
	}
	if now == trail.at || trail.opening && now.tab != 0 {
		return
	}
	if m.phonePage(now.tab) {
		if trail.origins == nil {
			trail.origins = make(map[window.TabID]phonePlace)
		}
		trail.origins[now.tab] = trail.at
	}
	trail.at = now
}

// phonePage reports a tab that Back lets go: a file in any viewer, or a review.
func (m *App) phonePage(id window.TabID) bool {
	tab := m.Win.TabByID(id)
	if tab == nil {
		return false
	}
	switch tab.Resource.Kind {
	case window.ResourceDocument, window.ResourceLocalDiff, window.ResourceGitReview:
		return true
	}
	return false
}

// leavePhonePage goes back from the page that shows and lets it go. A file
// with unsaved changes stays open: the drawer lists it with its dot.
func (m *App) leavePhonePage() tea.Cmd {
	tab := m.Win.ActiveTab()
	if tab == nil || !m.phonePage(tab.ID) {
		return m.showPhoneList(activityFiles)
	}
	id, kind := tab.ID, tab.Resource.Kind
	origin := m.places.phone.origins[id]
	delete(m.places.phone.origins, id)
	var close tea.Cmd
	if ed := m.editorForTab(id); ed == nil || !ed.Modified() {
		close = m.handleAgentTabClose(m.Win.IndexOf(id))
	}
	show := m.showPhonePlace(origin, kind)
	// Going back is not a way into the page that shows now: its own origin
	// stays.
	m.places.phone.at = m.currentPhonePlace()
	return tea.Batch(close, show)
}

// showPhonePlace shows a place again. When it is gone, a file goes back to
// Files and a review to Changes.
func (m *App) showPhonePlace(place phonePlace, from window.ResourceKind) tea.Cmd {
	switch {
	case place.panel != "" && place.panel != termdock.PanelGit:
		if m.phonePanel() != place.panel {
			m.toggleWorkspacePanel(place.panel)
		}
		return nil
	case place.panel == termdock.PanelGit, place == phonePlace{} && from == window.ResourceGitReview:
		if m.gitPanelOpen() {
			return nil
		}
		return m.toggleGitPanel()
	case place.lists:
		return m.showPhoneList(place.list)
	}
	if index := m.Win.IndexOf(place.tab); index >= 0 {
		m.Win.SwitchTo(index)
		m.handleTabSwitch()
		m.releaseTabBarFocus()
		m.showPhoneMain()
		return nil
	}
	return m.showPhoneList(activityFiles)
}
