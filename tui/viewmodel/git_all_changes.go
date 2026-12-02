package viewmodel

import (
	"path"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"

	"crude/tui/screens/gitpanel"
)

// A full sweep catches lost events or metadata outside the workspace watch.
// Between sweeps, only repositories with a file or metadata event are read.
const gitAllChangesSweep = 3 * time.Minute

func (m *App) showingGitAllChanges() bool {
	return m.gitPanelOpen() && m.gitPanel.Mode() == gitpanel.ModeChanges && m.gitPanel.AllRepositoryChanges()
}

// The strings describe paths on the core host, not necessarily this shell.
func gitRepositoryPathKey(name string) string {
	if len(name) > 2 && name[1] == ':' && (name[2] == '/' || name[2] == '\\') || strings.HasPrefix(name, `\\`) {
		name = strings.ToLower(strings.ReplaceAll(name, `\`, "/"))
	}
	return path.Clean(name)
}

func (m *App) indexGitRepositoryPaths() {
	s := &m.gitRepositoryCatalog
	paths := make(map[string]string, len(s.rows))
	for _, row := range s.rows {
		paths[gitRepositoryPathKey(row.Root)] = row.Root
		if row.GitDir != "" {
			paths[gitRepositoryPathKey(row.GitDir)] = row.Root
		}
	}
	if len(s.excluded) > 0 {
		for _, row := range s.discovered {
			if s.isExcluded(row.Root) {
				paths[gitRepositoryPathKey(row.Root)] = ""
				if row.GitDir != "" {
					paths[gitRepositoryPathKey(row.GitDir)] = ""
				}
			}
		}
	}
	for root := range s.states {
		if paths[gitRepositoryPathKey(root)] != root {
			delete(s.states, root)
		}
	}
	for root := range s.pending {
		if paths[gitRepositoryPathKey(root)] != root {
			delete(s.pending, root)
		}
	}
	s.paths = paths
}

func (m *App) queueGitAllChanges(force bool) {
	s := &m.gitRepositoryCatalog
	if s.pending == nil {
		s.pending = make(map[string]bool, len(s.rows))
	}
	current := m.gitPanel.Snapshot().RepositoryRoot
	for _, row := range s.rows {
		if row.Root == current {
			continue
		}
		if force {
			m.invalidateGitRepositoryState(row.Root)
		} else if s.states[row.Root].at.IsZero() {
			if _, ok := s.pending[row.Root]; !ok {
				s.pending[row.Root] = false
			}
		}
	}
	delete(s.pending, current)
	if force || s.nextSweep.IsZero() {
		s.nextSweep = time.Now().Add(gitAllChangesSweep)
	}
}

func (m *App) projectGitAllChanges(rowsChanged bool) {
	if !m.showingGitAllChanges() {
		return
	}
	s := &m.gitRepositoryCatalog
	active := m.gitPanel.Snapshot()
	var groups []gitpanel.RepositoryChanges
	failed, changed := 0, 0
	shownActive := false
	collect := func(root, label string) {
		entry := s.states[root]
		if root == active.RepositoryRoot {
			shownActive = true
			entry.changes = active.Changes
			entry.state.Failed = m.gitPanel.StatusStale()
		}
		if entry.state.Failed {
			failed++
		}
		if entry.state.Failed || len(entry.changes) > 0 {
			changed++
			if rowsChanged {
				groups = append(groups, gitpanel.RepositoryChanges{Root: root, Label: label, Changes: entry.changes, Stale: entry.state.Failed})
			}
		}
	}
	for _, row := range s.rows {
		label := row.Path
		if label == "." {
			label = row.Name
		}
		collect(row.Root, label)
	}
	if !shownActive && active.RepositoryRoot != "" && !s.isExcluded(active.RepositoryRoot) {
		collect(active.RepositoryRoot, active.RepositoryRoot)
	}
	status := gitpanel.AllChangesStatus(len(s.pending), failed, changed, !s.scanned)
	if s.scanned && s.state != "" {
		status = s.state
	}
	m.gitPanel.SetAllChanges(groups, status, rowsChanged)
}

func (m *App) toggleGitChangesScope() tea.Cmd {
	if !m.gitPanelOpen() || m.gitPanel.Mode() != gitpanel.ModeChanges {
		return nil
	}
	all := !m.gitPanel.AllRepositoryChanges()
	if all && len(m.gitRepositoryCatalog.rows) < 2 {
		return nil
	}
	m.gitRepositoryGen++
	m.gitPanel.SetAllRepositoryChanges(all)
	m.focusGitPanelControl(m.gitPanel.PreferredFocus())
	if !all {
		return m.prepareGitChangesIfVisible()
	}
	m.queueGitAllChanges(false)
	m.projectGitAllChanges(true)
	return m.tickGitRepositoryStates(time.Now())
}

func (m *App) openGitRepositoryChange(target gitpanel.RepositoryChange) tea.Cmd {
	if !m.showingGitAllChanges() || target.Root == "" {
		return nil
	}
	if target.Root == m.gitPanel.Snapshot().RepositoryRoot {
		return m.revealGitRepositoryChange(target.Key)
	}
	if m.gitRepositoryCatalog.paths[gitRepositoryPathKey(target.Root)] != target.Root {
		return nil
	}
	if cmd := m.selectGitWorktreeTarget(target.Root, false, gitpanel.ModeChanges, target.Key); cmd != nil {
		return cmd
	}
	m.notifyGitRepositoryBusy()
	return nil
}

func (m *App) revealGitRepositoryChange(key string) tea.Cmd {
	m.gitPanel.SetAllRepositoryChanges(false)
	m.showGitPanelMode(gitpanel.ModeChanges)
	if !m.gitPanel.SelectChange(key) {
		m.Feedback.NotifyError("This change is no longer listed. Refresh Changes and try again.")
	}
	return m.prepareGitChangesIfVisible()
}
