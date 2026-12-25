package localhistory

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"testing"
)

func TestRestorePathsPersistsOnlyRequestedPreview(t *testing.T) {
	s, root := newTestStore(t)
	ctx := t.Context()
	writeTestFile(t, root, "pick.txt", []byte("old\n"), 0o644)
	base, err := s.Snapshot(ctx, SnapshotOptions{})
	if err != nil {
		t.Fatal(err)
	}
	writeTestFile(t, root, "pick.txt", []byte("new\n"), 0o644)
	other := []byte(strings.Repeat("sample", 8192) + "\n")
	for i := range 24 {
		writeTestFile(t, root, fmt.Sprintf("other-%d.txt", i), other, 0o644)
	}

	var start, end runtime.MemStats
	runtime.ReadMemStats(&start)
	plan, err := s.PlanRestorePaths(ctx, base.ID, SnapshotOptions{}, []string{"./pick.txt", "pick.txt", "missing"})
	runtime.ReadMemStats(&end)
	if err != nil {
		t.Fatal(err)
	}
	if len(plan.Changes) != 1 || plan.Changes[0].Path != "pick.txt" ||
		!strings.Contains(plan.Changes[0].TextDiff, "-new\n+old") {
		t.Fatalf("wrong preview: %+v", plan.Changes)
	}
	// Allow the full workspace identity scan, but not rendering 24 other diffs.
	if allocated := end.TotalAlloc - start.TotalAlloc; allocated > 4<<20 {
		t.Errorf("single-file preview allocated %d bytes", allocated)
	}
	files, err := os.ReadDir(filepath.Join(s.Root(), "plans"))
	if err != nil || len(files) != 1 || files[0].Name() != plan.ID+".json" {
		t.Errorf("expected only the returned plan on disk: %v, %v", files, err)
	}
	var count int
	if err := s.db.QueryRow(`SELECT COUNT(*) FROM history_restore_plans`).Scan(&count); err != nil || count != 1 {
		t.Errorf("indexed plans=%d, err=%v", count, err)
	}
	if saved, err := s.LoadPlan(plan.ID); err != nil || !reflect.DeepEqual(saved, plan) {
		t.Fatalf("saved preview differs: %+v, %v", saved, err)
	}
	if _, err := s.ApplyRestore(ctx, plan.ID, nil); err != nil {
		t.Fatal(err)
	}
	if string(readTestFile(t, root, "pick.txt")) != "old\n" || !bytes.Equal(readTestFile(t, root, "other-0.txt"), other) {
		t.Fatal("restore did not respect the preview")
	}
}

func TestRestorePathsGuardsUnselectedChildrenAndEmptySelection(t *testing.T) {
	s, root := newTestStore(t)
	ctx := t.Context()
	base, err := s.Snapshot(ctx, SnapshotOptions{})
	if err != nil {
		t.Fatal(err)
	}
	writeTestFile(t, root, "dir/keep", []byte("mine"), 0o644)
	empty, err := s.PlanRestorePaths(ctx, base.ID, SnapshotOptions{}, nil)
	if err != nil || len(empty.Changes) != 0 {
		t.Fatalf("empty selection planned changes: %+v, %v", empty, err)
	}
	plan, err := s.PlanRestorePaths(ctx, base.ID, SnapshotOptions{}, []string{"dir"})
	if err != nil || len(plan.Changes) != 1 || plan.Changes[0].ConflictReason == "" || plan.Changes[0].ExactAllowed {
		t.Fatalf("missing directory guard: %+v, %v", plan, err)
	}
	if _, err := s.ApplyRestoreChoices(ctx, plan.ID, []RestoreChoice{{Path: "dir", Exact: true}}); err == nil {
		t.Fatal("allowed deleting an unselected child")
	}
	if string(readTestFile(t, root, "dir/keep")) != "mine" {
		t.Fatal("unselected file changed")
	}
}

func TestRestoreLargeDeletePreviewAndInverse(t *testing.T) {
	s, root := newTestStore(t)
	ctx := t.Context()
	path := filepath.Join(root, "large")
	data := bytes.Repeat([]byte("abcd"), 1<<20)
	writeTestFile(t, root, "large", data, 0o644)
	if err := s.KeepBeforeDelete(ctx, path); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(path, filepath.Join(root, "moved")); err != nil {
		t.Fatal(err)
	}
	rows, err := s.Timeline(1)
	if err != nil || len(rows) != 1 {
		t.Fatalf("delete backup: %v, %v", rows, err)
	}
	preview := func(id string, action ChangeAction) RestorePlan {
		t.Helper()
		var start, end runtime.MemStats
		runtime.ReadMemStats(&start)
		plan, err := s.PlanRestore(ctx, id, SnapshotOptions{})
		runtime.ReadMemStats(&end)
		if err != nil || len(plan.Changes) != 1 || plan.Changes[0].Action != action ||
			plan.Changes[0].Path != "large" || plan.Changes[0].TextDiff != "Binary or large file change" {
			t.Fatalf("%s preview: %+v, %v", action, plan, err)
		}
		if allocated := end.TotalAlloc - start.TotalAlloc; allocated >= uint64(len(data)) {
			t.Errorf("%s preview allocated %d bytes for a %d-byte file", action, allocated, len(data))
		}
		return plan
	}
	plan := preview(rows[0].ID, ChangeCreate)
	result, err := s.ApplyRestore(ctx, plan.ID, nil)
	if err != nil || !bytes.Equal(readTestFile(t, root, "large"), data) {
		t.Fatalf("restore did not recover exact bytes: %v", err)
	}
	inverse := preview(result.SafetySnapshotID, ChangeDelete)
	data[0]++
	writeTestFile(t, root, "large", data, 0o644)
	if _, err := s.ApplyRestore(ctx, inverse.ID, nil); err == nil || !bytes.Equal(readTestFile(t, root, "large"), data) {
		t.Fatalf("stale inverse did not preserve a same-size edit: %v", err)
	}
}

func TestRestoreLargePreviewStillRequiresValidChunks(t *testing.T) {
	s, root := newTestStore(t)
	ctx := t.Context()
	writeTestFile(t, root, "large", make([]byte, 512<<10), 0o644)
	base, err := s.Snapshot(ctx, SnapshotOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(filepath.Join(root, "large"), filepath.Join(root, "moved")); err != nil {
		t.Fatal(err)
	}
	plan, err := s.PlanRestorePaths(ctx, base.ID, SnapshotOptions{}, []string{"large"})
	if err != nil || len(plan.Changes) != 1 || plan.Changes[0].MovePeer != "moved" {
		t.Fatalf("lost move identity: %+v, %v", plan, err)
	}
	obj, err := s.readFileObject(base.Entries["large"].Hash)
	if err != nil {
		t.Fatal(err)
	}
	chunk, err := objectPath(s.Root(), "chunks", obj.Chunks[0].Hash, "")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(chunk, []byte("corrupt"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := s.ApplyRestore(ctx, plan.ID, nil); err == nil {
		t.Fatal("restored a corrupt backup")
	}
	if _, err := os.Lstat(filepath.Join(root, "large")); !os.IsNotExist(err) || len(readTestFile(t, root, "moved")) != 512<<10 {
		t.Fatal("failed restore mutated the workspace")
	}
}
