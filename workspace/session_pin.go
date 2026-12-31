package workspace

import (
	"context"
	"database/sql"
)

// PrepareSessionPin binds a pin mutation to this workspace's writer. The SQL
// predicate also protects saved roots which do not have a live owner.
func (w *Workspace) PrepareSessionPin(id string, pinned bool) (func(context.Context) error, error) {
	owner := w.SessionsByID[id]
	if !validClearID(id) || w.WorkspaceDB == nil || SessionIsErrand(owner) || owner != nil && owner.Incognito {
		return nil, sql.ErrNoRows
	}
	db := w.WorkspaceDB.DB
	return func(ctx context.Context) error {
		result, err := db.ExecContext(ctx, `UPDATE workspace_sessions SET pinned=? WHERE session_id=? AND db_missing=0
   AND NOT EXISTS (SELECT 1 FROM workspace_metadata WHERE key=?)
   AND NOT EXISTS (SELECT 1 FROM workspace_metadata WHERE key=? AND value=?)`, pinned, id, incognitoPrefix+id, workspaceErrandSessionKey, id)
		if err != nil {
			return err
		}
		n, err := result.RowsAffected()
		if err != nil {
			return err
		}
		if n != 1 {
			return sql.ErrNoRows
		}
		return nil
	}, nil
}
