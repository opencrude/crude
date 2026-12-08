package langserver

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"sync"

	"crude/internal/fileuri"
	"crude/lsp/lspclient"
	"crude/types/insight"
	"crude/types/setting"
	"crude/workspace/document"
)

// ErrStopped reports that the human stopped language servers; agent
// requests never restart them behind that decision.
var ErrStopped = errors.New("language servers were stopped from the Code Intelligence controls; start them there to use code intelligence")

// probe borrows a language-server view of path for one agent request. The
// editor's live buffer is used when the file is open there; otherwise the disk
// text is sent and the view is released afterwards. Agent probes are admitted
// independently of the editor's own enable switch (the session decides), but
// never while the human has stopped language servers.
type lspProbe struct {
	path       string
	doc        *lspDocument
	source     SourceLease
	generation uint64
	gate       func(setting.LSP) bool
	view       insight.LSPProbeView
}

func (m *Manager) probe(ctx context.Context, path string, gate func(setting.LSP) bool, gateName string, fn func(context.Context, lspclient.Client, string, insight.LSPProbeView) error) (insight.LSPProbeView, error) {
	probe, err := m.acquireProbe(ctx, path, gate, gateName)
	if err != nil {
		return insight.LSPProbeView{}, err
	}
	defer m.releasePreparedProbe(probe)
	return probe.view, m.runProbe(ctx, probe, fn)
}

func (m *Manager) releasePreparedProbe(probe *lspProbe) {
	m.releaseProbe(probe.path, probe.doc)
	probe.source.Release()
}

func (m *Manager) acquireProbe(ctx context.Context, path string, gate func(setting.LSP) bool, gateName string) (*lspProbe, error) {
	path = filepath.Clean(path)
	m.mu.Lock()
	if !filepath.IsAbs(path) {
		path = filepath.Join(m.workspaceRoot, path)
	}
	if m.closed {
		m.mu.Unlock()
		return nil, context.Canceled
	}
	if m.paused {
		m.mu.Unlock()
		return nil, ErrStopped
	}
	if err := m.analysisErrorLocked(); err != nil {
		m.mu.Unlock()
		return nil, err
	}
	if gate != nil && !gate(m.settings) {
		m.mu.Unlock()
		return nil, fmt.Errorf("%s is turned off in Code Intelligence settings", gateName)
	}
	spec, ok := m.resolveServerLocked(path)
	limit := m.settings.MaxDocumentBytes
	sources := m.sources
	generation := m.settingsGeneration
	m.mu.Unlock()
	if !ok {
		return nil, fmt.Errorf("no enabled language server handles %s files", languageLabel(path))
	}
	if sources == nil {
		return nil, errors.New("the workspace cannot read the file for analysis; reopen the workspace and try again")
	}
	source, err := sources.AcquireSource(ctx, path)
	if err != nil {
		return nil, err
	}
	retained := false
	defer func() {
		if !retained {
			source.Release()
		}
	}()
	snapshot, ref := source.Snapshot(), source.Ref()
	if limit > 0 && len(snapshot.Text) > limit {
		return nil, fmt.Errorf("%s is above the %d-byte language server document limit", path, limit)
	}

	// Respect the same document -> producer lock order as canonical mutation.
	// A source acquired before an edit must never roll back its newer send intent.
	var prepared *lspProbe
	err = source.Hold(func() error {
		m.mu.Lock()
		defer m.mu.Unlock()
		if m.closed || m.paused || generation != m.settingsGeneration || m.analysisErrorLocked() != nil ||
			gate != nil && !gate(m.settings) {
			return errors.New("language server access changed; check Code Intelligence settings and try again")
		}
		prepared = m.prepareProbeLocked(path, spec, snapshot, ref, generation, gate, source)
		return nil
	})
	if err != nil {
		return nil, err
	}
	retained = true
	return prepared, nil
}

// prepareProbeLocked attaches the leased source to the manager's view of path
// and counts one probe holder. The caller holds the document authority and m.mu.
func (m *Manager) prepareProbeLocked(path string, spec setting.LSPServerSpec, snapshot document.Snapshot, ref insight.Source, generation uint64, gate func(setting.LSP) bool, source SourceLease) *lspProbe {
	doc := m.documents[path]
	onDisk := !snapshot.Dirty && !snapshot.Conflict && snapshot.DiskExists
	if doc == nil {
		doc = &lspDocument{text: string(snapshot.Text), source: ref, revision: 1, diskView: onDisk}
		m.dropCheckResultLocked(path)
		m.documents[path] = doc
		// Keep the previous path status until the borrowed view has an
		// answer. An unanswered view must not make a problem look fixed.
		if !onDisk {
			m.removeProjectFactsLocked(func(b insight.Boundary) bool { return b.Source.Path == path })
		}
		// A view of the file as it is on disk shows the server nothing new, so
		// the other views keep their results and need not be sent again.
		if !onDisk {
			m.advancePathContextLocked(path, "Analysis source view opened; dependent context needs reanalysis.")
		}
	} else if doc.text != string(snapshot.Text) || doc.source != ref {
		doc.text = string(snapshot.Text)
		doc.source = ref
		doc.revision++
		doc.diskView = false
		m.advancePathContextLocked(path, "Requested analysis source changed.")
	}
	view := insight.LSPProbeView{BufferDiffers: snapshot.Dirty || snapshot.Conflict || !snapshot.DiskExists,
		Server: spec.Command, Source: ref, SourceText: string(snapshot.Text)}
	doc.probes++
	m.signalLocked()
	return &lspProbe{path: path, doc: doc, source: source, generation: generation, gate: gate, view: view}
}

// errProbeStateChanged means that the server got the file again while the
// request waited, for example after a change elsewhere in the project. The
// request itself did not fail.
var errProbeStateChanged = errors.New("the file or language server state changed during the request; run the request again")

func (m *Manager) runProbe(ctx context.Context, probe *lspProbe, fn func(context.Context, lspclient.Client, string, insight.LSPProbeView) error) error {
	path, doc, generation := probe.path, probe.doc, probe.generation
	source, gate, view := probe.source, probe.gate, probe.view
	ref := source.Ref()

	client, err := m.awaitProbeClient(ctx, path, doc, generation)
	if err != nil {
		return err
	}
	m.mu.Lock()
	boundary := doc.boundary
	admitted := generation == m.settingsGeneration && m.analysisErrorLocked() == nil && !m.closed && !m.paused &&
		(gate == nil || gate(m.settings))
	m.mu.Unlock()
	if !admitted {
		return errors.New("language server access changed; check Code Intelligence settings and try again")
	}
	if err := fn(ctx, client, path, view); err != nil {
		return err
	}
	if err := source.Validate(ctx); err != nil {
		return err
	}
	// Canonical source and producer are adjudicated in one authority ordering.
	// An edit between an unlocked source check and the producer check must not
	// make an older answer escape as the just-observed source.
	current := false
	if err := source.Hold(func() error {
		m.mu.Lock()
		defer m.mu.Unlock()
		current = generation == m.settingsGeneration && m.analysisErrorLocked() == nil &&
			(gate == nil || gate(m.settings)) &&
			m.documents[path] == doc && doc.source == ref && !m.paused && !m.closed &&
			doc.opened && doc.syncedContext == m.producerContextLocked(doc.key) && boundary.Equal(doc.boundary) &&
			m.states[doc.key] != nil && m.states[doc.key].client == client && !m.states[doc.key].closing &&
			!m.states[doc.key].stopped && m.states[doc.key].status == insight.LSPConnected
		return nil
	}); err != nil {
		return err
	}
	if !current {
		return errProbeStateChanged
	}
	return nil
}

func languageLabel(path string) string {
	if ext := filepath.Ext(path); ext != "" {
		return ext
	}
	return filepath.Base(path)
}

// awaitProbeClient waits for the document's server to connect and receive the
// current text. Failures that need a human (missing binary, stopped server,
// server limit) are returned at once instead of waiting out the deadline.
func (m *Manager) awaitProbeClient(ctx context.Context, path string, doc *lspDocument, generation uint64) (lspclient.Client, error) {
	for {
		m.mu.Lock()
		if m.documents[path] != doc || m.closed || generation != m.settingsGeneration {
			m.mu.Unlock()
			return nil, errors.New("the language service was reconfigured during the request; retry")
		}
		if m.paused {
			m.mu.Unlock()
			return nil, ErrStopped
		}
		if err := m.analysisErrorLocked(); err != nil {
			m.mu.Unlock()
			return nil, err
		}
		state := m.states[doc.key]
		changed := m.stateChanged
		switch {
		case state == nil:
		case state.stopped:
			m.mu.Unlock()
			return nil, fmt.Errorf("%s was stopped from the Language Servers list", state.cmd)
		case state.status == insight.LSPFailed:
			err := errors.New(state.err)
			m.mu.Unlock()
			return nil, err
		case doc.opened && doc.unsentRevision == doc.revision:
			m.mu.Unlock()
			return nil, errors.New("the language server does not accept changed document text")
		case state.waiting:
			err := errors.New(state.err)
			m.mu.Unlock()
			return nil, err
		case state.status == insight.LSPConnected && state.client != nil && !state.closing && doc.opened && doc.syncedRevision == doc.revision && doc.syncedContext == m.producerContextLocked(doc.key):
			client := state.client
			m.mu.Unlock()
			return client, nil
		}
		m.mu.Unlock()
		select {
		case <-ctx.Done():
			return nil, fmt.Errorf("the language server was not ready before the request ended: %w", ctx.Err())
		case <-changed:
		}
	}
}

func (m *Manager) releaseProbe(path string, doc *lspDocument) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.releaseProbeLocked(path, doc, false)
}

func (m *Manager) releaseProbeLocked(path string, doc *lspDocument, verifiedDiskCheck bool) {
	doc.probes--
	if m.documents[path] != doc || doc.probes > 0 {
		return
	}
	if !doc.editor {
		m.dropDocumentLocked(path, doc, verifiedDiskCheck)
		return
	}
	if m.wantedLocked(doc) {
		if doc.diagnosticReopenReady() {
			m.signalLocked()
		}
		return
	}
	// The editor holds the file but its own language features are off: close
	// the server view the probe opened so the server can go idle.
	if state := m.states[doc.key]; doc.opened && state != nil && state.client != nil && !state.closing {
		m.closedDocuments = append(m.closedDocuments, lspClosedDocument{path, state.client})
	}
	doc.key, doc.opened, doc.syncedRevision = "", false, 0
	m.advancePathContextLocked(path, "Borrowed producer view released; retained facts are stale.")
	m.recomputeActiveStatusLocked()
	m.signalLocked()
}

// ProbeDiagnostics returns the server's diagnostics for path once analysis has
// settled. settled=false means no accepted result was available before the
// request ended; the list may be incomplete.
func (m *Manager) ProbeDiagnostics(ctx context.Context, path string) (answer insight.Diagnostics, settled bool, view insight.LSPProbeView, err error) {
	view, err = m.probe(ctx, path, func(s setting.LSP) bool { return s.Diagnostics }, "Diagnostics", func(ctx context.Context, client lspclient.Client, path string, view insight.LSPProbeView) error {
		answer, settled = m.awaitProbeDiagnostics(ctx, client, path, view)
		return nil
	})
	if err != nil {
		answer, settled = insight.Diagnostics{}, false
	}
	return answer, settled, view, err
}

// ProbeDiagnosticsBatch registers all borrowed views before collecting results
// and releases them only after every read joins. Opening or closing one file
// must not invalidate another file in the same request. Actual source, settings,
// context and producer changes still pass through the ordinary probe checks.
func (m *Manager) ProbeDiagnosticsBatch(ctx context.Context, paths []string) []insight.LSPDiagnosticsResult {
	results := make([]insight.LSPDiagnosticsResult, len(paths))
	probes := make([]*lspProbe, len(paths))
	originals := make([]int, len(paths))
	seen := make(map[string]int, len(paths))
	m.mu.Lock()
	root := m.workspaceRoot
	m.mu.Unlock()
	defer func() {
		for _, probe := range probes {
			if probe != nil {
				m.releasePreparedProbe(probe)
			}
		}
	}()
	for i, path := range paths {
		if !filepath.IsAbs(path) {
			path = filepath.Join(root, path)
		}
		path = filepath.Clean(path)
		if original, ok := seen[path]; ok {
			originals[i] = original
			continue
		}
		seen[path], originals[i] = i, i
		probe, err := m.acquireProbe(ctx, path, func(s setting.LSP) bool { return s.Diagnostics }, "Diagnostics")
		if err != nil {
			results[i].Error = err.Error()
			continue
		}
		probes[i], results[i].View = probe, probe.view
	}
	var wg sync.WaitGroup
	for i, probe := range probes {
		if probe == nil {
			continue
		}
		wg.Go(func() {
			err := m.runProbe(ctx, probe, func(ctx context.Context, client lspclient.Client, path string, view insight.LSPProbeView) error {
				results[i].Diagnostics, results[i].Settled = m.awaitProbeDiagnostics(ctx, client, path, view)
				return nil
			})
			if err != nil {
				results[i].Diagnostics, results[i].Settled, results[i].Error = insight.Diagnostics{}, false, err.Error()
			}
		})
	}
	wg.Wait()
	for i, original := range originals {
		if original != i {
			results[i] = results[original]
		}
	}
	return results
}

func (m *Manager) awaitProbeDiagnostics(ctx context.Context, client lspclient.Client, path string, view insight.LSPProbeView) (insight.Diagnostics, bool) {
	publication, quiet := client.AwaitDiagnostics(ctx, path)
	m.mu.Lock()
	doc := m.documents[path]
	var key string
	var state *lspClientState
	if doc != nil {
		key, state = doc.key, m.states[doc.key]
	}
	m.mu.Unlock()
	if publication.Sequence != 0 && state != nil {
		m.receiveDiagnostics(key, state, publication)
	}
	answer, _ := m.probeDiagnosticFacts(view.Source)
	return answer, quiet && answer.ID != ""
}

// ProbeHover returns the hover text of a position and the view it came from.
func (m *Manager) ProbeHover(ctx context.Context, path string, position insight.LSPSourcePosition) (text string, view insight.LSPProbeView, err error) {
	view, err = m.probe(ctx, path, func(s setting.LSP) bool { return s.Hover }, "Hover", func(ctx context.Context, client lspclient.Client, path string, view insight.LSPProbeView) error {
		line, col, err := position.Resolve(view.SourceText)
		if err != nil {
			return err
		}
		hover, hoverErr := client.RequestHover(ctx, path, line, col)
		text = hover.Text
		return hoverErr
	})
	if err != nil {
		text = ""
	}
	return text, view, err
}

// ProbeSymbols returns the document symbols and the view they came from.
func (m *Manager) ProbeSymbols(ctx context.Context, path string) (symbols []insight.LSPSymbol, view insight.LSPProbeView, err error) {
	view, err = m.probe(ctx, path, func(s setting.LSP) bool { return s.Outline }, "Document outline", func(ctx context.Context, client lspclient.Client, path string, _ insight.LSPProbeView) error {
		symbols = client.RequestDocumentSymbols(ctx, path)
		return nil
	})
	if err != nil {
		symbols = nil
	}
	return symbols, view, err
}

// EditorEnabled reports the workspace's own LSP switch, which a session's
// code intelligence follows unless the session overrides it.
func (m *Manager) EditorEnabled() bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.analysisErrorLocked() == nil && m.settings.Enabled
}

// ServesWarm reports whether a connected server already holds path's language
// and root, so an automatic post-edit check never cold-starts a server.
func (m *Manager) ServesWarm(path string) bool {
	path = filepath.Clean(path)
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.paused || m.closed || m.analysisErrorLocked() != nil || !m.settings.Diagnostics {
		return false
	}
	spec, ok := m.resolveServerLocked(path)
	if !ok {
		return false
	}
	for _, state := range m.states {
		root, err := fileuri.ToPath(state.rootURI)
		if err == nil && state.status == insight.LSPConnected && state.client != nil && !state.closing && !state.stopped &&
			state.cmd == spec.Command && pathWithin(root, path) {
			return true
		}
	}
	return false
}
