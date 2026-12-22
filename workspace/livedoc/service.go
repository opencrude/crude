package livedoc

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"sync"
	"unicode"
	"unicode/utf8"

	"crude/text/textencoding"
	"crude/types/insight"
	"crude/types/usertext"
	"crude/workspace/docsave"
	"crude/workspace/eventbus"
	"crude/workspace/langserver"

	"crude/workspace/document"
	"crude/workspace/fileio"
)

const documentHistoryLimit = 1024
const documentHistoryBytes = 32 << 20
const documentCountLimit = 128

var errDocumentCapacity = fmt.Errorf("%w: %w", document.ErrLimit, usertext.InputError(
	fmt.Sprintf("This workspace has reached its limit of %d documents.", documentCountLimit)))

type documentOperation struct {
	revision       uint64
	inverseOf      uint64
	edits, inverse []document.Edit
	owner          document.Owner
	group          string
	change         document.Change
}
type documentUndoUnit []int
type liveDocument struct {
	snapshot     document.Snapshot
	owners       map[document.Owner]bool
	journal      []documentOperation
	undo, redo   map[document.Owner][]documentUndoUnit
	historyBytes int
	lspOpen      bool
	requests     map[string]documentRequest
	diskIntent   *documentDiskIntent
	relocation   *documentRelocation
}
type documentRequest struct {
	hash    [32]byte
	receipt document.Receipt
	err     error
}

// DocumentService owns live text, savepoints, revisions and per-owner undo.
// All methods serialize, including disk saves. Invoke I/O methods off any UI
// thread. The supplied save/LSP services are borrowed, not closed by this owner.
type Service struct {
	mu sync.Mutex
	// recentEdits is the bounded edit history across live documents, newest
	// last. Suggestions and "Finish this change" read it.
	recentEdits       []recentEdit
	ownerMu           sync.Mutex
	saveCancels       map[document.Owner]context.CancelFunc
	stateDB           *sql.DB
	stateErr          error
	stateSizes        map[string]int
	root              string
	saves             *docsave.Service
	lsp               *langserver.Manager
	Insight           *InsightService
	docs              map[string]*liveDocument
	epochs            map[string]uint64
	detached          map[document.Owner]bool
	fileOnlyOwners    map[document.Owner]bool
	closed            bool
	idleFenced        bool
	watch             *documentWatch
	bus               *eventbus.Bus
	subscribers       map[string]map[chan struct{}]bool
	reviewed          map[string]*reviewedEdit
	codeActions       map[string]*RetainedCodeActions
	inlayViews        map[inlayViewKey]*inlayView
	inlayRunning      int
	semanticViews     map[inlayViewKey]*semanticView
	semanticRunning   int
	completionViews   map[completionViewKey]*completionView
	completionRunning int
}

// NewDocumentService restores shared documents and binds their save and analysis services.
func New(root string, saves *docsave.Service, lsp *langserver.Manager, state ...*sql.DB) *Service {
	s := &Service{root: root, saves: saves, lsp: lsp, docs: make(map[string]*liveDocument), epochs: make(map[string]uint64), detached: make(map[document.Owner]bool)}
	s.stateSizes = make(map[string]int)
	s.saveCancels = make(map[document.Owner]context.CancelFunc)
	if len(state) > 0 {
		s.stateErr = s.attachState(state[0])
	}
	s.watch = newDocumentWatch(s)
	if s.stateErr == nil {
		_ = s.recoverRelocationsLocked()
		for id, d := range s.docs {
			if d.snapshot.Path == "" {
				continue
			}
			if d.relocation != nil {
				// An ambiguous move preserves a readable retained document even
				// when its old parent directory no longer exists.
				continue
			}
			// Inactive checkpoints outlive their disk paths. A lost directory or
			// unavailable watch is not a failure of the workspace's durable state;
			// reconcile every document and require its watch when a view opens.
			_ = s.watch.add(filepath.Dir(d.snapshot.Path))
			s.reconcile(id)
		}
	}
	s.Insight = newInsightService(s)
	for _, d := range s.docs {
		s.analysisIdentityLocked(d)
	}
	if lsp != nil {
		if err := lsp.BindSources(analysisSources{s}); err != nil {
			s.stateErr = errors.Join(s.stateErr, err)
		}
	}
	return s
}

// Open opens or attaches to a document for owner without requiring an existing file.
func (s *Service) Open(owner document.Owner, path string) (document.Snapshot, error) {
	return s.OpenPath(owner, path, false)
}

// OpenPath checks the result of the actual disk read before registering a new document.
func (s *Service) OpenPath(owner document.Owner, path string, existingOnly bool) (document.Snapshot, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.openPathLocked(owner, path, existingOnly)
}

// OpenUnsaved rechecks the menu selection and registers its view in one
// transaction. Never substitute a disk file for a saved or discarded edit.
func (s *Service) OpenUnsaved(owner document.Owner, id string) (document.Snapshot, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	d := s.docs[id]
	if d == nil || !d.snapshot.Dirty {
		return document.Snapshot{}, os.ErrNotExist
	}
	if d.snapshot.Path == "" {
		return s.openUntitledLocked(owner, id)
	}
	return s.openPathLocked(owner, d.snapshot.Path, true)
}

func (s *Service) openPathLocked(owner document.Owner, path string, existingOnly bool) (document.Snapshot, error) {
	if s.closed || s.idleFenced {
		return document.Snapshot{}, context.Canceled
	}
	if s.stateErr != nil {
		return document.Snapshot{}, s.stateErr
	}
	if !s.admitOwner(owner) {
		return document.Snapshot{}, document.ErrOwner
	}
	if path == "" {
		return document.Snapshot{}, fmt.Errorf("%w: %w", document.ErrLimit, usertext.InputError("Choose a file."))
	}
	if len(path) > 4096 {
		return document.Snapshot{}, fmt.Errorf("%w: %w", document.ErrLimit, usertext.InputError("The file path is too long. Choose a shorter path."))
	}
	if !filepath.IsAbs(path) {
		path = filepath.Join(s.root, path)
	}
	path, err := filepath.Abs(path)
	if err != nil {
		return document.Snapshot{}, err
	}
	d := s.documentAtPath(path)
	// Refuse symlink aliases, matching the checked disk writer's path contract.
	// A retained document whose parent was removed remains readable for recovery;
	// this never authorizes creating the missing path or following a new alias.
	err = fileio.CheckDirectoryNoSymlinks(filepath.Dir(path))
	missingParent := errors.Is(err, os.ErrNotExist)
	if existingOnly && missingParent && d == nil {
		return document.Snapshot{}, os.ErrNotExist
	}
	if err != nil && (d == nil || !missingParent) {
		return document.Snapshot{}, errors.New("document parent must be an existing non-symlink directory")
	}
	if d == nil {
		if s.docs[path] != nil {
			return document.Snapshot{}, errors.New("document identity is retained at another path")
		}
		if len(s.docs) >= documentCountLimit {
			return document.Snapshot{}, errDocumentCapacity
		}
		disk, err := readLiveDocument(path)
		if err != nil {
			return document.Snapshot{}, err
		}
		if existingOnly && !disk.Exists {
			return document.Snapshot{}, os.ErrNotExist
		}
		d = &liveDocument{snapshot: document.Snapshot{ID: path, Path: path, Revision: 1, Text: disk.Text, Saved: bytes.Clone(disk.Text), Encoding: disk.Encoding, SavedEncoding: disk.Encoding, DiskHash: disk.Hash, DiskExists: disk.Exists}, owners: make(map[document.Owner]bool), undo: make(map[document.Owner][]documentUndoUnit), redo: make(map[document.Owner][]documentUndoUnit), requests: make(map[string]documentRequest)}
		if err := s.persistDocument(d); err != nil {
			return document.Snapshot{}, err
		}
		s.docs[path] = d
	}
	if missingParent {
		trial := stageDocument(d)
		trial.snapshot.Conflict = true
		if err := s.persistDocument(trial); err != nil {
			return document.Snapshot{}, err
		}
		*d = *trial
	} else if err := s.watch.add(filepath.Dir(path)); err != nil {
		return document.Snapshot{}, err
	}
	if err := s.attachDocumentOwnerLocked(owner, d); err != nil {
		return document.Snapshot{}, err
	}
	return cloneDocument(d.snapshot), nil
}

// attachDocumentOwnerLocked shares the exact owner and language-view lifecycle
// between named and unnamed documents. The caller holds s.mu.
func (s *Service) attachDocumentOwnerLocked(owner document.Owner, d *liveDocument) error {
	if owner.Epoch > s.ownerEpoch(owner.ClientID) {
		for _, live := range s.docs {
			for previous := range live.owners {
				if previous.ClientID == owner.ClientID {
					s.closeCodeActionsLocked(previous, live.snapshot.ID)
					delete(live.owners, previous)
				}
			}
			s.closeLanguageView(live)
		}
	}
	s.ownerMu.Lock()
	if s.detached[owner] || owner.Epoch < s.epochs[owner.ClientID] {
		s.ownerMu.Unlock()
		return document.ErrOwner
	}
	s.epochs[owner.ClientID] = owner.Epoch
	d.owners[owner] = true
	s.ownerMu.Unlock()
	s.openLanguageView(d)
	s.Insight.observeLocked(d)
	return nil
}

// CreateUntitled creates a durable shared text document without a filesystem
// path. Automatic and ordinary saves cannot assign it a destination. An empty
// name selects the next free "Untitled-N"; a taken name gets a number. The
// first text counts as saved: the document is dirty only after an edit.
func (s *Service) CreateUntitled(owner document.Owner, encoding textencoding.Encoding, name, text string) (document.Snapshot, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed || s.idleFenced {
		return document.Snapshot{}, context.Canceled
	}
	if s.stateErr != nil {
		return document.Snapshot{}, s.stateErr
	}
	if !encoding.Valid() {
		return document.Snapshot{}, errors.New("unsupported file encoding")
	}
	if !utf8.ValidString(text) || len(text) > document.MaxBytes {
		return document.Snapshot{}, errUntitledText
	}
	if !s.admitOwner(owner) {
		return document.Snapshot{}, document.ErrOwner
	}
	if len(s.docs) >= documentCountLimit {
		return document.Snapshot{}, errDocumentCapacity
	}
	names := make(map[string]bool)
	for _, existing := range s.docs {
		if existing.snapshot.Path == "" {
			names[existing.snapshot.Name] = true
		}
	}
	id := "untitled:" + rand.Text()
	d := &liveDocument{snapshot: document.Snapshot{
		ID: id, Name: untitledName(name, names), Encoding: encoding, SavedEncoding: encoding, Revision: 1, DiskHash: sha256.Sum256(nil),
		Text: []byte(text), Saved: []byte(text),
	}, owners: make(map[document.Owner]bool), undo: make(map[document.Owner][]documentUndoUnit),
		redo: make(map[document.Owner][]documentUndoUnit), requests: make(map[string]documentRequest)}
	if err := s.persistDocument(d); err != nil {
		return document.Snapshot{}, err
	}
	s.docs[id] = d
	if err := s.attachDocumentOwnerLocked(owner, d); err != nil {
		return document.Snapshot{}, err
	}
	return cloneDocument(d.snapshot), nil
}

// errUntitledText rejects first text that a document cannot hold.
var errUntitledText = errors.New("the text is not UTF-8 or is larger than 16 MiB")

// untitledName is a requested display name on one line, numbered when it is
// taken, or the next free "Untitled-N".
func untitledName(requested string, taken map[string]bool) string {
	requested = strings.Join(strings.FieldsFunc(requested, func(r rune) bool {
		return unicode.IsSpace(r) || unicode.IsControl(r)
	}), " ")
	if runes := []rune(requested); len(runes) > 80 {
		requested = string(runes[:80])
	}
	if requested == "" {
		number := 1
		for taken[fmt.Sprintf("Untitled-%d", number)] {
			number++
		}
		return fmt.Sprintf("Untitled-%d", number)
	}
	name := requested
	for number := 2; taken[name]; number++ {
		name = fmt.Sprintf("%s %d", requested, number)
	}
	return name
}

// OpenUntitled reopens the exact retained identity, even if a prior first save
// assigned it a path while this client was detached.
func (s *Service) OpenUntitled(owner document.Owner, id string) (document.Snapshot, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.openUntitledLocked(owner, id)
}

func (s *Service) openUntitledLocked(owner document.Owner, id string) (document.Snapshot, error) {
	if s.closed || s.idleFenced {
		return document.Snapshot{}, context.Canceled
	}
	if s.stateErr != nil {
		return document.Snapshot{}, s.stateErr
	}
	if !s.admitOwner(owner) {
		return document.Snapshot{}, document.ErrOwner
	}
	if !document.IsUntitledID(id) {
		return document.Snapshot{}, document.ErrRequest
	}
	d := s.docs[id]
	if d == nil {
		return document.Snapshot{}, os.ErrNotExist
	}
	if d.snapshot.Path != "" {
		if err := s.watch.add(filepath.Dir(d.snapshot.Path)); err != nil {
			return document.Snapshot{}, err
		}
	}
	if err := s.attachDocumentOwnerLocked(owner, d); err != nil {
		return document.Snapshot{}, err
	}
	return cloneDocument(d.snapshot), nil
}

// ErrNotText identifies a file that cannot be edited as Unicode source.
var ErrNotText = errors.New("not editable text")

var errBinary = fmt.Errorf("%w: %w", ErrNotText, usertext.InputError("Crude does not support this binary file."))

// ErrFileTooLarge distinguishes one document's byte limit from workspace capacity.
var ErrFileTooLarge = fmt.Errorf("%w: %w", document.ErrLimit, usertext.InputError(
	fmt.Sprintf("This file exceeds the editor limit of %d MiB.", document.MaxBytes>>20)))

type documentDiskSource struct {
	Text     []byte
	Encoding textencoding.Encoding
	Hash     [32]byte
	Exists   bool
}

func readLiveDocument(path string) (documentDiskSource, error) {
	raw, info, err := readDiskBytes(path, true)
	if errors.Is(err, os.ErrNotExist) {
		return documentDiskSource{Hash: sha256.Sum256(nil)}, nil
	}
	if errors.Is(err, document.ErrLimit) {
		return documentDiskSource{}, ErrFileTooLarge
	}
	if err != nil {
		return documentDiskSource{}, err
	}
	if enc, _ := textencoding.DetectBOM(raw); enc == textencoding.UTF8 || enc == textencoding.UTF8BOM {
		if bytes.IndexByte(raw, 0) >= 0 {
			return documentDiskSource{}, errBinary
		}
	}
	text, encoding, err := textencoding.DecodeText(raw)
	if err != nil {
		return documentDiskSource{}, fmt.Errorf("%w: %w: %w", ErrNotText, err, usertext.InputError("Crude cannot decode this file as text."))
	}
	if (encoding == textencoding.UTF16LE || encoding == textencoding.UTF16BE) && bytes.IndexByte(text, 0) >= 0 {
		return documentDiskSource{}, errBinary
	}
	if len(text) > document.MaxBytes {
		err = ErrFileTooLarge
	}
	return documentDiskSource{Text: text, Encoding: encoding, Hash: sha256.Sum256(raw), Exists: info != nil}, err
}

func cloneDocument(s document.Snapshot) document.Snapshot {
	s.Text = bytes.Clone(s.Text)
	s.Saved = bytes.Clone(s.Saved)
	return s
}

// Snapshot returns a detached copy of the current accepted document.
func (s *Service) Snapshot(id string) (document.Snapshot, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return document.Snapshot{}, context.Canceled
	}
	d := s.docs[id]
	if d == nil {
		return document.Snapshot{}, document.ErrNotFound
	}
	return cloneDocument(d.snapshot), nil
}

// SnapshotIfOpen observes canonical retained work without acquiring a view or
// starting language services. Dirty zero-view documents count as open here.
func (s *Service) SnapshotIfOpen(path string) (document.Snapshot, bool) {
	if !filepath.IsAbs(path) {
		path = filepath.Join(s.root, path)
	}
	path = filepath.Clean(path)
	s.mu.Lock()
	defer s.mu.Unlock()
	d := s.documentAtPath(path)
	if s.closed || d == nil {
		return document.Snapshot{}, false
	}
	return cloneDocument(d.snapshot), true
}
func (s *Service) owned(owner document.Owner, id string) (*liveDocument, error) {
	if s.closed {
		return nil, context.Canceled
	}
	d := s.docs[id]
	if d == nil {
		return nil, os.ErrNotExist
	}
	s.ownerMu.Lock()
	valid := !s.detached[owner] && s.epochs[owner.ClientID] == owner.Epoch
	s.ownerMu.Unlock()
	if !d.owners[owner] || !valid {
		return nil, document.ErrOwner
	}
	return d, nil
}

// request IDs are scoped to the exact owner epoch, across all its documents.
func (s *Service) command(kind string, c document.Change, run func(*liveDocument) (uint64, error)) (document.Receipt, error) {
	r := document.Receipt{RequestID: c.RequestID, DocumentID: c.DocumentID}
	if c.RequestID == "" || len(c.RequestID) > 256 || len(c.GroupID) > 256 || len(c.Owner.ClientID) > 256 || len(c.DocumentID) > 4096 {
		r.Error = document.ErrLimit.Error()
		return r, document.ErrLimit
	}
	keyBytes, _ := json.Marshal(struct {
		Owner document.Owner
		ID    string
	}{c.Owner, c.RequestID})
	payload, _ := json.Marshal(struct {
		Kind   string
		Change document.Change
	}{kind, c})
	hash := sha256.Sum256(payload)
	key := string(keyBytes)
	d, err := s.owned(c.Owner, c.DocumentID)
	if err != nil {
		r.Error = err.Error()
		return r, err
	}
	r.Before = d.snapshot.Revision
	r.Revision = r.Before
	prior, found, lookupErr := s.lookupDocumentRequest(key)
	if lookupErr != nil {
		r.Error = lookupErr.Error()
		return r, lookupErr
	}
	if found {
		if prior.hash != hash {
			r.Error = document.ErrRequest.Error()
			return r, document.ErrRequest
		}
		return prior.receipt, prior.err
	}
	r.Before = d.snapshot.Revision
	r.Revision = r.Before
	trial := stageDocumentCommand(d, c.Owner)
	if c.BaseRevision != r.Before {
		err = document.ErrRevision
	} else {
		r.Revision, err = run(trial)
	}
	r.Accepted = err == nil
	if err != nil {
		r.Error = err.Error()
	}
	if err != nil {
		trial = stageDocumentCommand(d, c.Owner)
		r.Revision = r.Before
	}
	request := documentRequest{hash: hash, receipt: r, err: err}
	if storageErr := s.persistDocumentCommand(d, trial, author(c.Owner), key, request); storageErr != nil {
		r.Accepted = false
		r.Revision = r.Before
		r.Error = storageErr.Error()
		return r, storageErr
	}
	*d = *trial
	s.cacheDocumentRequest(d, key, request)
	if err == nil {
		s.noteAcceptedCommandLocked(d, r.Before)
		s.observeAnalysisLocked(d)
	}
	return r, err
}

func (s *Service) commit(d *liveDocument, c document.Change) (int, error) {
	text, inverse, err := document.Apply(d.snapshot.Text, c.Edits)
	if err != nil {
		return 0, err
	}
	weight := 0
	for _, e := range c.Edits {
		weight += len(e.Text)
	}
	for _, e := range inverse {
		weight += len(e.Text)
	}
	rollDocumentHistory(d)
	if len(d.journal) >= documentHistoryLimit || d.historyBytes+weight > documentHistoryBytes {
		return 0, document.ErrLimit
	}
	d.snapshot.Text = text
	d.snapshot.Revision++
	d.snapshot.Dirty = d.snapshot.ContentDirty()
	d.journal = append(d.journal, documentOperation{revision: d.snapshot.Revision, edits: append([]document.Edit(nil), c.Edits...), inverse: inverse, owner: c.Owner, group: c.GroupID, change: cloneChange(c)})
	d.historyBytes += weight
	s.noteRecentEditsLocked(d, c, inverse)
	return len(d.journal) - 1, nil
}

// Apply applies a document change against its declared base revision and records a receipt.
func (s *Service) Apply(c document.Change) (document.Receipt, error) {
	s.mu.Lock()
	defer func() { s.mu.Unlock(); s.changed(c.DocumentID) }()
	// Bound untrusted command serialization before request hashing.
	count, weight := 0, 0
	for step := range c.Steps {
		count += len(step.Edits)
		if len(step.Edits) == 0 || count > document.MaxEdits || len(step.GroupID) > 256 {
			return document.Receipt{}, document.ErrLimit
		}
		for _, e := range step.Edits {
			weight += len(e.Text)
			if weight > document.MaxBytes {
				return document.Receipt{}, document.ErrLimit
			}
		}
	}
	return s.command("edit", c, func(d *liveDocument) (uint64, error) {
		work := 0
		for step := range c.Steps {
			work += len(d.snapshot.Text)
			if work > document.MaxBytes {
				return d.snapshot.Revision, document.ErrLimit
			}
			if err := s.commitEditGroup(d, step); err != nil {
				return d.snapshot.Revision, err
			}
		}
		return d.snapshot.Revision, nil
	})
}

func (s *Service) commitEditGroup(d *liveDocument, c document.Change) error {
	index, err := s.commit(d, c)
	if err != nil {
		return err
	}
	stack := d.undo[author(c.Owner)]
	if c.GroupID != "" && len(stack) > 0 && len(d.redo[author(c.Owner)]) == 0 && d.journal[stack[len(stack)-1][len(stack[len(stack)-1])-1]].inverseOf == 0 && d.journal[stack[len(stack)-1][len(stack[len(stack)-1])-1]].group == c.GroupID {
		stack[len(stack)-1] = append(stack[len(stack)-1], index)
	} else {
		stack = append(stack, documentUndoUnit{index})
	}
	d.undo[author(c.Owner)] = stack
	delete(d.redo, author(c.Owner))
	return nil
}

// Undo undoes the last change available to owner at the expected document revision.
func (s *Service) Undo(owner document.Owner, id, requestID string, expected uint64) (document.Receipt, error) {
	return s.history(false, owner, id, requestID, expected)
}

// Redo reapplies the next change available to owner at the expected document revision.
func (s *Service) Redo(owner document.Owner, id, requestID string, expected uint64) (document.Receipt, error) {
	return s.history(true, owner, id, requestID, expected)
}
func (s *Service) history(redo bool, owner document.Owner, id, requestID string, expected uint64) (document.Receipt, error) {
	s.mu.Lock()
	defer func() { s.mu.Unlock(); s.changed(id) }()
	kind := "undo"
	if redo {
		kind = "redo"
	}
	return s.command(kind, document.Change{DocumentID: id, RequestID: requestID, Owner: owner, BaseRevision: expected}, func(d *liveDocument) (uint64, error) {
		from, to := d.undo, d.redo
		if redo {
			from, to = d.redo, d.undo
		}
		stack := from[author(owner)]
		if len(stack) == 0 {
			// Reaching the end of this author's history is a normal no-op,
			// not evidence of conflicting work by somebody else.
			return d.snapshot.Revision, nil
		}
		unit := stack[len(stack)-1]
		// Prepare the whole group on a detached document, so a later conflict or
		// capacity failure cannot partially undo a group.
		trial := &liveDocument{snapshot: d.snapshot, journal: append([]documentOperation(nil), d.journal...), historyBytes: d.historyBytes}
		result := documentUndoUnit{}
		for _, index := range slices.Backward(unit) {

			edits := trial.journal[index].inverse
			later, err := effectiveDocumentHistory(trial.journal[index+1:])
			if err != nil {
				return d.snapshot.Revision, err
			}
			for _, op := range later {
				edits, err = document.Rebase(edits, op.edits)
				if err != nil {
					return d.snapshot.Revision, err
				}
			}
			text, inverse, err := document.Apply(trial.snapshot.Text, edits)
			if err != nil {
				return d.snapshot.Revision, err
			}
			weight := 0
			for _, e := range edits {
				weight += len(e.Text)
			}
			for _, e := range inverse {
				weight += len(e.Text)
			}
			trial.snapshot.Text = text
			trial.snapshot.Revision++
			trial.historyBytes += weight
			group := trial.journal[index].group
			trial.journal = append(trial.journal, documentOperation{revision: trial.snapshot.Revision, inverseOf: trial.journal[index].revision, edits: edits, inverse: inverse, owner: owner, group: group, change: document.Change{DocumentID: id, RequestID: requestID, Owner: owner, BaseRevision: trial.snapshot.Revision - 1, GroupID: group, Edits: append([]document.Edit(nil), edits...)}})
			result = append(result, len(trial.journal)-1)
		}
		d.snapshot = trial.snapshot
		d.snapshot.Dirty = d.snapshot.ContentDirty()
		d.journal = trial.journal
		d.historyBytes = trial.historyBytes
		from[author(owner)] = stack[:len(stack)-1]
		to[author(owner)] = append(to[author(owner)], result)
		// Retire whole units only after their indices have been consumed. Undo
		// and redo must roll history too, rather than permanently filling it.
		for len(d.journal) >= documentHistoryLimit || d.historyBytes >= documentHistoryBytes/2 {
			rollDocumentHistory(d)
		}
		return d.snapshot.Revision, nil
	})
}

// effectiveDocumentHistory reduces explicit operation/inverse pairs in a suffix.
// Simply skipping their indices is wrong: intervening edits are expressed in the
// post-operation coordinates. Commute the inverse through those disjoint edits
// and move both their forward and inverse spans back to the pre-operation space.
// Revision provenance, not equal text or author identity, authorizes cancellation.
func effectiveDocumentHistory(journal []documentOperation) ([]documentOperation, error) {
	effective := make([]documentOperation, 0, len(journal))
	for _, op := range journal {
		index := -1
		if op.inverseOf != 0 {
			for i, e := range slices.Backward(effective) {
				if e.revision == op.inverseOf {
					index = i
					break
				}
			}
		}
		if index < 0 {
			effective = append(effective, op)
			continue
		}
		inverse := effective[index].inverse
		for i := index + 1; i < len(effective); i++ {
			later := &effective[i]
			movedInverse, err := document.Rebase(inverse, later.edits)
			if err != nil {
				return nil, err
			}
			edits, err := document.Rebase(later.edits, inverse)
			if err != nil {
				return nil, err
			}
			undo, err := document.Rebase(later.inverse, movedInverse)
			if err != nil {
				return nil, err
			}
			later.edits, later.inverse = edits, undo
			inverse = movedInverse
		}
		effective = append(effective[:index], effective[index+1:]...)
	}
	return effective, nil
}

// Save requires an owner separately from the document ID and exact revision.
// No formatting or synthetic text change occurs. The mutex fences edits through
// the checked commit, so its savepoint cannot acknowledge newer text.
func (s *Service) Save(ctx context.Context, owner document.Owner, id string, revision uint64, reason docsave.Reason) (document.Snapshot, error) {
	return s.save(ctx, owner, id, revision, reason, nil)
}

func (s *Service) save(ctx context.Context, owner document.Owner, id string, revision uint64, reason docsave.Reason, expectedEncoding *textencoding.Encoding) (document.Snapshot, error) {
	s.mu.Lock()
	defer func() { s.mu.Unlock(); s.changed(id) }()
	d, err := s.owned(owner, id)
	if err != nil {
		return document.Snapshot{}, err
	}
	if revision != d.snapshot.Revision || expectedEncoding != nil && d.snapshot.Encoding != *expectedEncoding {
		return cloneDocument(d.snapshot), document.ErrRevision
	}
	if d.snapshot.Path == "" {
		return cloneDocument(d.snapshot), errors.New("save the document with a file name")
	}
	if s.saves == nil {
		return cloneDocument(d.snapshot), fmt.Errorf("document disk authority is not configured")
	}
	ctx, cancel := context.WithCancel(ctx)
	s.ownerMu.Lock()
	if s.detached[owner] || s.epochs[owner.ClientID] != owner.Epoch {
		s.ownerMu.Unlock()
		cancel()
		return cloneDocument(d.snapshot), document.ErrOwner
	}
	s.saveCancels[owner] = cancel
	s.ownerMu.Unlock()
	defer func() {
		cancel()
		s.ownerMu.Lock()
		delete(s.saveCancels, owner)
		s.ownerMu.Unlock()
	}()
	// Recreate is a create-only commit, not a reload followed by an overwrite.
	// Keep the last savepoint and the removal conflict until the write succeeds.
	expectedExist, expectedHash := d.snapshot.DiskExists, d.snapshot.DiskHash
	if reason == docsave.Recreate {
		if !d.snapshot.Conflict || !d.snapshot.Removed {
			return cloneDocument(d.snapshot), docsave.ErrConflict
		}
		expectedExist, expectedHash = false, [32]byte{}
	} else if d.snapshot.Conflict {
		return cloneDocument(d.snapshot), docsave.ErrConflict
	}
	if d.diskIntent != nil || d.relocation != nil {
		return cloneDocument(d.snapshot), errors.New("document disk commit requires reconciliation")
	}
	// Durable intent precedes disk effects, retaining exact evidence if the final
	// savepoint transaction fails or the core crashes between the two commits.
	data, err := textencoding.EncodeText(d.snapshot.Text, d.snapshot.Encoding)
	if err != nil {
		return cloneDocument(d.snapshot), err
	}
	if len(data) > maxEncodedBytes {
		return cloneDocument(d.snapshot), document.ErrLimit
	}
	intent := stageDocument(d)
	intent.diskIntent = &documentDiskIntent{Revision: revision, Hash: sha256.Sum256(data), Exists: true}
	if err := s.persistDocument(intent); err != nil {
		return cloneDocument(d.snapshot), err
	}
	*d = *intent
	if s.lsp != nil && d.lspOpen {
		s.lsp.NotifyFileSave(ctx, d.snapshot.Path, string(d.snapshot.Text), reason, true)
	}
	r := s.saves.Save(ctx, docsave.Request{BufferID: id, Path: d.snapshot.Path, Data: data, Revision: revision, ExpectedHash: expectedHash, ExpectedExist: expectedExist, Reason: reason})
	if errors.Is(r.Err, docsave.ErrUncertain) {
		return cloneDocument(d.snapshot), r.Err
	}
	trial := stageDocument(d)
	if r.Committed || r.Unchanged {
		trial.snapshot.Saved = bytes.Clone(d.snapshot.Text)
		trial.snapshot.SavedEncoding = trial.snapshot.Encoding
		trial.snapshot.DiskHash = r.DiskHash
		trial.snapshot.DiskExists = true
		trial.snapshot.Dirty = false
		trial.snapshot.Conflict, trial.snapshot.Removed, trial.snapshot.DiskSeen = false, false, [32]byte{}
	}
	trial.diskIntent = nil
	if errors.Is(r.Err, docsave.ErrConflict) {
		trial.snapshot.Conflict = true
	}
	if err := s.persistDocument(trial); err != nil {
		d.snapshot.Conflict = true
		return cloneDocument(d.snapshot), fmt.Errorf("document disk result uncertain; reconcile required: %w", err)
	}
	*d = *trial
	if (r.Committed || r.Unchanged) && s.lsp != nil && d.lspOpen {
		s.lsp.NotifyFileSave(ctx, d.snapshot.Path, string(d.snapshot.Text), reason, false)
	}

	return cloneDocument(d.snapshot), r.Err
}

// Detach is an immediate connection fence, with no filesystem/LSP or mutation
// lock acquisition. The core schedules ReleaseDetached off its actor in order.
func (s *Service) Detach(owner document.Owner) {
	s.ownerMu.Lock()
	defer s.ownerMu.Unlock()
	if owner.ClientID == "" || owner.Epoch == 0 || s.epochs[owner.ClientID] > owner.Epoch {
		return
	}
	s.epochs[owner.ClientID] = owner.Epoch
	for previous := range s.detached {
		if previous.ClientID == owner.ClientID {
			delete(s.detached, previous)
		}
	}
	s.detached[owner] = true
	if cancel := s.saveCancels[owner]; cancel != nil {
		cancel()
	}
}

// ReleaseDetached performs ordered final LSP release off the core actor. It may
// wait for an already accepted save; Detach itself never does.
func (s *Service) ReleaseDetached(owner document.Owner) {
	defer func() { s.ownerMu.Lock(); delete(s.fileOnlyOwners, owner); s.ownerMu.Unlock() }()
	s.mu.Lock()
	defer s.mu.Unlock()
	s.closeCodeActionsLocked(owner, "")
	s.closeInlayViewsLocked(owner, "")
	s.closeSemanticViewsLocked(owner, "")
	s.closeCompletionViewsLocked(owner, "")
	for id, review := range s.reviewed {
		if review.owner == owner {
			delete(s.reviewed, id)
		}
	}
	for _, d := range s.docs {
		delete(d.owners, owner)
		s.closeLanguageView(d)
	}
}

// Close stops document watching and retires retained document and insight state.
func (s *Service) Close() {
	s.watch.close()
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		s.Insight.Close()
		return
	}
	s.closed = true
	s.reviewed = nil
	for _, set := range s.codeActions {
		set.retired.Store(true)
	}
	s.codeActions = nil
	for _, view := range s.inlayViews {
		view.cancel()
	}
	s.inlayViews = nil
	for _, view := range s.semanticViews {
		view.cancel()
	}
	s.semanticViews = nil
	for _, view := range s.completionViews {
		view.cancel()
	}
	s.completionViews = nil
	for id, d := range s.docs {
		if s.saves != nil {
			s.saves.Cancel(id)
		}
		if s.lsp != nil && d.lspOpen {
			s.lsp.CloseFile(context.Background(), d.snapshot.Path, false)
		}
	}
	s.mu.Unlock()
	s.Insight.Close()
}

// CloseView releases only this owner; retained text and history are not discarded.
func (s *Service) CloseView(owner document.Owner, id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	d, err := s.owned(owner, id)
	if err != nil {
		return err
	}
	// An untouched unnamed document has no work to retain. Releasing its last
	// view must also free its durable identity and document-capacity slot.
	if d.snapshot.Path == "" && !d.snapshot.Dirty && d.diskIntent == nil && len(d.owners) == 1 {
		if s.stateDB != nil {
			tx, err := s.stateDB.Begin()
			if err != nil {
				return err
			}
			defer func() { _ = tx.Rollback() }()
			for _, table := range []string{"workspace_document_deltas", "workspace_document_heads", "workspace_documents"} {
				if _, err := tx.Exec("DELETE FROM "+table+" WHERE id=?", id); err != nil {
					return err
				}
			}
			if err := tx.Commit(); err != nil {
				return err
			}
		}
		s.closeCodeActionsLocked(owner, id)
		s.closeInlayViewsLocked(owner, id)
		s.closeSemanticViewsLocked(owner, id)
		s.closeCompletionViewsLocked(owner, id)
		delete(d.owners, owner)
		s.closeLanguageView(d)
		delete(s.docs, id)
		delete(s.stateSizes, id)
		return nil
	}
	s.closeCodeActionsLocked(owner, id)
	s.closeInlayViewsLocked(owner, id)
	s.closeSemanticViewsLocked(owner, id)
	s.closeCompletionViewsLocked(owner, id)
	delete(d.owners, owner)
	s.closeLanguageView(d)
	return nil
}

// SetFileOnlyOwner records that this attachment does not request language views.
func (s *Service) SetFileOnlyOwner(owner document.Owner) {
	s.ownerMu.Lock()
	defer s.ownerMu.Unlock()
	if s.fileOnlyOwners == nil {
		s.fileOnlyOwners = make(map[document.Owner]bool)
	}
	s.fileOnlyOwners[owner] = true
}

// OpenFolder requests language views for this file attachment's existing buffers.
// It runs on the document worker, not the actor that owns workspace settings.
func (s *Service) OpenFolder(owner document.Owner) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.ownerMu.Lock()
	wasFile := s.fileOnlyOwners[owner] && !s.detached[owner]
	delete(s.fileOnlyOwners, owner)
	s.ownerMu.Unlock()
	if !wasFile || s.closed {
		return
	}
	for _, d := range s.docs {
		if d.owners[owner] {
			s.openLanguageView(d)
		}
	}
}

func (s *Service) languageViewNeeded(d *liveDocument) bool {
	s.ownerMu.Lock()
	defer s.ownerMu.Unlock()
	for owner := range d.owners {
		if !s.fileOnlyOwners[owner] && !s.detached[owner] {
			return true
		}
	}
	return false
}

func (s *Service) openLanguageView(d *liveDocument) {
	// Shared source identity also serves native syntax and editor navigation.
	source := s.analysisIdentityLocked(d)
	if d.snapshot.Path != "" && !d.lspOpen && s.lsp != nil && s.languageViewNeeded(d) {
		s.lsp.OpenFile(context.Background(), source, string(d.snapshot.Text))
		d.lspOpen = true
	}
}

func (s *Service) closeLanguageView(d *liveDocument) {
	s.ownerMu.Lock()
	for owner := range d.owners {
		if s.detached[owner] || s.epochs[owner.ClientID] != owner.Epoch {
			delete(d.owners, owner)
		}
	}
	s.ownerMu.Unlock()
	if d.lspOpen && s.lsp != nil && !s.languageViewNeeded(d) {
		s.lsp.CloseFile(context.Background(), d.snapshot.Path, d.snapshot.DiskExists && !d.snapshot.Dirty)
		d.lspOpen = false
	}
	s.Insight.observeLocked(d)
}

// DirtyCount is retained work, not a shell-view count. Durable dirty checkpoints
// can survive idle shutdown; callers must not interpret this as active execution.
func (s *Service) DirtyCount() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	n := 0
	for _, d := range s.docs {
		if d.snapshot.Dirty {
			n++
		}
	}
	return n
}
func cloneChange(c document.Change) document.Change {
	c.Edits = append([]document.Edit(nil), c.Edits...)
	return c
}

// Sync returns the changes after a revision or a reset snapshot if a delta is unavailable.
func (s *Service) Sync(owner document.Owner, id string, after uint64) (document.SyncResult, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	d, err := s.owned(owner, id)
	if err != nil {
		return document.SyncResult{}, err
	}
	out := s.syncDocumentLocked(d, after)
	if !out.Reset {
		out.Snapshot = cloneDocument(out.Snapshot)
	}
	return out, nil
}

func (s *Service) syncDocumentLocked(d *liveDocument, after uint64) document.SyncResult {
	out := document.SyncResult{Snapshot: d.snapshot}
	if after == 0 || after > d.snapshot.Revision {
		out.Reset = true
		out.Snapshot = cloneDocument(d.snapshot)
		return out
	}
	next := after
	for _, op := range d.journal {
		if op.revision > after {
			if op.change.BaseRevision != next {
				out.Reset = true
				out.Changes = nil
				out.Snapshot = cloneDocument(d.snapshot)
				return out
			}
			out.Changes = append(out.Changes, cloneChange(op.change))
			next = op.revision
		}
	}
	if next != d.snapshot.Revision {
		out.Reset = true
		out.Changes = nil
	}
	if out.Reset {
		out.Snapshot = cloneDocument(out.Snapshot)
	}
	return out
}

type DocumentChangedMsg struct{ ID string }

// SetEventBus replaces the recipient of document change notifications.
func (s *Service) SetEventBus(bus *eventbus.Bus) { s.mu.Lock(); s.bus = bus; s.mu.Unlock() }
func (s *Service) changed(id string)             { s.notifyDocument(id); s.watch.changed(id) }

// Format formats the accepted revision and applies the result only if that revision is still current.
func (s *Service) Format(ctx context.Context, owner document.Owner, id, requestID string, revision uint64) (document.Snapshot, error) {
	s.mu.Lock()
	d, err := s.owned(owner, id)
	if err != nil {
		s.mu.Unlock()
		return document.Snapshot{}, err
	}
	snap := cloneDocument(d.snapshot)
	s.mu.Unlock()
	if snap.Revision != revision {
		return snap, document.ErrRevision
	}
	text, err := FormatDocument(ctx, snap.Path, snap.Text)
	if err != nil {
		return snap, err
	}
	if err = ctx.Err(); err != nil {
		return snap, err
	}
	if bytes.Equal(text, snap.Text) {
		return snap, nil
	}
	_, err = s.Apply(document.Change{Owner: owner, DocumentID: id, RequestID: requestID, BaseRevision: revision, GroupID: requestID, Edits: []document.Edit{{Start: 0, End: len(snap.Text), Text: string(text)}}})
	if err != nil {
		return snap, err
	}
	return s.Snapshot(id)
}

// OpenDocumentEvidence is the core's accepted named working set, not a shell's
// open-tab list. Private buffers, authors, viewport and text are not exported.
type OpenDocumentEvidence struct {
	Source   insight.Source
	Dirty    bool
	Conflict bool
}

// InspectOpenDocuments reads accepted open-document evidence without waiting
// for the document lock. False reports unavailable evidence.
func (s *Service) InspectOpenDocuments() ([]OpenDocumentEvidence, bool) {
	// A slow save must not hide every other diagnostic for its duration.
	if !s.mu.TryLock() {
		return nil, false
	}
	defer s.mu.Unlock()
	if s.closed || s.stateErr != nil {
		return nil, false
	}
	out := make([]OpenDocumentEvidence, 0, len(s.docs))
	for _, d := range s.docs {
		b := d.snapshot
		if b.Path == "" || len(d.owners) == 0 {
			continue
		}
		out = append(out, OpenDocumentEvidence{Source: insight.Source{WorkspaceGeneration: b.AnalysisGeneration,
			Lifetime: b.AnalysisLifetime, DocumentID: b.ID, Path: b.Path, Revision: b.Revision, Kind: insight.SourceCanonical}, Dirty: b.Dirty, Conflict: b.Conflict})
	}
	return out, true
}

// WorkingSetBrief returns a bounded summary of named open documents for the logical workspace root.
func (s *Service) WorkingSetBrief(workDir string) *insight.WorkingSetEvidence {
	// An isolated run must not treat the logical workspace's files as its
	// own open checkout. A headless logical run can see accepted named files.
	if workDir != s.root {
		return nil
	}
	docs, available := s.InspectOpenDocuments()
	brief := &insight.WorkingSetEvidence{Available: available, Open: []insight.WorkingDocument{}}
	sort.Slice(docs, func(i, j int) bool { return docs[i].Source.Path < docs[j].Source.Path })
	for _, doc := range docs {
		if len(brief.Open) == 6 {
			brief.Omitted++
			continue
		}
		path, err := filepath.Rel(s.root, doc.Source.Path)
		if err != nil || !filepath.IsLocal(path) || len(path) > 512 {
			brief.Omitted++
			continue
		}
		brief.Open = append(brief.Open, insight.WorkingDocument{Path: filepath.ToSlash(path), Revision: doc.Source.Revision, Dirty: doc.Dirty})
	}
	return brief
}

// TryUnsavedCount counts documents with unsaved edits. It does not wait: a
// save or a recovery can hold the lock across I/O, so ok is false then.
func (s *Service) TryUnsavedCount() (count int, ok bool) {
	return s.VisitUnsaved(nil)
}

// VisitUnsaved samples the dirty set under the same lock as its count. The
// callback may collect metadata only and must not call back into the service.
func (s *Service) VisitUnsaved(visit func(id, path, name string)) (count int, ok bool) {
	if s == nil || !s.mu.TryLock() {
		return 0, false
	}
	defer s.mu.Unlock()
	if s.closed || s.stateErr != nil {
		return 0, false
	}
	for _, doc := range s.docs {
		if doc.snapshot.Dirty {
			count++
			if visit != nil {
				visit(doc.snapshot.ID, doc.snapshot.Path, doc.snapshot.Name)
			}
		}
	}
	return count, true
}

// IsOpen reports whether a shared document holds path.
func (s *Service) IsOpen(path string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.documentAtPath(path) != nil
}

// Root is the project folder that relative document paths resolve against.
func (s *Service) Root() string { return s.root }
