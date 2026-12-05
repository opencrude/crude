package langserver

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"slices"

	"crude/lsp/lspclient"
	"crude/lsp/lspnav"
	"crude/types/insight"
	"crude/types/setting"
)

func navigationGate(kind string) (func(setting.LSP) bool, error) {
	switch kind {
	case insight.LSPNavigationDefinition, insight.LSPNavigationTypeDefinition, insight.LSPNavigationImplementation:
		return func(s setting.LSP) bool { return s.Definition }, nil
	case insight.LSPNavigationReferences:
		return func(s setting.LSP) bool { return s.References }, nil
	default:
		return nil, errors.New("unknown navigation kind")
	}
}

// RequestNavigation uses the existing synchronized producer. Definition-family
// and reference preferences remain separate; an editor-off probe is admitted by
// probe(), never by silently enabling the editor's master switch.
func (m *Manager) RequestNavigation(ctx context.Context, path, kind string, line, col int, includeDeclaration bool) (insight.LSPNavigation, error) {
	gate, err := navigationGate(kind)
	if err != nil {
		return insight.LSPNavigation{}, err
	}
	if !m.featureOn(gate) {
		return insight.LSPNavigation{}, errors.New("navigation is off or blocked in Code Intelligence settings")
	}
	return m.navigationRequest(ctx, path, kind, line, col, includeDeclaration)
}

func (m *Manager) navigationRequest(ctx context.Context, path, kind string, line, col int, includeDeclaration bool) (insight.LSPNavigation, error) {
	ctx, stop := context.WithTimeout(ctx, ManualRequestTimeout)
	defer stop()
	gate, err := navigationGate(kind)
	if err != nil {
		return insight.LSPNavigation{}, err
	}
	if includeDeclaration && kind != insight.LSPNavigationReferences {
		return insight.LSPNavigation{}, errors.New("includeDeclaration applies only to references")
	}
	if err := ctx.Err(); err != nil {
		return insight.LSPNavigation{}, err
	}
	var out insight.LSPNavigation
	err = m.trackInflight(func() error {
		if err := m.awaitSynchronized(ctx, path); err != nil {
			return err
		}
		client, requestCtx, valid, cancel := m.requestClientWithin(ctx, path, ManualRequestTimeout)
		defer cancel()
		if client == nil {
			return errors.New("navigation needs a synchronized language server")
		}
		m.mu.Lock()
		doc := m.documents[filepath.Clean(path)]
		var boundary insight.Boundary
		wire, text := 0, ""
		root := m.workspaceRoot
		if doc != nil && doc.opened && !doc.syncPending && gate(m.settings) {
			boundary, wire, text = doc.boundary, doc.wireVersion, doc.text
			boundary.Context.UnknownInputs = slices.Clone(boundary.Context.UnknownInputs)
		}
		m.mu.Unlock()
		check, err := m.NavigationFence(boundary, wire, kind)
		if err != nil {
			return err
		}
		if err := lspnav.ValidatePosition(text, line, col); err != nil {
			return err
		}
		response, callErr := client.RequestNavigation(requestCtx, path, kind, line, col, includeDeclaration)
		if err := requestCtx.Err(); err != nil {
			return err
		}
		if !valid() {
			return errors.New("navigation source or provider changed during the request")
		}
		if err := check(); err != nil {
			return err
		}
		if callErr != nil {
			return callErr
		}
		if response.Kind != kind || response.WireVersion != wire {
			return errors.New("navigation response lost its original kind or synchronized wire source")
		}
		response.Boundary = boundary
		result, err := lspnav.Normalize(root, text, response, line, col, includeDeclaration)
		if err != nil {
			return err
		}
		if err := check(); err != nil {
			return err
		}
		out = result
		return requestCtx.Err()
	})
	if err != nil {
		return insight.LSPNavigation{}, err
	}
	return out, nil
}

// NavigationFence is memory-only and safe under DocumentService.mu. A target
// selection may observe current bytes only while its invoking source, producer,
// feature preference and context still identify the original answer.
func (m *Manager) NavigationFence(boundary insight.Boundary, wire int, kind string) (func() error, error) {
	gate, err := navigationGate(kind)
	if err != nil {
		return nil, err
	}
	return m.semanticFence(boundary, wire, gate, "navigation")
}

// semanticFence is the shared exact-source, producer and policy lifetime guard.
func (m *Manager) semanticFence(boundary insight.Boundary, wire int, gate func(setting.LSP) bool, operation string) (func() error, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	doc := m.documents[filepath.Clean(boundary.Source.Path)]
	if doc == nil || wire <= 0 || boundary.Source.DocumentID == "" {
		return nil, fmt.Errorf("%s source is not synchronized", operation)
	}
	state := m.states[doc.key]
	if state == nil || state.client == nil {
		return nil, fmt.Errorf("%s provider is unavailable", operation)
	}
	client, generation := state.client, m.settingsGeneration
	current := func() bool {
		return !m.closed && !m.paused && m.analysisErrorLocked() == nil && gate(m.settings) &&
			m.settingsGeneration == generation && m.producerContextLocked(doc.key) == boundary.Context.Generation &&
			m.documents[filepath.Clean(boundary.Source.Path)] == doc && doc.opened && !doc.syncPending &&
			doc.wireVersion == wire && doc.boundary.Equal(boundary) &&
			m.states[doc.key] == state && state.client == client && state.status == insight.LSPConnected &&
			!state.closing && !state.stopped && state.teardownErr == nil
	}
	if !current() {
		return nil, fmt.Errorf("%s source, provider or context is no longer synchronized", operation)
	}
	return func() error {
		m.mu.Lock()
		defer m.mu.Unlock()
		if !current() {
			return fmt.Errorf("%s source, provider or context changed; request it again", operation)
		}
		return nil
	}, nil
}

// ProbeNavigation shares the same protocol, normalization and negative-result
// fencing as the editor. Probe() owns source acquisition, Trust and lifetime.
func (m *Manager) ProbeNavigation(ctx context.Context, path, kind string, position insight.LSPSourcePosition, includeDeclaration bool) (result insight.LSPNavigation, view insight.LSPProbeView, err error) {
	gate, err := navigationGate(kind)
	if err != nil {
		return result, view, err
	}
	view, err = m.probe(ctx, path, gate, "Navigation", func(ctx context.Context, _ lspclient.Client, path string, view insight.LSPProbeView) error {
		line, col, err := position.Resolve(view.SourceText)
		if err != nil {
			return err
		}
		result, err = m.navigationRequest(ctx, path, kind, line, col, includeDeclaration)
		return err
	})
	if err != nil {
		return insight.LSPNavigation{}, view, err
	}
	return result, view, nil
}
