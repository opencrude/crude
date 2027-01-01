package sessionimport

import (
	"os"
	"path/filepath"
	"testing"

	"golang.org/x/sys/windows"
)

func TestIndexRetainsLockedDirectoryAndRefreshesSibling(t *testing.T) {
	c := piCatalog(t, 2)
	idx := NewIndex(t.TempDir())
	ctx := t.Context()
	if _, err := idx.Refresh(ctx, c); err != nil {
		t.Fatal(err)
	}
	root := filepath.Join(c.Env.Home, ".pi", "agent", "sessions")
	dir := filepath.Join(root, "--work--")
	name, err := windows.UTF16PtrFromString(dir)
	if err != nil {
		t.Fatal(err)
	}
	h, err := windows.CreateFile(name, windows.GENERIC_READ, 0, nil, windows.OPEN_EXISTING, windows.FILE_FLAG_BACKUP_SEMANTICS, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = windows.CloseHandle(h) }()
	if err = os.Mkdir(filepath.Join(root, "zzz"), 0700); err != nil {
		t.Fatal(err)
	}
	writeLines(t, filepath.Join(root, "zzz", "other.jsonl"), map[string]any{"type": "session", "id": "other", "cwd": "/another"}, map[string]any{"type": "message", "message": map[string]any{"role": "user", "content": "Hello"}})
	result, err := idx.Refresh(ctx, c)
	if err != nil || result.Removed != 0 || result.Changed != 1 || len(result.Problems) != 1 || result.Problems[0].Kind != "busy" {
		t.Fatal(result, err)
	}
	page, err := idx.Browse(ctx, Query{})
	if err != nil || len(page.Entries) != 3 {
		t.Fatal(page, err)
	}
}
