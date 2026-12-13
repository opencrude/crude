package memory

import (
	"context"
	"database/sql"
	"time"
)

// ClearSession removes the selected session's learned data within the workspace
// owner's transaction. Records or revisions with evidence from this session are
// removed as a whole; their immutable provenance cannot be edited in place.
func ClearSession(ctx context.Context, tx *sql.Tx, id string) error {
	const records = `SELECT id FROM workspace_memories WHERE source_session_id=?
 UNION SELECT memory_id FROM memory_revisions WHERE session_id=?
 UNION SELECT r.memory_id FROM memory_revisions r, json_each(r.record,'$.Evidence') e WHERE json_extract(e.value,'$.session_id')=?`
	rows, err := tx.QueryContext(ctx, records, id, id, id)
	if err != nil {
		return err
	}
	var ids []string
	for rows.Next() {
		var key string
		if err := rows.Scan(&key); err != nil {
			_ = rows.Close()
			return err
		}
		ids = append(ids, key)
	}
	err = rows.Err()
	if closeErr := rows.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return err
	}
	for _, key := range ids {
		if err := deleteRecord(ctx, tx, key); err != nil {
			return err
		}
	}
	for _, q := range []string{
		`DELETE FROM memory_exposures WHERE session_id=?`,
		`DELETE FROM memory_feedback WHERE session_id=?`,
		`DELETE FROM memory_observations WHERE session_id=?`,
		`DELETE FROM memory_episodes WHERE session_id=?`,
		`DELETE FROM memory_history_turns WHERE session_id=?`,
		`DELETE FROM memory_session_summaries WHERE session_id=?`,
		`DELETE FROM memory_journal WHERE session_id=?`,
		`DELETE FROM memory_meta WHERE key='extract:' || ?`,
		`DELETE FROM memory_meta WHERE key GLOB 'erased-turn:' || ? || ':*'`,
		`DELETE FROM memory_meta WHERE key GLOB 'erased-origin:' || ? || ':*'`,
	} {
		if _, err := tx.ExecContext(ctx, q, id); err != nil {
			return err
		}
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO memory_meta(key,value,updated_at) VALUES('knowledge_generation','1',?)
 ON CONFLICT(key) DO UPDATE SET value=CAST(value AS INTEGER)+1, updated_at=excluded.updated_at`, time.Now().UnixNano())
	return err
}
