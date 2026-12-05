package viewmodel

import (
	"sync"
	"sync/atomic"

	"crude/workspace"
)

// composerFeature is the shell state that keeps composer drafts in sync with
// the core.
type composerFeature struct {
	// Composer state changes at session activation, never from Paint. Warm
	// sessions retain their editor; cold persisted drafts load asynchronously.
	hydratedFor *workspace.Session
	draftEpoch  uint64
	draftClient *composerDraftClient
	draftErr    error
	// draftOwners has one owner for each session ID. A core restart can
	// publish a session again as a new object; it keeps the same draft.
	draftOwners   map[string]*composerDraftOwner
	draftWrites   sync.WaitGroup
	draftStopping atomic.Bool
}
