package livedoc

import (
	"bytes"
	"database/sql"
	"encoding/gob"
	"errors"
	"fmt"
	"maps"
	"path/filepath"

	"crude/workspace/document"
)

// Checkpoints are current-format only. Runtime connections and language views
// never survive a process boundary; author history is keyed by stable client ID.
const documentStateVersion = 2
const documentTotalBytes = 256 << 20

type durableDocumentOperation struct {
	Revision       uint64
	InverseOf      uint64
	Edits, Inverse []document.Edit
	Owner          document.Owner
	Group          string
	Change         document.Change
}
type durableDocumentRequest struct {
	Hash    [32]byte
	Receipt document.Receipt
}
type documentDiskIntent struct {
	Revision uint64
	Hash     [32]byte
	Exists   bool
	// Target is set only for a first save whose result was not yet settled.
	Target string
}
type durableDocument struct {
	Version    int
	Snapshot   document.Snapshot
	Journal    []durableDocumentOperation
	Undo, Redo map[string][]documentUndoUnit
	DiskIntent *documentDiskIntent
	Relocation *documentRelocation
}

func author(owner document.Owner) document.Owner { return document.Owner{ClientID: owner.ClientID} }

func (s *Service) ownerEpoch(id string) uint64 {
	s.ownerMu.Lock()
	defer s.ownerMu.Unlock()
	return s.epochs[id]
}

// attachedOwner checks the existing attachment fence without creating an owner.
func (s *Service) attachedOwner(owner document.Owner) bool {
	s.ownerMu.Lock()
	defer s.ownerMu.Unlock()
	return owner.ClientID != "" && owner.Epoch != 0 && !s.detached[owner] && s.epochs[owner.ClientID] == owner.Epoch
}
func (s *Service) admitOwner(owner document.Owner) bool {
	s.ownerMu.Lock()
	defer s.ownerMu.Unlock()
	return owner.ClientID != "" && len(owner.ClientID) <= 256 && owner.Epoch != 0 && owner.Epoch >= s.epochs[owner.ClientID] && !s.detached[owner] && (s.epochs[owner.ClientID] != 0 || len(s.epochs) < 1024)
}

// stageDocument copies only mutable metadata for this document. Text, immutable
// operation payloads and saved bytes are shared until replaced, not deep-copied.
func stageDocument(d *liveDocument) *liveDocument {
	c := *d
	c.journal = append([]documentOperation(nil), d.journal...)
	c.undo = cloneHistory(d.undo)
	c.redo = cloneHistory(d.redo)
	c.requests = make(map[string]documentRequest, len(d.requests))
	maps.Copy(c.requests, d.requests)
	return &c
}
func cloneHistory(src map[document.Owner][]documentUndoUnit) map[document.Owner][]documentUndoUnit {
	out := make(map[document.Owner][]documentUndoUnit, len(src))
	for key, stack := range src {
		units := make([]documentUndoUnit, len(stack))
		for i, unit := range stack {
			units[i] = append(documentUndoUnit(nil), unit...)
		}
		out[key] = units
	}
	return out
}

func (s *Service) attachState(db *sql.DB) error {
	if db == nil {
		return errors.New("document state storage is unavailable")
	}
	s.stateDB = db
	if _, err := db.Exec(`CREATE TABLE IF NOT EXISTS workspace_documents (id TEXT PRIMARY KEY, checkpoint BLOB NOT NULL)`); err != nil {
		return err
	}
	if err := s.createDocumentDeltaTables(); err != nil {
		return err
	}
	// No document can have an empty ID. Keep one high-water mark, not a
	// tombstone for every path ever browsed. A reopened path must never
	// accept an edit based on its previous (possibly different) disk text.
	if err := db.QueryRow(`SELECT COALESCE(MAX(revision),0) FROM workspace_document_heads WHERE id=''`).Scan(&s.retiredRevision); err != nil {
		return err
	}
	rows, err := db.Query(`SELECT id, checkpoint FROM workspace_documents`)
	if err != nil {
		return err
	}
	defer func() { _ = rows.Close() }()
	total := 0
	for rows.Next() {
		var id string
		var data []byte
		if err = rows.Scan(&id, &data); err != nil {
			return err
		}
		total += len(data)
		if len(s.docs) >= documentCountLimit || total > documentTotalBytes {
			return document.ErrLimit
		}
		var saved durableDocument
		if err = gob.NewDecoder(bytes.NewReader(data)).Decode(&saved); err != nil {
			return err
		}
		validID := document.IsUntitledID(id) || filepath.IsAbs(id) && filepath.Clean(id) == id
		validPath := saved.Snapshot.Path == "" && document.IsUntitledID(id) && saved.Snapshot.Name != "" ||
			filepath.IsAbs(saved.Snapshot.Path) && filepath.Clean(saved.Snapshot.Path) == saved.Snapshot.Path
		if saved.Version != documentStateVersion || saved.Snapshot.ID != id || !validID || !validPath || !saved.Snapshot.Encoding.Valid() || !saved.Snapshot.SavedEncoding.Valid() || len(saved.Snapshot.Text) > document.MaxBytes || len(saved.Snapshot.Saved) > document.MaxBytes || len(saved.Journal) > documentHistoryLimit {
			return fmt.Errorf("invalid document checkpoint: %s", id)
		}
		if intent := saved.Relocation; intent != nil {
			if !filepath.IsAbs(intent.Source) || !filepath.IsAbs(intent.Target) || filepath.Clean(intent.Source) != intent.Source || filepath.Clean(intent.Target) != intent.Target || PathUnder(intent.Source, intent.Target) || !PathUnder(intent.Source, saved.Snapshot.Path) || len(intent.Preimages) == 0 || len(intent.Preimages) > documentCountLimit+1 {
				return fmt.Errorf("invalid document relocation checkpoint: %s", id)
			}
			if _, ok := intent.Preimages[intent.Source]; !ok {
				return fmt.Errorf("missing relocation source preimage: %s", id)
			}
			if _, ok := intent.Preimages[saved.Snapshot.Path]; !ok {
				return fmt.Errorf("missing relocation document preimage: %s", id)
			}
			for path := range intent.Preimages {
				if !PathUnder(intent.Source, path) || filepath.Clean(path) != path {
					return fmt.Errorf("invalid relocation preimage path: %s", path)
				}
			}
		}
		d := &liveDocument{snapshot: saved.Snapshot, owners: make(map[document.Owner]bool), undo: make(map[document.Owner][]documentUndoUnit), redo: make(map[document.Owner][]documentUndoUnit), requests: make(map[string]documentRequest), diskIntent: saved.DiskIntent, relocation: saved.Relocation}
		for _, op := range saved.Journal {
			d.journal = append(d.journal, documentOperation{revision: op.Revision, inverseOf: op.InverseOf, edits: op.Edits, inverse: op.Inverse, owner: op.Owner, group: op.Group, change: op.Change})
			for _, edit := range op.Edits {
				d.historyBytes += len(edit.Text)
			}
			for _, edit := range op.Inverse {
				d.historyBytes += len(edit.Text)
			}
		}
		if d.historyBytes > documentHistoryBytes {
			return document.ErrLimit
		}
		for key, units := range saved.Undo {
			d.undo[document.Owner{ClientID: key}] = units
		}
		for key, units := range saved.Redo {
			d.redo[document.Owner{ClientID: key}] = units
		}
		for _, history := range []map[document.Owner][]documentUndoUnit{d.undo, d.redo} {
			for _, stack := range history {
				for _, unit := range stack {
					for _, index := range unit {
						if index < 0 || index >= len(d.journal) {
							return errors.New("invalid document undo checkpoint")
						}
					}
				}
			}
		}
		if d.diskIntent != nil {
			d.snapshot.Conflict = true
		}
		if s.documentAtPath(d.snapshot.Path) != nil {
			return fmt.Errorf("duplicate document path: %s", d.snapshot.Path)
		}
		s.docs[id] = d
		s.stateSizes[id] = len(data)
	}
	if err := rows.Err(); err != nil {
		return err
	}
	if err := rows.Close(); err != nil {
		return err
	}
	return s.loadDocumentDeltas()
}

func documentReceiptError(message string) error {
	if message == "" {
		return nil
	}
	for _, err := range []error{document.ErrRevision, document.ErrOwner, document.ErrRequest, document.ErrOverlap, document.ErrLimit} {
		if message == err.Error() {
			return err
		}
	}
	return errors.New(message)
}

func (s *Service) persistDocument(d *liveDocument) error {
	return s.persistDocuments([]*liveDocument{d})
}

func encodeDocument(d *liveDocument) ([]byte, error) {
	state := durableDocument{Version: documentStateVersion, Snapshot: d.snapshot, Undo: make(map[string][]documentUndoUnit), Redo: make(map[string][]documentUndoUnit), DiskIntent: d.diskIntent, Relocation: d.relocation}
	state.Snapshot.AnalysisGeneration, state.Snapshot.AnalysisLifetime = "", ""
	for _, op := range d.journal {
		state.Journal = append(state.Journal, durableDocumentOperation{op.revision, op.inverseOf, op.edits, op.inverse, op.owner, op.group, op.change})
	}
	for key, stack := range d.undo {
		state.Undo[key.ClientID] = stack
	}
	for key, stack := range d.redo {
		state.Redo[key.ClientID] = stack
	}
	var buf bytes.Buffer
	if err := gob.NewEncoder(&buf).Encode(state); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

// Watcher updates let open views follow disk changes. Once no views remain,
// they are not authored history. Never use a request ID alone to infer this.
func (d *liveDocument) hasAuthoredHistory() bool {
	if len(d.undo) != 0 || len(d.redo) != 0 {
		return true
	}
	for i := range d.journal {
		op := &d.journal[i]
		if op.owner != (document.Owner{}) || op.change.RequestID != document.DiskRequestID {
			return true
		}
	}
	return false
}

// Closed documents stay available for reconnect and workspace restore until
// another open needs their slot or checkpoint bytes. This also covers stores
// filled before retirement was implemented. Only drop reproducible disk reads.
func (s *Service) admitDocumentLocked(d *liveDocument) error {
	var data []byte
	if s.stateDB != nil {
		var err error
		data, err = encodeDocument(d)
		if err != nil {
			return err
		}
	}
	total := len(data)
	for _, size := range s.stateSizes {
		total += size
	}
	var retired []string
	floor := s.retiredRevision
	if len(s.docs) >= documentCountLimit || total > documentTotalBytes {
		for id, old := range s.docs {
			snap := old.snapshot
			if len(old.owners) != 0 || old.lspOpen || snap.Path != id || !snap.DiskExists ||
				snap.Dirty || snap.Conflict || snap.Removed || old.diskIntent != nil || old.relocation != nil ||
				old.hasAuthoredHistory() ||
				(s.stateDB == nil && len(old.requests) != 0) || snap.ContentDirty() {
				continue
			}
			// A removal or replacement may still be queued on the watcher.
			disk, err := readLiveDocument(snap.Path)
			if err != nil || !disk.Exists || disk.Hash != snap.DiskHash || disk.Encoding != snap.Encoding || !bytes.Equal(disk.Text, snap.Text) {
				continue
			}
			retired = append(retired, id)
			floor = max(floor, snap.Revision)
			total -= s.stateSizes[id]
			if total <= documentTotalBytes {
				break
			}
		}
	}
	if len(s.docs)-len(retired) >= documentCountLimit {
		return errDocumentCapacity
	}
	if total > documentTotalBytes {
		return document.ErrLimit
	}
	if s.stateDB != nil {
		if err := s.writeCheckpoints([]*liveDocument{d}, map[string][]byte{d.snapshot.ID: data}, retired, floor); err != nil {
			return err
		}
		s.stateSizes[d.snapshot.ID] = len(data)
	}
	s.docs[d.snapshot.ID] = d
	s.retiredRevision = floor
	for _, id := range retired {
		delete(s.docs, id)
		delete(s.stateSizes, id)
	}
	if len(retired) != 0 {
		s.watch.pruneLocked()
	}
	return nil
}

// Directory relocation publishes every checkpoint in one SQLite transaction.
func (s *Service) persistDocuments(docs []*liveDocument) error {
	if s.stateErr != nil {
		return s.stateErr
	}
	if s.stateDB == nil {
		return nil
	}
	payloads := make(map[string][]byte, len(docs))
	sizes := maps.Clone(s.stateSizes)
	for _, d := range docs {
		data, err := encodeDocument(d)
		if err != nil {
			return err
		}
		payloads[d.snapshot.ID] = data
		sizes[d.snapshot.ID] = len(data)
	}
	total := 0
	for _, size := range sizes {
		total += size
	}
	if total > documentTotalBytes {
		return document.ErrLimit
	}
	if err := s.writeCheckpoints(docs, payloads, nil, 0); err != nil {
		return err
	}
	s.stateSizes = sizes
	return nil
}

func (s *Service) writeCheckpoints(docs []*liveDocument, payloads map[string][]byte, retired []string, floor uint64) error {
	tx, err := s.stateDB.Begin()
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	for _, id := range retired {
		result, err := tx.Exec(`DELETE FROM workspace_document_heads WHERE id=? AND revision=?
			AND NOT EXISTS (SELECT 1 FROM workspace_document_deltas WHERE id=?)`, id, s.docs[id].snapshot.Revision, id)
		if err != nil {
			return err
		}
		if n, err := result.RowsAffected(); err != nil || n != 1 {
			return document.ErrRevision
		}
		if _, err := tx.Exec(`DELETE FROM workspace_documents WHERE id=?`, id); err != nil {
			return err
		}
	}
	if floor > s.retiredRevision {
		if _, err := tx.Exec(`INSERT INTO workspace_document_heads(id,revision) VALUES('',?)
			ON CONFLICT(id) DO UPDATE SET revision=excluded.revision`, floor); err != nil {
			return err
		}
	}
	for id, data := range payloads {
		if _, err = tx.Exec(`INSERT INTO workspace_documents(id, checkpoint) VALUES(?,?) ON CONFLICT(id) DO UPDATE SET checkpoint=excluded.checkpoint`, id, data); err != nil {
			return err
		}
		if _, err = tx.Exec(`INSERT INTO workspace_document_heads(id, revision) VALUES(?,?) ON CONFLICT(id) DO UPDATE SET revision=excluded.revision`, id, findDocumentRevision(docs, id)); err != nil {
			return err
		}
		if _, err = tx.Exec(`DELETE FROM workspace_document_deltas WHERE id=?`, id); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// Rolling drops whole old undo units, never part of a group. Sync detects the
// missing revision prefix and returns Reset. Retired undo is intentionally lost,
// but canonical text and exact request receipts are never discarded.
func rollDocumentHistory(d *liveDocument) {
	if len(d.journal) < documentHistoryLimit && d.historyBytes < documentHistoryBytes/2 {
		return
	}
	cut := len(d.journal) / 2
	if cut == 0 && len(d.journal) > 0 {
		cut = 1
	}
	for cut < len(d.journal) && cut > 0 && d.journal[cut].group != "" && d.journal[cut].group == d.journal[cut-1].group && author(d.journal[cut].owner) == author(d.journal[cut-1].owner) {
		cut++
	}
	for _, history := range []map[document.Owner][]documentUndoUnit{d.undo, d.redo} {
		for key, stack := range history {
			retained := []documentUndoUnit{}
			for _, unit := range stack {
				keep := true
				for _, index := range unit {
					if index < cut {
						keep = false
					}
				}
				if keep {
					shifted := make(documentUndoUnit, len(unit))
					for i, index := range unit {
						shifted[i] = index - cut
					}
					retained = append(retained, shifted)
				}
			}
			history[key] = retained
		}
	}
	d.journal = append([]documentOperation(nil), d.journal[cut:]...)
	d.historyBytes = 0
	for _, op := range d.journal {
		for _, e := range op.edits {
			d.historyBytes += len(e.Text)
		}
		for _, e := range op.inverse {
			d.historyBytes += len(e.Text)
		}
	}
}

// AttachStateIfEmpty gives durable storage to a service that started without
// it. It does nothing when the service has storage or an open document.
func (s *Service) AttachStateIfEmpty(db *sql.DB) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.stateDB == nil && len(s.docs) == 0 {
		s.stateErr = s.attachState(db)
	}
}
