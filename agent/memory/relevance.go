package memory

import (
	"context"
	"database/sql"
)

// Contradicted reports a veto on one exact revision. Explicit search can
// still return it for inspection, but must label that result.
func (st *Store) Contradicted(ctx context.Context, id string, revision int64) (bool, error) {
	return disputed(ctx, st.db, id, revision)
}

func disputed(ctx context.Context, db interface {
	QueryRowContext(context.Context, string, ...any) *sql.Row
}, id string, revision int64) (bool, error) {
	var disputed bool
	err := db.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM memory_feedback
		WHERE memory_id=? AND revision=? AND kind=? AND json_array_length(evidence)>0)`,
		id, revision, FeedbackContradicted).Scan(&disputed)
	return disputed, err
}
