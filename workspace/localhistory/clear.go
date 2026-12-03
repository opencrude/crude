package localhistory

import "context"

// ClearSession removes session undo links. It never removes project snapshots,
// safety protections or content shared with the file timeline.
func (s *Store) ClearSession(ctx context.Context, id string) error {
	release, err := s.safetyProtectionOperation(ctx)
	if err != nil {
		return err
	}
	defer release()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	for _, q := range []string{
		`DELETE FROM history_message_scopes WHERE session_id=?`,
		`DELETE FROM history_restore_events WHERE session_id=?`,
	} {
		if _, err := tx.ExecContext(ctx, q, id); err != nil {
			return err
		}
	}
	return tx.Commit()
}
