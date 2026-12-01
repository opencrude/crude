package viewmodel

import (
	"path/filepath"
	"slices"
	"strings"

	"crude/tui/ui"
	"crude/workspace"
)

// Branch favorites are local presentation choices keyed by exact worktree
// path and local branch name, never by abbreviated or remote ref names.
type gitBranchFavorites struct {
	byRoot   map[string][]string
	revision uint64
}

func (f *gitBranchFavorites) install(saved map[string][]string) {
	f.byRoot = nil
	for root, names := range saved {
		if !filepath.IsAbs(root) || root != filepath.Clean(root) {
			continue
		}
		for _, name := range names {
			if name != "" && !strings.ContainsRune(name, '\x00') {
				f.set(root, name, true)
			}
		}
	}
	f.revision++
}

func (f *gitBranchFavorites) capture() map[string][]string {
	if len(f.byRoot) == 0 {
		return nil
	}
	saved := make(map[string][]string, len(f.byRoot))
	for root, names := range f.byRoot {
		saved[root] = slices.Clone(names)
	}
	return saved
}

func (f *gitBranchFavorites) has(root string, branch workspace.GitBranchSummary) bool {
	return !branch.Remote && slices.Contains(f.byRoot[root], branch.Name)
}

func (f *gitBranchFavorites) set(root, branch string, favorite bool) {
	names := f.byRoot[root]
	i := slices.Index(names, branch)
	if (i >= 0) == favorite {
		return
	}
	if favorite {
		if f.byRoot == nil {
			f.byRoot = make(map[string][]string)
		}
		f.byRoot[root] = append(names, branch)
	} else if len(names) == 1 {
		delete(f.byRoot, root)
	} else {
		f.byRoot[root] = slices.Delete(names, i, i+1)
	}
	f.revision++
}

func (f *gitBranchFavorites) order(root string, branches []workspace.GitBranchSummary) []workspace.GitBranchSummary {
	if len(f.byRoot[root]) == 0 {
		return branches
	}
	ordered := make([]workspace.GitBranchSummary, 0, len(branches))
	for _, favorite := range []bool{true, false} {
		for _, branch := range branches {
			if f.has(root, branch) == favorite {
				ordered = append(ordered, branch)
			}
		}
	}
	return ordered
}

func (f *gitBranchFavorites) detail(root string, branch workspace.GitBranchSummary, detail string) string {
	if !f.has(root, branch) {
		return detail
	}
	if detail == "" {
		return "Favorite"
	}
	return "Favorite · " + detail
}

func (m *App) gitBranchFavoriteItem(target gitRefTarget, branch workspace.GitBranchSummary) ui.ContextMenuItem {
	favorite := !m.gitBranchFavorites.has(target.root, branch)
	label := "Add to favorites"
	if !favorite {
		label = "Remove from favorites"
	}
	return ui.ContextMenuItem{Label: label, Disabled: branch.Remote || branch.Name == "", Action: func() {
		if branch.Remote || branch.Name == "" || !m.gitRefTargetCurrent(target) {
			return
		}
		if !slices.ContainsFunc(m.gitPanel.Snapshot().Branches, func(candidate workspace.GitBranchSummary) bool {
			return !candidate.Remote && candidate.Name == branch.Name
		}) {
			return
		}
		m.gitBranchFavorites.set(target.root, branch.Name, favorite)
	}}
}
