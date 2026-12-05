package terminalruntime

import (
	"fmt"

	"crude/types/conversation"
)

// BeginIdleLease reserves an idle terminal service until the returned release.
// If closeShells is true, an idle interactive shell does not prevent reservation.
func (s *Service) BeginIdleLease(closeShells bool) (func(), error) {
	if !s.mu.TryLock() {
		return nil, conversation.IdleSettling("terminal operation is still running")
	}
	defer s.mu.Unlock()
	if s.closed || s.idleFenced || s.creating != 0 {
		return nil, conversation.IdleSettling("terminal creation or shutdown is in progress")
	}
	for id, r := range s.items {
		if r.lease.Owner.ClientID != "" {
			return nil, fmt.Errorf("terminal %s has a controller lease; release it", id)
		}
	}
	if closeShells {
		if running := s.manager.RunningPrograms(); len(running) != 0 {
			return nil, running[0]
		}
	} else {
		for _, info := range s.manager.List() {
			if info.Alive {
				return nil, fmt.Errorf("%s is open", info.DisplayName())
			}
		}
	}
	s.idleFenced = true
	return func() { s.mu.Lock(); s.idleFenced = false; s.mu.Unlock() }, nil
}
