package sessiondb

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
)

// A root and each child own separate session databases. Only the exact
// interrupted incident may resume this one outstanding request. Use the
// durable context owner: a root runtime ID can change on reopen.
const compactionNoteKey = "compaction_note"

// CompactionNote is private operation state, not a user message or audit text.
type CompactionNote struct {
	OwnerID     string `json:"owner_id"`
	IncidentID  string `json:"incident_id"`
	OperationID string `json:"operation_id"`
	Text        string `json:"text"`
}

// SaveCompactionNote makes admission durable before the turn is woken.
func SaveCompactionNote(ctx context.Context, db *sql.DB, n CompactionNote) error {
	if db == nil || n.OwnerID == "" || n.IncidentID == "" || n.OperationID == "" || n.Text == "" {
		return errors.New("missing compaction note owner")
	}
	raw, err := json.Marshal(n)
	if err != nil {
		return err
	}
	return SaveRuntimeState(ctx, db, compactionNoteKey, raw)
}

// LoadCompactionNote reads only the named incident, never a later turn.
func LoadCompactionNote(ctx context.Context, db *sql.DB, ownerID, incidentID string) (CompactionNote, error) {
	raw, err := LoadRuntimeState(ctx, db, compactionNoteKey)
	if err != nil || len(raw) == 0 {
		return CompactionNote{}, err
	}
	var n CompactionNote
	if err = json.Unmarshal(raw, &n); err != nil {
		return CompactionNote{}, err
	}
	if n.OwnerID != ownerID || n.IncidentID != incidentID {
		return CompactionNote{}, nil
	}
	return n, nil
}

func dropIncidentNote(tx *sql.Tx, id string) error {
	_, err := tx.Exec(`DELETE FROM session_runtime_state WHERE key=? AND json_extract(CAST(value AS TEXT),'$.incident_id')=?`, compactionNoteKey, id)
	return err
}
