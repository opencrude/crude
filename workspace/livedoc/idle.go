package livedoc

import (
	"errors"
	"fmt"

	"crude/types/conversation"
)

// BeginIdleLease fences new document work if no views are open and returns a function that releases the fence.
func (s *Service) BeginIdleLease() (func(), error) {
	if !s.mu.TryLock() {
		return nil, conversation.IdleSettling("document operation is still running")
	}
	defer s.mu.Unlock()
	if s.closed || s.idleFenced {
		return nil, errors.New("documents already reserved or closing")
	}
	for _, d := range s.docs {
		if len(d.owners) != 0 {
			return nil, fmt.Errorf("document %s has open view leases; close its editors", d.snapshot.Path)
		}
	}
	s.idleFenced = true
	s.pruneCodeActionSetsLocked()
	return func() { s.mu.Lock(); s.idleFenced = false; s.mu.Unlock() }, nil
}
