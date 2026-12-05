package langserver

import (
	"context"
	"errors"

	"crude/insight/facts"
	"crude/types/insight"
	"crude/workspace/document"
)

// Sources is the canonical document authority that a Manager analyzes. The
// manager sees documents only through this contract: it never reads their
// locks, maps or diagnostic caches. Lock order is fixed by the contract: the
// document authority first, then the manager.
type Sources interface {
	// Facts returns the diagnostic fact store, or nil when the authority keeps none.
	Facts() *facts.Store
	// Generation identifies the workspace generation that scopes every source.
	Generation() string
	// AcquireSource borrows one immutable source of path: the canonical
	// document when one exists, otherwise the bytes on disk.
	AcquireSource(ctx context.Context, path string) (SourceLease, error)
	// Hold runs fn while the document authority is held. identity returns the
	// canonical source identity of a document that is still open.
	Hold(fn func(identity DocumentIdentity))
}

// DocumentIdentity returns the canonical identity of the document with the
// given ID. The second result is false when no such document is retained.
type DocumentIdentity func(documentID string) (insight.Source, bool)

// SourceLease is one immutable source borrowed from Sources. A disk-only lease
// never silently moves to a later editor buffer or newer bytes.
type SourceLease interface {
	// Ref is the exact source identity that answers must carry.
	Ref() insight.Source
	// Snapshot is a detached copy of the leased text and its state.
	Snapshot() document.Snapshot
	// Release returns the lease. A released lease no longer validates.
	Release()
	// Validate confirms that the source is still the current one.
	Validate(ctx context.Context) error
	// Hold validates the lease under the document authority and then runs fn
	// under the same authority. A validation error skips fn.
	Hold(fn func() error) error
}

// ErrSourcesBound reports a second attempt to bind canonical sources.
var ErrSourcesBound = errors.New("language service already has a canonical source authority")

// BindSources attaches the canonical document authority once.
func (m *Manager) BindSources(sources Sources) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.sources != nil {
		return ErrSourcesBound
	}
	m.sources = sources
	return nil
}

// Sources returns the bound document authority, or nil before binding.
func (m *Manager) Sources() Sources {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.sources
}

// FactsChanged tells observers that diagnostic facts changed outside the manager.
func (m *Manager) FactsChanged() {
	m.mu.Lock()
	m.bumpVersionLocked()
	m.mu.Unlock()
}

// facts returns the bound fact store, or nil when nothing keeps one.
func (m *Manager) facts() *facts.Store {
	if m.sources == nil {
		return nil
	}
	return m.sources.Facts()
}
