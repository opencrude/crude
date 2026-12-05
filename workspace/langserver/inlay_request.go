package langserver

import (
	"bytes"
	"context"
	"errors"
	"path/filepath"
	"slices"

	"crude/lsp/lspclient"
	"crude/types/insight"
	"crude/types/setting"
)

func inlayHintsEnabled(s setting.LSP) bool { return s.InlayHints }

// InlayHintsState is a constant-size view gate. Its epoch revokes prior evidence
// across disable/re-enable, without restarting the producer or restamping facts.
func (m *Manager) InlayHintsState() (bool, uint64) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return !m.closed && !m.paused && m.analysisErrorLocked() == nil && m.settings.Enabled && m.settings.InlayHints, m.inlayGeneration
}

// inlayRequest borrows only the existing synchronized producer. No request,
// including tooltip-only resolve, starts a second server or trusts an
// adapter-authored Boundary. Negative answers cross the identical fences.
func (m *Manager) inlayRequest(ctx context.Context, path string, call func(context.Context, lspclient.Client, insight.Boundary, int) (insight.LSPInlayResponse, error)) (insight.LSPInlayResponse, error) {
	if err := ctx.Err(); err != nil {
		return insight.LSPInlayResponse{}, err
	}
	if !m.featureOn(inlayHintsEnabled) {
		return insight.LSPInlayResponse{}, errors.New("inlay hints are off or blocked in Code Intelligence settings")
	}
	var out insight.LSPInlayResponse
	err := m.trackInflight(func() error {
		client, requestCtx, valid, cancel := m.requestClient(ctx, path)
		defer cancel()
		if client == nil {
			return errors.New("inlay hints need a synchronized language server")
		}
		m.mu.Lock()
		doc := m.documents[filepath.Clean(path)]
		var boundary insight.Boundary
		wire := 0
		if doc != nil && doc.opened && !doc.syncPending {
			boundary, wire = doc.boundary, doc.wireVersion
			boundary.Context.UnknownInputs = slices.Clone(boundary.Context.UnknownInputs)
		}
		m.mu.Unlock()
		check, err := m.InlayFence(boundary, wire)
		if err != nil {
			return err
		}
		response, callErr := call(requestCtx, client, boundary, wire)
		if err := requestCtx.Err(); err != nil {
			return err
		}
		if !valid() {
			return errors.New("inlay source or provider changed during the request")
		}
		if err := check(); err != nil {
			return err
		}
		if callErr != nil {
			return callErr
		}
		if response.WireVersion != wire {
			return errors.New("inlay response lost its exact synchronized wire source")
		}
		response.Boundary = boundary
		response.JSON = bytes.Clone(response.JSON)
		out = response
		return nil
	})
	if err != nil {
		return insight.LSPInlayResponse{}, err
	}
	return out, nil
}

// RequestInlayHints asks the language server for the hints inside a range.
func (m *Manager) RequestInlayHints(ctx context.Context, path string, span insight.LSPInlayRange) (insight.LSPInlayResponse, error) {
	return m.inlayRequest(ctx, path, func(ctx context.Context, client lspclient.Client, _ insight.Boundary, _ int) (insight.LSPInlayResponse, error) {
		return client.RequestInlayHints(ctx, path, span)
	})
}

// ResolveInlayHint resolves one inlay hint only if its provider and source still match.
func (m *Manager) ResolveInlayHint(ctx context.Context, expected insight.Boundary, wire int, original []byte) (insight.LSPInlayResponse, error) {
	original = bytes.Clone(original)
	return m.inlayRequest(ctx, expected.Source.Path, func(ctx context.Context, client lspclient.Client, boundary insight.Boundary, version int) (insight.LSPInlayResponse, error) {
		if wire != version || !boundary.Equal(expected) {
			return insight.LSPInlayResponse{}, errors.New("the original inlay provider, source or context is no longer synchronized")
		}
		return client.ResolveInlayHint(ctx, expected.Source.Path, wire, original)
	})
}

// InlayFence is memory-only, safe under DocumentService.mu, and never a source
// reader. Settings/Trust, context, synchronized source and exact process instance
// all remain authoritative after a request has completed.
func (m *Manager) InlayFence(boundary insight.Boundary, wire int) (func() error, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	doc := m.documents[filepath.Clean(boundary.Source.Path)]
	if doc == nil || wire <= 0 || boundary.Source.DocumentID == "" || boundary.Source.Kind != "canonical" {
		return nil, errors.New("inlay source is not synchronized")
	}
	state := m.states[doc.key]
	if state == nil || state.client == nil {
		return nil, errors.New("inlay provider is unavailable")
	}
	client, settings, inlays := state.client, m.settingsGeneration, m.inlayGeneration
	current := func() bool {
		return !m.closed && !m.paused && m.analysisErrorLocked() == nil && m.settings.Enabled && m.settings.InlayHints &&
			m.settingsGeneration == settings && m.producerContextLocked(doc.key) == boundary.Context.Generation &&
			m.inlayGeneration == inlays &&
			m.documents[filepath.Clean(boundary.Source.Path)] == doc && doc.opened && !doc.syncPending &&
			doc.wireVersion == wire && doc.boundary.Equal(boundary) &&
			m.states[doc.key] == state && state.client == client && state.status == insight.LSPConnected &&
			!state.closing && !state.stopped && state.teardownErr == nil
	}
	if !current() {
		return nil, errors.New("inlay source, provider, settings or context is no longer synchronized")
	}
	return func() error {
		m.mu.Lock()
		defer m.mu.Unlock()
		if !current() {
			return errors.New("inlay source, provider, settings or context changed; request hints again")
		}
		return nil
	}, nil
}
