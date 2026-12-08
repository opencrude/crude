package langserver

import (
	"bytes"
	"context"
	"crypto/rand"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"

	"crude/insight/facts"
	"crude/lsp/lspclient/lspclienttest"
	"crude/types/insight"
	"crude/workspace/document"
)

// testSources is a minimal canonical document authority. It keeps open
// documents by identity, opens and edits them through the manager the way
// the document service does, and follows the same lock order: documents
// first, then the manager. It owns no persistence and no editor state.
type testSources struct {
	t          *testing.T
	manager    *Manager
	root       string
	store      *facts.Store
	generation string

	mu     sync.Mutex
	docs   map[string]*testDocument // by document ID
	paths  map[string]*testDocument // by path
	closed bool
}

type testDocument struct {
	id, path, lifetime string
	revision           uint64
	text               []byte
	viewOpen           bool
}

// probeSources binds a fresh test authority to manager.
func probeSources(t *testing.T, manager *Manager, root string) *testSources {
	t.Helper()
	store, err := facts.New(4096, 32768)
	if err != nil {
		t.Fatal(err)
	}
	s := &testSources{t: t, manager: manager, root: root, store: store, generation: rand.Text(),
		docs: make(map[string]*testDocument), paths: make(map[string]*testDocument)}
	if err := manager.BindSources(s); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(s.Close)
	return s
}

// sourcesOf returns the test authority bound to manager, binding one when needed.
func sourcesOf(t *testing.T, manager *Manager, root string) *testSources {
	t.Helper()
	if bound, ok := manager.Sources().(*testSources); ok {
		return bound
	}
	return probeSources(t, manager, root)
}

func (s *testSources) Facts() *facts.Store { return s.store }
func (s *testSources) Generation() string  { return s.generation }

// Close ends the authority. Later leases are refused, as after a document service closes.
func (s *testSources) Close() {
	s.mu.Lock()
	s.closed = true
	s.mu.Unlock()
}

func (s *testSources) identityLocked(d *testDocument) insight.Source {
	return insight.Source{WorkspaceGeneration: s.generation, Lifetime: d.lifetime, DocumentID: d.id,
		Path: d.path, Revision: d.revision, Kind: "canonical"}
}

func (s *testSources) snapshotLocked(d *testDocument) document.Snapshot {
	disk, err := os.ReadFile(d.path)
	return document.Snapshot{ID: d.id, Path: d.path, Revision: d.revision, Text: bytes.Clone(d.text),
		DiskExists: err == nil, Dirty: err != nil || !bytes.Equal(disk, d.text),
		AnalysisGeneration: s.generation, AnalysisLifetime: d.lifetime}
}

// Open retains the document at path with its disk text and opens a language view.
func (s *testSources) Open(path string) document.Snapshot {
	s.t.Helper()
	s.mu.Lock()
	defer s.mu.Unlock()
	d := s.paths[path]
	if d == nil {
		text, err := os.ReadFile(path)
		if err != nil {
			s.t.Fatal(err)
		}
		d = &testDocument{id: "doc-" + rand.Text()[:8], path: path, lifetime: rand.Text(), revision: 1, text: text}
		s.docs[d.id], s.paths[path] = d, d
	}
	if !d.viewOpen {
		s.manager.OpenFile(context.Background(), s.identityLocked(d), string(d.text))
		d.viewOpen = true
	}
	return s.snapshotLocked(d)
}

// Edit replaces the whole text and offers the new revision to the manager.
func (s *testSources) Edit(id, text string) document.Snapshot {
	s.t.Helper()
	s.mu.Lock()
	defer s.mu.Unlock()
	d := s.docs[id]
	if d == nil {
		s.t.Fatalf("no document %q", id)
	}
	d.revision++
	d.text = []byte(text)
	ref := s.identityLocked(d)
	changed := s.store.InvalidateSource(ref)
	if d.viewOpen {
		s.manager.QueueFileUpdate(ref, text)
	} else if changed {
		s.manager.FactsChanged()
	}
	return s.snapshotLocked(d)
}

// Snapshot returns the current state of one document.
func (s *testSources) Snapshot(id string) (document.Snapshot, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	d := s.docs[id]
	if d == nil {
		return document.Snapshot{}, document.ErrOwner
	}
	return s.snapshotLocked(d), nil
}

// CloseView drops the language view of the document at path and keeps the document.
func (s *testSources) CloseView(path string) {
	s.t.Helper()
	s.mu.Lock()
	defer s.mu.Unlock()
	d := s.paths[path]
	if d == nil {
		s.t.Fatalf("no document at %q", path)
	}
	if d.viewOpen {
		snapshot := s.snapshotLocked(d)
		s.manager.CloseFile(context.Background(), path, snapshot.DiskExists && !snapshot.Dirty)
		d.viewOpen = false
	}
}

func (s *testSources) Hold(fn func(identity DocumentIdentity)) {
	s.mu.Lock()
	defer s.mu.Unlock()
	fn(func(documentID string) (insight.Source, bool) {
		d := s.docs[documentID]
		if d == nil {
			return insight.Source{}, false
		}
		return s.identityLocked(d), true
	})
}

func (s *testSources) AcquireSource(ctx context.Context, path string) (SourceLease, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if !filepath.IsAbs(path) {
		path = filepath.Join(s.root, path)
	}
	path = filepath.Clean(path)
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return nil, context.Canceled
	}
	if d := s.paths[path]; d != nil {
		lease := &testLease{sources: s, doc: d, snapshot: s.snapshotLocked(d), ref: s.identityLocked(d)}
		s.mu.Unlock()
		return lease, nil
	}
	s.mu.Unlock()
	text, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	return &testLease{sources: s, snapshot: document.Snapshot{ID: path, Path: path, Revision: 1, Text: text, DiskExists: true},
		ref: insight.Source{WorkspaceGeneration: s.generation, DocumentID: path, Path: path, Lifetime: rand.Text(), Revision: 1, Kind: "disk"}}, nil
}

type testLease struct {
	sources  *testSources
	doc      *testDocument // nil for a disk-only lease
	snapshot document.Snapshot
	ref      insight.Source
	released atomic.Bool
}

func (l *testLease) Ref() insight.Source         { return l.ref }
func (l *testLease) Snapshot() document.Snapshot { return l.snapshot }
func (l *testLease) Release()                    { l.released.Store(true) }
func (l *testLease) validateLocked() error {
	if l.released.Load() || l.sources.closed {
		return document.ErrOwner
	}
	current := l.sources.paths[l.snapshot.Path]
	if l.doc == nil {
		if current != nil {
			return document.ErrRevision
		}
		return nil
	}
	if current != l.doc || l.sources.identityLocked(current) != l.ref {
		return document.ErrRevision
	}
	return nil
}

func (l *testLease) Hold(fn func() error) error {
	l.sources.mu.Lock()
	defer l.sources.mu.Unlock()
	if err := l.validateLocked(); err != nil {
		return err
	}
	return fn()
}

func (l *testLease) Validate(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	l.sources.mu.Lock()
	err := l.validateLocked()
	l.sources.mu.Unlock()
	if err != nil || l.doc != nil {
		return err
	}
	disk, err := os.ReadFile(l.snapshot.Path)
	if err != nil {
		return err
	}
	if !bytes.Equal(disk, l.snapshot.Text) {
		return document.ErrRevision
	}
	return ctx.Err()
}

// editorSource opens path in the test authority with exactly text, editing the
// retained document when its text differs.
func editorSource(t *testing.T, m *Manager, path, text string) document.Snapshot {
	t.Helper()
	s := sourcesOf(t, m, filepath.Dir(path))
	if _, err := os.Stat(path); os.IsNotExist(err) {
		createFile(t, path, text)
	}
	snapshot := s.Open(path)
	if string(snapshot.Text) != text {
		snapshot = s.Edit(snapshot.ID, text)
	}
	return snapshot
}

func closeEditor(t *testing.T, m *Manager, path string) {
	t.Helper()
	sourcesOf(t, m, filepath.Dir(path)).CloseView(path)
}

func waitDiagnosticSend(t *testing.T, m *Manager, c *lspclienttest.Client, snapshot document.Snapshot) {
	t.Helper()
	awaitLSP(t, func() bool {
		c.Mu.Lock()
		b := c.Boundaries[snapshot.Path]
		c.Mu.Unlock()
		m.mu.Lock()
		doc := m.documents[snapshot.Path]
		ready := doc != nil && doc.opened && !doc.syncPending && doc.syncedRevision == doc.revision &&
			doc.syncedContext == m.contextGeneration && doc.boundary.Equal(b)
		m.mu.Unlock()
		return ready && b.Source.Revision == snapshot.Revision
	})
}

func diagnosticFixture(t *testing.T) (*Manager, *lspclienttest.Client, document.Snapshot) {
	t.Helper()
	m, r, root := lifecycleManager(t)
	snapshot := editorSource(t, m, filepath.Join(root, "main.go"), "package main\r\nvar text = \"😀\"\r\n")
	awaitLSP(t, func() bool { return len(r.Snapshot()) == 1 })
	c := r.Snapshot()[0]
	waitDiagnosticSend(t, m, c, snapshot)
	return m, c, snapshot
}

func requireDiagnostic(t *testing.T, m *Manager, path, message string) insight.Diagnostics {
	t.Helper()
	batch, ok := m.FileDiagnostics(path)
	if !ok || batch.ID == "" || !batch.HasExactSource() || len(batch.Diagnostics) != 1 || batch.Diagnostics[0].Message != message {
		t.Fatalf("diagnostic fact = %+v, present=%v; want exact %q", batch, ok, message)
	}
	return batch
}
