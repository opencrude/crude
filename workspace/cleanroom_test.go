package workspace

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"crude/agent/cleanroom"
	"crude/agent/cleanroom/cleanroomtest"
	"crude/agent/cleanroom/guest"
	"crude/workspace/fileops"
	"crude/workspace/localhistory"
)

// cleanRoomFixture is a workspace whose clean room made changes in its
// own copy of the folder.
func cleanRoomFixture(t *testing.T, history bool) (*Workspace, guest.Layout) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("the clean room launcher runs on Linux")
	}
	root := t.TempDir()
	for name, content := range map[string]string{"app.txt": "original\n", "gone.txt": "old\n", "keep.txt": "same\n"} {
		if err := os.WriteFile(filepath.Join(root, name), []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	rt := &cleanroomtest.Runtime{Dir: t.TempDir()}
	host := &cleanroom.Host{Dir: t.TempDir(), Runtime: rt}
	cleanroom.SetDefault(host)
	t.Cleanup(func() { cleanroom.SetDefault(nil) })
	name := cleanroom.MachineName(cleanroom.RoomID(root))
	if err := rt.Create(context.Background(), cleanroom.MachineSpec{Name: name, Mounts: []cleanroom.Mount{{Host: root, Guest: cleanroom.GuestSource}}}, nil); err != nil {
		t.Fatal(err)
	}
	layout, err := rt.Layout(name)
	if err != nil {
		t.Fatal(err)
	}
	if err := guest.PrepareWorkspace(layout); err != nil {
		t.Fatal(err)
	}
	for name, content := range map[string]string{"app.txt": "changed in the clean room\n", "added/new.txt": "new\n", ".envrc": "export X=1\n"} {
		target := filepath.Join(layout.Workspace, filepath.FromSlash(name))
		_ = os.MkdirAll(filepath.Dir(target), 0o755)
		if err := os.WriteFile(target, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Remove(filepath.Join(layout.Workspace, "gone.txt")); err != nil {
		t.Fatal(err)
	}
	w := &Workspace{RootPath: root, FileOps: fileops.New(root, nil)}
	if history {
		store, err := localhistory.Open(filepath.Join(t.TempDir(), "history"), root)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = store.Close() })
		w.LocalHistory = store
	}
	return w, layout
}

func readText(t *testing.T, name string) string {
	t.Helper()
	data, err := os.ReadFile(name)
	if err != nil {
		return "<" + err.Error() + ">"
	}
	return string(data)
}

func TestCleanRoomChangesComeBackAfterReview(t *testing.T) {
	w, _ := cleanRoomFixture(t, true)
	ctx := context.Background()
	if status := w.CleanRoomStatus(ctx); status.State != "running" || status.Unavailable != "" {
		t.Fatalf("status = %+v", status)
	}
	review, err := w.ReviewCleanRoomChanges(ctx)
	if err != nil {
		t.Fatal(err)
	}
	var paths []string
	for _, change := range review.Changes {
		paths = append(paths, change.Path)
		if change.Path == "app.txt" && !strings.Contains(change.Diff, "+changed in the clean room") {
			t.Errorf("app.txt diff = %q", change.Diff)
		}
	}
	slices.Sort(paths)
	if strings.Join(paths, ",") != ".envrc,added/new.txt,app.txt,gone.txt" {
		t.Fatalf("paths = %v", paths)
	}
	applied, err := w.ApplyCleanRoomChanges(ctx, review.ID, false)
	if err != nil {
		t.Fatal(err)
	}
	if applied.Written != 2 || applied.Removed != 1 || len(applied.LeftOut) != 1 || applied.LeftOut[0] != ".envrc" || applied.Snapshot == "" {
		t.Fatalf("applied = %+v", applied)
	}
	root := w.RootPath
	if got := readText(t, filepath.Join(root, "app.txt")); got != "changed in the clean room\n" {
		t.Errorf("app.txt = %q", got)
	}
	if got := readText(t, filepath.Join(root, "added", "new.txt")); got != "new\n" {
		t.Errorf("added/new.txt = %q", got)
	}
	if _, err := os.Stat(filepath.Join(root, "gone.txt")); !os.IsNotExist(err) {
		t.Errorf("gone.txt is still here: %v", err)
	}
	if _, err := os.Stat(filepath.Join(root, ".envrc")); !os.IsNotExist(err) {
		t.Error("a sensitive change came back without a second look")
	}
	// A review is used one time.
	if _, err := w.ApplyCleanRoomChanges(ctx, review.ID, true); err == nil {
		t.Fatal("a used review applied again")
	}
}

func TestCleanRoomChangesStopWhenTheFolderChanged(t *testing.T) {
	w, _ := cleanRoomFixture(t, false)
	ctx := context.Background()
	review, err := w.ReviewCleanRoomChanges(ctx)
	if err != nil {
		t.Fatal(err)
	}
	// The person edits the file on this computer after the review.
	app := filepath.Join(w.RootPath, "app.txt")
	if err := os.WriteFile(app, []byte("edited here\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := w.ApplyCleanRoomChanges(ctx, review.ID, true); err == nil || !strings.Contains(err.Error(), "changed after the review") {
		t.Fatalf("apply after a change: %v", err)
	}
	if got := readText(t, app); got != "edited here\n" {
		t.Fatalf("the person's edit was lost: %q", got)
	}
	// A new review shows the conflict and brings back the rest.
	review, err = w.ReviewCleanRoomChanges(ctx)
	if err != nil {
		t.Fatal(err)
	}
	conflicts := 0
	for _, change := range review.Changes {
		if change.Conflict != "" {
			conflicts++
			if change.Path != "app.txt" {
				t.Errorf("unexpected conflict on %s", change.Path)
			}
		}
	}
	if conflicts != 1 {
		t.Fatalf("conflicts = %d", conflicts)
	}
	applied, err := w.ApplyCleanRoomChanges(ctx, review.ID, true)
	if err != nil {
		t.Fatal(err)
	}
	if got := readText(t, app); got != "edited here\n" {
		t.Fatalf("a conflicting change came back: %q", got)
	}
	if got := readText(t, filepath.Join(w.RootPath, ".envrc")); got != "export X=1\n" {
		t.Fatalf(".envrc = %q", got)
	}
	// Without Local History, Crude keeps the earlier files in a backup.
	if applied.Backup == "" {
		t.Fatalf("applied = %+v", applied)
	}
	if got := readText(t, filepath.Join(applied.Backup, "gone.txt")); got != "old\n" {
		t.Fatalf("backup of gone.txt = %q", got)
	}
}

func TestCleanRoomDiscardDeletesTheMachine(t *testing.T) {
	w, layout := cleanRoomFixture(t, false)
	ctx := context.Background()
	if err := w.DiscardCleanRoom(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(layout.Workspace); !os.IsNotExist(err) {
		t.Fatalf("the clean room's copy is still here: %v", err)
	}
	if status := w.CleanRoomStatus(ctx); status.State != "missing" {
		t.Fatalf("status = %+v", status)
	}
	if _, err := w.ReviewCleanRoomChanges(ctx); err == nil {
		t.Fatal("a deleted clean room reported changes")
	}
	// Deleting again is not an error.
	if err := w.DiscardCleanRoom(ctx); err != nil {
		t.Fatal(err)
	}
}
