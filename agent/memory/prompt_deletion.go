package memory

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"fmt"
	"time"
)

// PromptOrigins binds a history selection to one project and session. MatchText
// checks normalized full statements, never substring or semantic matches.
type PromptOrigins struct {
	Messages  map[string]bool
	Turns     map[int]bool
	MatchText func(string) bool
}

func erasedTurn(session string, turn int) string {
	return fmt.Sprintf("erased-turn:%s:%d", session, turn)
}

// Keep only an opaque origin marker. An in-flight manual memory or feedback
// request can arrive after the turn mirror and all its observations are gone.
func erasedOrigin(session, kind, id string) string {
	return fmt.Sprintf("erased-origin:%s:%x", session, sha256.Sum256([]byte(kind+":"+id)))
}

func checkRemovedEvidence(ctx context.Context, tx *sql.Tx, evidence []Evidence) error {
	if len(evidence) == 0 {
		return nil
	}
	var keys []string
	for _, e := range evidence {
		if e.MessageID != "" {
			keys = append(keys, erasedOrigin(e.SessionID, "message", e.MessageID))
		}
		if e.ToolCallID != "" {
			keys = append(keys, erasedOrigin(e.SessionID, "tool", e.ToolCallID))
		}
	}
	data, _ := json.Marshal(keys)
	var removed bool
	if err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM memory_meta WHERE key IN (SELECT value FROM json_each(?)))`, string(data)).Scan(&removed); err != nil {
		return err
	}
	if removed {
		return fmt.Errorf("%w: this evidence belongs to a removed prompt", ErrRetired)
	}
	return nil
}

// ClearPrompts removes complete knowledge records even if the attribution
// belongs to a previous revision. The transcript is not a memory store.
func ClearPrompts(ctx context.Context, tx *sql.Tx, session string, origins PromptOrigins) error {
	// The generation also invalidates a curator that already read this turn.
	if _, err := tx.ExecContext(ctx, `INSERT INTO memory_meta(key,value,updated_at) VALUES('knowledge_generation','1',?)
 ON CONFLICT(key) DO UPDATE SET value=CAST(value AS INTEGER)+1, updated_at=excluded.updated_at`, time.Now().UnixNano()); err != nil {
		return err
	}
	rows, err := tx.QueryContext(ctx, `SELECT turn,message_id,tool_call_id,observation FROM memory_observations WHERE session_id=?`, session)
	if err != nil {
		return err
	}
	defer rows.Close()
	calls := map[string]int{}
	for rows.Next() {
		var turn int
		var msg, call, raw string
		if err := rows.Scan(&turn, &msg, &call, &raw); err != nil {
			return err
		}
		if call != "" {
			calls[call] = turn
			continue
		}
		var o Observation
		if err := json.Unmarshal([]byte(raw), &o); err != nil {
			return err
		}
		if origins.Messages[msg] || o.Kind == EvidenceUser && origins.MatchText(o.Summary) {
			origins.Turns[turn] = true
			origins.Messages[msg] = true
		}
	}
	if err := rows.Err(); err != nil {
		return err
	}
	// Older mirrors may lack individual observations. Only an exact full
	// statement is evidence, never a partial match in a combined turn.
	turns, err := tx.QueryContext(ctx, `SELECT turn,user_text FROM memory_history_turns WHERE session_id=?`, session)
	if err != nil {
		return err
	}
	defer turns.Close()
	for turns.Next() {
		var n int
		var text string
		if err := turns.Scan(&n, &text); err != nil {
			return err
		}
		if origins.MatchText(text) {
			origins.Turns[n] = true
		}
	}
	if err := turns.Err(); err != nil {
		return err
	}
	var messages, tools []string
	for id := range origins.Messages {
		if id != "" {
			messages = append(messages, id)
		}
	}
	for id, n := range calls {
		if origins.Turns[n] {
			tools = append(tools, id)
		}
	}
	if len(messages) == 0 && len(origins.Turns) == 0 {
		return nil
	}
	msgJSON, _ := json.Marshal(messages)
	toolJSON, _ := json.Marshal(tools)
	// Revisions are JSON encodings of Record (Evidence), with JSON-tagged
	// Evidence fields. Feedback stores the evidence array directly.
	const matched = `json_extract(e.value,'$.session_id')=? AND (json_extract(e.value,'$.message_id') IN (SELECT value FROM json_each(?)) OR json_extract(e.value,'$.tool_call_id') IN (SELECT value FROM json_each(?)))`
	refs, err := tx.QueryContext(ctx, `SELECT DISTINCT r.memory_id FROM memory_revisions r,json_each(r.record,'$.Evidence') e WHERE `+matched, session, string(msgJSON), string(toolJSON))
	if err != nil {
		return err
	}
	defer refs.Close()
	var ids []string
	for refs.Next() {
		var id string
		if err := refs.Scan(&id); err != nil {
			return err
		}
		ids = append(ids, id)
	}
	if err := refs.Err(); err != nil {
		return err
	}
	for _, id := range ids {
		if err := deleteRecord(ctx, tx, id); err != nil {
			return err
		}
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM memory_feedback WHERE id IN (SELECT f.id FROM memory_feedback f,json_each(f.evidence) e WHERE `+matched+`)`, session, string(msgJSON), string(toolJSON)); err != nil {
		return err
	}
	mark := func(key string) error {
		_, err := tx.ExecContext(ctx, `INSERT OR IGNORE INTO memory_meta(key,value,updated_at) VALUES(?,'1',?)`, key, time.Now().UnixNano())
		return err
	}
	for _, id := range messages {
		if err := mark(erasedOrigin(session, "message", id)); err != nil {
			return err
		}
	}
	for _, id := range tools {
		if err := mark(erasedOrigin(session, "tool", id)); err != nil {
			return err
		}
	}
	for turn := range origins.Turns {
		if err := mark(erasedTurn(session, turn)); err != nil {
			return err
		}
		for _, table := range []string{"memory_observations", "memory_episodes", "memory_history_turns"} {
			if _, err := tx.ExecContext(ctx, `DELETE FROM `+table+` WHERE session_id=? AND turn=?`, session, turn); err != nil {
				return err
			}
		}
	}
	_, err = tx.ExecContext(ctx, `DELETE FROM memory_session_summaries WHERE session_id=?`, session)
	return err
}
