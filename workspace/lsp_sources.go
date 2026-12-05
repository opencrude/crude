package workspace

import (
	"context"

	"crude/insight/facts"
	"crude/types/insight"
	"crude/workspace/document"
	"crude/workspace/langserver"
)

// analysisSources lets the language service read canonical documents without
// reaching into the document service. It is the only bridge: the manager never
// sees a document lock, a document map or the diagnostic cache of the insight
// service.
type analysisSources struct{ s *DocumentService }

func (a analysisSources) Facts() *facts.Store {
	if a.s.Insight == nil {
		return nil
	}
	return a.s.Insight.diagnostics
}

func (a analysisSources) Generation() string {
	if a.s.Insight == nil {
		return ""
	}
	return a.s.Insight.generation
}

func (a analysisSources) AcquireSource(ctx context.Context, path string) (langserver.SourceLease, error) {
	lease, err := a.s.acquireAnalysisSource(ctx, path)
	if lease == nil {
		return nil, err
	}
	return lease, err
}

func (a analysisSources) Hold(fn func(identity langserver.DocumentIdentity)) {
	a.s.mu.Lock()
	defer a.s.mu.Unlock()
	fn(func(documentID string) (insight.Source, bool) {
		d := a.s.docs[documentID]
		if d == nil {
			return insight.Source{}, false
		}
		return a.s.analysisIdentityLocked(d), true
	})
}

// Ref is the exact source identity that answers must carry.
func (s *analysisSourceLease) Ref() insight.Source { return s.ref }

// Snapshot is the detached text and state that the lease borrowed.
func (s *analysisSourceLease) Snapshot() document.Snapshot { return s.snapshot }

// Hold validates the lease under the document authority and runs fn under it.
func (s *analysisSourceLease) Hold(fn func() error) error {
	s.documents.mu.Lock()
	defer s.documents.mu.Unlock()
	if err := s.validateLocked(); err != nil {
		return err
	}
	return fn()
}
