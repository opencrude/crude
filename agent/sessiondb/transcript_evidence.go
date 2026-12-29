package sessiondb

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"

	"crude/agent/provider"
)

// TranscriptEntry is one exact message of an agent's own transcript: what the
// model said, the calls it made and the results it got, including messages a
// checkpoint replaced. Reasoning is never returned.
type TranscriptEntry struct {
	ID             int64     `json:"message_id"`
	Turn           int       `json:"turn"`
	Role           string    `json:"role"`
	Origin         string    `json:"origin"`
	CreatedAt      time.Time `json:"created_at,omitzero"` // unknown in a run that has not ended
	ToolCallID     string    `json:"tool_call_id,omitempty"`
	ToolError      bool      `json:"tool_error,omitempty"`
	Text           string    `json:"text"`
	TextOffset     int64     `json:"text_offset"`
	TextBytes      int64     `json:"text_bytes"`
	NextTextOffset *int64    `json:"next_text_offset,omitempty"`
}

// TranscriptQuery selects entries newest first. Query matches message text,
// tool calls and results without case; Before is the keyset cursor of the
// previous page. MessageID with Offset reads one exact entry instead.
type TranscriptQuery struct {
	Query     string
	Before    int64
	MessageID int64
	Offset    int64
	Limit     int
	MaxBytes  int
}

const transcriptRows = `agent_id IN (?,?)`

// Leave time in the command's hard deadline to open the database and read the
// matched messages. Bound by both rows and elapsed time: tool results vary
// greatly in size. The cursor makes an incomplete scan useful, even at zero
// matches, without treating it as the end of the transcript.
const (
	transcriptScanRows = 2048
	transcriptScanTime = 750 * time.Millisecond

	// openRunID is the first message ID of a run that has not ended. The
	// messages table gets such a run at its end, and until then its archive
	// has all of it, also what checkpoints replaced. The ID adds the position
	// there, so these messages are newer than all others.
	openRunID = int64(1) << 40
)

// InspectTranscript reads an agent's transcript rows. It returns the entries
// and the exclusive cursor for the next unsearched range, or 0 when the scan
// reached the end. A batch can have no matches and still have a continuation.
// A match shows the text around its first occurrence.
func InspectTranscript(ctx context.Context, db *sql.DB, agentID, transcriptOwner string, q TranscriptQuery) ([]TranscriptEntry, int64, error) {
	if q.Limit < 1 || q.Limit > 32 || q.MaxBytes < utf8.UTFMax || q.MaxBytes > 16384 || q.Before < 0 || q.MessageID < 0 || q.Offset < 0 || q.Offset >= 1<<32 {
		return nil, 0, errors.New("invalid transcript range")
	}
	var match *regexp.Regexp
	if q.Query != "" {
		match = regexp.MustCompile("(?i)" + regexp.QuoteMeta(q.Query))
	}
	tx, err := db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return nil, 0, err
	}
	defer func() { _ = tx.Rollback() }()
	var entries []TranscriptEntry
	if q.MessageID >= openRunID || q.MessageID == 0 && (q.Before == 0 || q.Before > openRunID) {
		run, next, err := openRunEntries(ctx, tx, agentID, transcriptOwner, q, match)
		if err != nil || q.MessageID != 0 || next != 0 {
			return run, next, err
		}
		entries, q.Limit, q.Before = run, q.Limit-len(run), openRunID
		if q.Limit == 0 {
			return entries, openRunID, nil
		}
	}
	ids, next := []int64{q.MessageID}, int64(0)
	if q.MessageID == 0 {
		ids, next, err = transcriptMatches(ctx, tx, agentID, transcriptOwner, q)
		if err != nil || len(ids) == 0 {
			return entries, next, err
		}
	}
	args := make([]any, 0, 2+len(ids))
	args = append(args, agentID, transcriptOwner)
	for _, id := range ids {
		args = append(args, id)
	}
	const columns = `id, role, origin, turn_number, created_at, COALESCE(content,''), content_type, COALESCE(tool_calls,''), COALESCE(tool_result,''), COALESCE(tool_call_id,''), tool_error`
	rows, err := tx.QueryContext(ctx, `SELECT `+columns+` FROM messages WHERE `+transcriptRows+
		` AND id IN (`+strings.Repeat("?,", len(ids)-1)+`?) ORDER BY id DESC`, args...)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()
	for rows.Next() {
		var entry TranscriptEntry
		var created int64
		var content, contentType, calls, result string
		if err := rows.Scan(&entry.ID, &entry.Role, &entry.Origin, &entry.Turn, &created, &content, &contentType, &calls, &result, &entry.ToolCallID, &entry.ToolError); err != nil {
			return nil, 0, err
		}
		entry.CreatedAt = time.Unix(0, created).UTC()
		body := transcriptBody(content, contentType, calls, result)
		if err := entry.show(body, q, match); err != nil {
			return nil, 0, err
		}
		entries = append(entries, entry)
	}
	if err := rows.Err(); err != nil {
		return nil, 0, err
	}
	if q.MessageID != 0 && len(entries) == 0 {
		return nil, 0, errors.New("this message is not in the agent's transcript")
	}
	return entries, next, nil
}

// show puts the part of body into e that q asks for: from its offset, or around
// the first match.
func (e *TranscriptEntry) show(body string, q TranscriptQuery, match *regexp.Regexp) error {
	start := q.Offset
	if q.MessageID == 0 {
		start = 0
		if match != nil {
			// The SQL filter folds ASCII only; a row it admits on other
			// text simply shows from its start.
			if found := match.FindStringIndex(body); found != nil {
				start = int64(max(0, found[0]-q.MaxBytes/4))
			}
		}
	}
	if start > int64(len(body)) {
		return errors.New("text offset is after the end of this message")
	}
	for start > 0 && start < int64(len(body)) && !utf8.RuneStart(body[start]) {
		if q.MessageID != 0 {
			return errors.New("text offset must start at a UTF-8 character boundary; use next_text_offset")
		}
		start--
	}
	end := min(int64(len(body)), start+int64(q.MaxBytes))
	for end < int64(len(body)) && !utf8.RuneStart(body[end]) {
		end--
	}
	e.Text, e.TextOffset, e.TextBytes = strings.Clone(body[start:end]), start, int64(len(body))
	if end < int64(len(body)) {
		e.NextTextOffset = &end
	}
	return nil
}

// openRunEntries reads the run of the agent that has not ended, newest first.
// next is the cursor when messages are left there. It is 0 at the end of the
// run, and without one.
func openRunEntries(ctx context.Context, tx *sql.Tx, agentID, transcriptOwner string, q TranscriptQuery, match *regexp.Regexp) (entries []TranscriptEntry, next int64, err error) {
	var list int64
	var turn int
	err = tx.QueryRowContext(ctx, `SELECT l.list_id, COALESCE((SELECT max(turn_number) FROM messages WHERE `+transcriptRows+`), 0)
		FROM agent_recoveries r JOIN agent_recovery_lists l ON l.incident_id=r.incident_id AND l.field='archive'
		WHERE r.`+transcriptRows+` AND r.ended_at IS NULL ORDER BY r.updated_at DESC LIMIT 1`,
		agentID, transcriptOwner, agentID, transcriptOwner).Scan(&list, &turn)
	if errors.Is(err, sql.ErrNoRows) {
		if q.MessageID != 0 {
			err = errors.New("the run of this message has ended; search for its text to get its new message_id")
		} else {
			err = nil
		}
		return nil, 0, err
	}
	if err != nil {
		return nil, 0, err
	}
	first, last := int64(0), int64(math.MaxInt64)
	switch {
	case q.MessageID != 0:
		first, last = q.MessageID-openRunID, q.MessageID-openRunID
	case q.Before != 0:
		last = q.Before - openRunID - 1
	}
	// Most rows are without a match. Find that out in SQLite, by one word that
	// JSON does not escape, and decode only the others.
	rows, err := tx.QueryContext(ctx, `SELECT position, CASE WHEN ?='' OR instr(lower(CAST(message_json AS TEXT)), ?)>0 THEN CAST(message_json AS TEXT) END
		FROM agent_message_list_rows WHERE list_id=? AND position BETWEEN ? AND ? ORDER BY position DESC LIMIT ?`,
		longestWord(q.Query), longestWord(q.Query), list, first, last, transcriptScanRows)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()
	stopAt, scanned := time.Now().Add(transcriptScanTime), 0
	for rows.Next() {
		var position int64
		var raw []byte
		if err := rows.Scan(&position, &raw); err != nil {
			return nil, 0, err
		}
		if scanned++; scanned > 1 && time.Now().After(stopAt) {
			return entries, openRunID + position + 1, nil
		}
		next = openRunID + position
		if raw == nil {
			continue
		}
		var m struct {
			InternalID string                  `json:"internal_id"`
			Role       string                  `json:"role"`
			Origin     provider.MessageOrigin  `json:"origin"`
			Content    provider.MessageContent `json:"content"`
			ToolCalls  []provider.ToolCall     `json:"tool_calls"`
			ToolCallID string                  `json:"tool_call_id"`
			ToolError  bool                    `json:"tool_error"`
		}
		if err := json.Unmarshal(raw, &m); err != nil {
			return nil, 0, fmt.Errorf("read message %d of the open run: %w", position, err)
		}
		if q.MessageID == 0 && m.InternalID != "" {
			var stored int
			switch err := tx.QueryRowContext(ctx, `SELECT turn_number FROM messages WHERE internal_id=? LIMIT 1`, m.InternalID).Scan(&stored); {
			case errors.Is(err, sql.ErrNoRows):
			case err != nil:
				return nil, 0, err
			case stored < turn:
				return entries, 0, nil // the rest of the archive is from ended runs
			default:
				continue // the messages table has it
			}
		}
		body := withToolCalls(m.Content.ContentDescription(), m.ToolCalls)
		if q.MessageID == 0 && match != nil && !match.MatchString(body) {
			continue
		}
		if q.MessageID == 0 && len(entries) == q.Limit {
			return entries, openRunID + position + 1, nil // This match was not returned.
		}
		entry := TranscriptEntry{ID: openRunID + position, Turn: turn, Role: m.Role, Origin: string(m.Origin), ToolCallID: m.ToolCallID, ToolError: m.ToolError}
		if err := entry.show(body, q, match); err != nil {
			return nil, 0, err
		}
		entries = append(entries, entry)
	}
	if err := rows.Err(); err != nil {
		return nil, 0, err
	}
	if q.MessageID != 0 && len(entries) == 0 {
		return nil, 0, errors.New("this message is not in the agent's transcript")
	}
	if scanned < transcriptScanRows {
		next = 0
	}
	return entries, next, nil
}

// longestWord returns the longest run of ASCII letters and digits, in lower case.
func longestWord(text string) string {
	longest := ""
	for word := range strings.FieldsFuncSeq(text, func(r rune) bool {
		return (r < '0' || r > '9') && (r < 'a' || r > 'z') && (r < 'A' || r > 'Z')
	}) {
		if len(word) > len(longest) {
			longest = word
		}
	}
	return strings.ToLower(longest)
}

// Scan candidates in primary-key order, emitting even nonmatches so SQLite
// can yield between messages. A LIMIT on matching rows alone does not bound
// the scan. Use one direct upper bound so a continuation seeks to that range
// instead of testing the text of newer rows again.
func transcriptMatches(ctx context.Context, tx *sql.Tx, agentID, transcriptOwner string, q TranscriptQuery) ([]int64, int64, error) {
	upper := int64(math.MaxInt64)
	if q.Before > 0 {
		upper = q.Before - 1
	}
	// Arguments are JSON text inside JSON, so quotes and line breaks are escaped.
	inCalls, err := json.Marshal(q.Query)
	if err != nil {
		return nil, 0, err
	}
	rows, err := tx.QueryContext(ctx, `SELECT id, CASE
		WHEN `+transcriptRows+` THEN CASE WHEN ?='' THEN 1 ELSE
			instr(lower(COALESCE(content,'')||char(10)||COALESCE(tool_result,'')), lower(?))>0 OR instr(lower(COALESCE(tool_calls,'')), lower(?))>0 END
		ELSE 0 END
		FROM messages WHERE id<=? ORDER BY id DESC LIMIT ?`,
		agentID, transcriptOwner, q.Query, q.Query, string(inCalls[1:len(inCalls)-1]), upper, transcriptScanRows)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()
	stopAt := time.Now().Add(transcriptScanTime)
	var ids []int64
	var last int64
	for scanned := 1; rows.Next(); scanned++ {
		var id int64
		var matches bool
		if err := rows.Scan(&id, &matches); err != nil {
			return nil, 0, err
		}
		if matches {
			if len(ids) == q.Limit {
				return ids, last, nil // This match was not returned.
			}
			ids = append(ids, id)
		}
		last = id
		if scanned == transcriptScanRows || time.Now().After(stopAt) {
			return ids, last, nil
		}
	}
	return ids, 0, rows.Err()
}

// transcriptBody is the exact text of one row: its content (images named, not
// embedded), then each tool call with its exact arguments, or the tool result.
func transcriptBody(content, contentType, calls, result string) string {
	text := content
	if contentType == "multipart" {
		var parts provider.MessageContent
		if json.Unmarshal([]byte(content), &parts) == nil {
			text = parts.ContentDescription()
		}
	} else if result != "" {
		text = result
	}
	var toolCalls []provider.ToolCall
	if calls != "" {
		_ = json.Unmarshal([]byte(calls), &toolCalls)
	}
	return withToolCalls(text, toolCalls)
}

// withToolCalls adds each call with its exact arguments to the text.
func withToolCalls(text string, calls []provider.ToolCall) string {
	if len(calls) == 0 {
		return text
	}
	var body strings.Builder
	body.WriteString(text)
	for _, call := range calls {
		if body.Len() > 0 {
			body.WriteByte('\n')
		}
		fmt.Fprintf(&body, "tool_call name=%q id=%q arguments:\n%s", call.Function.Name, call.ID, call.Function.Arguments)
	}
	return body.String()
}
