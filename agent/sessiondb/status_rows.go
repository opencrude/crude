package sessiondb

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"time"

	"crude/agent/provider"
	"crude/types/attachment"
	"crude/types/conversation"
)

// CancelledInput retains only the display evidence of a cancelled send, not
// its executable payload, worktree binding or model context.
type CancelledInput struct {
	Text        string
	Origin      provider.MessageOrigin
	Attachments []attachment.Target `json:",omitempty"`
}

// StatusRow is a durable transcript line for a change the user made to the
// session. Cancelled sends have a typed display body instead of a status label.
type StatusRow struct {
	ID        string
	Phase     string
	Content   string
	CreatedAt time.Time
	Input     *CancelledInput
}

func appendStatusRow(db interface {
	Exec(string, ...any) (sql.Result, error)
}, row StatusRow) error {
	content := row.Content
	if row.Phase == conversation.InputCancelled {
		if row.Input == nil || row.ID == "" {
			return fmt.Errorf("sessiondb: missing cancelled input")
		}
		raw, err := json.Marshal(row.Input)
		if err != nil {
			return err
		}
		content = string(raw)
	}
	if _, err := db.Exec(`INSERT INTO session_status_rows (id, phase, content, created_at) VALUES (?, ?, ?, ?)`,
		row.ID, row.Phase, content, row.CreatedAt.UnixNano()); err != nil {
		return fmt.Errorf("sessiondb: append status row: %w", err)
	}
	return nil
}

// AppendStatusRow adds one standalone session change to the transcript.
func AppendStatusRow(db *sql.DB, row StatusRow) error {
	if db == nil {
		return nil
	}
	return appendStatusRow(db, row)
}

// ListStatusRows returns the rows in the order they were recorded. Chats from
// before the header showed the access have rows about it; they stay hidden.
func ListStatusRows(db *sql.DB) ([]StatusRow, error) {
	if db == nil {
		return nil, nil
	}
	rows, err := db.Query(`SELECT id, phase, content, created_at FROM session_status_rows
WHERE phase NOT IN ('yolo_enabled', 'yolo_disabled', 'session_review') ORDER BY created_at, id`)
	if err != nil {
		return nil, fmt.Errorf("sessiondb: list status rows: %w", err)
	}
	defer func() { _ = rows.Close() }()
	var out []StatusRow
	for rows.Next() {
		var row StatusRow
		var created int64
		if err := rows.Scan(&row.ID, &row.Phase, &row.Content, &created); err != nil {
			return nil, fmt.Errorf("sessiondb: scan status row: %w", err)
		}
		row.CreatedAt = time.Unix(0, created)
		if row.Phase == conversation.InputCancelled {
			row.Input = new(CancelledInput)
			if err := json.Unmarshal([]byte(row.Content), row.Input); err != nil {
				return nil, fmt.Errorf("sessiondb: read cancelled input: %w", err)
			}
			row.Content = ""
		}
		out = append(out, row)
	}
	return out, rows.Err()
}
