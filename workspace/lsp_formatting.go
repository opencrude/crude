package workspace

import (
	"context"
	"errors"
	"slices"

	"crude/types/insight"
	"crude/workspace/document"
)

// RequestSelectionFormatting formats an editor selection through the language server.
func (w *Workspace) RequestSelectionFormatting(ctx context.Context, owner document.Owner, in insight.LSPFormattingRequest) (insight.LSPFormattingResult, error) {
	if w == nil || w.LiveDocuments == nil || w.LSPMgr == nil {
		return insight.LSPFormattingResult{}, errors.New("selection formatting needs a language server")
	}
	in.Ranges = slices.Clone(in.Ranges)
	s := w.LiveDocuments
	s.mu.Lock()
	_, err := s.readOnlyLSPSourceLocked(owner, in.Source)
	s.mu.Unlock()
	if err != nil {
		return insight.LSPFormattingResult{}, err
	}
	out, err := w.LSPMgr.SelectionFormatting(ctx, in)
	if err != nil {
		return insight.LSPFormattingResult{}, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, err = s.readOnlyLSPSourceLocked(owner, in.Source); err != nil {
		return insight.LSPFormattingResult{}, err
	}
	if _, err = w.LSPMgr.FormattingFence(out.Boundary, out.WireVersion); err != nil {
		return insight.LSPFormattingResult{}, err
	}
	return out, ctx.Err()
}
