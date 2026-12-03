package collaboration

import (
	"context"
	"database/sql"
	"errors"
)

// Child agents have their own session IDs. Follow the durable ownership tree
// even when the workspace has not opened the root session.
const clearFamily = `WITH RECURSIVE owned(id,session_id) AS (
 SELECT id,session_id FROM collaboration_agents WHERE session_id=?
 UNION SELECT a.id,a.session_id FROM collaboration_agents a JOIN owned o ON a.parent_id=o.id
 ), agents(id) AS (SELECT id FROM owned) `

// SessionFamily lists the exact agents and session IDs owned by the root.
func SessionFamily(ctx context.Context, reader interface {
	QueryContext(context.Context, string, ...any) (*sql.Rows, error)
}, root string) (agents, sessions []string, err error) {
	rows, err := reader.QueryContext(ctx, clearFamily+`SELECT id,session_id FROM owned ORDER BY id`, root)
	if err != nil {
		return nil, nil, err
	}
	defer rows.Close()
	sessions = []string{root}
	seen := map[string]bool{root: true}
	for rows.Next() {
		var id, session string
		if err := rows.Scan(&id, &session); err != nil {
			return nil, nil, err
		}
		agents = append(agents, id)
		if !seen[session] {
			sessions = append(sessions, session)
			seen[session] = true
		}
	}
	return agents, sessions, rows.Err()
}

// ClearSession checks the family's ownership and optionally removes its Board
// records in the workspace transaction. Other authors' messages remain theirs.
func ClearSession(ctx context.Context, tx *sql.Tx, sessionID string, keep bool) error {
	var pinned bool
	if err := tx.QueryRowContext(ctx, clearFamily+`SELECT EXISTS(SELECT 1 FROM collaboration_agents WHERE id IN agents AND (current_run_id<>'' OR presence='attached')) OR EXISTS(SELECT 1 FROM collaboration_claims WHERE agent_id IN agents AND released_at=0)`, sessionID).Scan(&pinned); err != nil {
		return err
	}
	if pinned {
		return errors.New("an agent or file claim still uses this session. Stop or release it first")
	}
	if keep {
		return nil
	}
	for _, q := range []string{
		`DELETE FROM collaboration_deliveries WHERE recipient_id IN agents OR event_id IN (SELECT id FROM collaboration_events WHERE sender_id IN agents)`,
		`DELETE FROM collaboration_events WHERE sender_id IN agents`,
		`DELETE FROM collaboration_report_dedupe WHERE author_id IN agents`,
		`DELETE FROM collaboration_artifacts WHERE author_id IN agents`,
		`DELETE FROM collaboration_claims WHERE agent_id IN agents`,
		`DELETE FROM collaboration_runs WHERE agent_id IN agents`,
		`DELETE FROM collaboration_agents WHERE id IN agents`,
	} {
		if _, err := tx.ExecContext(ctx, clearFamily+q, sessionID); err != nil {
			return err
		}
	}
	return nil
}
