package viewmodel

import (
	"context"
	"errors"
	"fmt"
	"path"
	"path/filepath"
	"strings"
	"time"

	"crude/workspace/gitrepo"

	tea "charm.land/bubbletea/v2"

	"crude/core/shellport"
	"crude/tui/screens/gitpanel"
)

// A full sweep catches lost events or metadata outside the workspace watch.
// Between sweeps, only repositories with a file or metadata event are read.
const gitAllChangesSweep = 3 * time.Minute

func (m *App) showingGitAllChanges() bool {
	return m.gitPanelOpen() && m.git.panel.ChangesVisible() && m.git.panel.AllRepositoryChanges()
}

// The strings describe paths on the core host, not necessarily this shell.
func gitRepositoryPathKey(name string) string {
	if len(name) > 2 && name[1] == ':' && (name[2] == '/' || name[2] == '\\') || strings.HasPrefix(name, `\\`) {
		name = strings.ToLower(strings.ReplaceAll(name, `\`, "/"))
	}
	return path.Clean(name)
}

func (g *gitFeature) queueAllChanges(force bool) {
	s := &g.repositoryCatalog
	if s.pending == nil {
		s.pending = make(map[string]bool, len(s.rows))
	}
	current := g.panel.Snapshot().RepositoryRoot
	for _, row := range s.rows {
		if row.Root == current {
			continue
		}
		if force {
			g.invalidateRepositoryState(row.Root)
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
	s := &m.git.repositoryCatalog
	active := m.git.panel.Snapshot()
	var groups []gitpanel.RepositoryChanges
	failed, changed := 0, 0
	shownActive := false
	collect := func(root, label string) {
		entry := s.states[root]
		if root == active.RepositoryRoot {
			shownActive = true
			entry.changes = active.Changes
			entry.state.Failed = m.git.panel.StatusStale()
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
	m.git.panel.SetAllChanges(groups, status, rowsChanged)
}

func (m *App) toggleGitChangesScope() tea.Cmd {
	if !m.gitPanelOpen() || !m.git.panel.ChangesVisible() {
		return nil
	}
	all := !m.git.panel.AllRepositoryChanges()
	if all && len(m.git.repositoryCatalog.rows) < 2 {
		return nil
	}
	m.git.repositoryGen++
	m.git.panel.SetAllRepositoryChanges(all)
	m.focusGitPanelControl(m.git.panel.PreferredFocus())
	if !all {
		return nil
	}
	m.git.queueAllChanges(false)
	m.projectGitAllChanges(true)
	return m.tickGitRepositoryStates(time.Now())
}

func (m *App) openGitRepositoryChange(target gitpanel.RepositoryChange) tea.Cmd {
	if !m.showingGitAllChanges() || target.Root == "" {
		return nil
	}
	if target.Root == m.git.panel.Snapshot().RepositoryRoot {
		return m.revealGitRepositoryChange(target.Key)
	}
	if m.git.repositoryCatalog.paths[gitRepositoryPathKey(target.Root)] != target.Root {
		return nil
	}
	if cmd := m.selectGitWorktreeTarget(target.Root, false, gitpanel.ModeChanges, target.Key); cmd != nil {
		return cmd
	}
	m.notifyGitRepositoryBusy()
	return nil
}

func (m *App) revealGitRepositoryChange(key string) tea.Cmd {
	m.git.panel.SetAllRepositoryChanges(false)
	m.showGitPanelMode(gitpanel.ModeChanges)
	if !m.git.panel.SelectChange(key) {
		m.Feedback.NotifyError("This change is no longer listed. Refresh Changes and try again.")
		return nil
	}
	change, ok := m.git.panel.SelectedChange()
	if !ok {
		return nil
	}
	return m.openGitFileReview(change)
}

// gitRepositoryListed reports whether root is the open repository or an exact
// worktree in the repository list. Actions never run in any other folder.
func (m *App) gitRepositoryListed(root string) bool {
	if root == "" || m.git.panel == nil {
		return false
	}
	return root == m.git.panel.Snapshot().RepositoryRoot || m.git.repositoryCatalog.paths[gitRepositoryPathKey(root)] == root
}

// stageGitRepositories stages or unstages the exact checked changes of each
// worktree in one mutation, without opening any of them.
func (m *App) stageGitRepositories(sets []gitpanel.RepositoryChangeSet, stage bool) tea.Cmd {
	port, ok := m.ws.(shellport.GitRepositories)
	if !ok || len(sets) == 0 {
		return nil
	}
	files, roots := 0, make([]string, 0, len(sets))
	current := m.git.panel.Snapshot().RepositoryRoot
	for _, set := range sets {
		if !m.gitRepositoryListed(set.Root) {
			m.Feedback.NotifyError("A repository is no longer listed. Refresh Changes and try again.")
			return nil
		}
		if stage {
			if path := m.gitDirtyEditor(set.Changes); path != "" {
				m.Feedback.NotifyError(path + " has unsaved edits · save it before staging")
				return nil
			}
		}
		files += len(set.Changes)
		if set.Root != current {
			roots = append(roots, set.Root)
		}
	}
	verb := "Unstaged"
	if stage {
		verb = "Staged"
	}
	notice := verb + " " + gitCountNoun(files, "file")
	if len(sets) > 1 {
		notice += fmt.Sprintf(" in %d repositories", len(sets))
	}
	sets = append([]gitpanel.RepositoryChangeSet(nil), sets...)
	cmd := m.sourceControlMutation(notice, nil, func(ctx context.Context, open shellport.GitService) error {
		for _, set := range sets {
			service := open
			if set.Root != current {
				var err error
				if service, err = port.ResolveGitRepository(set.Root); err != nil {
					return err
				}
				if service == nil {
					return errors.New("Git repository is unavailable")
				}
			}
			paths := gitChangePaths(set.Changes)
			var err error
			if stage {
				err = service.Stage(ctx, paths...)
			} else {
				err = service.Unstage(ctx, paths...)
			}
			if err != nil {
				return fmt.Errorf("%s: %w", filepath.Base(set.Root), err)
			}
		}
		return nil
	})
	if len(roots) == 0 {
		return cmd
	}
	return withGitRepositories(cmd, roots...)
}

// commitGitRepositories commits what is staged in every listed repository with
// one message. It reuses the reviewed group commit: each index is checked
// before the first commit, and the user confirms the exact files.
func (m *App) commitGitRepositories(message string) {
	port, ok := m.ws.(shellport.GitRepositories)
	message = strings.TrimSpace(message)
	if !ok || message == "" || !m.showingGitAllChanges() {
		return
	}
	var rows []gitGroupRow
	for _, row := range m.git.panel.RepositoryChangeGroups() {
		if row.Stale || !m.gitRepositoryListed(row.Root) {
			continue
		}
		for _, change := range row.Changes {
			if change.Area == gitrepo.AreaStaged {
				rows = append(rows, gitGroupRow{root: row.Root, label: m.gitGroupRootLabel(row.Root)})
				break
			}
		}
	}
	if len(rows) == 0 {
		m.Feedback.NotifyError("Stage changes before you commit.")
		return
	}
	m.git.groupGen++
	target := gitGroupTarget{owner: m.workspaces.switchGen.Load(), generation: m.git.groupGen, repositoryGen: m.git.repositoryGen, kind: gitGroupCommit, port: port, message: message}
	m.loadGitGroup(target, rows, false)
}
