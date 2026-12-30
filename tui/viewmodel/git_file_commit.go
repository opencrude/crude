package viewmodel

import (
	"path"

	tea "charm.land/bubbletea/v2"

	"crude/tui/screens/gitpanel"
	"crude/workspace/gitrepo"
)

// editorFileChanged uses the same per-worktree status as All changes.
func (m *App) editorFileChanged(filename string, listed []gitrepo.Change, savedHunks bool) bool {
	if m.git.panel == nil {
		return false
	}
	s := m.git.panel.Snapshot()
	// A parent status lists a nested worktree as one directory, not its
	// files. Until that worktree is known the saved annotation is the only
	// exact-path signal. The action always resolves and checks the owner.
	root := s.RepositoryRoot
	for dir := path.Dir(gitRepositoryPathKey(filename)); ; dir = path.Dir(dir) {
		if found, known := m.git.repositoryCatalog.paths[dir]; known {
			if found == "" {
				return false
			}
			root = found
			break
		}
		if dir == path.Dir(dir) {
			break
		}
	}
	scope, ok := gitPathScope(root, filename)
	if !ok {
		return savedHunks
	}
	if root != s.RepositoryRoot {
		entry := m.git.repositoryCatalog.states[root]
		if !entry.state.Known || entry.state.Failed {
			return savedHunks
		}
		savedHunks = false // This worktree has an authoritative status of its own.
		listed = entry.changes
	}
	for _, change := range listed {
		if change.Path == scope {
			return change.Area != gitrepo.AreaConflict
		}
	}
	return savedHunks
}

// openGitFileCommit prepares a review, never a write. Already staged files
// remain part of the panel's normal commit, as with a hand-checked change.
func (m *App) openGitFileCommit(target gitRefTarget, scope string) tea.Cmd {
	if !m.gitRefTargetCurrent(target) {
		return nil
	}
	panel := m.git.panel
	if panel.Writing() || panel.RemoteBusy() != "" {
		m.notifyGitRepositoryBusy()
		return nil
	}
	if panel.Amending() {
		m.Feedback.NotifyInfo("Finish or cancel the amend before you start a new commit.")
		return nil
	}
	if !panel.CheckOnly(scope) {
		// A changelist filter can hide the explicitly requested file. Clear only
		// that filter; keep every assignment and the user's draft.
		snapshot := panel.Snapshot()
		if state := m.git.changelists[m.gitChangelistKey(target.root)]; state != nil && (state.filter != "" || state.unassignedOnly) {
			for _, c := range snapshot.Changes {
				if c.Path == scope && c.Area != gitrepo.AreaConflict {
					state.filter, state.unassignedOnly = "", false
					m.syncGitChangelistFilter()
					break
				}
			}
		}
		if !panel.CheckOnly(scope) {
			m.Feedback.NotifyInfo("This file has no changes to commit.")
			return nil
		}
	}
	cmd := m.openGitPanel(gitpanel.ModeChanges)
	// Opening the dock changes the shell slots. Publish them before asking
	// the host to lay out and focus the message, not the default file list.
	m.configureShell()
	panel.TakePendingFocus()
	m.focusGitPanelControl(gitpanel.MessageID)
	if r, ok := m.screenRectOf(gitpanel.MessageID); !ok || r.Empty() {
		m.openGitMessageEditor(panel.Message())
	}
	return cmd
}
