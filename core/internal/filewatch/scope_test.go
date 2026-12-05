package filewatch

import (
	"context"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"crude/core/coreprotocol"
	"crude/insight/textindex"
)

func TestVolumeRootWatchHasNoMissingParent(t *testing.T) {
	root := filepath.VolumeName(t.TempDir()) + string(filepath.Separator)
	w, err := newNativeWatcher(testWatchRoot(t, root))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = w.Close() }()
	if !addNativeParent(w, root) {
		t.Fatal("volume-root watcher will retry a parent which cannot exist")
	}
}

// Hold the recursive worker before its first walk. Directory reads and changes
// in loaded folders must still work while it prepares to take over.
func TestScopeObservesWhileRecursiveAdmissionPending(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, "browsed")
	if err := os.Mkdir(path, 0700); err != nil {
		t.Fatal(err)
	}
	analysis := make(chan struct{})
	entered, release := make(chan struct{}), make(chan struct{})
	events := make(chan string, 64)
	var first atomic.Bool
	idx := textindex.New(root, 0)
	defer idx.Close()
	w, err := startDirectoryScope(root, func(v coreprotocol.FileChange) {
		if v.Resync && first.CompareAndSwap(false, true) {
			close(entered)
			<-release
		}
		if !v.Resync {
			events <- v.Path
		}
	}, nil, func(bool) {}, analysis, idx)
	if err != nil {
		t.Fatal(err)
	}
	defer w.Close()
	defer close(release)
	owner := coreprotocol.Owner{ClientID: "browser", Epoch: 1}
	w.Attach(owner)
	if err := w.Observe(t.Context(), owner, path); err != nil {
		t.Fatal(err)
	}
	close(analysis)
	select {
	case <-entered:
	case <-time.After(3 * time.Second):
		t.Fatal("recursive admission did not start")
	}
	file := filepath.Join(path, "visible")
	if err := os.WriteFile(file, nil, 0600); err != nil {
		t.Fatal(err)
	}
	timeout := time.After(time.Second)
	for {
		select {
		case p := <-events:
			if p == file {
				return
			}
		case <-timeout:
			t.Fatal("loaded listing lost observation during recursive admission")
		}
	}
}

func TestScopeRejectsReplacementDuringRecursiveAdmission(t *testing.T) {
	parent := t.TempDir()
	root := filepath.Join(parent, "root")
	if err := os.Mkdir(root, 0700); err != nil {
		t.Fatal(err)
	}
	started, release := make(chan struct{}), make(chan struct{})
	var first, granted atomic.Bool
	analysis := make(chan struct{})
	idx := textindex.New(root, 0)
	defer idx.Close()
	w, err := startDirectoryScope(root, func(v coreprotocol.FileChange) {
		if v.Resync && first.CompareAndSwap(false, true) {
			close(started)
			<-release
		}
	}, nil, func(ok bool) {
		if ok {
			granted.Store(true)
		}
	}, analysis, idx)
	if err != nil {
		t.Fatal(err)
	}
	defer w.Close()
	close(analysis)
	select {
	case <-started:
	case <-time.After(3 * time.Second):
		t.Fatal("admission did not start")
	}
	err = os.Rename(root, filepath.Join(parent, "old"))
	if err == nil {
		err = os.Mkdir(root, 0700)
	}
	close(release)
	if err != nil {
		t.Fatal(err)
	}
	idx.Related("replacement", 1, nil)
	// Browse must not install a watch in the replacement. No producer may start.
	ctx, cancel := context.WithTimeout(t.Context(), time.Second)
	defer cancel()
	owner := coreprotocol.Owner{ClientID: "browser", Epoch: 1}
	w.Attach(owner)
	if err := w.Observe(ctx, owner, root); err == nil {
		t.Error("admitted a listing in the replacement root")
	}
	w.Close()
	if granted.Load() || idx.Ready() {
		t.Fatal("replacement root acquired coverage")
	}
}

func TestScopeIndexesReadableSiblingsAfterDeniedFolder(t *testing.T) {
	for _, order := range []string{"query-first", "analysis-first"} {
		t.Run(order, func(t *testing.T) {
			root := t.TempDir()
			blocked := filepath.Join(root, "a-denied")
			if err := os.Mkdir(blocked, 0700); err != nil {
				t.Fatal(err)
			}
			hidden := filepath.Join(blocked, "file.txt")
			if err := os.WriteFile(hidden, []byte("hiddenIdentifier"), 0600); err != nil {
				t.Fatal(err)
			}
			if err := os.Chmod(blocked, 0); err != nil {
				t.Fatal(err)
			}
			defer func() { _ = os.Chmod(blocked, 0700) }()
			if _, err := os.ReadDir(blocked); !os.IsPermission(err) {
				t.Skip("fixture needs an enforced directory permission denial")
			}
			visible := filepath.Join(root, "z-visible.txt")
			if err := os.WriteFile(visible, []byte("visibleIdentifier"), 0600); err != nil {
				t.Fatal(err)
			}
			idx := textindex.New(root, 0)
			defer idx.Close()
			analysis := make(chan struct{})
			var reliable atomic.Bool
			var resync atomic.Int64
			w, err := startDirectoryScope(root, func(v coreprotocol.FileChange) {
				if v.Resync {
					resync.Add(1)
				}
			}, func(_ context.Context, p string, _ int) { idx.Changed(p) }, func(ok bool) {
				reliable.Store(ok)
				if ok && idx.Ready() {
					idx.Rescan()
				}
			}, analysis, idx)
			if err != nil {
				t.Fatal(err)
			}
			defer w.Close()
			if order == "analysis-first" {
				close(analysis)
				select {
				case <-w.scope.promoted:
				case <-time.After(2 * time.Second):
					t.Fatal("readable folders never gained observation")
				}
				if idx.Ready() {
					t.Fatal("analysis built an unsolicited text index")
				}
			}
			idx.Related("visibleIdentifier", 1, nil)
			watchAwait(t, "readable content ranking", func() bool { return len(idx.Related("visibleIdentifier", 1, nil)) > 0 })
			if reliable.Load() || idx.Complete() {
				t.Fatal("unreadable tree claimed complete coverage")
			}
			before := resync.Load()
			time.Sleep(800 * time.Millisecond)
			if resync.Load() != before || idx.Stats().Builds != 1 {
				t.Fatalf("unchanged denial rescanned the workspace: resync %d -> %d, builds %d", before, resync.Load(), idx.Stats().Builds)
			}
			if err := os.Chmod(blocked, 0700); err != nil {
				t.Fatal(err)
			}
			watchAwait(t, "restored access and new ranking", func() bool {
				return reliable.Load() && idx.Complete() && len(idx.Related("hiddenIdentifier", 1, nil)) > 0
			})
		})
	}
}

func watchAwait(t *testing.T, what string, ready func() bool) {
	t.Helper()
	deadline := time.Now().Add(8 * time.Second)
	for time.Now().Before(deadline) {
		if ready() {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %s", what)
}
