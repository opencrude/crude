package workspace

import (
	"context"
	"errors"

	"crude/lsp/lspnav"
	"crude/types/insight"
	"crude/workspace/document"
)

// RequestLSPHighlights is a passive read over acknowledged canonical source. The
// answer never becomes a selection, an edit or a save; it is presentation only.
func (w *Workspace) RequestLSPHighlights(ctx context.Context, owner document.Owner, source insight.Source, line, col int) (insight.LSPHighlights, error) {
	if w == nil || w.LiveDocuments == nil || w.LSPMgr == nil {
		return insight.LSPHighlights{}, errors.New("occurrence highlights require shared source and a language service")
	}
	if err := ctx.Err(); err != nil {
		return insight.LSPHighlights{}, err
	}
	s := w.LiveDocuments
	s.mu.Lock()
	text, err := s.readOnlyLSPSourceLocked(owner, source)
	if err == nil {
		err = lspnav.ValidatePosition(string(text), line, col)
	}
	s.mu.Unlock()
	if err != nil {
		return insight.LSPHighlights{}, err
	}
	result, err := w.LSPMgr.RequestDocumentHighlights(ctx, source.Path, line, col)
	if err != nil {
		return insight.LSPHighlights{}, err
	}
	if result.Boundary.Source != source {
		return insight.LSPHighlights{}, document.ErrRevision
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, err := s.readOnlyLSPSourceLocked(owner, source); err != nil {
		return insight.LSPHighlights{}, err
	}
	if _, err := w.LSPMgr.HighlightFence(result.Boundary, result.WireVersion); err != nil {
		return insight.LSPHighlights{}, err
	}
	if err := ctx.Err(); err != nil {
		return insight.LSPHighlights{}, err
	}
	return result, nil
}
