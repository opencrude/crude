//go:build linux

package filewatch

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/fsnotify/fsnotify"
)

// A watched folder that moves and is then deleted has no watch left when its
// move arrives. The backend reported that as an error while it held its lock.
// The watch adds folders on the goroutine that reads the errors, so both sides
// waited for ever: no more notifications, and Crude could not close.
func TestAddDoesNotWaitForAnErrorOfAMovedFolder(t *testing.T) {
	root := t.TempDir()
	moved, fresh := filepath.Join(root, "moved"), filepath.Join(root, "fresh")
	for _, dir := range []string{moved, fresh} {
		if err := os.Mkdir(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	watcher, err := fsnotify.NewWatcher()
	if err != nil {
		t.Fatal(err)
	}
	for _, dir := range []string{root, moved} {
		if err := watcher.Add(dir); err != nil {
			t.Fatal(err)
		}
	}
	// Nobody reads yet, so the backend stops at the first event, before the
	// move. The folder is gone when it goes on.
	if err := os.WriteFile(filepath.Join(root, "first"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	away := filepath.Join(root, "away")
	if err := os.Rename(moved, away); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(away); err != nil {
		t.Fatal(err)
	}
	limit := time.After(5 * time.Second)
	for open := true; open; {
		select {
		case event := <-watcher.Events:
			// The create event of the new name comes just before the move of the folder itself.
			open = event.Name != away
		case <-limit:
			t.Fatal("the move did not arrive")
		}
	}
	time.Sleep(50 * time.Millisecond) // the backend handles the next event
	added := make(chan error, 1)
	go func() { added <- watcher.Add(fresh) }()
	select {
	case err := <-added:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("adding a folder waits for an error that nobody can read")
	}
	// The folder is gone, as the change says. That is not a failure, which
	// would make every reader start again.
	last := filepath.Join(fresh, "last")
	if err := os.WriteFile(last, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	for open := true; open; {
		select {
		case event := <-watcher.Events:
			open = event.Name != last
		case err := <-watcher.Errors:
			t.Fatalf("a moved and deleted folder is an error: %v", err)
		case <-time.After(5 * time.Second):
			t.Fatal("the watch reports nothing more")
		}
	}
	if err := watcher.Close(); err != nil {
		t.Fatal(err)
	}
}
