package langserver

import (
	"context"
	"errors"

	"crude/insight/facts"
	"crude/internal/fileuri"
	"crude/lsp/lspclient"
	"crude/types/insight"
	"crude/workspace/document"
)

// checkDiskDiagnostics uses the same scheduler, source authority and facts
// store as a borrowed view, without changing the server's open-file set.
func (m *Manager) checkDiskDiagnostics(ctx context.Context, g *analysisGroup, path, language string) error {
	m.mu.Lock()
	state := m.states[g.key]
	if state == nil || state.status != insight.LSPConnected || state.closing || m.documents[path] != nil {
		m.mu.Unlock()
		return errProbeStateChanged
	}
	connection := state.client
	client, ok := connection.(lspclient.DiskDiagnosticClient)
	sources, inventory, limit := m.sources, m.inventory, m.settings.MaxDocumentBytes
	contextGeneration := m.producerContextLocked(g.key)
	m.mu.Unlock()
	if !ok {
		return lspclient.ErrDiskDiagnosticsUnavailable
	}
	source, err := sources.AcquireSource(ctx, path)
	if err != nil {
		return err
	}
	defer source.Release()
	if source.Ref().Kind != insight.SourceDisk {
		return nil // the canonical view owns this file
	}
	if len(source.Snapshot().Text) > limit {
		return document.ErrLimit
	}
	p, err := client.PullDiskDiagnostics(ctx, path, language)
	if errors.Is(err, context.Canceled) && ctx.Err() == nil {
		return errProbeStateChanged
	}
	if err != nil {
		return err
	}
	if p.Limited {
		return facts.ErrLimit
	}
	if err := source.Validate(ctx); err != nil {
		return err
	}
	root, err := fileuri.ToPath(g.rootURI)
	if err != nil {
		return err
	}
	return source.Hold(func() error {
		m.mu.Lock()
		defer m.mu.Unlock()
		if ctx.Err() != nil || m.inventory != inventory || m.states[g.key] != state || state.client != connection ||
			state.closing || state.stopped || m.producerContextLocked(g.key) != contextGeneration ||
			!m.projectCheckAllowedLocked() || m.diskPullLanguageLocked(path, g.key) != language || !m.checkNeededLocked(path, g.key) {
			return errProbeStateChanged
		}
		if len(p.Diagnostics) == 0 {
			m.removeProjectFactsLocked(func(b insight.Boundary) bool { return b.Source.Path == path && b.Context.ID == g.key })
			m.rememberProjectCheckLocked(path, state.cmd, g.key, "")
			m.notePullContextLocked(path, contextGeneration)
			return nil
		}
		if err := m.publishProjectFactLocked(g.key, state, root, path, checkedFactPrefix, p); err != nil {
			return err
		}
		m.notePullContextLocked(path, contextGeneration)
		return nil
	})
}

// notePullContextLocked records the server context of a file's accepted disk
// result (see receiveUnopenedDiagnostics).
func (m *Manager) notePullContextLocked(path string, context uint64) {
	if m.pullContext == nil {
		m.pullContext = make(map[string]uint64)
	}
	m.pullContext[path] = context
}
