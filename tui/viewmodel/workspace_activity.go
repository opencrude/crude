package viewmodel

import (
	"context"
	"maps"
	"time"

	"crude/workspace/projectstore"

	tea "charm.land/bubbletea/v2"

	"crude/core/shellport"
	"crude/tui/screens/launcher"
	"crude/tui/ui"
)

// This retained observation is independent of catalog refresh: it never opens
// a workspace or scans saved storage, and it runs only for visible consumers.
type workspaceActivityReader interface {
	ReadWorkspaceActivity(context.Context) (map[string]projectstore.Activity, error)
}

type workspaceActivityState struct {
	counts map[string]projectstore.Activity
	cancel context.CancelFunc
	due    time.Time
	seq    uint64

	catalogOwner shellport.Workspace
	rows         workspaceRowsCache
	switcher     *ui.ContextMenuState
}

type workspaceActivityResultMsg struct {
	owner      shellport.Workspace
	generation uint64
	seq        uint64
	counts     map[string]projectstore.Activity
	// failed reports a read that did not complete (for example a timeout
	// while the core was busy). It is not an observation of zero activity.
	failed bool
}

func (w *workspacesFeature) cancelActivity() {
	s := &w.activity
	if s.cancel != nil {
		s.cancel()
		s.cancel = nil
		s.seq++
	}
	s.due = time.Time{}
}

func (m *App) workspaceSwitcherVisible() bool {
	st := m.workspaces.activity.switcher
	return st != nil && st == m.LastContextMenu && m.overlayHost != nil && m.overlayHost.IsOpen(ui.OverlayContextMenu)
}

func (m *App) workspaceActivityVisible() bool {
	return m.workspaceHubShown() || len(m.workspaces.infos) > 0 &&
		(m.activity.view == activityWorkspaces && m.sidebarHostVisible() ||
			m.launcherHostVisible() || m.workspaceSwitcherVisible())
}

func (m *App) workspaceActivityCmd(now time.Time) tea.Cmd {
	s := &m.workspaces.activity
	reader, supported := m.ws.(workspaceActivityReader)
	if !supported || !m.workspaceActivityVisible() || m.asyncIOStopped.Load() {
		m.workspaces.cancelActivity()
		if len(s.counts) > 0 {
			m.installWorkspaceActivity(nil)
		}
		return nil
	}
	if s.cancel != nil || now.Before(s.due) {
		return nil
	}
	s.seq++
	s.due = now.Add(time.Second)
	ctx, cancel := context.WithCancel(context.Background())
	s.cancel = cancel
	result := workspaceActivityResultMsg{owner: m.ws, generation: m.workspaces.switchGen.Load(), seq: s.seq}
	return m.clientIOCommand(ctx, func(ctx context.Context) tea.Msg {
		ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
		defer cancel()
		counts, err := reader.ReadWorkspaceActivity(ctx)
		result.counts, result.failed = counts, err != nil
		return result
	})
}

func (m *App) applyWorkspaceActivityResult(msg workspaceActivityResultMsg) {
	s := &m.workspaces.activity
	if msg.owner != m.ws || msg.generation != m.workspaces.switchGen.Load() ||
		s.cancel == nil || msg.seq != s.seq || m.asyncIOStopped.Load() {
		return
	}
	s.cancel()
	s.cancel = nil
	if !m.workspaceActivityVisible() {
		msg.counts, msg.failed = nil, false
		s.due = time.Time{}
	}
	if msg.failed {
		// Keep the badges of the last completed read; the next poll retries.
		return
	}
	if !maps.Equal(msg.counts, s.counts) {
		m.installWorkspaceActivity(msg.counts)
	}
}

func (m *App) installWorkspaceActivity(counts map[string]projectstore.Activity) {
	s := &m.workspaces.activity
	s.counts = counts
	s.rows = workspaceRowsCache{}
	changed := false
	if hub := m.hub.screen; hub != nil {
		count := counts[projectstore.IDFromAbsolute(m.ws.RootPath())].Unsaved
		if (count.Observed || counts == nil) && hub.SetUnsavedCount(count.Value) && m.workspaceHubShown() {
			if host := m.hostOf(hub.ID()); host != nil {
				host.MarkLayout()
			}
			changed = true
		}
	}
	if m.launcher.screen != nil && m.launcher.screen.SetWorkspaceActivity(counts) && m.launcherHostVisible() {
		m.rootHost.MarkComponentPaint(launcher.WorkspaceListID)
		changed = true
	}
	if m.activity.view == activityWorkspaces && m.sidebarHostVisible() {
		m.refreshActivityList()
		m.rootHost.MarkComponentPaint(m.activity.list.ID())
		changed = true
	}
	if m.refreshWorkspaceSwitcher() {
		changed = true
	}
	if changed {
		m.presentImmediateFrame()
	}
}
