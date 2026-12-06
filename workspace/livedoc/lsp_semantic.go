package livedoc

import (
	"bytes"
	"context"
	"errors"
	"time"

	"crude/types/insight"
	"crude/workspace/document"
	"crude/workspace/langserver"
)

// ErrSemanticBusy reports a known non-admission: no view or provider state
// changed, so a source-qualified reader may retry after the shared cooldown.
var ErrSemanticBusy = errors.New("semantic request capacity is occupied")

type semanticView struct {
	source   insight.Source
	sequence uint64
	expires  time.Time
	cancel   context.CancelFunc
	loading  bool
	base     *langserver.SemanticBase
}

func (s *Service) closeSemanticViewsLocked(owner document.Owner, id string) {
	for key, v := range s.semanticViews {
		if key.owner == owner && (id == "" || v.source.DocumentID == id) {
			v.cancel()
			if id == "" {
				delete(s.semanticViews, key)
			} else {
				// Keep the sequence fence across a peer-retained reopen, but
				// never reuse the closed view's semantic delta base.
				v.base = nil
				v.loading = false
			}
		}
	}
}
func (s *Service) pruneSemanticViewsLocked() {
	for key, v := range s.semanticViews {
		if time.Now().After(v.expires) {
			v.cancel()
			delete(s.semanticViews, key)
		}
	}
}

// ReleaseLSPSemantic retires a semantic view through the supplied sequence, including requests that arrive late.
func (s *Service) ReleaseLSPSemantic(owner document.Owner, view string, sequence uint64) error {
	if !ValidView(view, sequence) {
		return errors.New("invalid semantic view or sequence")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	// Requests and releases are independent read jobs. The release can arrive
	// first, including ahead of a newer request while an older one is retained.
	// Record its sequence before any late request can publish or retain a base.
	if s.closed || !s.attachedOwner(owner) {
		return nil
	}
	s.pruneSemanticViewsLocked()
	key := inlayViewKey{owner, view}
	previous := s.semanticViews[key]
	if previous != nil && previous.sequence > sequence {
		return nil
	}
	if previous == nil && len(s.semanticViews) >= inlayMaxSequences {
		return errors.New("too many semantic views")
	}
	if previous != nil {
		previous.cancel()
	}
	if s.semanticViews == nil {
		s.semanticViews = make(map[inlayViewKey]*semanticView)
	}
	s.semanticViews[key] = &semanticView{sequence: sequence, expires: time.Now().Add(inlayLifetime), cancel: func() {}}
	return nil
}

// RequestLSPSemantic qualifies every answer against an acknowledged source and
// active owner. The core retains only bounded delta bases per view, and cancels
// older sequences before dispatch. A result ID never comes from a shell.
func (s *Service) RequestLSPSemantic(ctx context.Context, owner document.Owner, source insight.Source, view string, sequence uint64, span insight.LSPSemanticRange) (insight.LSPSemanticSet, error) {
	if s == nil || s.lsp == nil {
		return insight.LSPSemanticSet{}, errors.New("semantic colors need shared source and a language server")
	}
	if !ValidView(view, sequence) {
		return insight.LSPSemanticSet{}, errors.New("invalid semantic view or sequence")
	}
	if err := ctx.Err(); err != nil {
		return insight.LSPSemanticSet{}, err
	}
	key := inlayViewKey{owner, view}
	s.mu.Lock()
	s.pruneSemanticViewsLocked()
	text, err := s.readOnlyLSPSourceLocked(owner, source)
	old := s.semanticViews[key]
	if err == nil && old != nil && sequence <= old.sequence {
		err = errors.New("semantic view request was superseded")
	}
	if err == nil && old == nil && len(s.semanticViews) >= inlayMaxSequences {
		// Retired sequence records expire, so this is also a definite
		// non-admission rather than a permanent provider failure.
		err = ErrSemanticBusy
	}
	// Count actual running requests, including superseded providers that have
	// not honored cancellation. Replacing a map entry must not free a slot.
	if err == nil && s.semanticRunning >= inlayMaxViews {
		err = ErrSemanticBusy
	}

	if err != nil {
		s.mu.Unlock()
		return insight.LSPSemanticSet{}, err
	}
	text = bytes.Clone(text)
	// Use one cancellation owner for both the caller and the view. A release
	// under s.mu must revoke publication synchronously, not via an asynchronously
	// scheduled context.AfterFunc relay that can run after the final fence.
	request, cancel := context.WithCancel(ctx)
	entry := &semanticView{source: source, sequence: sequence, expires: time.Now().Add(inlayLifetime), cancel: cancel, loading: true}
	if old != nil {
		old.cancel()
		if old.source.WorkspaceGeneration == source.WorkspaceGeneration && old.source.DocumentID == source.DocumentID && old.source.Lifetime == source.Lifetime && old.source.Path == source.Path {
			entry.base = old.base
		}
	}
	if s.semanticViews == nil {
		s.semanticViews = make(map[inlayViewKey]*semanticView)
	}
	s.semanticViews[key] = entry
	base := entry.base // acquire the immutable pointer before release can clear it
	s.semanticRunning++
	s.mu.Unlock()
	defer func() {
		cancel()
		s.mu.Lock()
		s.semanticRunning--
		if s.semanticViews[key] == entry {
			entry.loading = false
		}
		s.mu.Unlock()
	}()
	result, nextBase, err := s.lsp.SemanticTokens(request, source, span, string(text), base)
	if err != nil {
		return insight.LSPSemanticSet{}, err
	}
	fence, err := s.lsp.SemanticColorsFence(result.Boundary, result.WireVersion)
	if err != nil {
		return insight.LSPSemanticSet{}, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.semanticViews[key] != entry || request.Err() != nil {
		return insight.LSPSemanticSet{}, context.Canceled
	}
	if _, err := s.readOnlyLSPSourceLocked(owner, source); err != nil {
		return insight.LSPSemanticSet{}, err
	}
	if err := fence(); err != nil {
		return insight.LSPSemanticSet{}, err
	}
	retained := 0
	for k, v := range s.semanticViews {
		if k != key && v.base != nil {
			retained += v.base.Bytes()
		}
	}
	if nextBase != nil && retained+nextBase.Bytes() > inlayMaxRetainedBytes {
		nextBase = nil
	}
	entry.base = nextBase
	result.ViewID, result.Sequence = view, sequence
	return result, nil
}
