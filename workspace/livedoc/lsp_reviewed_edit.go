package livedoc

import (
	"bytes"
	"context"
	"errors"
	"strings"
	"unicode/utf8"

	"crude/lsp/lspedit"
	"crude/types/insight"
	"crude/workspace/document"
	"crude/workspace/localhistory"
)

// PrepareLSPRename is the one native/connected rename preparation route. The
// actor supplies owner; expected identifies the invoking acknowledged source.
// Provider JSON is normalized here, never decoded and rebuilt by the shell.
func (s *Service) PrepareLSPRename(ctx context.Context, owner document.Owner, expected insight.Source, line, col int, name string, history *localhistory.Store) (ReviewedEditPreview, error) {
	if s == nil || s.lsp == nil {
		return ReviewedEditPreview{}, errors.New("rename requires canonical source and a language server")
	}
	if history == nil {
		return ReviewedEditPreview{}, localhistory.ErrBackupUnavailable
	}
	if name == "" || len(name) > 256 || !utf8.ValidString(name) || strings.ContainsAny(name, "\r\n\x00") {
		return ReviewedEditPreview{}, errors.New("invalid or oversized rename label")
	}
	s.mu.Lock()
	err := s.validateReviewedSourceLocked(owner, expected)
	var text []byte
	if err == nil {
		source := s.docs[expected.DocumentID].snapshot.Text
		if len(source) > ReviewedEditFileBytes {
			err = errors.New("invoking rename source exceeds its 2 MiB review bound")
		} else {
			text = bytes.Clone(source)
		}
	}
	s.mu.Unlock()
	if err != nil {
		return ReviewedEditPreview{}, err
	}
	if _, err := lspedit.Offset(string(text), line, col); err != nil {
		return ReviewedEditPreview{}, err
	}
	result, err := s.lsp.RequestRename(ctx, expected.Path, line, col, name)
	if err != nil {
		return ReviewedEditPreview{}, err
	}
	if result.Boundary.Source != expected {
		return ReviewedEditPreview{}, document.ErrRevision
	}
	targets, err := lspedit.Parse(result.JSON)
	if err != nil {
		return ReviewedEditPreview{}, err
	}
	check, err := s.lsp.ReviewedEditFence(result.Boundary, result.WireVersion, targets)
	if err != nil {
		return ReviewedEditPreview{}, err
	}
	return s.prepareReviewedEdit(ctx, owner, "LSP rename", "", result.Boundary, targets, check)
}
