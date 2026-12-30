package session

import (
	"crude/agent/collaboration"
	"crude/agent/provider"
	"crude/agent/turnloop"
	"crude/types/conversation"
)

func (s *Session) childCompactionState(id string) *recoveryRunState {
	runner := s.SubAgentRunner()
	if runner == nil {
		return nil
	}
	runner.connMu.Lock()
	defer runner.connMu.Unlock()
	return runner.childStates[turnloop.AgentID(id)]
}

func (s *Session) requestChildCompaction(target collaboration.Agent, note *pendingNote) (PreparedCompaction, conversation.CompactResultMsg) {
	id := target.ID
	unavailable := conversation.CompactResultMsg{Error: "This child has no active turn. Start a new assignment if needed."}
	runner := s.SubAgentRunner()
	if runner == nil {
		return PreparedCompaction{}, unavailable
	}
	handle, ok := runner.Manager().Active(turnloop.AgentID(id))
	if !ok {
		return PreparedCompaction{}, unavailable
	}
	state := s.childCompactionState(id)
	if state == nil {
		return PreparedCompaction{}, unavailable
	}
	runner.connMu.Lock()
	connection := runner.activeConnections[turnloop.AgentID(id)]
	runner.connMu.Unlock()
	var program *turnloop.ProgramCompactor
	if cfg := runner.currentConfig(); cfg != nil {
		if account, ok := cfg.account(connection.AccountID); ok && account.Connection.APIStandard == provider.AgentProtocolID {
			if note != nil {
				return noNoteProgram()
			}
			state.mu.Lock()
			program = state.childProgram
			state.mu.Unlock()
			if !programAvailable(program, connection.AccountID) {
				return PreparedCompaction{}, conversation.CompactResultMsg{Error: noProgramCompact}
			}
		}
	}
	if handle.RuntimeEpoch != target.RuntimeEpoch || target.CurrentRunID == "" {
		return staleCompactTarget()
	}
	operation := newCompactionOperationID()
	var request manualCompaction
	if err := handle.WithSteeringAdmission(target.CurrentRunID, func() error {
		state.mu.Lock()
		defer state.mu.Unlock()
		if state.childCompact.id == "" {
			if program == nil && checkpointIsFresh(state.active) {
				return nil
			}
			if note != nil {
				if !note.save(handle.DB, handle.SessionID, operation) {
					return note.err
				}
				state.childCompact.note = note.text
			}
			state.childCompact.program = program
		}
		request = state.childCompact.request(operation)
		return nil
	}); err != nil {
		return PreparedCompaction{}, unavailable
	}
	if request.id == "" {
		return nothingToCompact()
	}
	return s.requestedCompactionResult(id, request, operation)
}

func (s *recoveryRunState) takeChildCompaction(external, cancelling bool) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !cancelling && (external != (s.childCompact.program != nil) || external && s.childProgram != s.childCompact.program) {
		return ""
	}
	return s.childCompact.take()
}

func (s *recoveryRunState) finishChildCompaction(id string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.childCompact.finish(id)
}

func (s *recoveryRunState) pendingChildCompaction() <-chan struct{} {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.childCompact.pending()
}
