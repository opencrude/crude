package sessiondb

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"

	"crude/agent/provider"
	"crude/internal/dataformat"
)

// indexLegacyArchiveV5 moves only a proven accepted prefix into the v5 index.
// The v4 recovery suffix, active context, raw input, owner and existing
// transcript bytes are preserved. Old shapes without enough evidence keep
// their exact recovery record rather than claiming a cut the data cannot prove.
func indexLegacyArchiveV5(ctx context.Context, q dataformat.Querier) error {
	var sessionID string
	var revision uint64
	err := q.QueryRowContext(ctx, `SELECT s.id,c.revision FROM sessions s
		JOIN agent_context_state c ON c.session_id=s.id AND c.agent_id=s.id
		WHERE (SELECT COUNT(*) FROM sessions)=1`).Scan(&sessionID, &revision)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	legacy, ok, err := legacyArchiveCutV5(ctx, q, sessionID)
	if err != nil || !ok {
		return err
	}
	query, args := transcriptQuery(sessionID, TranscriptColumns)
	if legacy.incident != "" {
		query += ` WHERE m.id<?`
		args = append(args, legacy.inputRow)
	}
	rows, err := q.QueryContext(ctx, query+` ORDER BY m.sequence_num,m.id`, args...)
	if err != nil {
		return err
	}
	visible, err := scanTranscriptRows(rows)
	if err != nil {
		return err
	}
	if len(visible) == 0 {
		return nil
	}
	ids, entries, err := TranscriptEntries(visible)
	if err != nil {
		return err
	}
	if legacy.incident == "" {
		// In v4 a settled root reopened from this ordered transcript.
		legacy.order = ids
	}
	prefix, verified, err := verifyArchivePrefixV5(ctx, q, sessionID, legacy, ids, entries, visible)
	if err != nil || !verified {
		return err
	}
	head := ArchiveHead{Count: int64(len(prefix)), Revision: revision, LastID: prefix[len(prefix)-1].InternalID}
	for _, row := range visible {
		head.VisibleThrough = max(head.VisibleThrough, row.rowID)
	}
	if err := writeArchivePrefixV5(ctx, q, sessionID, head, prefix); err != nil {
		return err
	}
	byID := make(map[string]provider.ChatMessage, len(prefix))
	for _, message := range prefix {
		byID[message.InternalID] = message
	}
	for i, entry := range entries {
		if err := recordArchiveReasoning(func(query string, args ...any) error {
			_, err := q.ExecContext(ctx, query, args...)
			return err
		}, sessionID, byID[ids[i]], entry.Meta); err != nil {
			return err
		}
	}
	if legacy.incident != "" {
		return pinLegacySuffixV5(ctx, q, legacy, head)
	}
	return nil
}

type legacyArchiveV5 struct {
	incident, agent string
	pending         []byte
	inputRow        int64
	list, cut       int64
	order           []string
	bodies          [][]byte
}

func legacyArchiveCutV5(ctx context.Context, q dataformat.Querier, sessionID string) (legacyArchiveV5, bool, error) {
	var legacy legacyArchiveV5
	var open int
	if err := q.QueryRowContext(ctx, `SELECT COUNT(*) FROM agent_recoveries
		WHERE session_id=? AND context_owner_id=? AND state NOT IN ('recovered','cancelled','continued','failed')`,
		sessionID, sessionID).Scan(&open); err != nil {
		return legacy, false, err
	}
	if open != 1 {
		return legacy, open == 0, nil
	}
	err := q.QueryRowContext(ctx, `SELECT r.incident_id,r.agent_id,r.pending_input_json,l.list_id FROM agent_recoveries r
		JOIN agent_recovery_lists f ON f.incident_id=r.incident_id AND f.field='archive'
		JOIN agent_message_lists l ON l.list_id=f.list_id AND l.version=f.version
		WHERE r.session_id=? AND r.context_owner_id=? AND CAST(r.archive_json AS TEXT)='[]'
			AND r.state NOT IN ('recovered','cancelled','continued','failed')`,
		sessionID, sessionID).Scan(&legacy.incident, &legacy.agent, &legacy.pending, &legacy.list)
	if errors.Is(err, sql.ErrNoRows) {
		return legacy, false, nil
	}
	if err != nil {
		return legacy, false, err
	}
	var input struct{ InternalID string }
	if err := json.Unmarshal(legacy.pending, &input); err != nil || input.InternalID == "" {
		return legacy, false, err
	}
	err = q.QueryRowContext(ctx, `SELECT id FROM messages WHERE internal_id=?`, input.InternalID).Scan(&legacy.inputRow)
	if errors.Is(err, sql.ErrNoRows) {
		return legacy, false, nil
	}
	if err != nil {
		return legacy, false, err
	}
	rows, err := q.QueryContext(ctx, `SELECT position,message_json FROM agent_message_list_rows WHERE list_id=? ORDER BY position`, legacy.list)
	if err != nil {
		return legacy, false, err
	}
	defer rows.Close()
	for rows.Next() {
		var position int64
		var raw []byte
		if err := rows.Scan(&position, &raw); err != nil {
			return legacy, false, err
		}
		if position != int64(len(legacy.order)) {
			return legacy, false, nil
		}
		var message struct {
			ID string `json:"internal_id"`
		}
		if err := json.Unmarshal(raw, &message); err != nil {
			return legacy, false, err
		}
		if message.ID == input.InternalID {
			legacy.cut = position
			return legacy, position > 0, nil
		}
		if message.ID == "" {
			return legacy, false, nil
		}
		legacy.order = append(legacy.order, message.ID)
		legacy.bodies = append(legacy.bodies, raw)
	}
	return legacy, false, rows.Err()
}

func verifyArchivePrefixV5(ctx context.Context, q dataformat.Querier, sessionID string, legacy legacyArchiveV5,
	ids []string, entries []ContextMessageDelta, visible []TranscriptRow,
) ([]provider.ChatMessage, bool, error) {
	if len(legacy.order) == 0 {
		return nil, false, nil
	}
	wanted := make(map[string]int, len(legacy.order))
	for i, id := range legacy.order {
		if id == "" {
			return nil, false, nil
		}
		if _, duplicate := wanted[id]; duplicate {
			return nil, false, nil
		}
		wanted[id] = i
	}
	rows, err := q.QueryContext(ctx, `SELECT internal_id,message_json FROM immutable_message_identities WHERE session_id=? AND agent_id=?`,
		sessionID, sessionID)
	if err != nil {
		return nil, false, err
	}
	defer rows.Close()
	prefix := make([]provider.ChatMessage, len(legacy.order))
	found := 0
	for rows.Next() {
		var id string
		var raw []byte
		if err := rows.Scan(&id, &raw); err != nil {
			return nil, false, err
		}
		i, needed := wanted[id]
		if !needed {
			continue
		}
		message, err := decodeMessageIdentity(raw)
		if err != nil || message.InternalID != id {
			return nil, false, nil
		}
		if legacy.bodies != nil {
			var archived provider.ChatMessage
			if err := json.Unmarshal(legacy.bodies[i], &archived); err != nil {
				return nil, false, err
			}
			archived.DisplayContent, archived.ReferenceLabels, archived.Attachments = "", nil, nil
			canonical, err := immutableMessagePayload(archived)
			if err != nil || !bytes.Equal(canonical, raw) {
				return nil, false, nil
			}
		}
		prefix[i], found = message, found+1
	}
	if err := rows.Err(); err != nil || found != len(prefix) {
		return nil, false, err
	}
	last := -1
	for i, id := range ids {
		position, ok := wanted[id]
		if !ok || position <= last {
			return nil, false, nil
		}
		last = position
		entries[i].Message = prefix[position]
	}
	if legacy.incident != "" {
		present := make(map[string]bool, len(ids))
		for _, id := range ids {
			present[id] = true
		}
		for _, message := range prefix {
			// A full restore would publish missing display rows. Do not
			// seal them as accepted while their presentation is still owed.
			if message.Role != "system" && (message.EffectiveVisibility() != provider.VisibilityContextOnly ||
				message.EffectiveOrigin() == provider.OriginTurnStopped) && !present[message.InternalID] {
				return nil, false, nil
			}
		}
		if err := VerifyTranscriptRows(visible, entries); err != nil {
			return nil, false, nil
		}
	}
	return prefix, true, nil
}

func writeArchivePrefixV5(ctx context.Context, q dataformat.Querier, sessionID string, head ArchiveHead, prefix []provider.ChatMessage) error {
	args := []any{sessionID, head.Count, head.Revision, head.LastID, head.VisibleThrough}
	if _, err := q.ExecContext(ctx, `INSERT INTO root_archive_heads(session_id,count,revision,last_id,visible_through)
		VALUES(?,?,?,?,?)`, args...); err != nil {
		return err
	}
	for i, message := range prefix {
		if _, err := q.ExecContext(ctx, `INSERT INTO root_archive_entries(session_id,position,internal_id,review_kind)
			VALUES(?,?,?,?)`, sessionID, i+1, message.InternalID, archiveReviewKind(message)); err != nil {
			return err
		}
		if err := recordArchiveMemories(func(query string, args ...any) error {
			_, err := q.ExecContext(ctx, query, args...)
			return err
		}, sessionID, message); err != nil {
			return err
		}
	}
	_, err := q.ExecContext(ctx, `INSERT INTO root_archive_cuts(session_id,count,revision,last_id,visible_through)
		VALUES(?,?,?,?,?)`, args...)
	return err
}

func pinLegacySuffixV5(ctx context.Context, q dataformat.Querier, legacy legacyArchiveV5, head ArchiveHead) error {
	row, err := q.ExecContext(ctx, `INSERT INTO agent_message_lists(agent_id,field,version) VALUES(?,'archive',1)`, legacy.agent)
	if err != nil {
		return err
	}
	list, err := row.LastInsertId()
	if err != nil {
		return err
	}
	if _, err := q.ExecContext(ctx, `INSERT INTO agent_message_list_rows(list_id,position,message_json)
		SELECT ?,position-?,message_json FROM agent_message_list_rows WHERE list_id=? AND position>=?`,
		list, legacy.cut, legacy.list, legacy.cut); err != nil {
		return err
	}
	if _, err := q.ExecContext(ctx, `UPDATE agent_recovery_lists SET list_id=?,version=1 WHERE incident_id=? AND field='archive'`,
		list, legacy.incident); err != nil {
		return err
	}
	cut, err := json.Marshal(head)
	if err != nil {
		return err
	}
	// Preserve every other field verbatim, including unknown input metadata.
	if _, err := q.ExecContext(ctx, `UPDATE agent_recoveries SET pending_input_json=json_set(CAST(pending_input_json AS TEXT),
		'$.archive_prefix',json(?)) WHERE incident_id=?`, string(cut), legacy.incident); err != nil {
		return fmt.Errorf("record the accepted archive cut: %w", err)
	}
	return nil
}
