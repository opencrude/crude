package viewmodel

import (
	"encoding/json"
	"maps"
	"slices"

	tea "charm.land/bubbletea/v2"

	"crude/tui/ui"
	"crude/types/setting"
)

func (s *gitRepositoryCatalog) isExcluded(root string) bool {
	return len(s.excluded) != 0 && s.excluded[gitRepositoryPathKey(root)]
}

func (m *App) gitRepositoryMappingItems(root string) []ui.ContextMenuItem {
	owner, seq := m.workspaces.switchGen.Load(), m.git.repositoryGen
	current := func() bool { return owner == m.workspaces.switchGen.Load() && seq == m.git.repositoryGen }
	save := func(key string, exclude bool) {
		if !current() {
			return
		}
		edit := setting.Edit{Path: []string{"git", "excluded", key}}
		label := "Included repository: " + m.gitGroupRootLabel(key)
		if exclude {
			edit.After = json.RawMessage("true")
			label = "Excluded repository: " + m.gitGroupRootLabel(root)
		}
		m.runDetachedAsyncCmd(m.saveSettingsShortcut(setting.ScopeWorkspace, []setting.Edit{edit}, label, nil, 0))
	}
	var items []ui.ContextMenuItem
	catalog := &m.git.repositoryCatalog
	if root != "" && catalog.paths[gitRepositoryPathKey(root)] == root {
		items = append(items, ui.ContextMenuItem{Label: "Exclude repository", Detail: m.gitGroupRootLabel(root), Action: func() { save(gitRepositoryPathKey(root), true) }})
	}
	if len(catalog.excluded) != 0 {
		items = append(items, ui.ContextMenuItem{Label: "Include excluded repository…", Action: func() {
			if !current() {
				return
			}
			var choices []ui.ContextMenuItem
			for _, key := range slices.Sorted(maps.Keys(catalog.excluded)) {
				if catalog.excluded[key] {
					choices = append(choices, ui.ContextMenuItem{Label: m.gitGroupRootLabel(key), Detail: key, Action: func() { save(key, false) }})
				}
			}
			m.openContextMenuState(tea.Mouse{X: m.width / 2, Y: m.shellTopRow()}, &ui.ContextMenuState{Title: "Include repository", SearchPlaceholder: "Find an excluded repository", Sections: []ui.ContextMenuSection{{Searchable: true, Items: choices}, {Items: []ui.ContextMenuItem{{Label: "Cancel"}}}}})
		}})
	}
	return items
}
