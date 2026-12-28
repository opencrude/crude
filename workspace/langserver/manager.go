package langserver

import (
	"context"
	"fmt"
	"maps"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"crude/insight/facts"
	"crude/internal/network"
	"crude/lsp/lspclient"
	"crude/types/insight"
	"crude/types/setting"
	"crude/types/statuscenter"

	"crude/agent/toolstore"
	"crude/insight/governor"
	"crude/internal/sysload"
	"crude/workspace/fileio"
)

// Manager is the sole workspace owner of server and open-document lifetimes.
// Expensive root discovery, startup, synchronization and shutdown run on its
// serialized worker; merely enabling intelligence never opens sources. The
// assembly service (lsp_assembly.go) lists file names to plan the project.
type Manager struct {
	analysisSettings      setting.WorkspaceAnalysis
	analysisRootIdentity  string
	analysisBlocked       string
	analysisRetry         bool
	analysisGovernor      *governor.Governor
	analysisWorkspace     string
	analysisGeneration    string
	analysisGovernorError string
	analysisRetained      bool
	analysisIdentity      func(string) (string, error)
	contextGeneration     uint64
	// factSequence orders the project results this manager publishes.
	factSequence uint64
	// Project check (lsp_project_check.go): checkPending asks for another
	// pass; lastEdit is the user's last edit or file open.
	checkPending bool
	checkRunning bool
	checkCancel  context.CancelFunc
	checkDone    chan struct{}
	checkPaths   map[string]bool // active background disk views, never editor or agent ownership
	// checkLaunches holds the servers whose background start the
	// foreground/load gate admitted; checkTargets counts, per server, the
	// pass workers that negotiate with or use it.
	checkLaunches map[string]bool
	checkTargets  map[string]int
	checkWaits    map[string]string
	// checkNow is the user's Refresh: the next complete pass does not wait
	// for an idle computer or mains power, as in the Always mode.
	checkNow      bool
	forceFallback bool // diagnostic test override, sampled once at manager creation
	inventory     *analysisInventory
	checkResults  map[string]projectCheckResult
	// pullContext is the server context in which Crude accepted a file's
	// disk result. A server report about the file after a newer project
	// input describes a newer project than that result.
	pullContext map[string]uint64
	// checkChanged holds closed files that changed on disk since their last
	// check, with the time of the change. A pass checks them before any other
	// file and stops its sweep at the next batch to take a new one.
	checkChanged map[string]time.Time
	// checkQueued holds the changed files that the running pass took from
	// checkChanged and has not checked yet; they return to checkChanged
	// when the pass ends.
	checkQueued map[string]time.Time
	// checkSaved holds the changed closed files that another program wrote;
	// their check sends the save notice an editor save would.
	checkSaved map[string]bool
	// checkRetries counts the checks of a file whose answer went stale
	// before it could be kept.
	checkRetries map[string]int
	// dependentScan holds, per server, the names whose users the next
	// dependent scan looks for (true for a changed file's own name);
	// dependentScanning is true while one is scheduled or running.
	dependentScan     map[string]map[string]bool
	dependentScanning bool
	checkCounts       map[string]checkCounts // compact background receipts by launch

	// workspacePulls joins the workspace diagnostic request loops.
	workspacePulls sync.WaitGroup
	// checkRetryAt delays a pass that stopped because a busy computer left
	// files without an answer; any explicit request clears it.
	checkRetryAt time.Time
	lastEdit     time.Time
	// load observes the computer; loadProbe and contention replace it in tests.
	load                   sysload.Probe
	loadProbe              func() sysload.Sample
	contention             func() bool
	sources                Sources
	export                 diagnosticExport
	summary                diagnosticSummary
	editStages             editStageRegistry
	reviewWatch            reviewedWatchRegistry
	mu                     sync.Mutex
	documentSend           sync.Mutex
	states                 map[string]*lspClientState
	documents              map[string]*lspDocument
	projects               map[string]insight.LSPProjectProducer // by server key
	projectOrder           []string                              // derived when projects is replaced
	projectWatchUnreliable bool
	// Watch reconciliation (watch_recovery.go): watchReady is set once
	// project observation was complete; watchGap while events are being
	// lost; stamps record the last metadata observation of each project
	// file; reconciling and reconcileAgain make one comparison run at a
	// time; reconciledAt is when the last one started and reconcileNext is
	// the earliest start of the next one.
	watchReady                  bool
	watchGap                    bool
	reconciling, reconcileAgain bool
	watchScanCancel             context.CancelFunc
	reconciledAt, reconcileNext time.Time
	stamps                      map[string]fileio.FileStamp
	watchedObservations         map[string]watchedObservation
	// Assembly (lsp_assembly.go): the published plan, the cached project
	// listing, and the tool locations the plan resolved.
	toolStore                   *toolstore.Store
	route                       *network.Route
	assemblyActive              bool
	assembly                    insight.AssemblyPlan
	assemblyRequested           uint64
	assemblyCancel              context.CancelFunc
	assemblyWG                  sync.WaitGroup
	assemblyInvalidationTimer   *time.Timer
	assemblyInvalidationEpoch   uint64
	assemblyInvalidationStarted time.Time
	discovery                   *assemblyDiscovery
	assemblyIgnoreRules         assemblyIgnoreRules
	toolPaths                   map[assemblyToolKey]string // server and command -> tool store executable
	toolExecutables             map[assemblyToolKey]string // observed program, including external tools
	toolMissing                 map[assemblyToolKey]string // server and command -> user reason
	updateTimers                map[string]*time.Timer
	// contextHold delays sending unchanged open documents again while the
	// user types; contextTimer wakes the worker when it ends.
	contextHold                 time.Time
	contextTimer                *time.Timer
	runtime                     lspclient.Runtime
	settings                    setting.LSP
	logger                      Logger
	workspaceRoot               string
	stoppedServers              map[string]bool // explicit stops for this workspace lifetime
	activeFilePath              string
	activeRootURI               string
	activeServer                string
	activeTeardown              bool
	activeConnected             bool
	activeError                 string
	activeStatus                insight.LSPStatus
	language                    insight.LanguageServiceStatus
	paused, manualStart, closed bool
	workerRunning               bool
	wake                        chan struct{}
	workerDone                  chan struct{}
	closedDocuments             []lspClosedDocument
	settingsGeneration          uint64
	inlayGeneration             uint64
	completionGeneration        uint64
	docSymbols                  map[string][]insight.LSPSymbol
	symbolCount                 int
	symbolsCached               bool
	syncing                     bool
	inflight                    int
	version                     uint64
	stateChanged                chan struct{}
	// crashes holds recent unexpected exits per server key; it bounds
	// automatic restarts. Explicit Restart and Start clear it.
	crashes map[string][]time.Time
}

// Status returns the connection state, status and last error of the active language server.
func (m *Manager) Status() (connected bool, status insight.LSPStatus, errMsg string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.activeConnected, m.activeStatus, m.activeError
}

func (m *Manager) recomputeActiveStatusLocked() {
	defer m.recomputeLanguageStatusLocked()
	m.bumpVersionLocked()
	// Teardown uncertainty remains actionable even while language features are
	// disabled. Paused is an admission decision, not evidence that work stopped.
	failedKey := ""
	for key, state := range m.states {
		if state.teardownErr != nil && (failedKey == "" || key < failedKey) {
			failedKey = key
		}
	}
	if failedKey != "" {
		m.applyAggregateStateLocked(*m.states[failedKey])
		return
	}
	if m.paused || m.closed || m.analysisErrorLocked() != nil || !m.settings.Enabled {
		m.applyAggregateStateLocked(lspClientState{status: insight.LSPIdle})
		return
	}
	if state, ok := m.activeFileStateLocked(); ok {
		m.applyAggregateStateLocked(*state)
		return
	}
	if doc := m.documents[m.activeFilePath]; doc != nil {
		status := insight.LSPIdle
		if m.serverPendingLocked(m.activeFilePath, doc) {
			status = insight.LSPStarting
		}
		m.applyAggregateStateLocked(lspClientState{status: status})
		return
	}

	keys := make([]string, 0, len(m.states))
	for key := range m.states {
		keys = append(keys, key)
	}
	sort.Strings(keys)

	var firstStarting, firstFailed *lspClientState
	for _, key := range keys {
		state := m.states[key]
		if state.closing || state.stopped {
			continue
		}
		switch state.status {
		case insight.LSPConnected:
			m.applyAggregateStateLocked(*state)
			return
		case insight.LSPStarting:
			if firstStarting == nil {
				firstStarting = state
			}
		case insight.LSPFailed:
			if firstFailed == nil {
				firstFailed = state
			}
		}
	}
	if firstStarting != nil {
		m.applyAggregateStateLocked(*firstStarting)
		return
	}
	if firstFailed != nil {
		m.applyAggregateStateLocked(*firstFailed)
		return
	}
	m.applyAggregateStateLocked(lspClientState{status: insight.LSPIdle})
}

// serverPendingLocked reports a file that just opened and gets its server from
// the worker next. That is a start, not a file without a server: a request
// waits for it instead of being refused.
func (m *Manager) serverPendingLocked(path string, doc *lspDocument) bool {
	if doc.key != "" || m.runtime == nil || !m.wantedLocked(doc) {
		return false
	}
	_, ok := m.resolveServerLocked(path)
	return ok
}

func (m *Manager) activeFileStateLocked() (*lspClientState, bool) {
	doc := m.documents[m.activeFilePath]
	if doc == nil {
		return nil, false
	}
	if len(doc.text) > m.settings.MaxDocumentBytes {
		return &lspClientState{status: insight.LSPIdle, err: "Document exceeds the configured LSP size limit."}, true
	}
	state, ok := m.states[doc.key]
	if ok && (state.closing || state.stopped) {
		return &lspClientState{rootURI: state.rootURI, cmd: state.cmd, status: insight.LSPIdle}, true
	}
	return state, ok
}

func (m *Manager) applyAggregateStateLocked(state lspClientState) {
	m.activeStatus = state.status
	m.activeConnected = state.status == insight.LSPConnected
	m.activeError = state.err
	m.activeServer = state.cmd
	m.activeTeardown = state.teardownErr != nil
	if state.rootURI != "" {
		m.activeRootURI = state.rootURI
	}
}

// ServerReady reports the selected status, usually for the active file. Without
// an active document it can fall back to another connected server. FileProducer
// observes the connected producer for a particular path.
func (m *Manager) ServerReady() bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.activeConnected && m.activeStatus == insight.LSPConnected
}

// IsConfigured returns true if StartForWorkspace has been called and
// produced a client (or attempted to). Distinguishes "never tried"
// (insight.LSPIdle, no clients) from "configured but not connected" (e.g.
// insight.LSPStarting, insight.LSPFailed, or insight.LSPConnected with activeConnected=true
// but no successful client). Used to enable "Restart LSP" only when
// there's actually something to restart.
func (m *Manager) IsConfigured() bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	if len(m.states) > 0 {
		return true
	}
	return m.activeStatus != insight.LSPIdle
}

// Changed atomically captures the version and the next state broadcast. The
// same channel wakes document probes and retained-core publication.
func (m *Manager) Changed() (uint64, <-chan struct{}) {
	if m == nil {
		return 0, nil
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.stateChanged == nil {
		m.stateChanged = make(chan struct{})
	}
	return m.version, m.stateChanged
}

func (m *Manager) bumpVersionLocked() {
	m.version++
	m.broadcastLocked()
}

// Version returns the monotonic projection revision.
func (m *Manager) Version() uint64 {
	if m == nil {
		return 0
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.version
}

// ProjectInsights combines lifecycle health with qualified, observed facts.
func (m *Manager) ProjectInsights() insight.ProjectInsights {
	m.mu.Lock()
	watchUnreliable := m.projectWatchUnreliable
	ins := insight.ProjectInsights{ServerName: m.activeServerNameLocked(), ServerReady: m.activeStatus == insight.LSPConnected && !m.isFailedLocked() && !m.syncing,
		ServerBusy: m.inflight > 0, ServerStarting: m.activeStatus == insight.LSPStarting || m.activeFileWaitingLocked(), ServerSyncing: m.syncing,
		ServerFailed: m.isFailedLocked(), ServerError: m.activeError, Language: m.language, SymbolsCount: m.symbolCount}
	if !ins.ServerFailed {
		ins.ServerError = ""
	}
	settings := setting.LSP{Diagnostics: m.settings.Diagnostics, MinSeverity: m.settings.MinSeverity}
	sources := m.sources
	analysis := m.analysisProgressLocked()
	wait := m.projectCheckWaitReasonLocked()
	checkActive := (m.checkRunning || m.checkPending) && m.inventory != nil && m.projectCheckAllowedLocked()
	working := false
	for key := range m.states {
		if m.serverBusyLocked(key) {
			working = true
			break
		}
	}
	clean, unchecked := 0, 0
	for _, counts := range m.checkCounts {
		clean += counts.clean
		unchecked += counts.unchecked
	}
	summary := insight.ProjectInsights{}
	haveFacts := sources != nil && sources.Facts() != nil
	if haveFacts {
		m.syncExportLocked()
		summary = m.summary.summarize(m.export.log, settings)
	}
	m.mu.Unlock()
	if !haveFacts {
		summary.CoverageDetail = "No canonical source authority; project coverage is unverified."
	}
	summary.ServerName, summary.ServerReady, summary.ServerBusy = ins.ServerName, ins.ServerReady, ins.ServerBusy
	summary.ServerStarting, summary.ServerSyncing, summary.ServerFailed = ins.ServerStarting, ins.ServerSyncing, ins.ServerFailed
	summary.ServerError, summary.Language, summary.SymbolsCount = ins.ServerError, ins.Language, ins.SymbolsCount
	summary.Analysis, summary.ProjectCheckWait, summary.ProjectCheckActive = analysis, wait, checkActive
	summary.ServersWorking = working
	summary.ProjectCheckUnchecked = unchecked
	summary.DiagnosticsObserved += clean
	summary.FilesTracked += clean
	if unchecked > 0 {
		summary.DiagnosticsLimited += unchecked
		summary.CoverageDetail += fmt.Sprintf(" %d closed files could not be checked. Use Refresh to try again.", unchecked)
	}
	if watchUnreliable {
		summary.DiagnosticsLimited++
		summary.CoverageDetail += " Project file observation is incomplete; results may be out of date."
	}
	return summary
}

// ProjectDiagnosticCounts returns the project’s error, warning and information counts.
func (m *Manager) ProjectDiagnosticCounts() (int, int, int) {
	view := m.ProjectInsights()
	return view.Errors, view.Warnings, view.Info + view.Hints
}

// RetainedResultHealth reports freshness and producer state of retained results.
//
// ServerHealthSnapshots exposes every configured/attempted server separately.
// Counts come from current published facts for each server context, not transport status.
// RetainedResultHealth describes the results that Crude keeps for a server
// that does not run now, for example after an idle stop or an eviction. The
// results describe files, not the process: Problems shows them, so the issues
// that they raise must stay too. Such results are Crude's checks of closed
// files, so their scope is open files.
func (m *Manager) RetainedResultHealth() []statuscenter.LSPServerHealth {
	if m == nil {
		return nil
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.facts() == nil {
		return nil
	}
	var out []statuscenter.LSPServerHealth
	for id, count := range m.projectContextSummariesLocked() {
		if _, running := m.states[id]; running || count.Provider == "" {
			continue
		}
		out = append(out, statuscenter.LSPServerHealth{
			ID: id, Name: filepath.Base(count.Provider), Command: count.Provider, Status: "Stopped",
			FilesTracked: count.FilesTracked + m.checkCounts[id].clean, FilesAffected: count.FilesAffected, SetupSuspects: count.SetupSuspects,
			Errors: count.Errors, Warnings: count.Warnings, Information: count.Information, Hints: count.Hints,
			LastDiagnostics: count.LastDiagnostics, Scope: insight.CoverageOpenFiles,
		})
	}
	return out
}

// ServerHealthSnapshots returns the health of every language server.
func (m *Manager) ServerHealthSnapshots() []statuscenter.LSPServerHealth {
	if m == nil {
		return nil
	}
	m.mu.Lock()
	out := make([]statuscenter.LSPServerHealth, 0, len(m.states))
	counts := m.projectContextSummariesLocked()
	now := time.Now()
	for id, state := range m.states {
		health := statuscenter.LSPServerHealth{
			ID: id, Name: filepath.Base(state.cmd), Command: state.cmd, RootURI: state.rootURI,
			ConfiguredCommand: configuredCommand(state.spec), Executable: m.serverExecutableLocked(state),
			WorkspaceRoot: m.workspaceRoot,
			Status:        lspStatusLabel(state.status), Error: state.err,
			Connected: state.status == insight.LSPConnected,
			Starting:  state.status == insight.LSPStarting,
			Syncing:   m.syncing, Busy: m.inflight > 0 || m.serverBusyLocked(id),
		}
		count := counts[id]
		health.FilesTracked, health.FilesAffected, health.SetupSuspects = count.FilesTracked+m.checkCounts[id].clean, count.FilesAffected, count.SetupSuspects
		health.Errors, health.Warnings, health.Information, health.Hints = count.Errors, count.Warnings, count.Information, count.Hints
		health.LastDiagnostics = count.LastDiagnostics
		for _, at := range m.crashes[id] {
			if now.Sub(at) < lspAutomaticRestartWindow {
				health.Restarts++
			}
		}
		health.Restarting = state.restarting && !state.stopped && !m.paused && !m.closed && state.teardownErr == nil && m.keyWantedLocked(id)
		health.Evidence = slices.Clone(state.evidence)
		if client, ok := state.client.(lspclient.EvidenceClient); ok {
			health.Evidence = client.Evidence()
			if !state.closing && !state.stopped && state.status == insight.LSPConnected {
				health.ErrorMessage = client.ErrorMessage()
			}
		}
		health.InstanceID = m.serverInstanceLocked(state)
		if state.waiting {
			health.Status, health.Error = "Waiting for slot", ""
		}
		// Coverage: what this producer checks. A project producer reports
		// files that are not open; any other server checks open files only.
		health.Scope, health.Coverage = insight.CoverageOpenFiles, openFilesCoverage(m.settings)
		if m.reportsProjectLocked(id, state) {
			health.Scope, health.Coverage = insight.CoverageProject, "Checks the whole project, including files that are not open."
			if m.inventory != nil {
				if group := m.inventory.byKey[id]; group != nil && m.supplementProjectLocked(group) {
					health.Coverage = partialProjectCoverage(m.settings)
				}
			}
			if m.projectWatchUnreliable {
				health.Coverage = "Project file observation is incomplete; results may be out of date."
			}
		}
		if state.closing {
			health.Status, health.Connected, health.Starting = "Stopping", false, false
		}
		if state.stopped && !state.closing && state.teardownErr == nil {
			health.Status, health.Connected, health.Starting = "Stopped", false, false
		}
		out = append(out, health)
	}
	m.mu.Unlock()
	sort.Slice(out, func(i, j int) bool {
		if out[i].Name != out[j].Name {
			return out[i].Name < out[j].Name
		}
		if out[i].RootURI != out[j].RootURI {
			return out[i].RootURI < out[j].RootURI
		}
		return out[i].ID < out[j].ID
	})
	return out
}

// projectContextSummariesLocked excludes editor-only results from server health
// and the setup issues derived from it.
func (m *Manager) projectContextSummariesLocked() map[string]facts.ContextSummary {
	if store := m.facts(); store != nil {
		return store.ContextSummaries(func(path string) bool { return !outsideWorkspace(m.workspaceRoot, path) })
	}
	return nil
}

func lspStatusLabel(status insight.LSPStatus) string {
	switch status {
	case insight.LSPStarting:
		return "Starting"
	case insight.LSPConnected:
		return "Connected"
	case insight.LSPFailed:
		return "Failed"
	case insight.LSPIdle:
		return "Stopped"
	default:
		return "Not configured"
	}
}

func (m *Manager) activeServerNameLocked() string {
	return m.activeServer
}

func (m *Manager) isFailedLocked() bool {
	return m.activeTeardown || !m.activeFileWaitingLocked() &&
		(m.activeStatus == insight.LSPFailed || m.activeError != "" && m.activeStatus != insight.LSPConnected)
}

// HasActiveFile reports whether a file is selected in the language-server projection.
func (m *Manager) HasActiveFile() bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.activeFilePath != ""
}

// InflightRequests returns the number of LSP requests currently in flight.
// The status bar uses this to show the busy indicator.
func (m *Manager) InflightRequests() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.inflight
}

//  ─ Request routing ──
//
// The methods below route a request to the correct LSP client (chosen by file
// extension + project root) and track in-flight counts for the busy indicator.
// All routes share the same bookkeeping helpers to keep the busy state
// accurate even when a request fails or panics.

// trackInflight increments the in-flight counter for the duration of fn.
func (m *Manager) trackInflight(fn func() error) error {
	m.mu.Lock()
	m.inflight++
	m.bumpVersionLocked()
	m.mu.Unlock()
	defer func() {
		m.mu.Lock()
		m.inflight--
		if m.inflight < 0 {
			m.inflight = 0
		}
		m.bumpVersionLocked()
		m.mu.Unlock()
	}()
	return fn()
}

func (m *Manager) featureOn(pred func(setting.LSP) bool) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.analysisErrorLocked() == nil && m.settings.Enabled && pred(m.settings)
}

// ShowDiagnosticsInEditor reports whether inline diagnostics are enabled for the editor.
func (m *Manager) ShowDiagnosticsInEditor() bool {
	return m.featureOn(func(s setting.LSP) bool { return s.Diagnostics && s.DiagInEditor })
}

// ShowDiagnosticsInTree reports whether the file tree should show diagnostic markers.
func (m *Manager) ShowDiagnosticsInTree() bool {
	return m.featureOn(func(s setting.LSP) bool { return s.Diagnostics && s.DiagInTree })
}

// ShowDiagnosticsInStatus reports whether the status area should show diagnostic counts.
func (m *Manager) ShowDiagnosticsInStatus() bool {
	return m.featureOn(func(s setting.LSP) bool { return s.Diagnostics && s.DiagInStatus })
}

// RequestDocumentSymbols routes a "document symbols" request to the right
// client and caches the result for the document outline panel.
func (m *Manager) RequestDocumentSymbols(ctx context.Context, filePath string) []insight.LSPSymbol {
	if !m.featureOn(func(s setting.LSP) bool { return s.Outline }) {
		return nil
	}
	path := filepath.Clean(filePath)
	m.mu.Lock()
	epoch, owner := m.settingsGeneration, m.documents[path]
	var revision uint64
	if owner != nil {
		revision = owner.revision
	}
	m.mu.Unlock()
	var out []insight.LSPSymbol
	_ = m.trackInflight(func() error {
		client, requestCtx, valid, cancel := m.requestClient(ctx, filePath)
		defer cancel()
		if client == nil {
			return nil
		}
		out = client.RequestDocumentSymbols(requestCtx, filePath)
		if !valid() {
			out = nil
		}
		if out != nil {
			m.mu.Lock()
			if m.analysisErrorLocked() != nil || m.closed || m.paused || !m.settings.Enabled || !m.settings.Outline ||
				m.settingsGeneration != epoch || owner == nil || m.documents[path] != owner || owner.revision != revision {
				out = nil
				m.mu.Unlock()
				return nil
			}
			m.symbolCount -= len(m.docSymbols[path])
			m.docSymbols[path] = out
			m.symbolCount += len(out)
			m.symbolsCached = true
			m.bumpVersionLocked()
			m.mu.Unlock()
		}
		return nil
	})
	return out
}

// DocumentSymbols returns the cached document outline for a file, if any.
// Callers should not assume the cache is fresh; refresh via
// RequestDocumentSymbols when the file's content has changed materially.
func (m *Manager) DocumentSymbols(filePath string) []insight.LSPSymbol {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.docSymbols[filepath.Clean(filePath)]
}

// AllDocumentSymbols returns the cached outlines for every file. Used by the
// workspace symbols fuzzy search so we can search across the whole project
// without hitting the LSP server again.
func (m *Manager) AllDocumentSymbols() map[string][]insight.LSPSymbol {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make(map[string][]insight.LSPSymbol, len(m.docSymbols))
	maps.Copy(out, m.docSymbols)
	return out
}

// RequestHover routes a hover request to the right client. It is an explicit
// question: the hover setting only stops the editor from asking when the
// pointer rests, as VS Code's editor.hover.enabled does.
func (m *Manager) RequestHover(ctx context.Context, filePath string, line, col int) (insight.LSPHover, error) {
	if !m.featureOn(func(setting.LSP) bool { return true }) {
		return insight.LSPHover{}, nil
	}
	var (
		out insight.LSPHover
		err error
	)
	err = m.trackInflight(func() error {
		client, requestCtx, valid, cancel := m.requestClient(ctx, filePath)
		defer cancel()
		if client == nil {
			return fmt.Errorf("no LSP client for %s", filePath)
		}
		var requestErr error
		out, requestErr = client.RequestHover(requestCtx, filePath, line, col)
		if !valid() {
			out = insight.LSPHover{}
			return fmt.Errorf("LSP document changed during hover")
		}
		return requestErr
	})
	return out, err
}

// RequestSignatureHelp uses the same exact synchronized source and provider
// lifetime as other explicit editor requests. It never starts an extra server.
func (m *Manager) RequestSignatureHelp(ctx context.Context, path string, line, col int, trigger insight.LSPSignatureContext) (insight.LSPSignatureHelp, error) {
	if !m.featureOn(func(s setting.LSP) bool { return s.Enabled }) {
		return insight.LSPSignatureHelp{}, fmt.Errorf("parameter information unavailable: language intelligence is off or blocked")
	}
	var out insight.LSPSignatureHelp
	err := m.trackInflight(func() error {
		client, requestCtx, valid, cancel := m.requestClient(ctx, path)
		defer cancel()
		if client == nil {
			return fmt.Errorf("parameter information unavailable: no synchronized language server")
		}
		m.mu.Lock()
		doc := m.documents[filepath.Clean(path)]
		var boundary insight.Boundary
		if doc != nil && doc.opened && !doc.syncPending {
			boundary = doc.boundary
			boundary.Context.UnknownInputs = append([]string(nil), boundary.Context.UnknownInputs...)
		}
		generation := m.producerContextLocked(boundary.Context.ID)
		m.mu.Unlock()
		if boundary.Source.DocumentID == "" || boundary.Context.Generation != generation {
			return fmt.Errorf("parameter information unavailable: source context is not synchronized")
		}
		if err := requestCtx.Err(); err != nil {
			return err
		}
		if trigger.Producer.InstanceID != "" && trigger.Producer != boundary.Producer {
			return fmt.Errorf("language server changed; request parameter information again")
		}
		var requestErr error
		out, requestErr = client.RequestSignatureHelp(requestCtx, path, line, col, trigger)
		if err := requestCtx.Err(); err != nil {
			out = insight.LSPSignatureHelp{}
			return err
		}
		m.mu.Lock()
		sameContext := generation == m.producerContextLocked(boundary.Context.ID)
		m.mu.Unlock()
		if !valid() || !sameContext {
			out = insight.LSPSignatureHelp{}
			return fmt.Errorf("LSP source or context changed during parameter information")
		}
		out.Boundary = boundary
		return requestErr
	})
	return out, err
}

// ContextCursor is the retained semantic-context clock, separate from status,
// progress and diagnostic publication versions. Reads perform no I/O.
func (m *Manager) ContextCursor(path string) (string, uint64) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.facts() == nil {
		return "", m.contextGeneration
	}
	if doc := m.documents[filepath.Clean(path)]; doc != nil {
		return m.sources.Generation(), m.producerContextLocked(doc.key)
	}
	return m.sources.Generation(), m.contextGeneration
}

// RequestRename routes a rename request to the right client.
func (m *Manager) RequestRename(ctx context.Context, filePath string, line, col int, newName string) (insight.LSPRenameEdit, error) {
	if !m.featureOn(func(s setting.LSP) bool { return s.Rename }) {
		return insight.LSPRenameEdit{}, fmt.Errorf("rename unavailable: language intelligence is off or blocked")
	}
	var out insight.LSPRenameEdit
	err := m.trackInflight(func() error {
		client, requestCtx, valid, cancel := m.requestClient(ctx, filePath)
		defer cancel()
		if client == nil {
			return fmt.Errorf("no LSP client for %s", filePath)
		}
		m.mu.Lock()
		doc := m.documents[filepath.Clean(filePath)]
		var boundary insight.Boundary
		wireVersion := 0
		if doc != nil && doc.opened && !doc.syncPending {
			boundary, wireVersion = doc.boundary, doc.wireVersion
			boundary.Context.UnknownInputs = append([]string(nil), boundary.Context.UnknownInputs...)
		}
		generation := m.producerContextLocked(boundary.Context.ID)
		m.mu.Unlock()
		if boundary.Source.DocumentID == "" || boundary.Context.Generation != generation || wireVersion <= 0 {
			return fmt.Errorf("rename unavailable: canonical source context is not synchronized")
		}
		var requestErr error
		out, requestErr = client.RequestRename(requestCtx, filePath, line, col, newName)
		m.mu.Lock()
		sameContext := generation == m.producerContextLocked(boundary.Context.ID)
		m.mu.Unlock()
		if !valid() || !sameContext || requestCtx.Err() != nil {
			out = insight.LSPRenameEdit{}
			return fmt.Errorf("LSP source or context changed during rename")
		}
		if requestErr == nil && out.WireVersion != wireVersion {
			out = insight.LSPRenameEdit{}
			return fmt.Errorf("rename response does not identify the synchronized wire source")
		}
		out.Boundary = boundary
		return requestErr
	})
	return out, err
}

// OpenDocuments counts the documents that the manager holds open on servers.
// A project check reads files without opening any, so it leaves this at zero.
func (m *Manager) OpenDocuments() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return len(m.documents)
}

// SetRoute gives language servers that start later the proxy of route. It must
// be called before the first server starts.
func (m *Manager) SetRoute(route *network.Route) { m.route = route }

// withProxy adds the workspace's proxy to the environment of a server. The
// person's own values for the server win.
func (m *Manager) withProxy(spec setting.LSPServerSpec) setting.LSPServerSpec {
	variables := m.route.Proxy().Variables()
	if len(variables) == 0 {
		return spec
	}
	for name, value := range spec.Environment {
		maps.DeleteFunc(variables, func(proxy, _ string) bool { return strings.EqualFold(proxy, name) })
		variables[name] = value
	}
	spec.Environment = variables
	return spec
}
