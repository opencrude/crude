package viewmodel

import (
	"context"
	"path/filepath"
	"slices"
	"time"

	tea "charm.land/bubbletea/v2"

	"crude/core/shellport"
	"crude/tui/screens/gitpanel"
	"crude/tui/screens/termdock"
	"crude/workspace"
)

type gitRepositorySidebar struct {
	rows       []workspace.GitRepositorySummary
	state      string
	manualRoot string
	next       time.Time
	request    *gitRepositorySidebarRequest
}

type gitRepositorySidebarRequest struct {
	owner  uint64
	cancel context.CancelFunc
}

type gitRepositorySidebarMsg struct {
	request *gitRepositorySidebarRequest
	rows    []workspace.GitRepositorySummary
	err     error
}

// Reconcile only a visible panel. Catalog reads are independent of Git actions
// and use only HEAD metadata, not one full status snapshot per repository.
func (m *App) tickGitRepositorySidebar(now time.Time) tea.Cmd {
	if !m.gitPanelOpen() || m.workspaceAttachPending || m.asyncIOStopped.Load() {
		m.hideGitRepositorySidebar()
		return nil
	}
	s := &m.gitRepositorySidebar
	if s.request != nil || now.Before(s.next) {
		return nil
	}
	port, ok := m.ws.(shellport.GitRepositoryCatalog)
	if !ok {
		return nil
	}
	ctx, cancel := context.WithCancel(context.Background())
	req := &gitRepositorySidebarRequest{owner: m.workspaceSwitchGen.Load(), cancel: cancel}
	s.request = req
	if s.next.IsZero() && len(s.rows) == 0 {
		s.state = "Finding repositories…"
		m.projectGitRepositorySidebar()
	}
	return m.clientIOCommand(ctx, func(ctx context.Context) tea.Msg {
		ctx, cancel := context.WithTimeout(ctx, defaultSourceControlTimeout)
		defer cancel()
		rows, err := port.RepositorySummaries(ctx)
		return gitRepositorySidebarMsg{request: req, rows: rows, err: err}
	})
}

func (m *App) applyGitRepositorySidebar(msg gitRepositorySidebarMsg) {
	s := &m.gitRepositorySidebar
	if msg.request == nil || msg.request != s.request {
		return
	}
	if msg.request.owner != m.workspaceSwitchGen.Load() || !m.gitPanelOpen() || m.workspaceAttachPending {
		m.hideGitRepositorySidebar()
		return
	}
	s.request.cancel()
	s.request = nil
	s.next = time.Now().Add(gitRepositoryRefreshFallback)
	state := ""
	if msg.err != nil {
		state = "Could not list repositories."
		msg.rows = s.rows
	}
	if state == s.state && slices.Equal(msg.rows, s.rows) {
		return
	}
	s.state, s.rows = state, msg.rows
	m.projectGitRepositorySidebar()
}

func (m *App) hideGitRepositorySidebar() {
	s := &m.gitRepositorySidebar
	if s.request != nil {
		s.request.cancel()
		s.request = nil
	}
	s.next = time.Time{}
}

func (m *App) resetGitRepositorySidebar() {
	m.hideGitRepositorySidebar()
	m.gitRepositorySidebar = gitRepositorySidebar{}
	if m.gitPanel != nil {
		m.gitPanel.SetRepositories(nil, "")
	}
}

func (m *App) projectGitRepositorySidebar() {
	if m.gitPanel == nil {
		return
	}
	s := &m.gitRepositorySidebar
	rows := make([]gitpanel.RepositoryRow, 0, len(s.rows))
	active := m.gitPanel.Snapshot()
	for _, row := range s.rows {
		rows = append(rows, gitpanel.RepositoryRow(row))
	}
	// An explicitly opened worktree can be deeper than the discovery limit.
	if root := s.manualRoot; root != "" && root == active.RepositoryRoot && !slices.ContainsFunc(s.rows, func(row workspace.GitRepositorySummary) bool { return row.Root == root }) {
		path, err := filepath.Rel(m.ws.RootPath(), root)
		if err != nil || !filepath.IsLocal(path) {
			path = root
		}
		rows = append(rows, gitpanel.RepositoryRow{Root: root, Name: filepath.Base(root), Path: filepath.ToSlash(path), Branch: active.Branch})
	}
	m.gitPanel.SetRepositories(rows, s.state)
	if tab := m.panelTab(termdock.PanelGit); tab != nil && m.mainPanes != nil {
		if window := m.mainPanes.windows[tab.Group]; window != nil {
			window.frame.Host().MarkLayout()
			window.fw.MarkContentDirty()
			return
		}
	}
	if m.rootHost != nil {
		m.hostFor(m.gitPanel.ID()).MarkLayout()
	}
}

func (m *App) selectGitRepositoryRow(root string) tea.Cmd {
	if !m.gitPanelOpen() || root == "" || root == m.gitPanel.Snapshot().RepositoryRoot {
		return nil
	}
	if !slices.ContainsFunc(m.gitRepositorySidebar.rows, func(row workspace.GitRepositorySummary) bool { return row.Root == root }) {
		return nil
	}
	if cmd := m.selectGitRepository(root); cmd != nil {
		return cmd
	}
	m.notifyGitRepositoryBusy()
	return nil
}
