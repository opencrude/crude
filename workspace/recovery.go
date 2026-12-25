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

func (w *Workspace) hydrateRecoveryViews(views []conversation.Message, owner *Session, span chatSpan) []conversation.Message {
	if owner == nil || owner.DB == nil {
		return views
	}
	records, err := sessiondb.LoadRecoveryRecordsForOwner(owner.DB, owner.SessionID, owner.SessionID)
	if err != nil {
		w.Logger.Warn("RECOVERY", "hydrate_failed", "error", err.Error())
		return views
	}
	return transcript.MergeRecoveryRows(views, recoveriesOf(views, records, span))
}

// recoveriesOf returns the incidents of a page: those of its time and those
// that one of its rows shows. The page that opens also has each incident that
// can still need the user, however old it is.
func recoveriesOf(views []conversation.Message, records []recovery.Status, span chatSpan) []recovery.Status {
	shown := make(map[string]bool, len(views))
	for _, view := range views {
		shown[view.InternalID] = true
	}
	var out []recovery.Status
	for _, record := range records {
		open := span.until.IsZero() && !record.State.Settled()
		if open || shown[record.ID] || span.holds(transcript.RecoveryMessage(record).Time) {
			out = append(out, record)
		}
	}
	return out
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
