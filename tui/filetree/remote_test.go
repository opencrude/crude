package filetree

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
)

func TestRemoteRefreshRenewsOnlyBrowsedListings(t *testing.T) {
	root := filepath.Join(t.TempDir(), "remote-only")
	parent := filepath.Join(root, "parent")
	nested, unopened := filepath.Join(parent, "nested"), filepath.Join(parent, "unopened")
	pending := filepath.Join(parent, "pending")
	requests := map[string]int{}
	tree := NewRemoteModel(root, func(_ context.Context, path string) tea.Cmd {
		requests[path]++
		return func() tea.Msg { return nil }
	})
	tree.SetDirectoryEntries(root, []DirectoryEntry{{Name: "parent", Path: parent, IsDir: true}})
	tree.Expand(parent)
	tree.SetDirectoryEntries(parent, []DirectoryEntry{
		{Name: "nested", Path: nested, IsDir: true},
		{Name: "unopened", Path: unopened, IsDir: true},
		{Name: "pending", Path: pending, IsDir: true},
	})
	tree.Expand(nested)
	tree.SetDirectoryEntries(nested, nil)
	tree.Expand(pending)
	tree.CollapseAll()
	loaded := tree.LoadedDirectories(nil)
	slices.Sort(loaded)
	if want := []string{root, parent, nested, pending}; !slices.Equal(loaded, want) {
		t.Fatalf("resync names %v, want %v", loaded, want)
	}
	if got := tree.LoadedDirectories(map[string]bool{nested: true, unopened: true, filepath.Join(root, "unknown"): true}); !slices.Equal(got, []string{nested}) {
		t.Fatalf("a change names %v, want only %q", got, nested)
	}
	if rows := tree.VisibleRows(); len(rows) != 1 || rows[0] != parent {
		t.Fatalf("refresh changed collapsed rows: %v", rows)
	}
}

func TestRemoteModelNeverLoadsClientDisk(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "local-only"), []byte("secret"), 0600); err != nil {
		t.Fatal(err)
	}
	requests := 0
	m := NewRemoteModel(root, func(context.Context, string) tea.Cmd { requests++; return func() tea.Msg { return nil } })
	if len(m.VisibleNodes()) != 0 || !m.Root.ModTime.IsZero() || m.GitResolver() != nil {
		t.Fatal("constructor read local metadata")
	}
	m.SetFilter("local")
	m.ExpandAll()
	m.SetDiagnostics(filepath.Join(root, "local-only"), 1, 0, 0)
	m.ApplyLocalMutation(FileChangeEvent{Type: FileCreated, Path: filepath.Join(root, "local-only")})
	if m.NodeByPath(filepath.Join(root, "local-only")) != nil {
		t.Fatal("local disk entered remote projection")
	}
	m.SetFilter("")
	if m.RequestRemoteDirectory(root) == nil || requests != 1 {
		t.Fatal("async request missing")
	}
	stamp := time.Unix(100, 0)
	msg := RemoteDirectoryMsg{Model: m, Path: root, Generation: 2, Entries: []DirectoryEntry{{Name: "remote folder", Path: filepath.Join(root, "remote folder"), IsDir: true, ModTime: stamp}}}
	if m.InstallRemoteDirectory(msg, 1) {
		t.Fatal("stale result installed")
	}
	if !m.InstallRemoteDirectory(msg, 2) || len(m.VisibleNodes()) != 1 {
		t.Fatal("remote rows absent")
	}
	n := m.VisibleNodes()[0]
	if !n.ModTime.Equal(stamp) || n.Depth != 0 || n.Parent != m.Root {
		t.Fatal("tree geometry metadata lost", n)
	}
	if m.Expand(n.Path) == nil || requests != 2 {
		t.Fatal("child load not async")
	}
	if !m.SetDirectoryEntries(n.Path, []DirectoryEntry{{Name: "leaf", Path: filepath.Join(n.Path, "leaf")}}) {
		t.Fatal("child installation failed")
	}
	if len(m.VisibleNodes()) != 2 || m.VisibleNodes()[1].Depth != 1 {
		t.Fatal("ancestor projection failed")
	}
}
