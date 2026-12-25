package sessiondb

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"time"

	"crude/agent/provider"
)

// Resume reads a session's transcript once. A long session holds thousands of
// rows and hundreds of megabytes; reading the rows, then their immutable
// identities, then the rows again to check a recovery archive decoded the same
// history several times on every open.

// TranscriptRow is one stored transcript row. The row carries the session's
// registered immutable message of the row, still encoded, when the row was
// read with TranscriptMessages and its message has one.
type TranscriptRow struct {
	MessageRow
	rowID      int64
	identity   []byte
	registered bool
}

// LoadRootMessageIdentity reads one immutable root message for a display
// reference. It does not expose a range of provider context to the shell.
func LoadRootMessageIdentity(db *sql.DB, sessionID, id string) (provider.ChatMessage, bool, error) {
	var raw []byte
	err := db.QueryRow(`SELECT message_json FROM immutable_message_identities WHERE internal_id=? AND session_id=? AND agent_id=?`,
		id, sessionID, sessionID).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return provider.ChatMessage{}, false, nil
	}
	if err != nil {
		return provider.ChatMessage{}, false, err
	}
	message, err := decodeMessageIdentity(raw)
	if err == nil && message.InternalID != id {
		err = &ContextMessageConflictError{InternalID: id, Location: "display source"}
	}
	return message, err == nil, err
}

// TranscriptHasMessage reports whether the exact row is already retained.
// Paged readers use it to distinguish a Board-only event from an older row.
func TranscriptHasMessage(db *sql.DB, id string) (bool, error) {
	var exists bool
	err := db.QueryRow(`SELECT EXISTS(SELECT 1 FROM messages WHERE internal_id=?)`, id).Scan(&exists)
	return exists, err
}

// LoadTranscriptCallProducer finds the exact tool call in the same preserved
// turn. A page may start at its result instead of the earlier assistant row.
func LoadTranscriptCallProducer(db *sql.DB, turn int, callID string) (provider.ChatMessage, bool, error) {
	var raw string
	err := db.QueryRow(`SELECT m.tool_calls FROM messages m
		WHERE m.turn_number=? AND m.role='assistant' AND json_valid(m.tool_calls)
		AND EXISTS (SELECT 1 FROM json_each(m.tool_calls) j WHERE json_extract(j.value,'$.id')=? OR json_extract(j.value,'$.internal_id')=?)
		ORDER BY m.sequence_num DESC LIMIT 1`, turn, callID, callID).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return provider.ChatMessage{}, false, nil
	}
	if err != nil {
		return provider.ChatMessage{}, false, err
	}
	message := provider.ChatMessage{Role: "assistant"}
	err = json.Unmarshal([]byte(raw), &message.ToolCalls)
	return message, err == nil, err
}

// TranscriptRead selects what LoadTranscript reads for each row.
type TranscriptRead uint8

const (
	// TranscriptMessages reads what rebuilding the transcript needs: the
	// identity of each registered message and, for those rows, only the
	// display columns. The stored message columns the identity replaces stay
	// unread.
	TranscriptMessages TranscriptRead = iota
	// TranscriptColumns reads every stored column and no identity, to compare
	// rows with a recovery archive.
	TranscriptColumns
)

// transcriptReplacedColumns are the stored message columns an identity
// replaces. TranscriptMessages reads them only for rows without one.
var transcriptReplacedColumns = []string{
	"collaboration_json", "content", "reasoning_content", "reasoning", "tool_calls",
	"tool_result", "provider_items", "cache_control",
}

// LoadTranscript reads the transcript in sequence order in one SQLite read.
func LoadTranscript(db *sql.DB, sessionID string, read TranscriptRead) ([]TranscriptRow, error) {
	query, args := transcriptQuery(sessionID, read)
	return queryTranscript(db, query+` ORDER BY m.sequence_num, m.id`, args)
}

// LoadUnsealedTranscript starts after the last visible row accepted by the
// archive cut. Recovery checks only this suffix against its checkpoint.
func LoadUnsealedTranscript(db *sql.DB, sessionID string, cut ArchiveHead, read TranscriptRead) ([]TranscriptRow, error) {
	query, args := transcriptQuery(sessionID, read)
	return queryTranscript(db, query+` WHERE m.id>? ORDER BY m.sequence_num, m.id`, append(args, cut.VisibleThrough))
}

// TranscriptCursor names an exclusive boundary in the stored transcript.
// The row identity breaks ties when two records share a sequence number.
type TranscriptCursor struct {
	Sequence int
	RowID    int64
}

// TranscriptPage is a bounded oldest-to-newest page. Before is nil if there
// are no earlier stored rows. Message bodies, attribution and display fields
// are read from their existing owners with the same decoder as resume.
type TranscriptPage struct {
	Messages []MessageWithMeta
	Before   *TranscriptCursor
}

// LoadTranscriptPage seeks directly to the recent rows before a cursor. A nil
// cursor reads the last page. One lookup cannot scan or decode the predecessor
// pages, regardless of how much history lies before the boundary.
func LoadTranscriptPage(db *sql.DB, sessionID string, before *TranscriptCursor, limit int) (TranscriptPage, error) {
	const maxRows = 256
	if limit <= 0 || limit > maxRows {
		return TranscriptPage{}, fmt.Errorf("sessiondb: history page must contain 1 to %d rows", maxRows)
	}
	query, args := transcriptQuery(sessionID, TranscriptMessages)
	if before != nil {
		if before.RowID <= 0 {
			return TranscriptPage{}, fmt.Errorf("sessiondb: invalid history cursor")
		}
		query += ` WHERE (m.sequence_num, m.id) < (?, ?)`
		args = append(args, before.Sequence, before.RowID)
	}
	rows, err := queryTranscript(db, query+` ORDER BY m.sequence_num DESC, m.id DESC LIMIT ?`, append(args, limit+1))
	if err != nil {
		return TranscriptPage{}, err
	}
	var page TranscriptPage
	if len(rows) > limit {
		rows = rows[:limit]
		oldest := rows[len(rows)-1]
		page.Before = &TranscriptCursor{Sequence: oldest.SequenceNum, RowID: oldest.rowID}
	}
	slices.Reverse(rows)
	page.Messages, err = HydrateTranscript(rows)
	if err != nil {
		return TranscriptPage{}, err
	}
	return page, nil
}

// TranscriptTime is when the row at a page boundary was accepted. Records that
// other tables own belong to the page whose time they have.
func TranscriptTime(db *sql.DB, at TranscriptCursor) (time.Time, error) {
	var created, accepted int64
	err := db.QueryRow(`SELECT m.created_at, COALESCE(i.created_at,0) FROM messages m
		LEFT JOIN immutable_message_identities i ON i.internal_id=m.internal_id WHERE m.id=?`, at.RowID).Scan(&created, &accepted)
	if err != nil {
		return time.Time{}, fmt.Errorf("sessiondb: read history boundary: %w", err)
	}
	if accepted > 0 && accepted < created {
		created = accepted
	}
	return time.Unix(0, created), nil
}

// transcriptQuery is the transcript select without a range or order.
func transcriptQuery(sessionID string, read TranscriptRead) (string, []any) {
	column := func(name string) string { return "m." + name }
	identity, registered := "NULL", "0"
	var args []any
	if read == TranscriptMessages {
		// SQLite reads a column only when it evaluates it, so a replaced
		// column of a row with an identity costs nothing.
		registered = "COALESCE(i.session_id=?1 AND m.internal_id<>'', 0)"
		column = func(name string) string {
			if slices.Contains(transcriptReplacedColumns, name) {
				return "CASE WHEN " + registered + " THEN NULL ELSE m." + name + " END"
			}
			return "m." + name
		}
		identity = "CASE WHEN " + registered + " THEN i.message_json END"
		args = append(args, sessionID)
	}
	query := `SELECT ` + column("role") + `, ` + column("origin") + `, ` + column("visibility") + `, ` + column("internal_id") + `, ` +
		column("collaboration_json") + `, ` + column("content") + `, ` + column("content_type") + `, ` + column("reasoning_content") + `, ` +
		column("reasoning") + `, ` + column("tool_calls") + `, ` + column("tool_name") + `, ` + column("tool_result") + `, ` +
		column("tool_call_id") + `, ` + column("tool_error") + `, ` + column("provider_items") + `, ` + column("cache_control") + `, ` +
		column("token_count") + `, ` + column("sequence_num") + `, ` + column("turn_number") + `, ` + column("agent_id") + `, ` +
		column("created_at") + `, ` + column("display_meta") + `, COALESCE(i.created_at,0), ` + identity + `, ` + registered + `, m.id
		FROM messages m LEFT JOIN immutable_message_identities i ON i.internal_id=m.internal_id`
	return query, args
}

func queryTranscript(db *sql.DB, query string, args []any) ([]TranscriptRow, error) {
	rows, err := db.Query(query, args...)
	if err != nil {
		return nil, fmt.Errorf("sessiondb: load transcript: %w", err)
	}
	return scanTranscriptRows(rows)
}

func scanTranscriptRows(rows *sql.Rows) ([]TranscriptRow, error) {
	defer rows.Close()
	var result []TranscriptRow
	for rows.Next() {
		var row TranscriptRow
		r := &row.MessageRow
		if err := rows.Scan(
			&r.Role, &r.Origin, &r.Visibility, &r.InternalID, &r.Collaboration,
			&r.Content, &r.ContentType, &r.ReasoningContent, &r.Reasoning,
			&r.ToolCalls, &r.ToolName, &r.ToolResult, &r.ToolCallID,
			&r.ToolError, &r.ProviderItems, &r.CacheControl, &r.TokenCount, &r.SequenceNum, &r.TurnNumber,
			&r.AgentID, &r.CreatedAt, &r.DisplayMeta, &r.FirstAcceptedAt, &row.identity, &row.registered, &row.rowID,
		); err != nil {
			return nil, fmt.Errorf("sessiondb: load transcript scan: %w", err)
		}
		result = append(result, row)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("sessiondb: load transcript rows: %w", err)
	}
	return result, nil
}

// HydrateTranscript builds the resumed transcript from rows read with
// TranscriptMessages. A registered message is its full immutable identity: the
// stored columns are a presentation projection that omits provider replay
// facts, and resumed state built from them conflicts with later recovery
// checkpoints. Display content, reference labels and attachments stay owned
// by the row. Rows are decoded in parallel and released as they are decoded.
func HydrateTranscript(rows []TranscriptRow) ([]MessageWithMeta, error) {
	if len(rows) == 0 {
		return nil, nil
	}
	result := make([]MessageWithMeta, len(rows))
	failures := make([]error, len(rows))
	decodeParallel(len(rows), func(i int) {
		row := &rows[i]
		shown := messageWithMetaFromRow(&row.MessageRow)
		if row.registered {
			identity, err := decodeMessageIdentity(row.identity)
			if err != nil {
				failures[i] = fmt.Errorf("sessiondb: decode message identity %q: %w", row.InternalID.String, err)
				return
			}
			if identity.InternalID != row.InternalID.String {
				failures[i] = &ContextMessageConflictError{InternalID: row.InternalID.String, Location: "resumed transcript identity"}
				return
			}
			identity.DisplayContent = shown.Msg.DisplayContent
			identity.ReferenceLabels = shown.Msg.ReferenceLabels
			identity.Attachments = shown.Msg.Attachments
			shown.Msg = identity
		}
		result[i] = shown
		*row = TranscriptRow{}
	})
	for _, err := range failures {
		if err != nil {
			return nil, err
		}
	}
	return result, nil
}

// decodeMessageIdentity decodes a registered identity, restoring the empty
// slices JSON cannot tell from absent ones.
func decodeMessageIdentity(raw []byte) (provider.ChatMessage, error) {
	var identity immutableMessageIdentity
	if err := json.Unmarshal(raw, &identity); err != nil {
		return provider.ChatMessage{}, err
	}
	if !identity.NilToolCalls && identity.Message.ToolCalls == nil {
		identity.Message.ToolCalls = []provider.ToolCall{}
	}
	if !identity.NilReasoningDetails && identity.Message.ReasoningDetails == nil {
		identity.Message.ReasoningDetails = []json.RawMessage{}
	}
	if !identity.NilProviderItems && identity.Message.ProviderItems == nil {
		identity.Message.ProviderItems = []provider.Item{}
	}
	return identity.Message, nil
}

// TranscriptEntries are the identity and stored row facts of each transcript
// row read with TranscriptColumns, in order, with each row's display metadata
// decoded in parallel.
func TranscriptEntries(rows []TranscriptRow) ([]string, []ContextMessageDelta, error) {
	ids := make([]string, len(rows))
	deltas := make([]ContextMessageDelta, len(rows))
	failures := make([]error, len(rows))
	decodeParallel(len(rows), func(i int) {
		row := &rows[i]
		ids[i] = row.InternalID.String
		deltas[i] = ContextMessageDelta{Turn: row.TurnNumber, CreatedAt: row.CreatedAt, AgentID: row.AgentID.String}
		if row.DisplayMeta.Valid && row.DisplayMeta.String != "" {
			failures[i] = json.Unmarshal([]byte(row.DisplayMeta.String), &deltas[i].Meta)
		}
	})
	for _, err := range failures {
		if err != nil {
			return nil, nil, err
		}
	}
	return ids, deltas, nil
}

// VerifyTranscriptRows checks every delta against the transcript row of its
// message, comparing exactly as a transcript append does. rows were read with
// TranscriptColumns; a resume checks a long history with the rows it already
// read instead of republishing it row by row.
func VerifyTranscriptRows(rows []TranscriptRow, deltas []ContextMessageDelta) error {
	if len(deltas) == 0 {
		return nil
	}
	wanted := make(map[string]int, len(deltas))
	for i, delta := range deltas {
		wanted[delta.Message.InternalID] = i
	}
	found := make([]*MessageRow, len(deltas))
	for r := range rows {
		i, ok := wanted[rows[r].InternalID.String]
		if !ok {
			continue
		}
		if found[i] != nil {
			return fmt.Errorf("sessiondb: duplicate immutable transcript id %q", rows[r].InternalID.String)
		}
		found[i] = &rows[r].MessageRow
	}
	failures := make([]error, len(deltas))
	decodeParallel(len(deltas), func(i int) {
		if found[i] == nil {
			failures[i] = &ContextMessageConflictError{deltas[i].Message.InternalID, "missing transcript row"}
			return
		}
		existing, err := decodePersistedMessage(*found[i])
		if err != nil {
			failures[i] = err
			return
		}
		desired := canonicalPersistedMessage(persistedMessage(deltas[i]))
		if !persistedMessageEqual(existing, transcriptPersistedProjection(desired)) {
			failures[i] = &ContextMessageConflictError{deltas[i].Message.InternalID, "transcript"}
		}
	})
	for _, err := range failures {
		if err != nil {
			return err
		}
	}
	return nil
}
