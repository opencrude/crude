package livedoc

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"crude/workspace/document"
)

func TestDocumentBrowseBeyondCapacity(t *testing.T) {
	for _, release := range []string{"close", "detach"} {
		t.Run(release, func(t *testing.T) {
			s, _, first, owner := durableDeltaFixture(t)
			for i := range documentCountLimit + 5 {
				dir := filepath.Join(s.Root(), fmt.Sprint(i))
				if err := os.Mkdir(dir, 0700); err != nil {
					t.Fatal(err)
				}
				path := filepath.Join(dir, "text")
				createFile(t, path, dir)
				snap, err := s.OpenPath(owner, path, true)
				if err != nil || string(snap.Text) != dir {
					t.Fatalf("open %d: %+v %v", i, snap, err)
				}
				_, cancel, err := s.SubscribeDocument(owner, snap.ID)
				if err != nil {
					t.Fatal(err)
				}
				cancel()
				if release == "close" {
					if err := s.CloseView(owner, snap.ID); err != nil {
						t.Fatal(err)
					}
				} else {
					s.Detach(owner)
					s.ReleaseDetached(owner)
					owner.Epoch++
				}
			}
			if release == "close" {
				if _, err := s.Sync(owner, first.ID, first.Revision); err != nil {
					t.Fatal("browsing retired another open view:", err)
				}
			}
			s.mu.Lock()
			defer s.mu.Unlock()
			if len(s.docs) > documentCountLimit || len(s.stateSizes) != len(s.docs) || len(s.subscribers) != 0 {
				t.Fatal("unbounded documents or stale size and subscription records")
			}
			if dirs := s.watch.watcher.WatchList(); len(dirs) > documentCountLimit+1 {
				t.Fatalf("retired paths retained %d watches", len(dirs))
			}
		})
	}
}

func TestDocumentRetirementFromSaturatedStore(t *testing.T) {
	s, db, first, owner := durableDeltaFixture(t)
	root := s.Root()
	open := func(name string) document.Snapshot {
		t.Helper()
		path := filepath.Join(root, name)
		createFile(t, path, name)
		snap, err := s.Open(owner, path)
		if err != nil {
			t.Fatal(err)
		}
		return snap
	}
	// A receipt with no corresponding edit must still be found after the
	// checkpoint is retired. A replay must not execute a second command.
	noOp, err := s.Undo(owner, first.ID, "empty-undo", first.Revision)
	if err != nil {
		t.Fatal(err)
	}
	history, draft, missing := open("history"), open("draft"), open("missing")
	edit := documentEdit(t, s, owner, history.ID, "change", history.Revision, 0, 0, "my ")
	undo, err := s.Undo(owner, history.ID, "undo", edit.Revision)
	if err != nil {
		t.Fatal(err)
	}
	documentEdit(t, s, owner, draft.ID, "text", draft.Revision, 0, 0, "keep ")
	// Leave exactly one reproducible checkpoint. As in a pre-retirement
	// store, shutdown leaves every checkpoint and no durable view owners.
	for range documentCountLimit - 4 {
		if _, err := s.CreateUntitled(owner, "", "", "saved workspace"); err != nil {
			t.Fatal(err)
		}
	}
	s.Close()
	if err := os.Remove(missing.Path); err != nil {
		t.Fatal(err)
	}
	s = New(root, nil, nil, db.DB)
	defer s.Close()
	if _, err := db.DB.Exec(`CREATE TRIGGER refuse_open BEFORE INSERT ON workspace_documents
		BEGIN SELECT RAISE(ABORT,'open refused'); END`); err != nil {
		t.Fatal(err)
	}
	if _, err := s.CreateUntitled(owner, "", "", ""); err == nil || errors.Is(err, document.ErrLimit) {
		t.Fatal("expected storage failure admitting a new document:", err)
	}
	documentText(t, s, first.ID, "original")
	if _, err := db.DB.Exec(`DROP TRIGGER refuse_open`); err != nil {
		t.Fatal(err)
	}
	next := open("next")
	if _, err := s.Snapshot(first.ID); !errors.Is(err, document.ErrNotFound) {
		t.Fatal("expected only the reproducible file to retire:", err)
	}
	s.Close()
	createFile(t, first.Path, "replacement")
	s = New(root, nil, nil, db.DB)
	defer s.Close()
	restored, err := s.OpenPath(owner, first.Path, true)
	if err != nil || restored.ID != first.ID || restored.Revision <= first.Revision || string(restored.Text) != "replacement" {
		t.Fatalf("reopened stale source: %+v %v", restored, err)
	}
	if _, err := s.Snapshot(next.ID); !errors.Is(err, document.ErrNotFound) {
		t.Fatal("reopening a file did not reuse the next eligible slot:", err)
	}
	if _, err := s.Apply(document.Change{Owner: owner, DocumentID: first.ID, RequestID: "late", BaseRevision: first.Revision,
		Edits: []document.Edit{{Text: "stale "}}}); !errors.Is(err, document.ErrRevision) {
		t.Fatal("stale edit crossed retirement:", err)
	}
	if replay, err := s.Undo(owner, first.ID, "empty-undo", first.Revision); err != nil || replay != noOp {
		t.Fatal("lost original receipt:", replay, err)
	}
	documentText(t, s, first.ID, "replacement")
	if got, err := s.OpenUnsaved(owner, draft.ID); err != nil || string(got.Text) != "keep draft" {
		t.Fatal("lost unsaved delta:", got, err)
	}
	if got := documentText(t, s, missing.ID, "missing"); !got.Conflict || !got.Removed {
		t.Fatal("lost removed-file evidence:", got)
	}
	if _, err := s.Open(owner, history.Path); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Redo(owner, history.ID, "redo", undo.Revision); err != nil {
		t.Fatal(err)
	}
	documentText(t, s, history.ID, "my history")
}

func TestDocumentRetirementRequiresLastViewAndExactDisk(t *testing.T) {
	s, file, a, peer := documentFixture(t, "original")
	for range documentCountLimit - 1 {
		if _, err := s.CreateUntitled(a, "", "", ""); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.CloseView(a, file.ID); err != nil {
		t.Fatal(err)
	}
	refuse := func() {
		t.Helper()
		if _, err := s.CreateUntitled(a, "", "", ""); !errors.Is(err, document.ErrLimit) {
			t.Fatalf("discarded a protected document: %v", err)
		}
		documentText(t, s, file.ID, "original")
	}
	refuse()
	s.Detach(peer)
	s.ReleaseDetached(peer)
	s.watch.close() // Do not let a watcher update the checkpoint before admission.
	createFile(t, file.Path, "changed")
	refuse()
	if err := os.Remove(file.Path); err != nil {
		t.Fatal(err)
	}
	refuse()
	createFile(t, file.Path, "original")
	if _, err := s.CreateUntitled(a, "", "", ""); err != nil {
		t.Fatal(err)
	}
}

func TestDocumentRetirementAfterExternalUpdates(t *testing.T) {
	s, db, first, owner := durableDeltaFixture(t)
	root := s.Root()
	paths := []string{first.Path}
	for i := 1; i < documentCountLimit; i++ {
		path := filepath.Join(root, fmt.Sprintf("file-%03d", i))
		createFile(t, path, "before")
		snap, err := s.Open(owner, path)
		if err != nil {
			t.Fatal(err)
		}
		if err := s.CloseView(owner, snap.ID); err != nil {
			t.Fatal(err)
		}
		paths = append(paths, path)
	}
	s.Close()
	for _, path := range paths {
		createFile(t, path, "after")
	}
	// Startup records external changes. They are not a user's undo history.
	s = New(root, nil, nil, db.DB)
	for _, path := range paths {
		documentText(t, s, path, "after")
	}
	s.Close()
	s = New(root, nil, nil, db.DB)
	defer s.Close()
	next := filepath.Join(root, "next")
	createFile(t, next, "new file")
	if snap, err := s.Open(owner, next); err != nil || string(snap.Text) != "new file" {
		t.Fatalf("disk-only updates prevented opening the next file: %v", err)
	}
}
