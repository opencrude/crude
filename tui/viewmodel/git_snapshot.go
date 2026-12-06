package viewmodel

import (
	"time"

	"crude/workspace/gitrepo"

	tea "charm.land/bubbletea/v2"
)

const (
	// gitSnapshotIdleDelay is how long repository events must pause before the
	// header identity reconciles. One save or commit touches several paths
	// (file, index, refs, HEAD), and an agent turn writes many files, so a read
	// per event would keep the Git service busy for no visible gain.
	gitSnapshotIdleDelay = 400 * time.Millisecond
	// gitSnapshotHoldLimit bounds how long a continuous burst (an agent writing
	// a whole tree) may hold the branch and change counts stale.
	gitSnapshotHoldLimit = 2 * time.Second
	// gitSnapshotFallback bounds staleness when no watcher event arrives at all:
	// an overflowed or dropped event must not freeze the header identity until
	// the user opens the Git panel.
	gitSnapshotFallback = 30 * time.Second
)

// requestGitSnapshot records one repository-relevant watcher event. The read
// itself starts from the tick loop so a burst collapses into a single snapshot,
// mirroring the editor's gutter Git projection.
func (m *App) requestGitSnapshot(now time.Time) {
	if m == nil || m.git.panel == nil {
		return
	}
	m.git.snapshotEventAt = now
	if m.git.snapshotBurstAt.IsZero() {
		m.git.snapshotBurstAt = now
	}
}

// gitSnapshotDue reports whether the pending reconciliation is due: the event
// burst has settled, a continuous burst has held the projection stale past the
// hold limit, or the fallback interval elapsed without any event.
func (m *App) gitSnapshotDue(now time.Time) bool {
	if m == nil || m.git.panel == nil {
		return false
	}
	if !m.git.snapshotEventAt.IsZero() {
		if now.Sub(m.git.snapshotEventAt) >= gitSnapshotIdleDelay {
			return true
		}
		return !m.git.snapshotBurstAt.IsZero() && now.Sub(m.git.snapshotBurstAt) >= gitSnapshotHoldLimit
	}
	return !m.git.snapshotAt.IsZero() && now.Sub(m.git.snapshotAt) >= gitSnapshotFallback
}

// gitSnapshotReady reports whether the tick loop may start the reconciliation
// read: a read is due and no Git read of any kind is in flight. Reconciliation
// yields to explicit refreshes and mutations instead of competing for the same
// repository lane. Mutation settlement is independent of read supersession.
func (m *App) gitSnapshotReady(now time.Time) bool {
	if m == nil || m.git.panel == nil || m.git.readsInFlight > 0 {
		return false
	}
	return m.gitSnapshotDue(now)
}

// startGitSnapshotRead launches the silent reconciliation read. Callers check
// gitSnapshotReady first; this consumes the pending event burst and owns one
// in-flight slot until its result settles.
func (m *App) startGitSnapshotRead() tea.Cmd {
	if m == nil || m.git.panel == nil || m.git.readsInFlight > 0 {
		return nil
	}
	m.git.snapshotEventAt = time.Time{}
	m.git.snapshotBurstAt = time.Time{}
	m.ws.EnsureGit()
	service := m.gitPanelService()
	gen := m.git.refreshGen.Add(1)
	m.git.readsInFlight++
	return func() tea.Msg {
		ctx, cancel := m.git.sourceControlContext()
		defer cancel()
		snapshot, err := service.Snapshot(ctx)
		return sourceControlResultMsg{gen: gen, snapshot: snapshot, err: err, silent: true}
	}
}

// sameGitSnapshot reports whether two projections paint the same header
// identity and Git panel. A silent reconciliation that finds no
// change must not rebuild the panel list or invalidate the editor's gutter
// annotation (a Git read of its own) on every fallback pass.
func sameGitSnapshot(a, b gitrepo.Snapshot) bool {
	return gitrepo.SameSnapshot(a, b)
}
