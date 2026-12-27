package langserver

import (
	"context"
	"crude/lsp/lspclient"
	"maps"
	"os"
	"time"

	"crude/types/insight"
	"crude/workspace/fileio"
)

// watchReconcileEvery is how often Crude compares the project files with
// their stamps while file events are being lost.
const watchReconcileEvery = 2 * time.Second

// A comparison reads the metadata of every known file. The next one waits
// reconcileRest times its length, at most reconcileLongest.
const (
	reconcileRest    = 4
	reconcileLongest = 5 * time.Second
)

// stampInventoryLocked records the files of a new inventory that have no
// stamp yet, off the lock.
func (m *Manager) stampInventoryLocked(inventory *analysisInventory) {
	var missing []string
	for path := range inventory.owners {
		if _, ok := m.stamps[path]; !ok {
			missing = append(missing, path)
		}
	}
	if len(missing) == 0 {
		return
	}
	root := m.workspaceRoot
	m.assemblyWG.Go(func() {
		found := make(map[string]fileio.FileStamp, len(missing))
		for _, path := range missing {
			if stamp, err := fileio.ReadFileStamp(path); err == nil {
				found[path] = stamp
			}
		}
		m.mu.Lock()
		defer m.mu.Unlock()
		if m.closed || m.workspaceRoot != root || m.inventory != inventory {
			return
		}
		if m.stamps == nil {
			m.stamps = make(map[string]fileio.FileStamp, len(found))
		}
		for path, stamp := range found {
			// A watched change recorded meanwhile is newer.
			if _, ok := m.stamps[path]; !ok {
				m.stamps[path] = stamp
			}
		}
	})
}

// observeWatchedStamp reads metadata off the manager lock. Directory and
// unrelated file notifications do not need a metadata read.
func (m *Manager) observeWatchedStamp(path string, changeType int) (fileio.FileStamp, bool) {
	if changeType == lspFileDeleted {
		return fileio.FileStamp{}, false
	}
	m.mu.Lock()
	_, seen := m.stamps[path]
	tracked := !m.closed && (seen || m.inventory != nil && m.inventory.owners[path] != "")
	m.mu.Unlock()
	if !tracked {
		return fileio.FileStamp{}, false
	}
	stamp, err := fileio.ReadFileStamp(path)
	return stamp, err == nil
}

// reconcileLocked starts a comparison of the project files with their
// stamps, or asks the running one to run again.
func (m *Manager) reconcileLocked() {
	if m.reconciling {
		m.reconcileAgain = true
		return
	}
	ctx, cancel := context.WithCancel(context.Background())
	m.watchScanCancel = cancel
	m.reconciling, m.reconciledAt = true, time.Now()
	m.assemblyWG.Go(func() {
		defer cancel()
		m.reconcileFiles(ctx)
	})
}

// cancelWatchReconcileLocked fences file observations from a former root or
// a workspace that is closing. The assembly join also owns these workers.
func (m *Manager) cancelWatchReconcileLocked() {
	if m.watchScanCancel != nil {
		m.watchScanCancel()
	}
	m.reconcileAgain = false
}

// reconcileFiles reports disk changes it can establish from the known
// listing. A separate discovery pass recovers names missed by the watch.
func (m *Manager) reconcileFiles(ctx context.Context) {
	defer func() {
		m.mu.Lock()
		m.reconciling, m.watchScanCancel = false, nil
		if m.reconcileAgain && !m.closed {
			m.reconcileAgain = false
			m.reconcileLocked()
		}
		m.mu.Unlock()
	}()
	for {
		m.mu.Lock()
		wait := time.Until(m.reconcileNext)
		m.mu.Unlock()
		if wait > 0 {
			select {
			case <-ctx.Done():
				return
			case <-time.After(wait):
			}
		}
		began := time.Now()
		m.mu.Lock()
		// This comparison serves every request until now.
		m.reconcileAgain = false
		known := maps.Clone(m.stamps)
		var listed []string
		if m.inventory != nil {
			for path := range m.inventory.owners {
				listed = append(listed, path)
			}
		}
		m.mu.Unlock()
		type change struct {
			path string
			kind int
		}
		var changes []change
		for path, old := range known {
			if ctx.Err() != nil {
				return
			}
			same, err := old.MatchesFile(path)
			switch {
			case os.IsNotExist(err):
				changes = append(changes, change{path, lspFileDeleted})
			case err == nil && !same:
				changes = append(changes, change{path, lspFileChanged})
			}
		}
		for _, path := range listed {
			if ctx.Err() != nil {
				return
			}
			if _, ok := known[path]; !ok {
				if _, err := fileio.ReadFileStamp(path); err == nil {
					changes = append(changes, change{path, lspFileCreated})
				}
			}
		}
		files := make([]lspclient.WatchedFile, 0, len(changes))
		for _, c := range changes {
			files = append(files, lspclient.WatchedFile{Path: c.path, Type: c.kind})
		}
		m.notifyWatchedFiles(ctx, files, watchDelivery{reconciled: true})
		m.mu.Lock()
		m.reconcileNext = time.Now().Add(min(time.Since(began)*reconcileRest, reconcileLongest))
		if !m.reconcileAgain || m.closed || ctx.Err() != nil {
			m.mu.Unlock()
			return
		}
		m.reconcileAgain = false
		m.reconciledAt = time.Now()
		m.mu.Unlock()
	}
}

// tickReconcileLocked runs on the worker: while file events are being lost,
// Crude keeps comparing the files instead of trusting the watch.
func (m *Manager) tickReconcileLocked(now time.Time) {
	if m.watchGap && !m.closed && now.Sub(m.reconciledAt) >= watchReconcileEvery {
		m.reconcileLocked()
	}
}

// SetProjectWatchReliable records whether project file observation is complete.
// It only changes in-memory authority; the existing worker joins and starts
// producers outside the caller. Repeated identical observations are harmless.
// Complete observation after lost events (ProjectWatchGap) compares the files
// once more and keeps every result and server.
func (m *Manager) SetProjectWatchReliable(reliable bool) {
	m.editStages.setReliable(reliable)
	m.reviewWatch.setReliable(reliable)
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.closed {
		return
	}
	if reliable && m.watchGap && !m.projectWatchUnreliable {
		m.watchGap = false
		m.reconcileLocked()
		// A stamp comparison cannot find names that entered the workspace
		// during the gap. Re-list once on recovery, not on each retry tick.
		m.invalidateAssemblyDiscoveryLocked()
		m.scheduleAssemblyInvalidationLocked(context.Background())
		m.bumpVersionLocked()
		return
	}
	m.watchGap = false
	m.setProjectWatchReliableLocked(reliable)
}

// ProjectWatchGap records that file observation lost events, for example
// when a build wrote more files than the watch queue holds. Crude does not
// guess what changed: it compares every project file with what it last saw
// (reconcileFiles) at once, every watchReconcileEvery while events are lost,
// and once more when observation is complete again. Results of files that
// did not change stay as they are, and no server restarts. Before
// observation was first complete, a gap fences the project servers.
func (m *Manager) ProjectWatchGap() {
	m.editStages.setReliable(false)
	m.reviewWatch.setReliable(false)
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.closed {
		return
	}
	if !m.watchReady || m.projectWatchUnreliable {
		m.setProjectWatchReliableLocked(false)
		return
	}
	if !m.watchGap {
		m.watchGap = true
		m.bumpVersionLocked()
	}
	m.reconcileLocked()
}

func (m *Manager) setProjectWatchReliableLocked(reliable bool) {
	if reliable {
		m.watchReady = true
	}
	if m.projectWatchUnreliable == !reliable {
		return
	}
	m.projectWatchUnreliable = !reliable
	m.cancelAssemblyInvalidationLocked()
	m.invalidateAssemblyDiscoveryLocked()
	if !reliable {
		m.cancelProjectCheckLocked()
		m.invalidateCheckedResultsLocked(func(string, string, string) bool { return true }, "Project file observation is incomplete; this result may be out of date.")
	}
	if reliable {
		m.invalidateCheckedResultsLocked(func(string, string, string) bool { return true },
			"File observation resumed. Crude will check this file again.")
		m.requestProjectCheckLocked()
		// The lost watch generation may have missed ignores or an entire source
		// subtree. Refresh even if there are no active project producers.
		m.scheduleAssemblyInvalidationLocked(context.Background())
	}
	if !reliable && m.facts() != nil {
		m.facts().InvalidateMatching(func(b insight.Boundary) bool {
			return isProjectFact(b) || m.reportsProjectLocked(b.Context.ID, m.states[b.Context.ID])
		}, "Project file observation is incomplete; this result may be out of date.")
	}
	// Retire on both edges: a shared document server may have started during
	// the gap, and only a new process after recovery can re-index the project.
	for key, state := range m.states {
		if !state.stopped && m.reportsProjectLocked(key, state) {
			m.retireLocked(state)
		}
	}
	m.bumpVersionLocked()
	if len(m.projects) > 0 || len(m.states) > 0 {
		m.signalLocked()
	}
}
