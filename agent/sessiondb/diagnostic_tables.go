package sessiondb

import (
	"context"
	"database/sql"
	"fmt"
	"strings"
)

// CopyDiagnosticTables copies a bounded, consistent selection of this agent's
// metadata into an isolated SQLite connection. Never attach the session DB to
// the connection that accepts query text. New columns stay private by default.
func CopyDiagnosticTables(ctx context.Context, db *sql.DB, dst *sql.Conn, agent, owner string, usageOnly bool) ([]string, error) {
	tx, err := db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback() }()
	out, err := dst.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer func() { _ = out.Rollback() }()
	var notes []string
	for _, spec := range []struct{ table, columns, order string }{
		{"messages", `id, internal_id, agent_id, turn_number, sequence_num, role, origin, visibility, content_type, tool_name, tool_call_id, tool_error, token_count, created_at`, "id"},
		{"agent_turns", `session_id, agent_id, generation, origin, state, started_at, ended_at`, "started_at"},
		{"agent_recoveries", `incident_id, agent_id, generation, state, attempt, retry_at, substr(summary,1,1024) AS summary, substr(detail,1,2048) AS detail, substr(action,1,512) AS action, input_admitted, context_revision, context_generation, created_at, updated_at, ended_at`, "updated_at"},
		{"usage_requests", `request_id, agent_id, turn_generation, attempt, request_kind, request_outcome, provider_id, model_id, prompt_tokens, completion_tokens, cached_tokens, cache_write_tokens, reasoning_tokens, context_used, context_window, cost_usd, cost_known, estimated, partial, created_at, updated_at, context_projected`, "created_at"},
		{"context_compactions", `operation_id, agent_id, provider_id, model_id, trigger_kind, state, stage_name, retry_attempt, before_tokens, after_tokens, context_window, started_at, updated_at, ended_at, writer, audit`, "started_at"},
		{"agent_context_state", `agent_id, revision, generation, reason, updated_at`, "updated_at"},
	} {
		if usageOnly && spec.table != "usage_requests" && spec.table != "context_compactions" {
			continue
		}
		// All identifiers and expressions are constants above. Only owner
		// identities are inputs, and they are bound values.
		query := "SELECT " + spec.columns + " FROM " + spec.table + " WHERE " + transcriptRows + " ORDER BY " + spec.order + " DESC LIMIT 2049"
		more, err := copyDiagnosticRows(ctx, tx, out, spec.table, query, agent, owner)
		if err != nil {
			return nil, err
		}
		if more {
			notes = append(notes, fmt.Sprintf("%s contains only the latest 2048 rows.", spec.table))
		}
	}
	return notes, out.Commit()
}

func copyDiagnosticRows(ctx context.Context, src, dst *sql.Tx, table, query, agent, owner string) (bool, error) {
	rows, err := src.QueryContext(ctx, query, agent, owner)
	if err != nil {
		return false, err
	}
	defer rows.Close()
	columns, err := rows.Columns()
	if err != nil {
		return false, err
	}
	if _, err := dst.ExecContext(ctx, "CREATE TABLE "+table+" ("+strings.Join(columns, ",")+")"); err != nil {
		return false, err
	}
	stmt, err := dst.PrepareContext(ctx, "INSERT INTO "+table+" VALUES ("+strings.Repeat("?,", len(columns)-1)+"?)")
	if err != nil {
		return false, err
	}
	defer stmt.Close()
	values, targets := make([]any, len(columns)), make([]any, len(columns))
	for i := range values {
		targets[i] = &values[i]
	}
	for i := 0; rows.Next(); i++ {
		if i == 2048 {
			return true, nil
		}
		if err := rows.Scan(targets...); err != nil {
			return false, err
		}
		if _, err := stmt.ExecContext(ctx, values...); err != nil {
			return false, err
		}
	}
	return false, rows.Err()
}
