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
	CreatedAt      time.Time `json:"created_at"`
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
	ids, next := []int64{q.MessageID}, int64(0)
	if q.MessageID == 0 {
		ids, next, err = transcriptMatches(ctx, tx, agentID, transcriptOwner, q)
		if err != nil || len(ids) == 0 {
			return nil, next, err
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
	var entries []TranscriptEntry
	for rows.Next() {
		var entry TranscriptEntry
		var created int64
		var content, contentType, calls, result string
		if err := rows.Scan(&entry.ID, &entry.Role, &entry.Origin, &entry.Turn, &created, &content, &contentType, &calls, &result, &entry.ToolCallID, &entry.ToolError); err != nil {
			return nil, 0, err
		}
		entry.CreatedAt = time.Unix(0, created).UTC()
		body := transcriptBody(content, contentType, calls, result)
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
			return nil, 0, errors.New("text offset is after the end of this message")
		}
		for start > 0 && start < int64(len(body)) && !utf8.RuneStart(body[start]) {
			if q.MessageID != 0 {
				return nil, 0, errors.New("text offset must start at a UTF-8 character boundary; use next_text_offset")
			}
			start--
		}
		end := min(int64(len(body)), start+int64(q.MaxBytes))
		for end < int64(len(body)) && !utf8.RuneStart(body[end]) {
			end--
		}
		entry.Text, entry.TextOffset, entry.TextBytes = strings.Clone(body[start:end]), start, int64(len(body))
		if end < int64(len(body)) {
			entry.NextTextOffset = &end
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

// Scan candidates in primary-key order, emitting even nonmatches so SQLite
// can yield between messages. A LIMIT on matching rows alone does not bound
// the scan. Use one direct upper bound so a continuation seeks to that range
// instead of testing the text of newer rows again.
func transcriptMatches(ctx context.Context, tx *sql.Tx, agentID, transcriptOwner string, q TranscriptQuery) ([]int64, int64, error) {
	upper := int64(math.MaxInt64)
	if q.Before > 0 {
		upper = q.Before - 1
	}
	rows, err := tx.QueryContext(ctx, `SELECT id, CASE
		WHEN `+transcriptRows+` THEN CASE WHEN ?='' THEN 1 ELSE
			instr(lower(COALESCE(content,'')||char(10)||COALESCE(tool_calls,'')||char(10)||COALESCE(tool_result,'')), lower(?))>0 END
		ELSE 0 END
		FROM messages WHERE id<=? ORDER BY id DESC LIMIT ?`,
		agentID, transcriptOwner, q.Query, q.Query, upper, transcriptScanRows)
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
	if calls == "" || json.Unmarshal([]byte(calls), &toolCalls) != nil || len(toolCalls) == 0 {
		return text
	}
	var body strings.Builder
	body.WriteString(text)
	for _, call := range toolCalls {
		if body.Len() > 0 {
			body.WriteByte('\n')
		}
		fmt.Fprintf(&body, "tool_call name=%q id=%q arguments:\n%s", call.Function.Name, call.ID, call.Function.Arguments)
	}
	return body.String()
}
