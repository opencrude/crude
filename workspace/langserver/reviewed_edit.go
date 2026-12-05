package langserver

import (
	"errors"
	"fmt"
	"path/filepath"
	"slices"

	"crude/lsp/lspedit"
	"crude/types/insight"
)

type reviewedLSPSource struct {
	path     string
	document *lspDocument
	boundary insight.Boundary
	wire     int
}

// ReviewedEditFence captures the memory identities that must match before a reviewed edit is applied.
//
// Captures only memory identities. Callers may use the returned fence while
// holding DocumentService.mu; it never acquires documents or performs I/O.
func (m *Manager) ReviewedEditFence(boundary insight.Boundary, wireVersion int, targets []lspedit.DocumentEdit) (func() error, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	main := m.documents[filepath.Clean(boundary.Source.Path)]
	if main == nil || !main.opened || main.syncPending || main.wireVersion != wireVersion ||
		!main.boundary.Equal(boundary) || main.boundary.Context.Generation != m.producerContextLocked(main.key) {
		return nil, errors.New("reviewed edit source/provider/context is no longer synchronized")
	}
	state := m.states[main.key]
	if state == nil || state.client == nil || state.closing || state.stopped || state.teardownErr != nil {
		return nil, errors.New("reviewed edit provider is no longer available")
	}
	client, settingsGeneration, contextGeneration := state.client, m.settingsGeneration, m.producerContextLocked(main.key)
	capture := func(path string, doc *lspDocument) reviewedLSPSource {
		boundary := doc.boundary
		boundary.Context.UnknownInputs = slices.Clone(boundary.Context.UnknownInputs)
		return reviewedLSPSource{path, doc, boundary, doc.wireVersion}
	}
	sources := []reviewedLSPSource{capture(boundary.Source.Path, main)}
	for _, target := range targets {
		path, err := lspedit.TargetPath(m.workspaceRoot, target.URI)
		if err != nil {
			return nil, err
		}
		if !target.Versioned || target.Version == nil {
			continue
		}
		doc := m.documents[path]
		if doc == nil || !doc.opened || doc.syncPending || doc.key != main.key ||
			doc.wireVersion != int(*target.Version) || doc.wireVersion <= 0 ||
			doc.boundary.Producer != boundary.Producer || doc.boundary.Context.Generation != contextGeneration {
			return nil, fmt.Errorf("reviewed target does not match its exact provider wire version")
		}
		sources = append(sources, capture(path, doc))
	}
	return func() error {
		m.mu.Lock()
		defer m.mu.Unlock()
		currentState := m.states[main.key]
		if m.closed || m.paused || m.settingsGeneration != settingsGeneration || m.producerContextLocked(main.key) != contextGeneration ||
			currentState != state || state.client != client || state.closing || state.stopped || state.teardownErr != nil {
			return errors.New("reviewed edit provider or semantic context changed")
		}
		for _, source := range sources {
			doc := m.documents[filepath.Clean(source.path)]
			if doc != source.document || !doc.opened || doc.syncPending || doc.wireVersion != source.wire ||
				!doc.boundary.Equal(source.boundary) {
				return errors.New("reviewed edit synchronized source changed")
			}
		}
		return nil
	}, nil
}
