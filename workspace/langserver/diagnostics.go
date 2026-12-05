package langserver

import (
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"unicode/utf16"

	"crude/insight/facts"
	"crude/internal/fileuri"
	"crude/types/insight"
	"crude/workspace/document"
)

// DiagnosticCursor returns the store identity and version for the diagnostic projection.
func (m *Manager) DiagnosticCursor() (string, uint64) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.facts() == nil {
		return "", m.version
	}
	return m.sources.Generation(), m.facts().Version()
}

// AllDiagnostics returns every document diagnostic, or nil without an insight source.
func (m *Manager) AllDiagnostics() map[string]insight.Diagnostics {
	m.mu.Lock()
	sources := m.sources
	m.mu.Unlock()
	if sources == nil || sources.Facts() == nil {
		return nil
	}
	return diagnosticsByPath(sources.Facts())
}

// FileDiagnostics returns the diagnostics of one file.
func (m *Manager) FileDiagnostics(path string) (insight.Diagnostics, bool) {
	m.mu.Lock()
	sources := m.sources
	m.mu.Unlock()
	if sources == nil || sources.Facts() == nil {
		return insight.Diagnostics{}, false
	}
	return sources.Facts().SnapshotPath(filepath.Clean(path))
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
	validSource := p.ReportedVersion == nil || *p.ReportedVersion != p.WireVersion ||
		validDiagnosticSource(text, p.Diagnostics)
	sources.Hold(func(identity DocumentIdentity) {
		m.mu.Lock()
		defer m.mu.Unlock()
		m.adjudicateDiagnosticsLocked(sources, identity, key, owner, p, validSource)
	})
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
			copy := p
			copy.Diagnostics = slices.Clone(p.Diagnostics)
			copy.Boundary.Context.UnknownInputs = slices.Clone(p.Boundary.Context.UnknownInputs)
			if p.ReportedVersion != nil {
				v := *p.ReportedVersion
				copy.ReportedVersion = &v
			}
			doc.pendingPublication = &copy
		}
		return
	}
	if !doc.opened || doc.wireVersion != p.WireVersion || !doc.boundary.Equal(p.Boundary) {
		return
	}
	if !validSource {
		_ = store.Invalidate(doc.source.DocumentID, "Diagnostic source range is outside the synchronized source or splits a UTF-16 surrogate.")
		m.bumpVersionLocked()
		return
	}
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
