package settingspages

import (
	tea "charm.land/bubbletea/v2"

	"crude/text/textsearch"
)

// Test helpers. They name facts the tests check; the product reads the same
// facts through PrepareSave, SettleSave and NavigationItems.

// hasUnsavedPreferences reports values the next automatic save carries, or a
// value it cannot carry yet.
func (m *Model) hasUnsavedPreferences() bool {
	return len(m.Edits()) != 0 || m.unsavableReason() != ""
}

// categoryDirty reports changed fields on one page since its last save.
func (m *Model) categoryDirty(index int) bool {
	if index < 0 || index >= len(m.categories) || index == catAccounts {
		return false
	}
	if index == catLanguageServers {
		return m.lspLanguagesDirty()
	}
	form := m.categories[index].Form
	return form != nil && form.AnyDirty()
}

// BeginSave starts the automatic save the way the shell does.
func (m *Model) BeginSave() bool {
	_, ok := m.PrepareSave()
	return ok
}

// FinishSave settles a page's save the way the shell does.
func (s *WorkspaceSettingsSurface) FinishSave(target *Model, err error) bool {
	_, ok := s.SettleSave(target, err)
	return ok
}

// hasUnsavedDrafts reports anything that is not stored yet.
func (s *WorkspaceSettingsSurface) hasUnsavedDrafts() bool {
	return s.model.hasUnsavedPreferences() || s.unfinishedEditor() != ""
}

// searchPages returns the pages the Settings sidebar shows for query, in
// order. It matches the sidebar rows the way the shared activity list does.
func searchPages(m *Model, query string) []int {
	compiled := textsearch.CompileListQuery(query)
	var found []int
	for _, item := range m.NavigationItems() {
		if item.Header || item.Spacer || !compiled.Match(item.Label, item.Detail, item.Subtitle, item.SearchText) {
			continue
		}
		for index, page := range pages {
			if string(page) == item.ID && page != "" {
				found = append(found, index)
			}
		}
	}
	return found
}

// openAccounts shows the Accounts page in s and focuses its roster, as the
// shell does when it opens the Accounts tab.
func openAccounts(s *WorkspaceSettingsSurface) {
	s.model.SelectCategory(catAccounts)
	s.syncModel()
	s.ShowAccounts()
}

// openAgent shows the page of one agent in s and opens it, as the shell does
// when it opens an agent's settings.
func openAgent(s *WorkspaceSettingsSurface, key string) tea.Cmd {
	s.model.SelectPage(RolePage(key))
	s.syncModel()
	return s.ShowAgentPage(key, "model")
}
