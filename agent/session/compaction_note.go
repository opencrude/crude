package session

import (
	"context"
	"database/sql"

	"crude/agent/collaboration"
	"crude/agent/sessiondb"
	"crude/types/conversation"
)

// A note is saved only by the winner of the usual root/child admission
// gate, before the wake signal. The gateway runs this on its worker.
type pendingNote struct {
	ctx            context.Context
	incident, text string
	err            error
}

func (n *pendingNote) save(db *sql.DB, ownerID, id string) bool {
	n.err = sessiondb.SaveCompactionNote(n.ctx, db, sessiondb.CompactionNote{OwnerID: ownerID, IncidentID: n.incident, OperationID: id, Text: n.text})
	return n.err == nil
}

// RequestSelfCompaction admits a live caller's private checkpoint note. A
// stopped run cannot transfer it to an idle worker or to a later request.
func (s *Session) RequestSelfCompaction(ctx context.Context, target collaboration.Agent, text string) (PreparedCompaction, conversation.CompactResultMsg) {
	s.recoveryMu.Lock()
	slot := s.recoverySlots[target.ID]
	s.recoveryMu.Unlock()
	if slot == nil || target.CurrentRunID == "" || text == "" {
		return staleCompactTarget()
	}
	note := &pendingNote{ctx: ctx, incident: slot.id, text: text}
	prepared, result := s.prepareCompaction(target.ID, &target, note)
	if note.err != nil {
		return PreparedCompaction{}, conversation.CompactResultMsg{Error: "Cannot save the checkpoint note. Check session storage."}
	}
	return prepared, result
}

func noNoteProgram() (PreparedCompaction, conversation.CompactResultMsg) {
	return PreparedCompaction{}, conversation.CompactResultMsg{Error: "This agent program does not accept checkpoint notes. Omit note to request /compact."}
}

func (r *manualCompaction) noteFor(id string) string {
	if r.id == id && r.taken {
		return r.note
	}
	return ""
}

// A restart settles the old attempt as interrupted. Continue may claim the
// note for a fresh operation only on the exact same recovery incident.
func resumeCompactionNote(ctx context.Context, db *sql.DB, ownerID, incidentID string) (manualCompaction, error) {
	n, err := sessiondb.LoadCompactionNote(ctx, db, ownerID, incidentID)
	if err != nil || n.Text == "" {
		return manualCompaction{}, err
	}
	n.OperationID = newCompactionOperationID()
	if err = sessiondb.SaveCompactionNote(ctx, db, n); err != nil {
		return manualCompaction{}, err
	}
	request := manualCompaction{note: n.Text}
	return request.request(n.OperationID), nil
}
