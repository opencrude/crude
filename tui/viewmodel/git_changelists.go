package viewmodel

import (
	"errors"
	"slices"
	"strings"
	"unicode"

	"crude/tui/ui"
	"crude/workspace"
)

type gitChangelistKey struct{ workspace, repository string }

type gitChangelistState struct {
	lists          map[string]bool
	assignments    map[string]string
	filter         string
	unassignedOnly bool
}

func (m *App) gitChangelistKey(root string) gitChangelistKey {
	if m.ws == nil || root == "" {
		return gitChangelistKey{}
	}
	return gitChangelistKey{workspace: m.ws.RootPath(), repository: root}
}

func (m *App) filterGitChangelist(snapshot workspace.GitSnapshot) workspace.GitSnapshot {
	state := m.gitChangelists[m.gitChangelistKey(snapshot.RepositoryRoot)]
	if state == nil || state.filter == "" && !state.unassignedOnly {
		return snapshot
	}
	visible := make([]workspace.GitChange, 0, len(snapshot.Changes))
	for _, change := range snapshot.Changes {
		// Conflicts must remain visible irrespective of a client grouping.
		if change.Area == workspace.GitAreaConflict || state.assignments[change.Path] == state.filter {
			visible = append(visible, change)
		}
	}
	snapshot.Changes = visible
	return snapshot
}

func (m *App) gitChangelistItems(changes []workspace.GitChange) []ui.ContextMenuItem {
	if m.gitPanel == nil {
		return nil
	}
	root := m.gitPanel.Snapshot().RepositoryRoot
	key := m.gitChangelistKey(root)
	if key.repository == "" {
		return nil
	}
	target := gitRefTarget{root: root, owner: m.workspaceSwitchGen.Load(), repositoryGen: m.gitRepositoryGen}
	current := func() bool { return m.gitRefTargetCurrent(target) && m.gitChangelistKey(root) == key }
	var paths []string
	for _, change := range changes {
		if change.Path != "" {
			paths = append(paths, change.Path)
		}
	}
	slices.Sort(paths)
	paths = slices.Compact(paths)
	return []ui.ContextMenuItem{{Label: "Changelists…", Action: func() {
		if !current() {
			return
		}
		if m.gitChangelists == nil {
			m.gitChangelists = make(map[gitChangelistKey]*gitChangelistState)
		}
		state := m.gitChangelists[key]
		if state == nil {
			state = &gitChangelistState{lists: make(map[string]bool), assignments: make(map[string]string)}
			m.gitChangelists[key] = state
		}
		filter := func(name string, none bool) func() {
			return func() {
				if current() {
					state.filter, state.unassignedOnly = name, none
					m.syncGitChangelistFilter()
				}
			}
		}
		assign := func(name string) func() {
			return func() {
				if !current() {
					return
				}
				for _, path := range paths {
					if name == "" {
						delete(state.assignments, path)
					} else {
						state.assignments[path] = name
					}
				}
				m.syncGitChangelistFilter()
			}
		}
		items := []ui.ContextMenuItem{
			{Label: "Show all changes", Action: filter("", false)},
			{Label: "Show unassigned files", Action: filter("", true)},
			{Label: "New changelist…", Action: func() {
				if !current() {
					return
				}
				prompt := "Name this changelist."
				if len(paths) != 0 {
					prompt = "Name the changelist for the selected files."
				}
				m.openTextPrompt(ui.TextPromptGeneric, "New changelist", prompt, "", func(value string) error {
					if !current() {
						return workspace.ErrGitReviewStale
					}
					name := strings.TrimSpace(value)
					if name == "" || len(name) > 80 || strings.IndexFunc(name, unicode.IsControl) >= 0 {
						return errors.New("Enter a changelist name of at most 80 bytes.")
					}
					if state.lists[name] {
						return errors.New("This repository already has a changelist with that name.")
					}
					if len(state.lists) >= 100 {
						return errors.New("This repository already has 100 changelists.")
					}
					state.lists[name] = true
					assign(name)()
					return nil
				})
			}},
		}
		names := make([]string, 0, len(state.lists))
		for name := range state.lists {
			names = append(names, name)
		}
		slices.Sort(names)
		for _, name := range names {
			detail := ""
			if name == state.filter {
				detail = "Current filter"
			}
			items = append(items, ui.ContextMenuItem{Label: "Show " + name, Detail: detail, Action: filter(name, false)})
		}
		if len(paths) != 0 {
			items = append(items, ui.ContextMenuItem{Label: "Unassign selected files", Action: assign("")})
			for _, name := range names {
				items = append(items, ui.ContextMenuItem{Label: "Assign selected files to " + name, Action: assign(name)})
			}
		}
		m.openGitPushMenu("Changelists", items)
	}}}
}
