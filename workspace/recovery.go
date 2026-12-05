package workspace

import (
	"crude/agent/sessiondb"
	"crude/types/conversation"
	"crude/types/recovery"
	"crude/types/statuscenter"
	"crude/workspace/transcript"
)

// RetryAgentRecovery captures an exact owner in the UI and does its durable
// resume work off Update. It never switches tabs or consumes the composer.
func (w *Workspace) PrepareAgentRecovery(agentID, incidentID string, generation uint64) func() error {
	if owner := w.sessionForAgent(agentID); owner != nil && owner.backend != nil {
		backend := owner.backend
		return func() error { return backend.RetryRecoveryFor(agentID, incidentID, generation) }
	}
	return nil
}

func (w *Workspace) PrepareCancelAgentRecovery(agentID, incidentID string, generation uint64) func() error {
	if owner := w.sessionForAgent(agentID); owner != nil && owner.backend != nil {
		backend := owner.backend
		return func() error { return backend.CancelRecoveryFor(agentID, incidentID, generation) }
	}
	return nil
}

func (w *Workspace) hydrateRecoveryViews(views []conversation.Message, owner *Session) []conversation.Message {
	if owner == nil || owner.DB == nil {
		return views
	}
	records, err := sessiondb.LoadRecoveryRecordsForOwner(owner.DB, owner.SessionID, owner.SessionID)
	if err != nil {
		w.Logger.Warn("RECOVERY", "hydrate_failed", "error", err.Error())
		return views
	}
	return transcript.MergeRecoveryRows(views, records)
}

func recoveryPhase(status recovery.Status) (statuscenter.AgentPhase, bool) {
	switch status.State {
	case recovery.Recovering:
		return statuscenter.AgentRecovering, false
	case recovery.NeedsAttention:
		return statuscenter.AgentNeedsAttention, true
	case recovery.Interrupted:
		return statuscenter.AgentInterrupted, true
	default:
		return statuscenter.AgentPreparing, false
	}
}
