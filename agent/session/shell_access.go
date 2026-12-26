package session

import (
	"crude/agent/turnloop"
	"crude/workspace/commandrun"
)

// ShellManager finds the exact live command owner. A child never inherits
// its parent's grant, including when a retained snapshot outlives the child.
func (s *Session) ShellManager(id string) *commandrun.Manager {
	s.orchMu.Lock()
	o := s.orchestrators[id]
	s.orchMu.Unlock()
	if o != nil && !o.closing.Load() {
		return s.asyncMgr
	}
	if r := s.SubAgentRunner(); r != nil {
		if h, ok := r.Manager().Active(turnloop.AgentID(id)); ok && h != nil && h.Agent != nil {
			return h.Agent.AsyncMgr
		}
	}
	return nil
}
