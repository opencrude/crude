package langserver

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"path"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"crude/insight/catalog"
	"crude/insight/facts"
	"crude/internal/fileuri"
	"crude/internal/sysload"
	"crude/lsp/lspclient"
	"crude/types/insight"
	"crude/types/setting"
)

// The fallback covers the eligible files of a launch that cannot report its
// whole project. It borrows a bounded set of current disk views, lets the
// server rest between sets, and yields to editor and agent work. An unanswered
// file does not prevent a different file from producing diagnostics.
//
// When idle (the default) it also yields to the rest of the computer, after
// established background indexers: KDE Baloo pauses on battery power, the
// Windows Search indexer backs off under high system activity, and Linux
// pressure stall information measures that activity as contention for CPU,
// memory and I/O (see package sysload). A file whose server is not running
// waits until the computer has the server's memory hint free. Always turns
// these waits off, as the Windows DisableBackoff policy does; typing and
// agent requests still come first.

const checkExcludedGenerated = "Generated file"

// A receipt records an accepted clean disk view (empty outcome), a skipped
// generated file, or an unsuccessful attempt, without a payload or view.
// Receipts survive eviction just like checked facts. Only a
// source/configuration change or an explicit check clears them. The discovery
// listing bounds this map; it is not a retry queue.
type projectCheckResult struct {
	command, key string
	outcome      string
}

const (
	// The user is idle after this long without an edit or file open.
	projectCheckIdle = 3 * time.Second
	projectCheckPoll = 500 * time.Millisecond
	// dependentChangeAge orders the users of a change around the change
	// itself. A user that shows problems is dated this much after it: its
	// grey row is what the user waits for, so it goes first, before the
	// files of a batch that the servers hear of later. Any other user is
	// dated this much before it: the written files go first and only they
	// skip the wait for an idle computer.
	dependentChangeAge = time.Hour
	// projectCheckUrgentUsers is how many users of changed files a pass
	// checks without waiting for an idle computer; a larger fanout (a branch
	// switch) waits like the sweep.
	projectCheckUrgentUsers = 32
	// projectCheckStaleRetries bounds the checks of a file whose answers
	// were older than the project when they arrived.
	projectCheckStaleRetries = 3
	// A file that has no result in this time waits for a change or explicit check.
	projectCheckFileTimeout = 10 * time.Second
	projectCheckMinGap      = 100 * time.Millisecond
	// Bound borrowed disk views across the workspace. A change pass uses
	// one view per root; the sweep uses the whole budget in one root.
	projectCheckBatch = 4
	// A file without an answer while the computer or its server was busy is
	// not the file's fault; the check tries again after this long.
	projectCheckRetry = time.Minute
)

// errProjectCheckBusy is a file that got no answer while the computer or its
// server was busy. It is not remembered; the server's other files wait for
// the next pass.
var errProjectCheckBusy = errors.New("the language server was busy")

var errProjectCheckUnsettled = errors.New("the language server did not report this file in time")

// errProjectCheckHeld is a closed file whose document holds unsaved text:
// the check leaves it to that document and neither retries nor blames it.
var errProjectCheckHeld = errors.New("unsaved text holds the file")

// vendoredPath reports a file that a project copies from elsewhere or a tool
// writes, by its slash-separated path relative to the project: the catalog's
// vendored_paths rules (from GitHub Linguist's vendor.yml and generated.rb).
// Its problems show when the file is open or its server reports it, but Crude
// does not spend idle time on it: a JSON server reported the trailing commas
// of Bun's lock file as problems nobody can fix by hand. Each name of the path
// is compared once with a table of exact names, and with the few rules that
// have wildcards.
func vendoredPath(rel string) bool {
	return currentVendoredRules().match(rel)
}

// vendoredRules is the catalog's vendored_paths, split for matching:
// single exact names in tables, everything else in order.
type vendoredRules struct {
	dirs, files map[string]bool
	dirRules    [][]string // consecutive directory names; any may have wildcards
	fileRules   [][]string // the last names of the path; any may have wildcards
}

var vendoredCache struct {
	sync.Mutex
	catalog *catalog.Catalog
	rules   vendoredRules
}

func currentVendoredRules() vendoredRules {
	current := catalog.Current()
	vendoredCache.Lock()
	defer vendoredCache.Unlock()
	if vendoredCache.catalog != current {
		vendoredCache.catalog, vendoredCache.rules = current, newVendoredRules(current.VendoredPaths())
	}
	return vendoredCache.rules
}

func newVendoredRules(rules []string) vendoredRules {
	v := vendoredRules{dirs: map[string]bool{}, files: map[string]bool{}}
	for _, rule := range rules {
		dir := strings.HasSuffix(rule, "/")
		names := strings.Split(strings.TrimSuffix(rule, "/"), "/")
		exact := len(names) == 1 && !strings.ContainsAny(names[0], "*?[\\")
		switch {
		case exact && dir:
			v.dirs[names[0]] = true
		case exact:
			v.files[names[0]] = true
		case dir:
			v.dirRules = append(v.dirRules, names)
		default:
			v.fileRules = append(v.fileRules, names)
		}
	}
	return v
}

func (v vendoredRules) match(rel string) bool {
	names := strings.Split(rel, "/")
	dirs, file := names[:len(names)-1], names[len(names)-1]
	if v.files[file] {
		return true
	}
	for _, dir := range dirs {
		if v.dirs[dir] {
			return true
		}
	}
	for _, rule := range v.dirRules {
		for start := 0; start+len(rule) <= len(dirs); start++ {
			if namesMatch(rule, dirs[start:start+len(rule)]) {
				return true
			}
		}
	}
	for _, rule := range v.fileRules {
		if len(rule) <= len(names) && namesMatch(rule, names[len(names)-len(rule):]) {
			return true
		}
	}
	return false
}

// namesMatch compares path names with patterns of the same length.
func namesMatch(patterns, names []string) bool {
	for i, pattern := range patterns {
		if ok, _ := path.Match(pattern, names[i]); !ok {
			return false
		}
	}
	return true
}

// generatedFile reports whether the first 1 KiB of path carries a generated
// marker of the catalog (catalog.Document.GeneratedMarkers, from GitHub
// Linguist's generated.rb): a tool wrote the file, so its problems are the
// tool's input or setup, not code a person fixes there. Cython's C output,
// for one, cannot find Python.h without the build's flags, and a failed
// Cython build leaves a stub with only an #error.
func generatedFile(path string) bool {
	markers := catalog.Current().GeneratedMarkers()
	if len(markers) == 0 {
		return false
	}
	f, err := os.Open(path)
	if err != nil {
		return false
	}
	defer f.Close()
	buf := make([]byte, 1024)
	n, _ := io.ReadFull(f, buf)
	head := string(buf[:n])
	for _, marker := range markers {
		if strings.Contains(head, marker) {
			return true
		}
	}
	return false
}

// projectCheckAllowedLocked is the user's and the workspace's permission.
func (m *Manager) projectCheckAllowedLocked() bool {
	return !m.closed && !m.paused && !m.projectWatchUnreliable && m.editorActiveLocked() &&
		m.settings.Diagnostics && m.settings.ProjectCheckMode() != setting.ProjectCheckOff
}

// cancelProjectCheckLocked stops a running pass; another one starts when
// the check is allowed again.
func (m *Manager) cancelProjectCheckLocked() {
	if m.checkCancel != nil {
		m.checkCancel()
	}
	m.checkPending = true
}

// requestProjectCheckLocked asks for another pass. The worker starts it; a
// project without open files or servers still needs the worker for that.
func (m *Manager) requestProjectCheckLocked() {
	m.checkPending, m.checkRetryAt = true, time.Time{}
	if !m.closed {
		m.signalLocked()
	}
}

// tickProjectCheckLocked starts a check pass on the language-server worker.
func (m *Manager) tickProjectCheckLocked(now time.Time) {
	if m.checkRunning || !m.checkPending || m.discovery == nil || m.inventory == nil || !m.projectCheckAllowedLocked() ||
		now.Sub(m.lastEdit) < projectCheckIdle || now.Before(m.checkRetryAt) {
		return
	}
	m.checkPending = false
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	m.checkRunning, m.checkCancel, m.checkDone = true, cancel, done
	go m.runProjectCheck(ctx, cancel, m.settingsGeneration, done)
}

func (m *Manager) runProjectCheck(ctx context.Context, cancel context.CancelFunc, generation uint64, done chan struct{}) {
	defer func() {
		finished := ctx.Err() == nil
		cancel()
		m.mu.Lock()
		if finished {
			// A Refresh pass ends when it went through every file; one that
			// an edit interrupted continues in the next pass.
			m.checkNow = false
		}
		// Changed files that the pass took and did not check go back to the
		// front of the queue. A branch switch cancelled the pass while it
		// checked a grey row first; the next pass found that file only in
		// its sweep, minutes later.
		if len(m.checkQueued) != 0 {
			m.restoreQueuedChecksLocked()
			m.checkPending = true
		}
		m.checkRunning, m.checkCancel, m.checkPaths, m.checkTargets, m.checkLaunches, m.checkWaits = false, nil, nil, nil, nil, nil
		m.bumpVersionLocked()
		if m.checkPending && !m.closed {
			m.signalLocked()
		}
		close(done)
		m.mu.Unlock()
	}()
	m.mu.Lock()
	inventory := m.inventory
	var anchors []string
	for path, doc := range m.documents {
		if doc.editor {
			anchors = append(anchors, filepath.Dir(path))
		}
	}
	m.checkPaths = make(map[string]bool, projectCheckBatch)
	m.mu.Unlock()
	// A file changed on disk is where a new problem is most likely: an agent
	// or another tool just wrote it. Check those first, then sweep the
	// project; a new change stops the sweep at the next batch and comes first
	// again. Files that already have answers cost nothing on the next sweep.
	for ctx.Err() == nil {
		m.mu.Lock()
		groups, written, users := m.changedFirstLocked(inventory)
		m.mu.Unlock()
		// Each server is its own process, so the changed files of different
		// servers are checked side by side: a branch switch that touches
		// TypeScript, C and Zig does not put C behind several TypeScript
		// roots. Keep the same total disk-view budget as the sweep.
		workers := make(chan struct{}, projectCheckBatch)
		var wg sync.WaitGroup
		for _, g := range groups {
			if len(written[g.key]) == 0 {
				continue
			}
			select {
			case workers <- struct{}{}:
			case <-ctx.Done():
			}
			if ctx.Err() != nil {
				break
			}
			wg.Go(func() {
				defer func() { <-workers }()
				m.mu.Lock()
				native := m.nativeGroupLocked(g)
				m.mu.Unlock()
				// A file that a person or an agent just wrote is checked even
				// while the computer is busy: it is one file, and it is where a
				// new problem is. The files that use it wait like the sweep.
				m.runAnalysisGroup(ctx, generation, g, written[g.key], native, true)
			})
		}
		wg.Wait()
		if m.requeueIfChanged() {
			continue
		}
		for _, g := range groups {
			m.mu.Lock()
			native := m.nativeGroupLocked(g)
			m.mu.Unlock()
			if m.runAnalysisGroup(ctx, generation, g, users[g.key], native, false) {
				break
			}
		}
		if m.requeueIfChanged() {
			continue
		}
		if ctx.Err() != nil || m.sweepProject(ctx, generation, inventory, anchors) {
			return
		}
		if !m.requeueIfChanged() {
			return
		}
	}
}

// A newer input interrupts a written batch as well as a sweep. Preserve the
// unfinished work so a superseded result does not wait behind the entire batch.
func (m *Manager) requeueIfChanged() bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	if len(m.checkChanged) == 0 || !m.projectCheckAllowedLocked() {
		return false
	}
	m.restoreQueuedChecksLocked()
	return true
}

func (m *Manager) restoreQueuedChecksLocked() {
	for path, at := range m.checkQueued {
		m.markChangedLocked(path, at)
	}
	clear(m.checkQueued)
}

// sweepProject checks every file that has no current result. It reports
// false when a changed file stopped it and the pass must take that first.
func (m *Manager) sweepProject(ctx context.Context, generation uint64, inventory *analysisInventory, anchors []string) bool {
	// Use spare process slots to negotiate all roots before a slow document
	// checker can delay native reporting for an unrelated language. Do not evict
	// another process for discovery, or re-launch servers with current results.
	for _, g := range inventory.groups {
		m.mu.Lock()
		spare := !m.forceFallback && !m.nativeGroupLocked(g) && m.states[g.key] == nil && m.liveCountLocked() < m.settings.MaxServers
		m.mu.Unlock()
		if !spare {
			continue
		}
		for _, path := range g.paths {
			if ctx.Err() != nil {
				return true
			}
			m.mu.Lock()
			needed := m.checkNeededLocked(path, g.key)
			m.mu.Unlock()
			if !needed {
				continue
			}
			if !m.awaitProjectCheckTurn(ctx, generation, g.key, false) {
				return true
			}
			_ = m.prepareAnalysisServer(ctx, g)
			break
		}
	}
	for _, group := range inventory.groups {
		if ctx.Err() != nil {
			return true
		}
		m.mu.Lock()
		native := m.nativeGroupLocked(group)
		var paths []string
		diskPull := m.supplementProjectLocked(group)
		if native && !diskPull && m.facts() != nil {
			paths = m.facts().StaleProblemPaths(group.key)
			paths = slices.DeleteFunc(paths, func(p string) bool { return inventory.owners[p] != group.key })
		}
		m.mu.Unlock()
		if diskPull {
			paths = orderedFiles(group.diskPaths, anchors)
		} else if !native {
			paths = orderedFiles(group.paths, anchors)
		}
		if len(paths) > 0 && m.runAnalysisGroup(ctx, generation, group, paths, native, false) {
			return false
		}
	}
	return true
}

// Negotiate before opening a disk view. The existing worker and governor own
// the process; an unknown server may announce whole-project coverage at startup.
func (m *Manager) prepareAnalysisServer(ctx context.Context, g *analysisGroup) error {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	defer func() { m.mu.Lock(); delete(m.checkLaunches, g.key); m.mu.Unlock() }()
	for {
		m.mu.Lock()
		if ctx.Err() != nil || !m.projectCheckAllowedLocked() {
			m.mu.Unlock()
			return context.Canceled
		}
		if m.checkLaunches == nil {
			m.checkLaunches = make(map[string]bool)
		}
		m.checkLaunches[g.key] = true
		state := m.states[g.key]
		m.signalLocked()
		if state == nil {
			state = newServerState(g.rootURI, g.spec)
			m.states[g.key] = state
		}
		switch {
		case state.stopped || state.status == insight.LSPFailed || state.teardownErr != nil:
			m.mu.Unlock()
			return errors.New("language server stopped; restart it to check again")
		case state.waiting:
			m.mu.Unlock()
			return errProjectCheckBusy
		case state.client != nil && state.status == insight.LSPConnected && !state.closing:
			m.mu.Unlock()
			return nil
		}
		changed := m.stateChanged
		m.mu.Unlock()
		select {
		case <-ctx.Done():
			return errProjectCheckBusy
		case <-changed:
		}
	}
}

func (m *Manager) checkNeededLocked(path, key string) bool {
	if m.documents[path] != nil || m.facts() == nil {
		return false
	}
	if r, ok := m.checkResults[path]; ok && r.key == key {
		return false
	}
	store := m.facts()
	if store.CurrentDocument(checkedFactPrefix+path, key) {
		return false
	}
	return m.diskPullLanguageLocked(path, key) != "" || !store.CurrentDocument(projectFactPrefix+path, key)
}

func (m *Manager) diskPullLanguageLocked(path, key string) string {
	if m.inventory != nil && m.inventory.owners[path] == key && m.supplementProjectLocked(m.inventory.byKey[key]) {
		return m.inventory.diskPull[path]
	}
	return ""
}

// runAnalysisGroup checks paths with the group's server. It returns true
// when newer inputs stopped the batch early.
func (m *Manager) runAnalysisGroup(ctx context.Context, generation uint64, g *analysisGroup, paths []string, recheckNative, urgent bool) bool {
	if len(paths) == 0 {
		return false
	}
	active := false
	defer func() {
		if !active {
			return
		}
		m.mu.Lock()
		delete(m.checkTargets, g.key)
		delete(m.checkWaits, g.key)
		m.bumpVersionLocked()
		if !m.closed {
			m.signalLocked()
		}
		m.mu.Unlock()
	}()
	var serverErr error
	for len(paths) > 0 && ctx.Err() == nil {
		m.mu.Lock()
		if m.nativeGroupLocked(g) != recheckNative || !m.projectCheckAllowedLocked() {
			m.mu.Unlock()
			return false
		}
		if len(m.checkChanged) > 0 {
			m.mu.Unlock()
			return true
		}
		batch := make([]string, 0, projectCheckBatch)
		slots := m.projectCheckSlotsLocked()
		if urgent {
			slots = min(1, slots)
		}
		// Keep each lock hold bounded even when thousands of files already have answers.
		for n := 0; n < 64 && len(paths) > 0 && len(batch) < max(1, slots); n++ {
			path := paths[0]
			paths = paths[1:]
			if !m.checkNeededLocked(path, g.key) {
				delete(m.checkQueued, path)
				continue
			}
			switch {
			case serverErr != nil:
				delete(m.checkQueued, path)
				m.rememberProjectCheckLocked(path, g.spec.Command, g.key, serverErr.Error())
			case slots == 0:
				delete(m.checkQueued, path)
				m.rememberProjectCheckLocked(path, g.spec.Command, g.key, "The diagnostic store is full. Refresh after closing files to check again.")
			default:
				batch = append(batch, path)
			}
		}
		if len(batch) > 0 && !active {
			active = true
			if m.checkTargets == nil {
				m.checkTargets = make(map[string]int)
			}
			m.checkTargets[g.key] = 1
			m.bumpVersionLocked()
		}
		m.mu.Unlock()
		if len(batch) == 0 {
			continue
		}
		if !m.awaitProjectCheckTurn(ctx, generation, g.key, urgent) {
			return m.hasNewCheckWork()
		}
		serverErr = m.prepareAnalysisServer(ctx, g)
		if serverErr != nil {
			if ctx.Err() != nil {
				return false
			}
			if errors.Is(serverErr, errProjectCheckBusy) {
				m.deferProjectCheck(ctx, generation, g.key)
				return false
			}
			paths = append(batch, paths...)
			continue
		}
		m.mu.Lock()
		native := m.nativeGroupLocked(g)
		m.mu.Unlock()
		if native != recheckNative {
			return false
		}
		// A connection can start reporting project preparation immediately
		// after initialization. Recheck admission before opening a disk view.
		if !m.awaitProjectCheckTurn(ctx, generation, g.key, urgent) {
			return m.hasNewCheckWork()
		}
		start := time.Now()
		var wg sync.WaitGroup
		errs := make([]error, len(batch))
		for i, path := range batch {
			wg.Go(func() { errs[i] = m.checkClosedFile(ctx, path, g, recheckNative) })
		}
		wg.Wait()
		if ctx.Err() != nil {
			return false
		}
		m.rebaseLoad()
		for _, err := range errs {
			if errors.Is(err, errProjectCheckBusy) {
				m.deferProjectCheck(ctx, generation, g.key)
				return false
			}
		}
		// Leave measured idle time between working sets. Waiting for an answer
		// never allocates more views or raises server concurrency.
		if len(paths) > 0 && !urgent {
			timer := time.NewTimer(max(projectCheckMinGap, time.Since(start)))
			select {
			case <-ctx.Done():
				timer.Stop()
				return false
			case <-timer.C:
			}
		}
	}
	return false
}

func (m *Manager) hasNewCheckWork() bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return len(m.checkChanged) != 0 && m.projectCheckAllowedLocked()
}

// deferProjectCheck schedules more work after a busy server or computer
// stopped a batch. Server progress gates that launch in the next pass,
// not the admission of the entire pass.
func (m *Manager) deferProjectCheck(ctx context.Context, generation uint64, key string) {
	m.mu.Lock()
	if ctx.Err() == nil && generation == m.settingsGeneration {
		m.checkPending = true
		if !m.serverBusyLocked(key) && len(m.checkChanged) == 0 {
			m.checkRetryAt = time.Now().Add(projectCheckRetry)
		}
	}
	m.mu.Unlock()
}

// awaitProjectCheckTurn waits until the check may take the next file of the
// server command. It reports false when the pass must stop. An urgent file
// (one just written) does not wait for the computer's load or power.
func (m *Manager) awaitProjectCheckTurn(ctx context.Context, generation uint64, key string, urgent bool) bool {
	for {
		// The probe reads the system; never under the manager lock.
		load := m.loadSample()
		m.mu.Lock()
		if ctx.Err() != nil || generation != m.settingsGeneration || !m.projectCheckAllowedLocked() || len(m.checkChanged) > 0 {
			delete(m.checkWaits, key)
			m.mu.Unlock()
			return false
		}
		wait := m.projectCheckWaitLocked(key, load, urgent)
		measuring := load.Warming && wait == "" && !m.checkAlwaysLocked() && !urgent
		if measuring {
			// The first sample has no interval yet; never treat an unmeasured
			// computer as idle. The status keeps its last reason meanwhile.
			wait = m.checkWaits[key]
		}
		if m.checkWaits[key] != wait {
			if wait == "" {
				delete(m.checkWaits, key)
			} else {
				if m.checkWaits == nil {
					m.checkWaits = make(map[string]string)
				}
				m.checkWaits[key] = wait
			}
			m.bumpVersionLocked()
		}
		changed := m.stateChanged
		m.mu.Unlock()
		if wait == "" && !measuring {
			return true
		}
		timer := time.NewTimer(projectCheckPoll)
		select {
		case <-ctx.Done():
			timer.Stop()
			return false
		case <-changed:
			timer.Stop()
		case <-timer.C:
		}
	}
}

// projectCheckWaitReasonLocked describes a workspace-wide wait only when
// all active roots are blocked for the same reason. Otherwise each root
// reports its own state.
func (m *Manager) projectCheckWaitReasonLocked() string {
	for key := range m.checkTargets {
		if !checkPause(m.checkWaits[key]) {
			return ""
		}
		if m.checkWaits[key] == "" {
			return ""
		}
	}
	var reason string
	for _, wait := range m.checkWaits {
		if !checkPause(wait) || reason != "" && reason != wait {
			return ""
		}
		reason = wait
	}
	return reason
}

// checkAlwaysLocked reports whether the check skips the computer's load and
// power: the Always mode, or a pass the user asked for with Refresh.
func (m *Manager) checkAlwaysLocked() bool {
	return m.checkNow || m.settings.ProjectCheckMode() == setting.ProjectCheckAlways
}

// Waits that are part of checking: the user's own work and the server's
// preparation come first, and results still change meanwhile. Only the
// computer's load, power or memory pauses the check (checkPause).
const (
	waitTyping         = "while you type"
	waitAgentCheck     = "while an agent checks code"
	waitServerPrepares = "while the language server prepares the project"
)

// checkPause reports whether wait pauses the project check for the
// computer's sake, rather than being one step of checking.
func checkPause(wait string) bool {
	switch wait {
	case "", waitTyping, waitAgentCheck, waitServerPrepares:
		return false
	}
	return true
}

// projectCheckWaitLocked says why the next file must wait, empty when it may
// start. The user's own work in Crude always comes first.
func (m *Manager) projectCheckWaitLocked(key string, load sysload.Sample, urgent bool) string {
	if time.Since(m.lastEdit) < projectCheckIdle {
		return waitTyping
	}
	for path, doc := range m.documents {
		if doc.probes > 0 && (!m.checkPaths[path] || doc.probes > 1) {
			return waitAgentCheck
		}
	}
	if m.serverBusyLocked(key) {
		// Its own work, for example indexing, is not the computer's load:
		// the server answers the next file after it.
		return waitServerPrepares
	}
	if m.checkAlwaysLocked() || urgent {
		return ""
	}
	if load.PowerKnown && load.OnBattery {
		return "on battery power"
	}
	if load.Busy() {
		return "while the computer is busy"
	}
	state := m.states[key]
	running := state != nil && state.client != nil && !state.closing && !state.stopped
	if !running && load.MemoryKnown && load.AvailableMemory < uint64(m.settings.ServerMemoryMB)<<20 {
		return "for free memory"
	}
	return ""
}

// loadSample observes the computer for the project check.
func (m *Manager) loadSample() sysload.Sample {
	if m.loadProbe != nil {
		return m.loadProbe()
	}
	return m.load.Sample()
}

// rebaseLoad starts the next load measurement when the check stops working.
func (m *Manager) rebaseLoad() {
	if m.loadProbe == nil {
		m.load.Rebase()
	}
}

// recentContention reports contention over the last ten seconds, the time of
// one file at most. Unknown is not contention.
func (m *Manager) recentContention() bool {
	if m.contention != nil {
		return m.contention()
	}
	contended, _ := sysload.RecentContention()
	return contended
}

// serverBusyLocked reports whether a running server of command reports its
// own work in progress.
func (m *Manager) serverBusyLocked(key string) bool {
	state := m.states[key]
	if state == nil || state.closing || state.stopped {
		return false
	}
	client, ok := state.client.(lspBusyClient)
	return ok && client.Busy()
}

// checkClosedFile checks one file through a view of it as it is on disk.
// Release and freshness checks share the manager lock.
func (m *Manager) checkClosedFile(ctx context.Context, path string, g *analysisGroup, recheckNative bool) (err error) {
	m.mu.Lock()
	command := g.spec.Command
	if ctx.Err() != nil || !m.projectCheckAllowedLocked() || m.nativeGroupLocked(g) != recheckNative || !m.checkNeededLocked(path, g.key) {
		if !m.checkNeededLocked(path, g.key) {
			delete(m.checkQueued, path)
		}
		m.mu.Unlock()
		return nil
	}
	m.checkPaths[path] = true
	// Another program wrote the file: its view also gets the save notice
	// that an editor save sends.
	saved := m.checkSaved[path]
	delete(m.checkSaved, path)
	generation := m.settingsGeneration
	producerContext := m.producerContextLocked(g.key)
	diskLanguage := m.diskPullLanguageLocked(path, g.key)
	m.mu.Unlock()
	key := g.key
	defer func() {
		// A file without an answer under load says nothing about the file.
		contended := errors.Is(err, errProjectCheckUnsettled) && ctx.Err() == nil && m.recentContention()
		m.mu.Lock()
		delete(m.checkPaths, path)
		if errors.Is(err, errProjectCheckUnsettled) && (contended || m.serverBusyLocked(key)) {
			err = errProjectCheckBusy
		}
		defer m.mu.Unlock()
		// Cancellation and server backpressure leave the file in the queue.
		if ctx.Err() != nil || errors.Is(err, errProjectCheckBusy) {
			return
		}
		priority := m.checkQueued[path]
		delete(m.checkQueued, path)
		if errors.Is(err, errProjectCheckHeld) {
			err = nil
			delete(m.checkRetries, path)
			return
		}
		if generation != m.settingsGeneration || !m.checkNeededLocked(path, key) {
			delete(m.checkRetries, path)
			return
		}
		if err != nil && !errors.Is(err, errProbeStateChanged) {
			delete(m.checkRetries, path)
			m.rememberProjectCheckLocked(path, command, key, err.Error())
			return
		}
		// A newer input made the answer unusable. Retry at the original
		// priority, not at the end of the project sweep.
		if producerContext != m.producerContextLocked(key) {
			// Several batches of one branch switch can each supersede a
			// different request. Do not spend the new input's retry budget
			// on replies to older inputs.
			delete(m.checkRetries, path)
		} else {
			if m.checkRetries == nil {
				m.checkRetries = make(map[string]int)
			}
			m.checkRetries[path]++
			if m.checkRetries[path] > projectCheckStaleRetries {
				delete(m.checkRetries, path)
				m.rememberProjectCheckLocked(path, command, key, "The language server's answers were older than the file. Refresh to check again.")
				return
			}
		}
		if priority.IsZero() {
			priority = time.Now()
		}
		m.markChangedLocked(path, priority)
		m.requestProjectCheckLocked()
	}()
	if generatedFile(path) {
		// Not checked in the background; its problems show when it is open.
		m.mu.Lock()
		if generation == m.settingsGeneration && m.checkNeededLocked(path, key) {
			// An older answer, from before the tool wrote its marker, goes too.
			m.forgetCheckedFactsLocked(path)
			m.rememberProjectCheckLocked(path, command, key, checkExcludedGenerated)
		}
		m.mu.Unlock()
		return nil
	}
	fileCtx, cancel := context.WithTimeout(ctx, projectCheckFileTimeout)
	defer cancel()
	if diskLanguage != "" {
		err = m.checkDiskDiagnostics(fileCtx, g, path, diskLanguage)
		if errors.Is(fileCtx.Err(), context.DeadlineExceeded) {
			return errProjectCheckUnsettled
		}
		return err
	}
	probe, err := m.acquireProbe(fileCtx, path, func(s setting.LSP) bool { return s.Diagnostics && s.ProjectCheckMode() != setting.ProjectCheckOff }, "Diagnostics")
	if err != nil {
		return err // the file itself: too large, unreadable or removed
	}
	defer probe.source.Release()
	m.mu.Lock()
	diskView := probe.doc.diskView && !probe.doc.editor
	if !diskView {
		m.releaseProbeLocked(path, probe.doc, false)
	}
	m.mu.Unlock()
	if !diskView {
		// Unsaved text holds the file; its owner reports it, not the check.
		return errProjectCheckHeld
	}
	check := func(ctx context.Context, client lspclient.Client, path string, view insight.LSPProbeView) error {
		if saved {
			saved = false
			m.mu.Lock()
			text := probe.doc.text
			m.mu.Unlock()
			if err := client.NotifySave(ctx, path, text, 1, false); err != nil {
				if errors.Is(err, lspclient.ErrSaveNotReady) {
					m.mu.Lock()
					if m.checkSaved == nil {
						m.checkSaved = make(map[string]bool)
					}
					m.checkSaved[path] = true
					m.mu.Unlock()
					return errProjectCheckBusy
				}
				return err
			}
		}
		answer, settled := m.awaitProbeDiagnostics(ctx, client, path, view)
		if !settled {
			return errProjectCheckUnsettled
		}
		if answer.Limited || answer.State == insight.Limited {
			return facts.ErrLimit
		}
		return nil
	}
	// A change elsewhere in the project (a build that writes its output, a
	// server that writes its cache) makes Crude send the file again, and the
	// wait for the old send ends early. That is not silence: wait for the
	// answer to the new send within the same time. Only the end of that time
	// says that the server did not answer.
	for {
		m.mu.Lock()
		seen := m.producerContextLocked(g.key)
		m.mu.Unlock()
		err = m.runProbe(fileCtx, probe, check)
		m.mu.Lock()
		interrupted := errors.Is(err, errProbeStateChanged) || (err == nil || errors.Is(err, errProjectCheckUnsettled)) && m.producerContextLocked(g.key) != seen
		if !interrupted || fileCtx.Err() != nil {
			// Releasing the last disk view converts its answer to project coverage.
			// Do that in the same critical section as the freshness check: a sibling
			// file's watch event must not invalidate the answer in between.
			if probe.doc.key != "" {
				key = probe.doc.key
			}
			if err != nil && m.documents[path] == probe.doc && probe.doc.diskView && !probe.doc.editor && probe.doc.probes == 1 && m.facts() != nil {
				// runProbe validated the disk lease after the report. A
				// rejected lease must not become a retained result or clean
				// receipt just because its last holder releases the view.
				m.facts().RemoveMatching(func(b insight.Boundary) bool { return b.Source == probe.view.Source })
			}
			m.releaseProbeLocked(path, probe.doc, err == nil && !interrupted && fileCtx.Err() == nil)
			m.mu.Unlock()
			break
		}
		m.mu.Unlock()
	}
	if err != nil && ctx.Err() == nil && fileCtx.Err() != nil {
		return errProjectCheckUnsettled
	}
	return err
}

// openFilesCoverage says what a server that reports only open files covers.
func openFilesCoverage(settings setting.LSP) string {
	if settings.Diagnostics && settings.ProjectCheckMode() != setting.ProjectCheckOff {
		return "Checks open files. Crude checks closed files with it while you do not type."
	}
	return "Checks open files only."
}

func partialProjectCoverage(settings setting.LSP) string {
	if settings.Diagnostics && settings.ProjectCheckMode() != setting.ProjectCheckOff {
		return "Reports project problems. Crude checks files for additional problems while you do not type."
	}
	return "Reports project problems. Additional checks of closed files are off."
}

// sharedDirectories counts the leading directories two paths share.
func sharedDirectories(a, b string) int {
	as := strings.Split(filepath.ToSlash(a), "/")
	bs := strings.Split(filepath.ToSlash(b), "/")
	n := 0
	for n < len(as) && n < len(bs) && as[n] == bs[n] {
		n++
	}
	return n
}

// invalidateCheckedFactsLocked marks Crude's own results for path (a file or
// a directory) out of date after the file changed; the next pass checks
// them again. A server that reports closed files maintains its own results.
// lspFileDeleted is the LSP FileChangeType of a deleted file or directory.
const lspFileDeleted = 3

// lspFileCreated is the LSP FileChangeType for a created file.
const lspFileCreated = 1

// forgetCheckedFactsLocked drops Crude's results for a deleted file or for
// every file below a deleted directory. A file that is gone has no problems;
// an out-of-date row for it would stay in Problems forever, because nothing
// checks a file that does not exist.
func (m *Manager) forgetCheckedFactsLocked(path string) {
	changed := false
	if m.facts() != nil {
		changed = m.facts().RemoveMatching(func(b insight.Boundary) bool {
			return isProjectFact(b) && pathWithin(path, b.Source.Path)
		}) > 0
	}
	for candidate := range m.checkResults {
		if pathWithin(path, candidate) {
			m.dropCheckResultLocked(candidate)
			changed = true
		}
	}
	if changed {
		m.bumpVersionLocked()
	}
}

func (m *Manager) invalidateCheckedFactsLocked(path string) {
	// A native reporter may not observe an external edit. Never keep its old
	// result current while waiting for a fresh report (or explicit refresh).
	if m.facts() != nil && m.facts().InvalidateMatching(func(b insight.Boundary) bool {
		return strings.HasPrefix(b.Source.DocumentID, projectFactPrefix) && path == b.Source.Path
	}, "The file changed after the server checked it.") {
		m.requestProjectCheckLocked()
		m.bumpVersionLocked()
	}
	// A disk pull analyzes the package that contains the file. Changes to a
	// sibling source can change its answer. A non-source input that belongs to
	// the same launch (for example a module manifest) may change every package.
	inv := m.inventory
	key := m.projectOwnerLocked(path)
	dir := filepath.Dir(path)
	priority := time.Now().Add(dependentChangeAge)
	m.retireCheckedResultsLocked(func(candidate, _, owner string) bool {
		if path == candidate {
			return true
		}
		return inv != nil && inv.diskPull[candidate] != "" &&
			(filepath.Dir(candidate) == dir || key != "" && key == owner && inv.diskPull[path] == "")
	},
		"The file changed after Crude checked it.", func(path string) {
			// A later write in the same package can retire an answer that
			// just settled. Its row is waiting again, not a sweep candidate.
			if m.documents[path] == nil && m.projectOwnerLocked(path) != "" {
				m.markChangedLocked(path, priority)
			}
		})
	// A closed file that nothing checked yet, for example one that an editor
	// held during the last pass, still needs a check after it changes. Found
	// with an error written into a closed C or Rust file: no receipt existed,
	// so no pass started and the error never showed.
	if inv == nil || inv.owners[path] == "" {
		return
	}
	if m.documents[path] == nil {
		m.markChangedLocked(path, time.Now())
		if m.checkSaved == nil {
			m.checkSaved = make(map[string]bool)
		}
		m.checkSaved[path] = true
		m.requestProjectCheckLocked()
	}
	m.scanDependentsLocked(path)
}

func (m *Manager) markChangedLocked(path string, at time.Time) {
	if m.checkChanged == nil {
		m.checkChanged = make(map[string]time.Time)
	}
	// A later background scan must not demote a file already waiting for
	// an urgent check, including one whose first check is on the wire.
	if queued := m.checkQueued[path]; queued.After(at) {
		at = queued
	}
	if at.After(m.checkChanged[path]) {
		m.checkChanged[path] = at
	}
}

const (
	// dependentScanBytes bounds how much of each file the dependent scan
	// reads: includes and imports come first in a source file.
	dependentScanBytes = 16 << 10
	// dependentScanNames bounds the names in one scan; more changed files
	// than this in one server's files check all of its files again.
	dependentScanNames = 256
	// dependentScanFiles bounds the files one scan reads.
	dependentScanFiles = 4096
)

// dependentNamesLocked returns the group of a changed file and the names
// that its users mention: the file's own name first, then the name of its
// root and the directories between them. A server that reports the whole
// project finds the users itself; one that Crude asks file by file, or
// package by package (a disk pull), does not, and only those get names.
func (m *Manager) dependentNamesLocked(path string) (*analysisGroup, []string) {
	inv := m.inventory
	if inv == nil {
		return nil, nil
	}
	g := inv.byKey[inv.owners[path]]
	if g == nil || m.nativeGroupLocked(g) && len(g.diskPaths) == 0 {
		return nil, nil
	}
	names := []string{strings.TrimSuffix(filepath.Base(path), filepath.Ext(path))}
	if root, err := fileuri.ToPath(g.rootURI); err == nil {
		// The root's own name is how other roots of the server import it:
		// "@quarry/model" for the TypeScript package in packages/model.
		names = append(names, filepath.Base(root))
		if rel, err := filepath.Rel(root, filepath.Dir(path)); err == nil && rel != "." && !strings.HasPrefix(rel, "..") {
			names = append(names, strings.Split(filepath.ToSlash(rel), "/")...)
		}
	}
	return g, names
}

// addDependentNames records names in a per-server set; the file's own name
// (the first) is specific, a directory name may be generic.
func addDependentNames(pending map[string]map[string]bool, key string, names []string) map[string]map[string]bool {
	if pending == nil {
		pending = make(map[string]map[string]bool)
	}
	if pending[key] == nil {
		pending[key] = make(map[string]bool)
	}
	for i, name := range names {
		if name != "" {
			pending[key][name] = pending[key][name] || i == 0
		}
	}
	return pending
}

// scanDependentsLocked notes that path changed, so that the closed files of
// its server that use it are checked again after it. A server that checks
// files one at a time does not report the files that a changed header or
// module breaks: the audit renamed a field in a closed C header, and the
// never-opened C file that used it showed no error; a changed TypeScript type
// in one workspace package broke a closed file in another. Files that name
// the changed file or a directory it is in (an include, an import of a
// module or package) are its users. The scan starts when the batch that
// holds the change has gone to the servers (startDependentScanLocked).
func (m *Manager) scanDependentsLocked(path string) {
	if g, names := m.dependentNamesLocked(path); g != nil {
		m.dependentScan = addDependentNames(m.dependentScan, g.key, names)
	}
}

// startDependentScanLocked scans for the users of the changes noted so far.
// Changes that arrive during a scan go to the next one, so a branch switch
// is a few scans, not one per file, and no timer decides where a batch ends.
func (m *Manager) startDependentScanLocked() {
	if len(m.dependentScan) == 0 || m.dependentScanning || m.closed {
		return
	}
	m.dependentScanning = true
	go func() {
		for {
			m.mu.Lock()
			if len(m.dependentScan) == 0 || m.closed {
				m.dependentScanning = false
				m.mu.Unlock()
				return
			}
			m.mu.Unlock()
			m.runDependentScan()
		}
	}()
}

// shownProblemFilesLocked lists, per server root, the closed files whose
// counted result has problems: Crude's disk check or the server's push.
func (m *Manager) shownProblemFilesLocked() map[string]map[string]bool {
	shown := make(map[string]map[string]bool)
	store := m.facts()
	if store == nil {
		return shown
	}
	for _, h := range store.Headers(nil) {
		if h.Problems == 0 || h.State == insight.Stale || m.documents[h.Path] != nil ||
			!strings.HasPrefix(h.DocumentID, projectFactPrefix) && !strings.HasPrefix(h.DocumentID, checkedFactPrefix) {
			continue
		}
		if shown[h.ContextID] == nil {
			shown[h.ContextID] = make(map[string]bool)
		}
		shown[h.ContextID][h.Path] = true
	}
	return shown
}

// dependentScansLocked turns pending names into one scan per server. Users
// can live in another root of the same server: a TypeScript package imports
// its sibling package, a Go module another module. The files that show
// problems come first; with others, the closed files that have a result.
func (m *Manager) dependentScansLocked(pending map[string]map[string]bool, shown map[string]map[string]bool, others bool) []dependentScan {
	var scans []dependentScan
	for key, names := range pending {
		var g *analysisGroup
		if m.inventory != nil {
			g = m.inventory.byKey[key]
		}
		if g == nil {
			continue
		}
		var candidates []string
		for _, other := range m.inventory.groups {
			if other.spec.Command != g.spec.Command {
				continue
			}
			for candidate := range shown[other.key] {
				if len(candidates) < dependentScanFiles && m.inventory.owners[candidate] == other.key {
					candidates = append(candidates, candidate)
				}
			}
		}
		sc := dependentScan{shown: len(candidates), every: len(names) > dependentScanNames}
		for _, other := range m.inventory.groups {
			if !others || other.spec.Command != g.spec.Command {
				continue
			}
			native := m.nativeGroupLocked(other)
			for _, candidate := range other.paths {
				if shown[other.key][candidate] {
					continue // already a candidate
				}
				if len(candidates) == dependentScanFiles {
					break
				}
				if native && m.inventory.diskPull[candidate] == "" {
					continue
				}
				if m.documents[candidate] == nil && !m.checkNeededLocked(candidate, other.key) {
					candidates = append(candidates, candidate)
				}
			}
		}
		if len(candidates) == 0 {
			continue
		}
		sc.candidates = candidates
		for name, stem := range names {
			sc.names, sc.stem = append(sc.names, name), append(sc.stem, stem)
		}
		scans = append(scans, sc)
	}
	return scans
}

// retireShownUsers takes the problems of closed files that use a file of
// the batch out of the counts before the servers hear of it, in the same
// moment as the changed files' own results: a repair of a rename went from
// 524 errors to 517, 492 and 0 in a quarter of a second while the scan read
// the rest of the project. Any name counts here, even a generic one: the
// cost of a mistake is a grey row that is checked again at once.
func (m *Manager) retireShownUsers(files []lspclient.WatchedFile) {
	m.mu.Lock()
	var pending map[string]map[string]bool
	for _, file := range files {
		if g, names := m.dependentNamesLocked(filepath.Clean(file.Path)); g != nil {
			pending = addDependentNames(pending, g.key, names)
		}
	}
	if len(pending) == 0 || m.closed {
		m.mu.Unlock()
		return
	}
	generation := m.settingsGeneration
	scans := m.dependentScansLocked(pending, m.shownProblemFilesLocked(), false)
	m.mu.Unlock()
	if len(scans) == 0 {
		return
	}
	var users []string
	buf := make([]byte, dependentScanBytes)
	for _, sc := range scans {
		users = append(users, sc.users(buf, false)...)
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if !m.closed && generation == m.settingsGeneration {
		m.retireUsersLocked(users, len(users), time.Now())
	}
}

// runDependentScan reads the start of each candidate file off the lock and
// marks the files that name a changed file. A directory name that most files
// contain (src, lib) says nothing about use and does not count alone.
//
// Files that show problems come first. When a file that they use changes,
// those problems describe an older project: they stop counting at once and
// go first in the queue, until the server's next report or a disk pull
// confirms or clears them. A repaired rename kept 517 cleared errors counted:
// the scan then matched one regular expression per name against every file
// and ran for seconds; it now reads each file once.
func (m *Manager) runDependentScan() {
	m.mu.Lock()
	pending := m.dependentScan
	m.dependentScan = nil
	generation, changedAt := m.settingsGeneration, time.Now()
	var scans []dependentScan
	if len(pending) > 0 {
		scans = m.dependentScansLocked(pending, m.shownProblemFilesLocked(), true)
	}
	m.mu.Unlock()
	var users []string
	shown := 0
	buf := make([]byte, dependentScanBytes)
	for _, sc := range scans {
		found := sc.users(buf, true)
		// The users that show problems come first in each scan's answer;
		// gather all of them ahead of the rest.
		n := 0
		for _, user := range found {
			if slices.Contains(sc.candidates[:sc.shown], user) {
				n++
			}
		}
		users = slices.Insert(users, shown, found[:n]...)
		users, shown = append(users, found[n:]...), shown+n
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if !m.closed && generation == m.settingsGeneration {
		m.retireUsersLocked(users, shown, changedAt)
	}
}

// retireUsersLocked checks the users of a change again. The first shown of
// them show problems: those stop counting, turn grey and are checked before
// everything else, urgent like a written file, because the user sees them
// wait. The other users go after the changed files themselves, in the order
// found.
func (m *Manager) retireUsersLocked(users []string, shown int, changedAt time.Time) {
	set := make(map[string]bool, len(users))
	for i, user := range users {
		if m.documents[user] != nil {
			continue
		}
		set[user] = true
		at := changedAt.Add(-dependentChangeAge - time.Duration(i)*time.Microsecond)
		if i < shown {
			at = changedAt.Add(dependentChangeAge - time.Duration(i)*time.Microsecond)
		}
		m.markChangedLocked(user, at)
	}
	if len(set) == 0 {
		return
	}
	m.invalidateCheckedResultsLocked(func(candidate, _, _ string) bool { return set[candidate] },
		"A file that it uses changed after Crude checked it.")
	// A server does not report a file again when its problems did not
	// change, so only a disk pull can confirm a push that is still right.
	// Where the check is turned off, the push stays the latest answer.
	if store := m.facts(); store != nil && m.inventory != nil && !m.paused && m.settings.Diagnostics &&
		m.settings.ProjectCheckMode() != setting.ProjectCheckOff && store.InvalidateMatching(func(b insight.Boundary) bool {
		return set[b.Source.Path] && strings.HasPrefix(b.Source.DocumentID, projectFactPrefix) && m.inventory.diskPull[b.Source.Path] != ""
	}, "A file that it uses changed after the server reported it.") {
		m.bumpVersionLocked()
	}
	m.requestProjectCheckLocked()
}

// dependentScan is one server's candidates and the names of its changed
// files.
type dependentScan struct {
	names      []string
	stem       []bool // the name is a changed file's own name
	every      bool   // too many changes to tell users apart
	candidates []string
	shown      int // the first candidates show problems
}

// users reads each candidate's start once and returns the candidates that
// name a changed file as a whole word, in candidate order. With generic, a
// directory name that most candidates contain does not count alone.
func (sc dependentScan) users(buf []byte, generic bool) []string {
	if sc.every {
		return sc.candidates
	}
	words := make(map[string]int, len(sc.names))
	var other []int // names with bytes that a word cannot hold
	// Most words of a file are not a name; their first byte and length say
	// so without a map lookup.
	var first [256]bool
	var lengths [65]bool
	for i, name := range sc.names {
		simple := name != ""
		for j := 0; j < len(name); j++ {
			simple = simple && wordByte(name[j])
		}
		switch {
		case simple:
			words[name] = i
			first[name[0]] = true
			lengths[min(len(name), 64)] = true
		case name != "":
			other = append(other, i)
		}
	}
	hits := make([][]int, len(sc.candidates)) // the names each candidate contains
	count := make([]int, len(sc.names))
	seen := make([]int, len(sc.names)) // candidate+1 that last matched the name
	note := func(c, i int) {
		if seen[i] != c+1 {
			seen[i] = c + 1
			hits[c] = append(hits[c], i)
			count[i]++
		}
	}
	for c, candidate := range sc.candidates {
		f, err := os.Open(candidate)
		if err != nil {
			continue
		}
		n, _ := io.ReadFull(f, buf)
		f.Close()
		head := buf[:n]
		for at := 0; at < len(head); {
			if !wordByte(head[at]) {
				at++
				continue
			}
			end := at + 1
			for end < len(head) && wordByte(head[end]) {
				end++
			}
			if first[head[at]] && lengths[min(end-at, 64)] {
				if i, ok := words[string(head[at:end])]; ok {
					note(c, i)
				}
			}
			at = end
		}
		for _, i := range other {
			if containsWord(head, sc.names[i]) {
				note(c, i)
			}
		}
	}
	var users []string
	for c, candidate := range sc.candidates {
		for _, i := range hits[c] {
			if !generic || sc.stem[i] || count[i]*2 <= len(sc.candidates) || len(sc.candidates) < 4 {
				users = append(users, candidate)
				break
			}
		}
	}
	return users
}

// wordByte reports whether b can be part of a name in source text: an ASCII
// letter, digit or underscore, or a byte of a non-ASCII character.
func wordByte(b byte) bool {
	return b == '_' || b >= '0' && b <= '9' || b >= 'a' && b <= 'z' || b >= 'A' && b <= 'Z' || b >= 0x80
}

// containsWord reports whether head contains name with no word byte
// directly before or after it, for names such as "crude-fallback".
func containsWord(head []byte, name string) bool {
	for from := 0; from <= len(head)-len(name); {
		i := bytes.Index(head[from:], []byte(name))
		if i < 0 {
			return false
		}
		start, end := from+i, from+i+len(name)
		if (start == 0 || !wordByte(head[start-1]) || !wordByte(name[0])) &&
			(end == len(head) || !wordByte(head[end]) || !wordByte(name[len(name)-1])) {
			return true
		}
		from = start + 1
	}
	return false
}

// changedFirstLocked takes the closed files that changed since their last
// check, grouped by server, the newest change first. A file that an editor
// opened or that already has a current result leaves the list.
func (m *Manager) changedFirstLocked(inv *analysisInventory) (groups []*analysisGroup, written, users map[string][]string) {
	type change struct {
		path string
		at   time.Time
	}
	var changes []change
	for path, at := range m.checkChanged {
		delete(m.checkChanged, path)
		key := inv.owners[path]
		if g := inv.byKey[key]; g == nil || !m.checkNeededLocked(path, key) ||
			m.nativeGroupLocked(g) && inv.diskPull[path] == "" && (!g.diagnosticOnWrite || m.workspacePullLocked(m.states[key])) {
			// Prefer a server that observes writes itself or answers a
			// workspace request. Do not send it a second diagnostic view.
			continue
		}
		changes = append(changes, change{path, at})
		if m.checkQueued == nil {
			m.checkQueued = make(map[string]time.Time)
		}
		m.checkQueued[path] = at
	}
	slices.SortFunc(changes, func(a, b change) int { return b.at.Compare(a.at) })
	written, users = make(map[string][]string), make(map[string][]string)
	seen := make(map[string]bool)
	// A user found by the dependent scan is marked an hour before its
	// change; a file written on disk is marked when it was written. The
	// first users go with the written files: that is where the error of a
	// changed declaration shows, and a build beside it keeps the computer
	// busy.
	recent := time.Now().Add(-dependentChangeAge / 2)
	urgentUsers := 0
	for _, c := range changes {
		key := inv.owners[c.path]
		g := inv.byKey[key]
		if !seen[key] {
			seen[key] = true
			groups = append(groups, g)
		}
		if c.at.After(recent) || urgentUsers < projectCheckUrgentUsers {
			if !c.at.After(recent) {
				urgentUsers++
			}
			written[key] = append(written[key], c.path)
		} else {
			users[key] = append(users[key], c.path)
		}
	}
	return groups, written, users
}

// UncheckedFile is a closed file that the project check could not check, and
// why. It is shown to agents so that they can find the cause.
type UncheckedFile struct {
	Path, Command, Outcome string
}

// UncheckedFiles lists the closed files that the project check remembers as
// not checked, sorted by path.
func (m *Manager) UncheckedFiles() []UncheckedFile {
	m.mu.Lock()
	var out []UncheckedFile
	for path, result := range m.checkResults {
		if result.outcome == "" || result.outcome == checkExcludedGenerated {
			continue
		}
		out = append(out, UncheckedFile{Path: path, Command: result.command, Outcome: result.outcome})
	}
	m.mu.Unlock()
	sort.Slice(out, func(i, j int) bool { return out[i].Path < out[j].Path })
	return out
}

type checkCounts struct{ clean, unchecked, excluded int }

func (m *Manager) dropCheckResultLocked(path string) {
	delete(m.pullContext, path)
	r, ok := m.checkResults[path]
	if !ok {
		return
	}
	delete(m.checkResults, path)
	c := m.checkCounts[r.key]
	switch r.outcome {
	case "":
		c.clean--
	case checkExcludedGenerated:
		c.excluded--
	default:
		c.unchecked--
	}
	if c == (checkCounts{}) {
		delete(m.checkCounts, r.key)
	} else {
		m.checkCounts[r.key] = c
	}
}

func (m *Manager) rememberProjectCheckLocked(path, command, key, outcome string) {
	if m.checkResults == nil {
		m.checkResults = make(map[string]projectCheckResult)
	}
	m.dropCheckResultLocked(path)
	if m.checkCounts == nil {
		m.checkCounts = make(map[string]checkCounts)
	}
	c := m.checkCounts[key]
	switch outcome {
	case "":
		c.clean++
	case checkExcludedGenerated:
		c.excluded++
	default:
		c.unchecked++
	}
	m.checkCounts[key] = c
	m.checkResults[path] = projectCheckResult{command: command, key: key, outcome: outcome}
	m.bumpVersionLocked()
}

// invalidateCheckedResultsLocked treats stored problems and unusable attempts
// as one check outcome. Ordinary server stops deliberately do not call it.
func (m *Manager) invalidateCheckedResultsLocked(match func(path, command, key string) bool, reason string) {
	m.retireCheckedResultsLocked(match, reason, nil)
}

func (m *Manager) retireCheckedResultsLocked(match func(path, command, key string) bool, reason string, problem func(string)) {
	changed := false
	if m.facts() != nil {
		changed = m.facts().RetireMatching(func(b insight.Boundary) bool {
			return isCheckedFact(b) && match(b.Source.Path, b.Producer.Provider, b.Context.ID)
		}, reason, problem)
	}
	for path, result := range m.checkResults {
		if match(path, result.command, result.key) {
			m.dropCheckResultLocked(path)
			changed = true
		}
	}
	for path := range m.checkPaths {
		key := m.projectOwnerLocked(path)
		spec, _ := m.resolveServerLocked(path)
		if match(path, spec.Command, key) {
			m.cancelProjectCheckLocked()
			changed = true
			break
		}
	}
	if changed {
		m.bumpVersionLocked()
		m.requestProjectCheckLocked()
	}
}

// Reserve slots, messages and bytes for editor documents. The store remains
// bounded; a background pass must yield capacity instead of failing a server.
func (m *Manager) projectCheckSlotsLocked() int {
	if m.facts() == nil {
		return 0
	}
	usage := m.facts().Usage()
	if usage.Diagnostics > usage.MaxDiagnostics-min(1024, usage.MaxDiagnostics/8) || usage.Bytes >= facts.MaxRetainedBytes-(1<<20) {
		return 0
	}
	return min(projectCheckBatch, max(0, usage.MaxDocuments-max(1, min(64, usage.MaxDocuments/8))-usage.Documents))
}

func (m *Manager) projectPublicationFitsLocked(p insight.DiagnosticPublication) bool {
	store := m.facts()
	usage := store.Usage()
	return store.CanPublishWithReserve(p, max(1, min(64, usage.MaxDocuments/8)), min(1024, usage.MaxDiagnostics/8), 1<<20)
}
