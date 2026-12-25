package sessiondb

import (
	"context"
	"database/sql"
	"errors"
	"fmt"

	"crude/internal/dataformat"
)

// importedV8 holds where an imported session came from. imported_session
// has one row: the source agent, its own session id, the digest of what was
// read and the complete source record as JSON (sessionimport.Session), so
// that nothing the source held is lost when the transcript shows only the
// conversation. imported_messages links each transcript message to its
// source message.
const importedV8 = `
CREATE TABLE IF NOT EXISTS imported_session (
    session_id        TEXT PRIMARY KEY,
    source            TEXT NOT NULL,
    source_name       TEXT NOT NULL,
    source_session_id TEXT NOT NULL,
    title             TEXT NOT NULL DEFAULT '',
    workspace         TEXT NOT NULL DEFAULT '',
    created_at        INTEGER NOT NULL DEFAULT 0,
    updated_at        INTEGER NOT NULL DEFAULT 0,
    imported_at       INTEGER NOT NULL,
    digest            TEXT NOT NULL,
    incomplete_json   TEXT NOT NULL DEFAULT '[]',
    record_json       BLOB NOT NULL
);
CREATE TABLE IF NOT EXISTS imported_messages (
    internal_id       TEXT PRIMARY KEY,
    position          INTEGER NOT NULL,
    source_message_id TEXT NOT NULL DEFAULT '',
    time_known        INTEGER NOT NULL DEFAULT 1
);
`

// addImportedSessions adds the record of imported sessions. Sessions saved
// before this version were not imported.
func addImportedSessions(ctx context.Context, u dataformat.Unit) error {
	_, err := u.Q.ExecContext(ctx, importedV8)
	u.Progress(1)
	return err
}

// ImportedSource is where an imported session came from.
type ImportedSource struct {
	SessionID       string
	Source          string
	SourceName      string
	SourceSessionID string
	Title           string
	Workspace       string
	// CreatedAt, UpdatedAt and ImportedAt are Unix nanoseconds; the first
	// two are 0 when the source did not record them.
	CreatedAt, UpdatedAt, ImportedAt int64
	Digest                           string
	// IncompleteJSON lists, as a JSON array of text, what the source did not
	// hold in full.
	IncompleteJSON string
}

// ImportedMessage links a transcript message to its source message.
type ImportedMessage struct {
	InternalID      string
	Position        int
	SourceMessageID string
	// TimeKnown is false when the source recorded no time for the message.
	// The transcript row then has the time of the message before it, only
	// to keep its place; that time is not the source's.
	TimeKnown bool
}

// SaveImported records the source of an imported session in one
// transaction with its message links.
func SaveImported(ctx context.Context, db *sql.DB, source ImportedSource, record []byte, messages []ImportedMessage) error {
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := tx.ExecContext(ctx, `INSERT INTO imported_session (session_id, source, source_name, source_session_id, title, workspace,
		created_at, updated_at, imported_at, digest, incomplete_json, record_json) VALUES (?,?,?,?,?,?,?,?,?,?,?,?)`,
		source.SessionID, source.Source, source.SourceName, source.SourceSessionID, source.Title, source.Workspace,
		source.CreatedAt, source.UpdatedAt, source.ImportedAt, source.Digest, source.IncompleteJSON, record); err != nil {
		return fmt.Errorf("sessiondb: save import source: %w", err)
	}
	for _, m := range messages {
		if _, err := tx.ExecContext(ctx, `INSERT INTO imported_messages (internal_id, position, source_message_id, time_known) VALUES (?,?,?,?)`,
			m.InternalID, m.Position, m.SourceMessageID, m.TimeKnown); err != nil {
			return fmt.Errorf("sessiondb: save import link: %w", err)
		}
	}
	return tx.Commit()
}

// LoadImported returns where a session came from, or false for a session
// that was not imported.
func LoadImported(ctx context.Context, db *sql.DB) (ImportedSource, bool, error) {
	var s ImportedSource
	err := db.QueryRowContext(ctx, `SELECT session_id, source, source_name, source_session_id, title, workspace,
		created_at, updated_at, imported_at, digest, incomplete_json FROM imported_session LIMIT 1`).Scan(
		&s.SessionID, &s.Source, &s.SourceName, &s.SourceSessionID, &s.Title, &s.Workspace,
		&s.CreatedAt, &s.UpdatedAt, &s.ImportedAt, &s.Digest, &s.IncompleteJSON)
	if errors.Is(err, sql.ErrNoRows) {
		return ImportedSource{}, false, nil
	}
	if err != nil {
		return ImportedSource{}, false, fmt.Errorf("sessiondb: load import source: %w", err)
	}
	return s, true, nil
}

// LoadImportedRecord returns the complete source record of an imported
// session, as JSON.
func LoadImportedRecord(ctx context.Context, db *sql.DB) ([]byte, error) {
	var record []byte
	err := db.QueryRowContext(ctx, `SELECT record_json FROM imported_session LIMIT 1`).Scan(&record)
	if err != nil {
		return nil, fmt.Errorf("sessiondb: load import record: %w", err)
	}
	return record, nil
}

// LoadImportedMessages returns the source links of an imported session's
// messages, in transcript order.
func LoadImportedMessages(ctx context.Context, db *sql.DB) ([]ImportedMessage, error) {
	rows, err := db.QueryContext(ctx, `SELECT internal_id, position, source_message_id, time_known FROM imported_messages ORDER BY position`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []ImportedMessage
	for rows.Next() {
		var m ImportedMessage
		if err := rows.Scan(&m.InternalID, &m.Position, &m.SourceMessageID, &m.TimeKnown); err != nil {
			return nil, err
		}
		out = append(out, m)
	}
	return out, rows.Err()
}
