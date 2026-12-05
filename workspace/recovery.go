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

func (a *AgentState) RecoveryStatus() recovery.Status {
	status := a.Recovery
	if latest := a.Messages.LatestRecovery(); status.ID == "" || latest.UpdatedAt.After(status.UpdatedAt) {
		status = latest
	}
	if status.Generation > 0 && status.Generation < a.TurnIdentity.Generation {
		return recovery.Status{}
	}
	return status
}

// ActionableRecovery is the incident a run control may target now. Compaction
// owns the controls while it runs, without settling a parked incident.
func (a *AgentState) ActionableRecovery() (recovery.Status, bool) {
	if a == nil || a.Cancelling || a.Completed || a.ActiveCompaction.OperationID != "" {
		return recovery.Status{}, false
	}
	status := a.RecoveryStatus()
	return status, status.CanRetry()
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
