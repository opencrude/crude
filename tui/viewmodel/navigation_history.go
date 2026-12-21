package viewmodel

import (
	"strings"

	"crude/tui/placenav"

	tea "charm.land/bubbletea/v2"

	"crude/tui/screens/gitpanel"
	"crude/tui/window"
)

// Back and forward navigation, as in established IDEs (VS Code's Go Back /
// Go Forward). The history records the places the user worked: every tab
// change, every jump of the caret by navigationJumpLines or more inside one
// file, and the start of every code navigation (Go to Definition, references,
// Ctrl+click). Go Back returns to the last place; Go Forward undoes Go Back.
//
// Recording is O(1) per update and never allocates in steady state: the
// shell compares the focused place with the last observed one after each
// update. Restoring is synchronous when the place is still open (the tab, its
// caret and its scroll), so Back and Forward are instant; a file closed since
// then reopens in the pane it was in.

func (m *App) currentNavLocation() (placenav.Location, bool) {
	if m.Win == nil {
		return placenav.Location{}, false
	}
	tab := m.Win.ActiveTab()
	if tab == nil {
		return placenav.Location{}, false
	}
	loc := placenav.Location{Tab: tab.ID, Group: tab.Group}
	if page := m.settings.tabs[tab.ID]; page != nil {
		loc.Record, loc.Section = page.HistoryPlace()
	} else if v := m.editorView(tab.ID); v != nil {
		loc.Path = v.Path
		loc.Caret, loc.ScrollY = v.Editor.Caret()
	} else if v := m.panes.largeView(tab.ID); v != nil {
		loc.Path, loc.Window = tab.Resource.ID, v.Place()
	} else if isViewerTab(tab) {
		loc.Path = tab.Resource.ID
	}
	return loc, true
}

// syncNavigationHistory observes the focused place after each update.
func (m *App) syncNavigationHistory() {
	// A tab switch can run before its saved detail or caret has been
	// restored. Observing that intermediate view would erase Forward.
	if m.places.restoring {
		return
	}
	loc, ok := m.currentNavLocation()
	if !ok {
		return
	}
	m.navigationHistory().Observe(loc)
}

// A modal window uses the same navigation rules, but never visits a tab
// behind it or consumes the shell's Forward path.
func (m *App) navigationHistory() *placenav.History {
	if m.settingsWindowActive() {
		return &m.settings.window.history
	}
	return &m.places.history
}

// noteLeavingPlace runs before every tab switch is applied: the focused file
// view is the place being left, with its caret as it is now. A switch made
// outside an update (an open from a menu callback) is then still recorded.
func (m *App) noteLeavingPlace() {
	if m.places.restoring || m.EditorState == nil || m.settingsWindowActive() {
		return
	}

	v := m.editorView(m.EditorState.ActiveTab)
	if v == nil {
		return
	}
	loc := placenav.Location{Tab: v.Tab, Group: m.Win.GroupOf(v.Tab), Path: v.Path}
	loc.Caret, loc.ScrollY = v.Editor.Caret()
	m.places.history.BeforeLeaving(loc, func(tab window.TabID) bool { return m.Win.IndexOf(tab) >= 0 })
}

// recordNavigationOrigin keeps the current place before an explicit jump, even
// a short one inside the same file.
func (m *App) recordNavigationOrigin() {
	if loc, ok := m.currentNavLocation(); ok {
		m.navigationHistory().RecordOrigin(loc)
	}
}

// recordNavigationLanding makes the place a navigation reached the current
// one, so the next jump records it.
func (m *App) recordNavigationLanding() {
	if loc, ok := m.currentNavLocation(); ok {
		m.navigationHistory().Arrive(loc)
	}
}

func (m *App) canNavigate(back bool) bool {
	if page := m.activeSettingsPage(); page != nil {
		if page.Busy() {
			return false
		}
		if back {
			return page.HasParent()
		}
	}
	return m.navigationHistory().CanMove(back, m.navLocationReachable)
}

func (m *App) navLocationReachable(loc placenav.Location) bool {
	if m.settingsWindowActive() {
		return m.Win.GroupOf(loc.Tab) == m.settings.window.group && m.settings.tabs[loc.Tab] != nil
	}
	return m.Win.IndexOf(loc.Tab) >= 0 || loc.Path != ""
}

// navigateHistory runs Go Back (back) or Go Forward. Places that no longer
// exist (a closed agent tab) are skipped.
func (m *App) navigateHistory(back bool) tea.Cmd {
	m.syncNavigationHistory()
	current, observed := m.currentNavLocation()
	history := m.navigationHistory()
	if page := m.activeSettingsPage(); page != nil {
		if page.Busy() {
			return nil
		}
		if back {
			if !page.HasParent() {
				return nil
			}
			cmd := page.HistoryBack()
			if parent, ok := m.currentNavLocation(); ok && current.Record != "" && parent.Record == "" && current.Tab == parent.Tab {
				history.Ascend(parent)
			}
			m.markSettingsChanged(page)
			return cmd
		}
	}
	if loc, ok := history.Move(back, current, observed, m.navLocationReachable); ok {
		return m.restoreNavLocation(loc)
	}
	return nil
}

func (m *App) restoreNavLocation(loc placenav.Location) tea.Cmd {
	m.closeNavigation()
	m.places.restoring = true
	defer func() { m.places.restoring = false }()
	if index := m.Win.IndexOf(loc.Tab); index >= 0 {
		if index != m.Win.ActiveIndex() || m.Win.ActiveGroup() != loc.Group {
			m.Win.SwitchTo(index)
			m.handleTabSwitch()
		}
		m.focusMainGroup(m.Win.GroupOf(loc.Tab))
		if page := m.settings.tabs[loc.Tab]; page != nil {
			m.settings.last = page
			m.settings.window.browse = false
			cmd := page.RestorePlace(loc.Record, loc.Section)
			m.markSettingsChanged(page)
			m.layoutSettingsFocus()
			m.recordNavigationLanding()
			return cmd
		}
		if large := m.panes.largeView(loc.Tab); large != nil && large.Doc().Path() == loc.Path {
			large.Restore(loc.Window)
		}
		if v := m.editorView(loc.Tab); v != nil && loc.Path != "" {
			v.Editor.RestoreCaret(loc.Caret, loc.ScrollY)
		}
		m.forceFrame()
		return nil
	}
	// The file was closed: open it again where it was, at the same place.
	group := loc.Group
	if !m.Win.HasGroup(group) {
		group = m.Win.ActiveGroup()
	}
	if v := m.groupEditorView(group, loc.Path); v != nil {
		m.Win.SwitchTo(m.Win.IndexOf(v.Tab))
		m.handleTabSwitch()
		v.Editor.RestoreCaret(loc.Caret, loc.ScrollY)
		loc.Tab, loc.Group = v.Tab, group
		m.places.history.Arrive(loc)
		return nil
	}
	cmd := m.openPaneFiles([]string{loc.Path}, group)
	if cmd == nil {
		return nil
	}
	restore := loc
	loc.Tab = 0 // adopted by the view that opens
	m.places.history.Arrive(loc)
	return func() tea.Msg {
		msg, ok := cmd().(paneFilesOpenedMsg)
		if ok {
			msg.restore = &restore
		}
		return msg
	}
}

// applyNavRestore positions a view reopened by Go Back or Go Forward.
func (m *App) applyNavRestore(loc *placenav.Location) {
	if large := m.activeLargeView(); loc != nil && large != nil && large.Doc().Path() == loc.Path {
		large.Restore(loc.Window)
		m.recordNavigationLanding()
		return
	}
	if loc == nil || m.EditorState.Editor == nil || m.EditorState.ActiveView != loc.Path {
		return
	}
	m.EditorState.Editor.RestoreCaret(loc.Caret, loc.ScrollY)
	m.recordNavigationLanding()
}

// focusedDiffDocument reports whether a diff document has the keyboard; it
// binds Alt+Left/Right to its previous and next file.
func (m *App) focusedDiffDocument() bool {
	if m.rootHost == nil {
		return false
	}
	focused := m.rootHost.Focused()
	return focused == gitpanel.PreviewID || focused == gitpanel.CommitDocID ||
		m.isGitReviewActive() && strings.HasSuffix(string(focused), "/document")
}

// handleNavigationMouse runs Go Back / Go Forward for the mouse's back and
// forward buttons, anywhere in the window.
func (m *App) handleNavigationMouse(msg tea.MouseClickMsg) (tea.Cmd, bool) {
	switch msg.Button {
	case tea.MouseBackward:
		return m.navigateHistory(true), true
	case tea.MouseForward:
		return m.navigateHistory(false), true
	}
	return nil, false
}
