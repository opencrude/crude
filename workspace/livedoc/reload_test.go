package livedoc

import (
	"context"
	"crypto/sha256"
	"errors"
	"os"
	"testing"

	"crude/workspace/docsave"

	"crude/workspace/document"
)

func TestDiscardRemovedRestoresSavepointWithoutRecreating(t *testing.T) {
	s, snap, owner, _ := documentFixture(t, "saved")
	r := documentEdit(t, s, owner, snap.ID, "edit", snap.Revision, 0, 5, "draft")
	if err := os.Remove(snap.Path); err != nil {
		t.Fatal(err)
	}
	if err := s.ReconcileDisk(t.Context(), snap.ID); err != nil {
		t.Fatal(err)
	}
	got, err := s.Reload(t.Context(), owner, snap.ID, "discard", r.Revision, nil)
	if err != nil || !got.Removed || !got.Conflict || got.Dirty || s.DirtyCount() != 0 || string(got.Text) != "saved" {
		t.Fatalf("expected the original saved text and no hidden draft, got %+v err=%v", got, err)
	}
	if _, err := s.Undo(owner, snap.ID, "undo", got.Revision); err != nil {
		t.Fatal(err)
	}
	documentText(t, s, snap.ID, "draft")
	if _, err := os.Stat(snap.Path); !os.IsNotExist(err) {
		t.Fatalf("discard or undo wrote the file: %v", err)
	}
}

func TestRecreateOnlyWhileMissing(t *testing.T) {
	s, snap, owner, _ := documentFixture(t, "saved")
	r := documentEdit(t, s, owner, snap.ID, "edit", snap.Revision, 0, 5, "draft")
	if err := os.Remove(snap.Path); err != nil {
		t.Fatal(err)
	}
	if err := s.ReconcileDisk(t.Context(), snap.ID); err != nil {
		t.Fatal(err)
	}
	for _, reason := range []docsave.Reason{docsave.Manual, docsave.AfterDelay, docsave.FocusOut} {
		if _, err := s.Save(t.Context(), owner, snap.ID, r.Revision, reason); !errors.Is(err, docsave.ErrConflict) {
			t.Fatalf("ordinary %s save bypassed removal: %v", reason, err)
		}
	}
	if _, err := s.Reload(t.Context(), owner, snap.ID, "overwrite", r.Revision, &document.Resolution{}); !errors.Is(err, docsave.ErrConflict) {
		t.Fatalf("overwrite abandoned the old baseline: %v", err)
	}
	if err := os.WriteFile(snap.Path, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	// An empty file and a missing file have the same content hash.
	if _, err := s.Save(t.Context(), owner, snap.ID, r.Revision, docsave.Recreate); !errors.Is(err, docsave.ErrConflict) {
		t.Fatalf("accepted a stale recreation: %v", err)
	}
	if data, err := os.ReadFile(snap.Path); err != nil || len(data) != 0 {
		t.Fatalf("replaced a file another writer created: %q, %v", data, err)
	}
	if got := documentText(t, s, snap.ID, "draft"); !got.Dirty {
		t.Fatal("a refused save lost the draft")
	}
}

// documentConflict edits the document, then changes the same line of its file
// outside Crude, which leaves unsaved text in conflict with the disk.
func documentConflict(t *testing.T) (*Service, document.Snapshot, document.Owner) {
	t.Helper()
	s, snap, owner, _ := documentFixture(t, "one\ntwo\n")
	r := documentEdit(t, s, owner, snap.ID, "mine", snap.Revision, 0, 3, "ONE")
	if err := os.WriteFile(snap.Path, []byte("uno\nTWO\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := s.ReconcileDisk(context.Background(), snap.ID); err != nil {
		t.Fatal(err)
	}
	current := documentText(t, s, snap.ID, "ONE\ntwo\n")
	if !current.Conflict || current.Revision != r.Revision {
		t.Fatalf("setup did not reach a disk conflict: %+v", current)
	}
	return s, current, owner
}

// Discard loads the file text and clears the conflict, as one undoable change.
func TestReloadDiscardSettlesDiskConflict(t *testing.T) {
	s, snap, owner := documentConflict(t)
	got, err := s.Reload(context.Background(), owner, snap.ID, "discard", snap.Revision, nil)
	if err != nil || string(got.Text) != "uno\nTWO\n" || got.Conflict || got.Dirty {
		t.Fatalf("discard: %q conflict=%v dirty=%v err=%v", got.Text, got.Conflict, got.Dirty, err)
	}
	if _, err := s.Undo(owner, snap.ID, "undo", got.Revision); err != nil {
		t.Fatal(err)
	}
	documentText(t, s, snap.ID, "ONE\ntwo\n")
}

// Keeping the text makes the changed file the save baseline, so Save writes
// the user's version over it.
func TestReloadKeepThenSaveOverwrites(t *testing.T) {
	s, snap, owner := documentConflict(t)
	got, err := s.Reload(context.Background(), owner, snap.ID, "keep", snap.Revision, &document.Resolution{})
	if err != nil || string(got.Text) != "ONE\ntwo\n" || got.Conflict || !got.Dirty {
		t.Fatalf("keep: %q conflict=%v dirty=%v err=%v", got.Text, got.Conflict, got.Dirty, err)
	}
	if _, err := s.Save(context.Background(), owner, snap.ID, got.Revision, docsave.Manual); err != nil {
		t.Fatal(err)
	}
	if data, _ := os.ReadFile(snap.Path); string(data) != "ONE\ntwo\n" {
		t.Fatalf("file = %q", data)
	}
}

// A merged text replaces the document only against the exact disk version
// the user compared; a newer file is refused as a conflict.
func TestReloadReplaceRequiresTheReviewedDiskVersion(t *testing.T) {
	s, snap, owner := documentConflict(t)
	reviewed := sha256.Sum256([]byte("uno\nTWO\n"))
	if err := os.WriteFile(snap.Path, []byte("newer\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	_, err := s.Reload(context.Background(), owner, snap.ID, "stale", snap.Revision, &document.Resolution{Text: []byte("ONE\nTWO\n"), Replace: true, DiskHash: reviewed})
	if !errors.Is(err, docsave.ErrConflict) {
		t.Fatalf("an unseen disk version must be refused, got %v", err)
	}
	documentText(t, s, snap.ID, "ONE\ntwo\n")
	current := sha256.Sum256([]byte("newer\n"))
	got, err := s.Reload(context.Background(), owner, snap.ID, "merge", snap.Revision, &document.Resolution{Text: []byte("ONE\nnewer\n"), Replace: true, DiskHash: current})
	if err != nil || string(got.Text) != "ONE\nnewer\n" || got.Conflict || !got.Dirty || string(got.Saved) != "newer\n" {
		t.Fatalf("merge: %q saved=%q conflict=%v err=%v", got.Text, got.Saved, got.Conflict, err)
	}
}
