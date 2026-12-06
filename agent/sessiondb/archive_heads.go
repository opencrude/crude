package sessiondb

import (
	"database/sql"
	"errors"
	"fmt"
	"sort"
	"strings"

	"crude/agent/prompt"
	"crude/agent/provider"
)

// ArchiveHead identifies an exact accepted prefix of the root archive. Its
// revision is the publication that advanced it, not the current provider
// context revision. Compaction does not reorder or replace the archive.
type ArchiveHead struct {
	Count          int64
	Revision       uint64
	LastID         string
	VisibleThrough int64
}

// ArchiveAdvance extends one proven head with newly finalized messages, in
// archive order. It never replaces earlier membership. These messages can
// include control or compaction evidence that never appears in the transcript.
type ArchiveAdvance struct {
	Expected ArchiveHead
	Append   []provider.ChatMessage
}

// ErrArchiveDirty reports a change outside the accepted publication path.
var ErrArchiveDirty = errors.New("sessiondb: accepted root archive was changed")

const archiveHeadsV5 = `
CREATE TABLE IF NOT EXISTS root_archive_heads (
    session_id TEXT PRIMARY KEY REFERENCES sessions(id) ON UPDATE CASCADE ON DELETE CASCADE,
    count      INTEGER NOT NULL CHECK(count >= 0),
    revision   INTEGER NOT NULL CHECK(revision > 0),
    last_id    TEXT NOT NULL,
    visible_through INTEGER NOT NULL CHECK(visible_through >= 0),
    dirty      INTEGER NOT NULL DEFAULT 0
);
CREATE TABLE IF NOT EXISTS root_archive_cuts (
    session_id TEXT NOT NULL REFERENCES root_archive_heads(session_id) ON UPDATE CASCADE ON DELETE CASCADE,
    revision   INTEGER NOT NULL,
    count      INTEGER NOT NULL,
    last_id    TEXT NOT NULL,
    visible_through INTEGER NOT NULL,
    PRIMARY KEY (session_id, revision)
);
CREATE TABLE IF NOT EXISTS root_archive_entries (
    session_id TEXT NOT NULL REFERENCES root_archive_heads(session_id) ON UPDATE CASCADE ON DELETE CASCADE,
    position   INTEGER NOT NULL CHECK(position > 0),
    internal_id TEXT NOT NULL REFERENCES immutable_message_identities(internal_id),
    review_kind INTEGER NOT NULL DEFAULT 0,
    PRIMARY KEY (session_id, position),
    UNIQUE (session_id, internal_id)
);
CREATE INDEX IF NOT EXISTS idx_root_archive_entry_identity ON root_archive_entries(internal_id, session_id);
CREATE INDEX IF NOT EXISTS idx_root_archive_reviews ON root_archive_entries(session_id, review_kind, position);
CREATE TABLE IF NOT EXISTS root_archive_memories (
    session_id TEXT NOT NULL REFERENCES root_archive_heads(session_id) ON UPDATE CASCADE ON DELETE CASCADE,
    memory_id TEXT NOT NULL,
    revision INTEGER NOT NULL,
    PRIMARY KEY (session_id, memory_id, revision)
);
CREATE TRIGGER IF NOT EXISTS root_archive_identity_changed
AFTER UPDATE OF message_json, created_at ON immutable_message_identities
WHEN EXISTS (SELECT 1 FROM root_archive_entries e WHERE e.session_id=OLD.session_id AND e.internal_id=OLD.internal_id)
BEGIN
    UPDATE root_archive_heads SET dirty=1 WHERE session_id=OLD.session_id;
END;
CREATE TRIGGER IF NOT EXISTS root_archive_identity_removed
AFTER DELETE ON immutable_message_identities
WHEN EXISTS (SELECT 1 FROM root_archive_entries e WHERE e.session_id=OLD.session_id AND e.internal_id=OLD.internal_id)
BEGIN
    UPDATE root_archive_heads SET dirty=1 WHERE session_id=OLD.session_id;
END;
CREATE TRIGGER IF NOT EXISTS root_archive_entry_changed
AFTER UPDATE OF position, internal_id, review_kind ON root_archive_entries
BEGIN
    UPDATE root_archive_heads SET dirty=1 WHERE session_id=OLD.session_id;
END;
CREATE TRIGGER IF NOT EXISTS root_archive_entry_removed
AFTER DELETE ON root_archive_entries
BEGIN
    UPDATE root_archive_heads SET dirty=1 WHERE session_id=OLD.session_id;
END;
CREATE TRIGGER IF NOT EXISTS root_archive_transcript_changed
AFTER UPDATE ON messages
BEGIN
    UPDATE root_archive_heads SET dirty=1 WHERE OLD.id <= visible_through OR NEW.id <= visible_through;
END;
CREATE TRIGGER IF NOT EXISTS root_archive_transcript_inserted
AFTER INSERT ON messages
BEGIN
    UPDATE root_archive_heads SET dirty=1 WHERE NEW.id <= visible_through;
END;
CREATE TRIGGER IF NOT EXISTS root_archive_transcript_removed
AFTER DELETE ON messages
BEGIN
    UPDATE root_archive_heads SET dirty=1 WHERE OLD.id <= visible_through;
END;
` + archiveReasoningV5

func readArchiveHead(db interface {
	QueryRow(string, ...any) *sql.Row
}, sessionID string) (ArchiveHead, bool, error) {
	var head ArchiveHead
	var dirty bool
	err := db.QueryRow(`SELECT count,revision,last_id,visible_through,dirty FROM root_archive_heads WHERE session_id=?`, sessionID).
		Scan(&head.Count, &head.Revision, &head.LastID, &head.VisibleThrough, &dirty)
	if errors.Is(err, sql.ErrNoRows) {
		return ArchiveHead{}, false, nil
	}
	if err != nil {
		return ArchiveHead{}, false, err
	}
	if dirty {
		return ArchiveHead{}, false, ErrArchiveDirty
	}
	return head, true, nil
}

func verifyArchiveCut(tx *sql.Tx, sessionID string, cut ArchiveHead) error {
	head, exists, err := readArchiveHead(tx, sessionID)
	if err != nil {
		return err
	}
	if !exists || head.Revision < cut.Revision {
		return errors.New("sessiondb: recovery refers to an unavailable archive cut")
	}
	var stored ArchiveHead
	stored.Revision = cut.Revision
	err = tx.QueryRow(`SELECT count,last_id,visible_through FROM root_archive_cuts WHERE session_id=? AND revision=?`,
		sessionID, cut.Revision).Scan(&stored.Count, &stored.LastID, &stored.VisibleThrough)
	if err != nil {
		return err
	}
	if stored != cut {
		return errors.New("sessiondb: recovery archive cut does not match the accepted prefix")
	}
	return nil
}

// LoadArchiveHead reads the durable accepted prefix without walking its rows.
// A false result means this session has not established its archived prefix.
func LoadArchiveHead(db *sql.DB, sessionID string) (ArchiveHead, bool, error) {
	return readArchiveHead(db, sessionID)
}

// LoadArchiveWindow reads only an exact range of accepted identities. It
// refuses gaps instead of allowing an absent message to pass as an empty one.
func LoadArchiveWindow(db *sql.DB, sessionID string, head ArchiveHead, after int64, limit int) ([]provider.ChatMessage, error) {
	const maxRows = 256
	if limit <= 0 || limit > maxRows || after < 0 || after > head.Count {
		return nil, errors.New("sessiondb: invalid root archive window")
	}
	tx, err := db.Begin()
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback() }()
	current, ok, err := readArchiveHead(tx, sessionID)
	if err != nil {
		return nil, err
	}
	if !ok || current != head {
		return nil, errors.New("sessiondb: accepted root archive head changed")
	}
	n := min(int64(limit), head.Count-after)
	rows, err := tx.Query(`SELECT e.position,e.internal_id,i.message_json FROM root_archive_entries e
		JOIN immutable_message_identities i ON i.internal_id=e.internal_id AND i.session_id=e.session_id AND i.agent_id=e.session_id
		WHERE e.session_id=? AND e.position>? AND e.position<=? ORDER BY e.position`, sessionID, after, after+n)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	messages := make([]provider.ChatMessage, 0, n)
	for rows.Next() {
		var position int64
		var id string
		var body []byte
		if err := rows.Scan(&position, &id, &body); err != nil {
			return nil, err
		}
		if position != after+int64(len(messages))+1 {
			return nil, errors.New("sessiondb: accepted root archive has a gap")
		}
		message, err := decodeMessageIdentity(body)
		if err != nil {
			return nil, fmt.Errorf("sessiondb: decode accepted archive identity: %w", err)
		}
		if message.InternalID != id {
			return nil, &ContextMessageConflictError{InternalID: id, Location: "accepted archive"}
		}
		messages = append(messages, message)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if int64(len(messages)) != n {
		return nil, errors.New("sessiondb: accepted root archive has missing messages")
	}
	return messages, tx.Commit()
}

func advanceArchiveTx(tx *sql.Tx, sessionID string, revision uint64, advance *ArchiveAdvance) (ArchiveHead, error) {
	head, exists, err := readArchiveHead(tx, sessionID)
	if err != nil {
		return ArchiveHead{}, err
	}
	if head != advance.Expected {
		return ArchiveHead{}, fmt.Errorf("sessiondb: accepted root archive head changed")
	}
	if !exists {
		if _, err := tx.Exec(`INSERT INTO root_archive_heads(session_id,count,revision,last_id,visible_through) VALUES(?,0,?,'',0)`, sessionID, revision); err != nil {
			return ArchiveHead{}, err
		}
	}
	previousVisible := head.VisibleThrough
	for _, message := range advance.Append {
		id := message.InternalID
		if id == "" {
			return ArchiveHead{}, errors.New("sessiondb: accepted archive message requires an identity")
		}
		if err := registerImmutableMessageTx(tx, sessionID, sessionID, message, "accepted archive"); err != nil {
			return ArchiveHead{}, err
		}
		head.Count++
		if _, err := tx.Exec(`INSERT INTO root_archive_entries(session_id,position,internal_id,review_kind) VALUES(?,?,?,?)`,
			sessionID, head.Count, id, archiveReviewKind(message)); err != nil {
			return ArchiveHead{}, err
		}
		if err := recordArchiveMemories(func(query string, args ...any) error {
			_, err := tx.Exec(query, args...)
			return err
		}, sessionID, message); err != nil {
			return ArchiveHead{}, err
		}
		if err := recordArchiveReasoningTx(tx, sessionID, message); err != nil {
			return ArchiveHead{}, err
		}
		head.LastID = id
	}
	head.Revision = revision
	// Visible membership is a different order than model messages. Record its
	// cut only when the caller finalized all rows up to this transaction.
	if err := tx.QueryRow(`SELECT COALESCE(MAX(id),0) FROM messages`).Scan(&head.VisibleThrough); err != nil {
		return ArchiveHead{}, err
	}
	var missing string
	err = tx.QueryRow(`SELECT COALESCE(m.internal_id,'') FROM messages m
		WHERE m.id>? AND NOT EXISTS (SELECT 1 FROM root_archive_entries e WHERE e.session_id=? AND e.internal_id=m.internal_id)
		LIMIT 1`, previousVisible, sessionID).Scan(&missing)
	if err == nil {
		return ArchiveHead{}, &ContextMessageConflictError{InternalID: missing, Location: "missing accepted archive member"}
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return ArchiveHead{}, err
	}
	if _, err := tx.Exec(`INSERT INTO root_archive_cuts(session_id,revision,count,last_id,visible_through)
		VALUES(?,?,?,?,?)`, sessionID, head.Revision, head.Count, head.LastID, head.VisibleThrough); err != nil {
		return ArchiveHead{}, err
	}
	_, err = tx.Exec(`UPDATE root_archive_heads SET count=?,revision=?,last_id=?,visible_through=? WHERE session_id=?`, head.Count, head.Revision, head.LastID, head.VisibleThrough, sessionID)
	return head, err
}

func recordArchiveMemories(execute func(string, ...any) error, sessionID string, message provider.ChatMessage) error {
	if message.EffectiveOrigin() != provider.OriginRuntimeContext || message.EffectiveVisibility() != provider.VisibilityContextOnly || !message.Content.IsText() {
		return nil
	}
	_, memories := prompt.ReadWorkspaceMemory(message.ContentString())
	for _, item := range memories {
		if err := execute(`INSERT INTO root_archive_memories(session_id,memory_id,revision) VALUES(?,?,?) ON CONFLICT DO NOTHING`,
			sessionID, item.ID, item.Revision); err != nil {
			return err
		}
	}
	return nil
}

// ArchiveSawMemory checks a candidate revision without enumerating archived
// exposures. It is the persisted half of the session's recall exclusion set.
func ArchiveSawMemory(db *sql.DB, sessionID, id string, revision int64) (bool, error) {
	var found bool
	err := db.QueryRow(`SELECT EXISTS(SELECT 1 FROM root_archive_memories WHERE session_id=? AND memory_id=? AND revision=?)`,
		sessionID, id, revision).Scan(&found)
	return found, err
}

// LoadAcceptedArchiveMessage reads one exact archived identity, such as a
// resumed input's attachment preparation. It never searches payload text.
func LoadAcceptedArchiveMessage(db *sql.DB, sessionID, id string) (provider.ChatMessage, bool, error) {
	var body []byte
	err := db.QueryRow(`SELECT i.message_json FROM root_archive_entries e
		JOIN immutable_message_identities i ON i.internal_id=e.internal_id
		WHERE e.session_id=? AND e.internal_id=? AND i.session_id=? AND i.agent_id=?`,
		sessionID, id, sessionID, sessionID).Scan(&body)
	if errors.Is(err, sql.ErrNoRows) {
		return provider.ChatMessage{}, false, nil
	}
	if err != nil {
		return provider.ChatMessage{}, false, err
	}
	message, err := decodeMessageIdentity(body)
	if err == nil && message.InternalID != id {
		err = &ContextMessageConflictError{InternalID: id, Location: "accepted archive"}
	}
	return message, err == nil, err
}
func archiveReviewKind(message provider.ChatMessage) int {
	switch {
	case message.Role == "user" && message.IsGenuineUserInput() && strings.TrimSpace(message.ContentString()) != "":
		return 1
	case message.Role == "assistant" && len(message.ToolCalls) != 0:
		return 2
	default:
		return 0
	}
}

// ArchiveContains reports whether an identity is already part of a sealed
// prefix. The accepted payload itself remains in the immutable registry.
func ArchiveContains(db *sql.DB, sessionID string, head ArchiveHead, id string) (bool, error) {
	var found bool
	err := db.QueryRow(`SELECT EXISTS(SELECT 1 FROM root_archive_entries WHERE session_id=? AND internal_id=? AND position<=?)`,
		sessionID, id, head.Count).Scan(&found)
	return found, err
}

// ArchiveReviewMessages reads the bounded genuine requests and tool-call
// producers needed to seed review evidence. The review owner still clips and
// selects individual calls. Wide gaps of outputs cost no additional reads.
func ArchiveReviewMessages(db *sql.DB, sessionID string, requests, callRows int) ([]provider.ChatMessage, error) {
	const maxRows = 64
	if requests <= 0 || requests > maxRows || callRows <= 0 || callRows > maxRows {
		return nil, errors.New("sessiondb: invalid archive review window")
	}
	tx, err := db.Begin()
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback() }()
	head, ok, err := readArchiveHead(tx, sessionID)
	if !ok || err != nil {
		return nil, err
	}
	type row struct {
		message  provider.ChatMessage
		position int64
	}
	var selected []row
	for index, limit := range []int{requests, callRows} {
		rows, err := tx.Query(`SELECT e.position,i.message_json
			FROM root_archive_entries e JOIN immutable_message_identities i ON i.internal_id=e.internal_id
			WHERE e.session_id=? AND e.review_kind=? AND e.position<=?
			ORDER BY e.position DESC LIMIT ?`, sessionID, index+1, head.Count, limit)
		if err != nil {
			return nil, err
		}
		for rows.Next() {
			var position int64
			var encoded []byte
			if err := rows.Scan(&position, &encoded); err != nil {
				rows.Close()
				return nil, err
			}
			message, err := decodeMessageIdentity(encoded)
			if err != nil {
				rows.Close()
				return nil, err
			}
			selected = append(selected, row{message: message, position: position})
		}
		err = rows.Err()
		rows.Close()
		if err != nil {
			return nil, err
		}
	}
	sort.Slice(selected, func(i, j int) bool { return selected[i].position < selected[j].position })
	messages := make([]provider.ChatMessage, 0, len(selected))
	for _, row := range selected {
		messages = append(messages, row.message)
	}
	return messages, tx.Commit()
}
