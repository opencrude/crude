package langserver

import (
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
	"strings"
	"unicode/utf16"

	"crude/insight/catalog"
	"crude/insight/facts"
	"crude/internal/fileuri"
	"crude/types/insight"
	"crude/types/setting"
	"crude/workspace/document"
)

// diagnosticExport is the manager's path-keyed view of the fact store, with
// the freshness of each result. Readers copy only the files that changed after
// their cursor; nothing is exported when neither the store nor the manager
// changed.
type diagnosticExport struct {
	log          *facts.PathLog
	store        *facts.Store
	storeVersion uint64
	version      uint64
	headers      []facts.Header
	best         map[string]facts.Header
}

// syncExportLocked brings the export up to the fact store and to the
// manager's knowledge of which results its servers will check again.
func (m *Manager) syncExportLocked() {
	x := &m.export
	store := m.facts()
	if x.log == nil || x.store != store {
		x.log, x.store, x.storeVersion, x.version = facts.NewPathLog(), store, 0, 0
		x.best = make(map[string]facts.Header)
	}
	if store == nil {
		return
	}
	if version := store.Version(); x.storeVersion == version && x.version == m.version && x.version != 0 {
		return
	}
	x.storeVersion, x.version = store.Version(), m.version
	x.headers = store.Headers(x.headers[:0])
	clear(x.best)
	for _, h := range x.headers {
		if !h.Answered || h.Path == "" {
			continue
		}
		doc := m.documents[h.Path]
		if doc == nil && outsideWorkspace(m.workspaceRoot, h.Path) {
			// A file outside the workspace has a result only while a holder
			// has it open; a server's report for it alone is not kept.
			continue
		}
		if doc != nil && doc.diskView && !doc.editor && doc.source.DocumentID == h.DocumentID {
			// A borrowed view's answer is not yet a project result. Keep
			// the existing file projection until the disk lease validates
			// and the check commits or rejects the answer on release.
			continue
		}
		if current, ok := x.best[h.Path]; !ok || facts.Prefer(h, current) {
			x.best[h.Path] = h
		}
	}
	for path, h := range x.best {
		freshness := m.freshnessLocked(path, h)
		key := h.DocumentID + "\x00" + strconv.FormatUint(h.Changed, 10) + "\x00" + string(freshness)
		outside := outsideWorkspace(m.workspaceRoot, path)
		if outside {
			key += "\x00outside"
		}
		if old, ok := x.log.Key(path); ok && old == key {
			continue
		}
		batch, ok := store.Snapshot(h.DocumentID)
		if !ok {
			continue
		}
		batch.Freshness = freshness
		batch.Setup = m.setupResultLocked(store, path, batch)
		batch.Outside = outside
		x.log.Put(path, key, batch)
	}
	for _, path := range x.log.Paths() {
		if _, ok := x.best[path]; !ok {
			x.log.Remove(path)
		}
	}
}

// setupResultLocked reports whether every error in batch is one that its
// server's catalog entry marks as a header or module it cannot find, in a
// file that Crude never saw clean or changed. The audit's clean Quarry
// project listed a cgo C file with "quarry_codec.h file not found": the Go
// build passes the include path, clangd has no flags for the file. Its own
// edit, or a change in a file it uses, makes such an error the code's again.
func (m *Manager) setupResultLocked(store *facts.Store, path string, batch insight.Diagnostics) bool {
	errors := 0
	for _, d := range batch.Diagnostics {
		if d.Severity == insight.DiagError {
			errors++
		}
	}
	if errors == 0 || store.Unblamed(path) {
		return false
	}
	var spec setting.LSPServerSpec
	if state := m.states[batch.Boundary.Context.ID]; state != nil {
		spec = state.spec
	} else if m.inventory != nil && m.inventory.byKey[batch.Boundary.Context.ID] != nil {
		spec = m.inventory.byKey[batch.Boundary.Context.ID].spec
	}
	if spec.ServerID == "" {
		return false
	}
	server, ok := catalog.Current().Server(spec.ServerID)
	if !ok || len(server.SetupCodes) == 0 {
		return false
	}
	for _, d := range batch.Diagnostics {
		if d.Severity == insight.DiagError && !slices.Contains(server.SetupCodes, d.Code) {
			return false
		}
	}
	return true
}

// freshnessLocked says whether a retained result describes the file as it
// is now, and if not, whether a server will answer for it again by itself.
func (m *Manager) freshnessLocked(path string, h facts.Header) insight.Freshness {
	switch {
	case h.State != insight.Stale && h.Bound && !h.Limited:
		return insight.FreshCurrent
	case h.State != insight.Stale:
		return insight.FreshUnverified
	case m.willRecheckLocked(path, h):
		return insight.FreshRechecking
	}
	return insight.FreshOutOfDate
}

// willRecheckLocked reports whether a server will replace this stale result
// without user action: the document is open with a server that runs or
// starts, or the closed-file check will look at the file again.
func (m *Manager) willRecheckLocked(path string, h facts.Header) bool {
	if m.closed || m.paused || m.analysisErrorLocked() != nil || !m.settings.Diagnostics {
		return false
	}
	live := func(key string) bool {
		state := m.states[key]
		return state != nil && !state.stopped && state.teardownErr == nil && (state.status != insight.LSPFailed || state.restarting)
	}
	if doc := m.documents[path]; doc != nil && m.wantedLocked(doc) && len(doc.text) <= m.settings.MaxDocumentBytes {
		if doc.key == "" {
			return h.ContextID != "" && live(h.ContextID)
		}
		return live(doc.key)
	}
	key := m.projectOwnerLocked(path)
	if key == "" {
		key = h.ContextID
	}
	if result, ok := m.checkResults[path]; ok && result.outcome != "" {
		return false
	}
	if state := m.states[key]; state != nil && state.stopped {
		return false
	}
	if result, finished := m.checkResults[path]; finished && result.key == key && result.outcome != "" {
		return false // this check ended without a usable result
	}
	if m.projectCheckAllowedLocked() && m.projectOwnerLocked(path) != "" {
		return true
	}
	// A server that reports its own project replaces or settles the
	// results of files that no editor holds.
	state := m.states[key]
	return live(key) && m.reportsProjectLocked(key, state)
}

// DiagnosticCursor is the export position after the latest change.
func (m *Manager) DiagnosticCursor() insight.DiagnosticCursor {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.syncExportLocked()
	return m.export.log.Cursor()
}

// DiagnosticChanges returns the files whose results changed after cursor.
func (m *Manager) DiagnosticChanges(cursor insight.DiagnosticCursor) insight.DiagnosticChanges {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.syncExportLocked()
	return m.export.log.Since(cursor)
}

// AllDiagnostics returns every file's result with its freshness.
func (m *Manager) AllDiagnostics() map[string]insight.Diagnostics {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.syncExportLocked()
	if m.export.store == nil {
		return nil
	}
	return m.export.log.All()
}

// FileDiagnostics returns the result of one file with its freshness. A file
// that waits for its first answer reports that pending state with no result.
func (m *Manager) FileDiagnostics(path string) (insight.Diagnostics, bool) {
	path = filepath.Clean(path)
	m.mu.Lock()
	defer m.mu.Unlock()
	m.syncExportLocked()
	if batch, ok := m.export.log.Get(path); ok || m.export.store == nil {
		return batch, ok
	}
	batch, ok := m.export.store.SnapshotPath(path)
	if ok && outsideWorkspace(m.workspaceRoot, path) {
		if m.documents[path] == nil {
			// Like the export, leave out a closed file outside the workspace.
			return insight.Diagnostics{}, false
		}
		batch.Outside = true
	}
	return batch, ok
}

// The caller holds only the producer lock. This path never acquires document
// authority, exports text or publishes through a synchronous UI event bus.
func (m *Manager) invalidateDiagnosticsLocked(reason string) {
	if m.facts() != nil {
		m.facts().InvalidateAll(reason)
	}
	m.bumpVersionLocked()
}

// advanceContextLocked retires editor-bound facts. Project facts belong to
// their producer: it republishes the files an edit affects, and the facts go
// away when the producer stops or a document opens for the file.
func (m *Manager) advanceContextLocked(reason string) {
	m.advanceProducerContextsLocked(reason, nil)
}

// One sequence stamps only the producers affected by an input. Two roots can
// share an executable, but never each other's pending queries or source views.
func (m *Manager) advanceProducerContextsLocked(reason string, affected func(string, *lspClientState) bool) {
	next := m.contextGeneration + 1
	changed := false
	for key, state := range m.states {
		if state.contextGeneration == 0 {
			state.contextGeneration = m.contextGeneration
		}
		if affected == nil || affected(key, state) {
			state.contextGeneration = next
			changed = true
		}
	}
	if !changed && affected != nil {
		return
	}
	m.contextGeneration = next
	if m.facts() != nil {
		m.facts().InvalidateMatching(func(b insight.Boundary) bool {
			state := m.states[b.Context.ID]
			return !isProjectFact(b) && (affected == nil || state != nil && state.contextGeneration == next)
		}, reason)
	}
	m.bumpVersionLocked()
}

func (m *Manager) advancePathContextLocked(path, reason string) {
	m.advanceProducerContextsLocked(reason, func(_ string, state *lspClientState) bool {
		root, err := fileuri.ToPath(state.rootURI)
		return err == nil && pathWithin(root, path)
	})
}

func (m *Manager) producerContextLocked(key string) uint64 {
	if state := m.states[key]; state != nil && state.contextGeneration != 0 {
		return state.contextGeneration
	}
	return m.contextGeneration
}

func (m *Manager) diagnosticBoundaryLocked(doc *lspDocument, state *lspClientState) insight.Boundary {
	root, err := fileuri.ToPath(state.rootURI)
	if err != nil {
		root = "" // Invalid roots cannot claim a native source boundary.
	}
	return insight.Boundary{Source: doc.source,
		Context: insight.Context{ID: doc.key, Root: root,
			Generation: m.producerContextLocked(doc.key), UnknownInputs: []string{
				"Complete dependency and build graph has not been established.",
				"Inherited environment and toolchain identity are not fully tracked.",
				"Executable digest is unverified; tool identity describes launch configuration only.",
			}},
		Producer: insight.Producer{InstanceID: state.instance, Provider: state.cmd, ToolIdentity: "launch-config:" + doc.key}}
}

// A callback can beat syncDocument's send receipt. Retain one pending envelope
// for that exact send, then adjudicate it after recording the actual wire version.
// No unqualified diagnostic answer is installed in the producer.
func (m *Manager) receiveDiagnostics(key string, owner *lspClientState, p insight.DiagnosticPublication) {
	m.mu.Lock()
	sources := m.sources
	doc := m.documents[p.Boundary.Source.Path]
	if m.analysisErrorLocked() != nil || m.projectWatchUnreliable && m.projects[key].Root != "" || owner == nil || m.states[key] != owner || doc == nil || doc.source != p.Boundary.Source {
		m.mu.Unlock()
		return
	}
	text := doc.text // immutable send-intent string, not another source export
	m.mu.Unlock()
	if sources == nil {
		return
	}
	// A report bound to the sent text, by version or by arrival, must fit it.
	bound := p.Arrival && p.ReportedVersion == nil || p.ReportedVersion != nil && *p.ReportedVersion == p.WireVersion
	validSource := !bound || validDiagnosticSource(text, p.Diagnostics)
	sources.Hold(func(identity DocumentIdentity) {
		m.mu.Lock()
		defer m.mu.Unlock()
		m.adjudicateDiagnosticsLocked(sources, identity, key, owner, p, validSource)
	})
}

// clonePublication returns a copy that shares no slices or pointers with p.
func clonePublication(p insight.DiagnosticPublication) *insight.DiagnosticPublication {
	copy := p
	copy.Diagnostics = slices.Clone(p.Diagnostics)
	copy.Boundary.Context.UnknownInputs = slices.Clone(p.Boundary.Context.UnknownInputs)
	if p.ReportedVersion != nil {
		v := *p.ReportedVersion
		copy.ReportedVersion = &v
	}
	return &copy
}

// adjudicateDiagnosticsLocked runs under the document authority and then the
// manager lock, in that order.
func (m *Manager) adjudicateDiagnosticsLocked(sources Sources, identity DocumentIdentity, key string, owner *lspClientState, p insight.DiagnosticPublication, validSource bool) {
	store := sources.Facts()
	if store == nil {
		return
	}
	path := p.Boundary.Source.Path
	doc := m.documents[path]
	if m.states[key] != owner || owner.closing || owner.stopped || owner.teardownErr != nil ||
		m.analysisErrorLocked() != nil || m.projectWatchUnreliable && m.projects[key].Root != "" || m.paused || m.closed || doc == nil || doc.key != key || doc.source != p.Boundary.Source ||
		!m.diagnosticBoundaryLocked(doc, owner).Equal(p.Boundary) {
		return
	}
	if p.Boundary.Source.Kind == "canonical" {
		if current, ok := identity(p.Boundary.Source.DocumentID); !ok || current != p.Boundary.Source {
			return
		}
	}
	if doc.syncPending {
		if doc.pendingPublication == nil || p.Sequence > doc.pendingPublication.Sequence {
			doc.pendingPublication = clonePublication(p)
		}
		return
	}
	if !doc.opened || doc.wireVersion != p.WireVersion || !doc.boundary.Equal(p.Boundary) {
		return
	}
	if !validSource {
		_ = store.Invalidate(doc.source.DocumentID, "Diagnostic source range is outside the synchronized source or splits a UTF-16 surrogate.")
		// The server's copy of the text no longer matches the editor's; send
		// it whole again. csharp-ls once merged a disk read with an edit and
		// reported a name that is not in the file.
		m.askAgainLocked(path, doc)
		m.bumpVersionLocked()
		return
	}
	p.Diagnostics = owner.normalizeDiagnosticSites(p.Diagnostics)
	if doc.diskView && m.checkPaths[path] && !m.projectPublicationFitsLocked(p) {
		p.Diagnostics, p.Limited, p.Detail = nil, true, "The diagnostic store is full. Closed-file coverage is limited."
	}
	_, err := store.Publish(p)
	if errors.Is(err, facts.ErrSequence) {
		return // Await re-observes the same callback, not a new product fact.
	}
	if err != nil && !errors.Is(err, facts.ErrLimit) {
		if errors.Is(err, facts.ErrInvalid) {
			_ = store.Invalidate(doc.source.DocumentID, "Malformed diagnostic publication rejected.")
			m.bumpVersionLocked()
		}
		return
	}
	if err == nil {
		doc.askedAgain = false
	}
	if err == nil && !p.Limited {
		m.dropCheckResultLocked(path)
	}
	if errors.Is(err, facts.ErrLimit) {
		m.summary.note(err.Error())
	}
	m.bumpVersionLocked()
}

// Only requested endpoints are retained. Walk source once off authority locks;
// never allocate an index for every newline in a potentially large document.
func validDiagnosticSource(text string, diagnostics []insight.LSPDiagnostic) bool {
	type point struct{ line, column int }
	points := make([]point, 0, 2*len(diagnostics))
	for _, d := range diagnostics {
		if d.Line < 0 || d.Col < 0 || d.EndLine < d.Line || d.EndCol < 0 ||
			d.Line == d.EndLine && d.EndCol < d.Col {
			return false
		}
		points = append(points, point{d.Line, d.Col}, point{d.EndLine, d.EndCol})
	}
	sort.Slice(points, func(i, j int) bool {
		return points[i].line < points[j].line || points[i].line == points[j].line && points[i].column < points[j].column
	})
	currentLine := 0
	for len(points) > 0 {
		for currentLine < points[0].line {
			_, rest, ok := strings.Cut(text, "\n")
			if !ok {
				return false
			}
			text = rest
			currentLine++
		}
		line, rest, more := strings.Cut(text, "\n")
		line = strings.TrimSuffix(line, "\r")
		units := 0
		for _, r := range line {
			for len(points) > 0 && points[0] == (point{currentLine, units}) {
				points = points[1:]
			}
			units += utf16.RuneLen(r)
			if len(points) > 0 && points[0].line == currentLine && points[0].column < units {
				return false
			}
		}
		for len(points) > 0 && points[0] == (point{currentLine, units}) {
			points = points[1:]
		}
		if len(points) > 0 && (points[0].line == currentLine || !more) {
			return false
		}
		text = rest
		currentLine++
	}
	return true
}

func (m *Manager) probeDiagnosticFacts(source insight.Source) (insight.Diagnostics, error) {
	m.mu.Lock()
	sources := m.sources
	m.mu.Unlock()
	if sources == nil {
		return insight.Diagnostics{}, document.ErrOwner
	}
	store := sources.Facts()
	if store == nil {
		return insight.Diagnostics{}, document.ErrOwner
	}
	answer, ok := store.Snapshot(source.DocumentID)
	if !ok || answer.ID == "" || answer.Boundary.Source != source || answer.State == insight.Stale {
		return answer, fmt.Errorf("no diagnostic publication for the requested immutable source")
	}
	return answer, nil
}
