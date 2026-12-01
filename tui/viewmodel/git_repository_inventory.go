package viewmodel

import (
	"context"
	"slices"
	"time"

	tea "charm.land/bubbletea/v2"

	"crude/core/shellport"
	"crude/tui/ui"
)

const (
	gitRepositoryRefreshIdle  = 400 * time.Millisecond
	gitRepositoryRefreshBurst = 2 * time.Second
	// Connected shells may not receive a topology event for an external move
	// or for a newly initialized nested repository. Reconcile only while open.
	gitRepositoryRefreshFallback = 5 * time.Second
)

// gitRepositoryInventory tracks one mounted repository menu. Refresh does not
// advance the Git action/selection generation or select a Git service.
type gitRepositoryInventory struct {
	menu             *ui.ContextMenuState
	owner, selection uint64
	roots            []string
	eventAt, burstAt time.Time
	fallbackAt       time.Time
	request          *gitRepositoryRefreshRequest
}

type gitRepositoryRefreshRequest struct {
	cancel context.CancelFunc
}

type gitRepositoryRefreshMsg struct {
	request *gitRepositoryRefreshRequest
	result  gitRepositoriesMsg
}

func (m *App) trackGitRepositoryInventory(menu *ui.ContextMenuState, msg gitRepositoriesMsg) {
	if menu == nil || m.LastContextMenu != menu {
		return
	}
	m.cancelGitRepositoryRefresh()
	m.gitRepositoryInventory = gitRepositoryInventory{
		menu: menu, owner: msg.owner, selection: msg.sequence, roots: slices.Clone(msg.roots),
		fallbackAt: time.Now().Add(gitRepositoryRefreshFallback),
	}
}

func (m *App) gitRepositoryMenuClosed(menu *ui.ContextMenuState) {
	if m.gitRepositoryInventory.menu == menu {
		m.cancelGitRepositoryRefresh()
	}
}

func (m *App) cancelGitRepositoryRefresh() {
	if req := m.gitRepositoryInventory.request; req != nil {
		req.cancel()
	}
	m.gitRepositoryInventory = gitRepositoryInventory{}
}

func (m *App) gitRepositoryInventoryCurrent() bool {
	s := &m.gitRepositoryInventory
	return s.menu != nil && s.menu == m.LastContextMenu && s.owner == m.workspaceSwitchGen.Load() &&
		s.selection == m.gitRepositoryGen && m.gitPanel != nil && m.overlayHost != nil &&
		m.overlayHost.IsOpen(ui.OverlayContextMenu)
}

func (m *App) requestGitRepositoryRefresh(now time.Time) {
	if !m.gitRepositoryInventoryCurrent() {
		return
	}
	s := &m.gitRepositoryInventory
	s.eventAt = now
	if s.burstAt.IsZero() {
		s.burstAt = now
	}
}

func (m *App) tickGitRepositoryRefresh(now time.Time) tea.Cmd {
	s := &m.gitRepositoryInventory
	if s.menu == nil {
		return nil
	}
	if !m.gitRepositoryInventoryCurrent() {
		m.cancelGitRepositoryRefresh()
		return nil
	}
	if s.request != nil {
		return nil
	}
	if !s.eventAt.IsZero() {
		if now.Sub(s.eventAt) < gitRepositoryRefreshIdle && now.Sub(s.burstAt) < gitRepositoryRefreshBurst {
			return nil
		}
	} else if now.Before(s.fallbackAt) {
		return nil
	}
	port, ok := m.ws.(shellport.GitRepositories)
	if !ok {
		m.cancelGitRepositoryRefresh()
		return nil
	}
	s.eventAt, s.burstAt = time.Time{}, time.Time{}
	ctx, cancel := context.WithCancel(context.Background())
	req := &gitRepositoryRefreshRequest{cancel: cancel}
	s.request = req
	owner, sequence := s.owner, s.selection
	return m.clientIOCommand(ctx, func(ctx context.Context) tea.Msg {
		ctx, cancel := context.WithTimeout(ctx, defaultSourceControlTimeout)
		defer cancel()
		roots, err := port.Repositories(ctx)
		return gitRepositoryRefreshMsg{request: req, result: gitRepositoriesMsg{owner: owner, sequence: sequence, roots: roots, err: err}}
	})
}

func (m *App) applyGitRepositoryRefresh(msg gitRepositoryRefreshMsg) {
	s := &m.gitRepositoryInventory
	if msg.request == nil || msg.request != s.request {
		return
	}
	if !m.gitRepositoryInventoryCurrent() || msg.result.owner != s.owner || msg.result.sequence != s.selection {
		m.cancelGitRepositoryRefresh()
		return
	}
	s.request.cancel()
	s.request = nil
	s.fallbackAt = time.Now().Add(gitRepositoryRefreshFallback)
	if msg.result.err != nil || slices.Equal(s.roots, msg.result.roots) {
		return
	}

	// Keep the window/overlay (and its return-focus scope). The native list
	// has the latest keyboard or pointer selection, not the async command.
	fw := m.overlayHost.Window(ui.OverlayContextMenu)
	if frame, ok := fw.Content.(*ui.ComponentWidget); ok {
		ui.SyncContextMenuCursor(frame, s.menu)
	}
	next := m.gitRepositoriesMenu(msg.result)
	preserveGitRepositoryCursor(s.menu, s.roots, next, msg.result.roots)
	*s.menu = *next
	s.roots = slices.Clone(msg.result.roots)
	fw.SetContent(ui.BuildContextMenuFrame(m.Theme, s.menu))
	w, h := m.contextMenuSize(ui.ContextMenuPopupWidth(s.menu), ui.ContextMenuPopupHeight(s.menu))
	x, y := fw.Position()
	fw.SetSize(w, h)
	fw.SetPosition(m.clampShellPopupPosition(x, y, w, h))
}

// preserveGitRepositoryCursor matches repository rows by their absolute root,
// never by display name or old index. The menu puts inventory rows first (an
// empty state uses one disabled row), then unique command labels. If a target
// disappeared, focus Cancel rather than redirecting Enter to a different root.
func preserveGitRepositoryCursor(old *ui.ContextMenuState, oldRoots []string, next *ui.ContextMenuState, roots []string) {
	next.Build()
	section, item, ok := old.FlatItemAt(old.Cursor)
	if !ok {
		return
	}
	root, command := "", ""
	if section == 0 && item < len(oldRoots) {
		root = oldRoots[item]
	} else {
		command = old.Sections[section].Items[item].Label
	}
	for i := range next.FlatItems {
		si, ii, _ := next.FlatItemAt(i)
		if si == 0 && ii < len(roots) {
			if root == roots[ii] {
				next.Cursor = i
				return
			}
		} else if next.Sections[si].Items[ii].Label == command {
			next.Cursor = i
			return
		}
	}
	next.Cursor = len(next.FlatItems) - 1 // Cancel is the last action.
}
