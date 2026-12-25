package clientstate

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
)

// DocumentNotes names a private profile's notes for a file.
// A session, another client or a replacement attachment cannot write them.
type DocumentNotes struct {
	Store      *Store
	Attachment Attachment
	Workspace  string
}

const documentNotesSchema = `CREATE TABLE IF NOT EXISTS document_notes_v1 (
 client_id TEXT NOT NULL, workspace_id TEXT NOT NULL, document TEXT NOT NULL,
 revision INTEGER NOT NULL, data BLOB NOT NULL,
 PRIMARY KEY(client_id,workspace_id,document));`

func (n DocumentNotes) transaction(ctx context.Context, key string, fn func(*sql.Conn) error) error {
	a := n.Attachment
	if n.Store == nil || validateViewMemory(a, n.Workspace) != nil || !validID(key) {
		return ErrInvalid
	}
	return n.Store.transaction(ctx, func(c *sql.Conn) error {
		if err := authorize(ctx, c, a.ClientID, a.Epoch); err != nil {
			return err
		}
		if _, err := c.ExecContext(ctx, documentNotesSchema); err != nil {
			return err
		}
		return fn(c)
	})
}

const maxNoteBytes = 16 << 20

// Move gives the set of one key to another key, whose own set it replaces. It
// keeps the revision. Nothing happens when from has no set.
func (n DocumentNotes) Move(ctx context.Context, from, to string) error {
	if !validID(from) {
		return ErrInvalid
	}
	if from == to {
		return nil
	}
	return n.transaction(ctx, to, func(c *sql.Conn) error {
		_, err := c.ExecContext(ctx, `DELETE FROM document_notes_v1 WHERE client_id=? AND workspace_id=? AND document=?
 AND EXISTS (SELECT 1 FROM document_notes_v1 WHERE client_id=? AND workspace_id=? AND document=?)`,
			n.Attachment.ClientID, n.Workspace, to, n.Attachment.ClientID, n.Workspace, from)
		if err == nil {
			_, err = c.ExecContext(ctx, `UPDATE document_notes_v1 SET document=? WHERE client_id=? AND workspace_id=? AND document=?`,
				to, n.Attachment.ClientID, n.Workspace, from)
		}
		return err
	})
}

// Load returns the last committed version. An absent set starts at revision zero.
func (n DocumentNotes) Load(ctx context.Context, key string) ([]byte, int64, error) {
	var data []byte
	var rev int64
	err := n.transaction(ctx, key, func(c *sql.Conn) error {
		err := c.QueryRowContext(ctx, `SELECT revision,data FROM document_notes_v1 WHERE client_id=? AND workspace_id=? AND document=?`, n.Attachment.ClientID, n.Workspace, key).Scan(&rev, &data)
		if errors.Is(err, sql.ErrNoRows) {
			return nil
		}
		if err == nil && (rev <= 0 || len(data) > maxNoteBytes || !json.Valid(data)) {
			return ErrInvalid
		}
		return err
	})
	return data, rev, err
}

// Save commits the entire edit, including multi-page highlights, or none of it.
func (n DocumentNotes) Save(ctx context.Context, key string, previous int64, data []byte) error {
	if previous < 0 || len(data) > maxNoteBytes || !json.Valid(data) {
		return ErrInvalid
	}
	return n.transaction(ctx, key, func(c *sql.Conn) error {
		var result sql.Result
		var err error
		if previous == 0 {
			result, err = c.ExecContext(ctx, `INSERT INTO document_notes_v1 VALUES (?,?,?,1,?) ON CONFLICT DO NOTHING`, n.Attachment.ClientID, n.Workspace, key, data)
		} else {
			result, err = c.ExecContext(ctx, `UPDATE document_notes_v1 SET revision=revision+1,data=? WHERE client_id=? AND workspace_id=? AND document=? AND revision=?`, data, n.Attachment.ClientID, n.Workspace, key, previous)
		}
		if err != nil {
			return err
		}
		count, err := result.RowsAffected()
		if err == nil && count != 1 {
			return ErrConflict
		}
		return err
	})
}
