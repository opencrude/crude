package viewmodel

import (
	"errors"
	"slices"
	"strings"
	"unicode"

	"crude/workspace/gitrepo"

	"crude/tui/ui"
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

func (m *App) filterGitChangelist(snapshot gitrepo.Snapshot) (gitrepo.Snapshot, string) {
	state := m.git.changelists[m.gitChangelistKey(snapshot.RepositoryRoot)]
	if state == nil || state.filter == "" && !state.unassignedOnly {
		return snapshot, ""
	}
	visible := make([]gitrepo.Change, 0, len(snapshot.Changes))
	for _, change := range snapshot.Changes {
		// Conflicts must remain visible irrespective of a client grouping.
		if change.Area == gitrepo.AreaConflict || state.assignments[change.Path] == state.filter {
			visible = append(visible, change)
		}
	}
	snapshot.Changes = visible
	if state.unassignedOnly {
		return snapshot, "unassigned files"
	}
	return snapshot, state.filter
}

func (m *App) gitChangelistItems(changes []gitrepo.Change) []ui.ContextMenuItem {
	if m.git.panel == nil {
		return nil
	}
	root := m.git.panel.Snapshot().RepositoryRoot
	key := m.gitChangelistKey(root)
	if key.repository == "" {
		return nil
	}
	target := gitRefTarget{root: root, owner: m.workspaces.switchGen.Load(), repositoryGen: m.git.repositoryGen}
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
		if m.git.changelists == nil {
			m.git.changelists = make(map[gitChangelistKey]*gitChangelistState)
		}
		state := m.git.changelists[key]
		if state == nil {
			state = &gitChangelistState{lists: make(map[string]bool), assignments: make(map[string]string)}
			m.git.changelists[key] = state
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
				m.openActionPrompt(ui.TextPromptGeneric, "Create", "New changelist", prompt, "", func(value string) error {
					if !current() {
						return gitrepo.ErrReviewStale
					}
					name := strings.TrimSpace(value)
					if name == "" || len(name) > 80 || strings.IndexFunc(name, unicode.IsControl) >= 0 {
						return errors.New("enter a changelist name of at most 80 bytes")
					}
					if state.lists[name] {
						return errors.New("this repository already has a changelist with that name")
					}
					if len(state.lists) >= 100 {
						return errors.New("this repository already has 100 changelists")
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
		m.openGitMenu("Changelists", items)
	}}}
}
