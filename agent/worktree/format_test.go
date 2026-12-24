package worktree

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// recordV1 writes the record of a context as format 1 stored it: with every
// project file inside.
func recordV1(t *testing.T, store string, full Context) string {
	t.Helper()
	full.Version, full.StorageBytes = 1, 0
	data, err := json.Marshal(full)
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{".files", ".result"} {
		if err := os.Remove(filepath.Join(store, full.ID+name)); err != nil && !os.IsNotExist(err) {
			t.Fatal(err)
		}
	}
	path := filepath.Join(store, full.ID+".json")
	if err := os.WriteFile(path, data, 0600); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestOpenReadsNoProjectFilesOfSavedWorktrees(t *testing.T) {
	root, store, s := fixture(t)
	put(t, root, "large.txt", bytes.Repeat([]byte("project text\n"), 200_000))
	c, err := s.Create(t.Context(), Request{Owner: testOwner, Mode: Isolated})
	if err != nil {
		t.Fatal(err)
	}
	files := filepath.Join(store, c.ID+".files")
	record, err := os.Stat(filepath.Join(store, c.ID+".json"))
	if err != nil || record.Size() > 4096 {
		t.Fatalf("the record holds more than its state: %d bytes, %v", record.Size(), err)
	}
	before, err := os.Stat(files)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Pin(c.ID, Owner{AgentID: "child", RunID: "run"}); err != nil {
		t.Fatal(err)
	}
	if after, err := os.Stat(files); err != nil || !os.SameFile(before, after) || !after.ModTime().Equal(before.ModTime()) {
		t.Fatal("a pin wrote the project files again")
	}
	reopened, err := Open(root, store, Options{})
	if err != nil {
		t.Fatal(err)
	}
	for id, held := range reopened.contexts {
		if held.Baseline != nil || held.DocumentRevisions != nil {
			t.Fatalf("%s keeps its project files in memory", id)
		}
	}
	if list := reopened.List(); len(list) != 1 || list[0].StorageBytes < before.Size() {
		t.Fatalf("the inventory lost the size of the worktree: %+v", list)
	}
	full, err := reopened.Inspect(c.ID)
	if err != nil || !bytes.Equal(full.Baseline["large.txt"].Data, c.Baseline["large.txt"].Data) {
		t.Fatalf("an exact inspection lost the baseline: %v", err)
	}

	// Damaged files stop their own review and nothing else.
	if err := os.WriteFile(files, []byte(`{"files":{}}`), 0600); err != nil {
		t.Fatal(err)
	}
	damaged, err := Open(root, store, Options{})
	if err != nil {
		t.Fatalf("one damaged worktree stopped the workspace: %v", err)
	}
	if _, err := damaged.Review(t.Context(), c.ID); err == nil || !strings.Contains(err.Error(), "changed on disk") {
		t.Fatalf("a review used damaged files: %v", err)
	}
}

func TestUpdateRecordKeepsTheReviewOfAFormat1Worktree(t *testing.T) {
	root, store, s := fixture(t)
	documents := map[string]Document{"a.txt": {Revision: 7, Exists: true, Data: []byte("accepted\n")}}
	c, err := s.Create(t.Context(), Request{Owner: testOwner, Mode: Isolated, Documents: documents})
	if err != nil {
		t.Fatal(err)
	}
	put(t, c.Root, "a.txt", []byte("child\n"))
	want, err := s.Review(t.Context(), c.ID)
	if err != nil || len(want.Changes) != 1 {
		t.Fatalf("review: %+v %v", want.Changes, err)
	}
	full, err := s.Inspect(c.ID)
	if err != nil {
		t.Fatal(err)
	}
	path := recordV1(t, store, full)
	old, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := Open(root, store, Options{}); err == nil {
		t.Fatal("a format 1 record opened without its update")
	}
	backup := filepath.Join(t.TempDir(), "backup", filepath.Base(path))
	if err := UpdateRecord(t.Context(), path, backup, func(float64) {}); err != nil {
		t.Fatal(err)
	}
	if kept, err := os.ReadFile(backup); err != nil || !bytes.Equal(kept, old) {
		t.Fatalf("the backup is not the old record: %v", err)
	}
	if version, err := RecordVersion(path); err != nil || version != FormatVersion {
		t.Fatalf("version %d, %v", version, err)
	}
	updated, err := Open(root, store, Options{})
	if err != nil {
		t.Fatal(err)
	}
	got, err := updated.Review(t.Context(), c.ID)
	if err != nil || got.Digest != want.Digest {
		t.Fatalf("the update changed the review: %s, want %s, %v", got.Digest, want.Digest, err)
	}
	if after, err := updated.Inspect(c.ID); err != nil || after.DocumentRevisions["a.txt"] != 7 {
		t.Fatalf("the update lost the accepted revision: %v %v", after.DocumentRevisions, err)
	}
	// The next start changes nothing.
	if err := UpdateRecord(t.Context(), path, filepath.Join(t.TempDir(), "none"), func(float64) {}); err != nil {
		t.Fatal(err)
	}
}

func TestUpdateRecordCarriesAnUnfinishedArchiveAndARemovedWorktree(t *testing.T) {
	root, store, s := fixture(t)
	c, err := s.Create(t.Context(), Request{Owner: testOwner, Mode: Isolated})
	if err != nil {
		t.Fatal(err)
	}
	full, err := s.Inspect(c.ID)
	if err != nil {
		t.Fatal(err)
	}
	full.ArchivedResult = map[string]File{"result.txt": {Type: "file", Mode: 0644, Hash: hash([]byte("result")), Data: []byte("result")}}
	path := recordV1(t, store, full)
	removed := Context{ID: "22222222222222222222222222222222", LogicalRoot: root, Root: root, Mode: Shared, Owner: testOwner, Ready: true, Removed: true}
	for _, record := range []string{path, recordV1(t, store, removed)} {
		if err := UpdateRecord(t.Context(), record, filepath.Join(t.TempDir(), "backup"), func(float64) {}); err != nil {
			t.Fatal(err)
		}
	}
	updated, err := Open(root, store, Options{})
	if err != nil {
		t.Fatal(err)
	}
	if after, err := updated.Inspect(c.ID); err != nil || string(after.ArchivedResult["result.txt"].Data) != "result" {
		t.Fatalf("the update lost the archived result: %+v %v", after.ArchivedResult, err)
	}
	if after, err := updated.Inspect(removed.ID); err != nil || !after.Removed {
		t.Fatalf("the update lost a removed worktree: %+v %v", after, err)
	}
	if _, err := RecordVersion(filepath.Join(store, c.ID+".files")); err == nil {
		t.Fatal("project files were read as a record")
	}
}
