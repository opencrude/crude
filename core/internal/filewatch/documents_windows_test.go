package filewatch

import (
	"os"
	"os/exec"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/fsnotify/fsnotify"

	"crude/agent/sessiondb"
	"crude/core/coreprotocol"
	"crude/workspace/document"
	"crude/workspace/livedoc"
)

// A rename by a different process cannot ask Crude to release a handle first.
func TestExternalRenameWithNestedDocument(t *testing.T) {
	for _, mode := range []string{"project", "deferred", "listed", "restored"} {
		t.Run(mode, func(t *testing.T) {
			root := t.TempDir()
			path := filepath.Join(root, "a", "b", "c", "x.txt")
			if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(path, []byte("original"), 0600); err != nil {
				t.Fatal(err)
			}
			owner := document.Owner{ClientID: "owner", Epoch: 1}
			var docs *livedoc.Service
			if mode == "restored" {
				db, err := sessiondb.Open(filepath.Join(t.TempDir(), "workspace.db"))
				if err != nil {
					t.Fatal(err)
				}
				defer db.Close()
				before := livedoc.New(root, nil, nil, db)
				_, err = before.Open(owner, path)
				before.Close()
				if err != nil {
					t.Fatal(err)
				}
				docs = livedoc.New(root, nil, nil, db)
				if _, err := docs.Snapshot(path); err != nil {
					t.Fatal("checkpoint did not restore:", err)
				}
			} else {
				docs = livedoc.New(root, nil, nil)
			}
			defer docs.Close()
			feed := testFeed(func(coreprotocol.FileChange) {}, nil, nil)
			feed.Documents = docs.WatchProject
			var promotion *Promotion
			if mode == "deferred" || mode == "listed" {
				promotion = &Promotion{}
			}
			w, err := feed.Start(root, promotion)
			if err != nil {
				t.Fatal(err)
			}
			defer w.Close()
			<-w.Ready()
			if mode == "listed" {
				if err := w.Observe(t.Context(), filepath.Dir(path)); err != nil {
					t.Fatal(err)
				}
			}
			snap, err := docs.Open(owner, path)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := docs.Apply(document.Change{Owner: owner, DocumentID: snap.ID, RequestID: "local", BaseRevision: snap.Revision, Edits: []document.Edit{{Text: "draft "}}}); err != nil {
				t.Fatal(err)
			}
			wake, release, err := docs.SubscribeDocument(owner, snap.ID)
			if err != nil {
				t.Fatal(err)
			}
			defer release()
			cmd := exec.CommandContext(t.Context(), "cmd.exe", "/d", "/c", "ren", "a", "z")
			cmd.Dir = root
			if out, err := cmd.CombinedOutput(); err != nil {
				t.Fatalf("external rename a to z: %v: %s", err, out)
			}
			deadline := time.After(time.Second)
			for {
				current, err := docs.Snapshot(snap.ID)
				if err != nil {
					t.Fatal(err)
				}
				if current.Removed {
					if current.Path != path || !current.Conflict || !current.Dirty || string(current.Text) != "draft original" || string(current.Saved) != "original" {
						t.Fatalf("wrong recovery state: %+v", current)
					}
					break
				}
				select {
				case <-wake:
				case <-deadline:
					t.Fatal("rename was not observed promptly")
				}
			}
			if got, err := os.ReadFile(filepath.Join(root, "z", "b", "c", "x.txt")); err != nil || string(got) != "original" {
				t.Fatalf("moved file %q: %v", got, err)
			}
		})
	}
}

// The text index can take its time to start. Neither a shell's choice of
// folders nor a slow scan may hold up a file already open in the editor.
func TestProjectDocumentsAcrossPromotion(t *testing.T) {
	root := t.TempDir()
	inside := filepath.Join(root, "unlisted", "é + 中文 #1.txt")
	ignored := filepath.Join(root, ".claude", "worktrees", "ignored", "file")
	outside := filepath.Join(t.TempDir(), "outside", "file")
	docs := livedoc.New(root, nil, nil)
	defer docs.Close()
	owner := document.Owner{ClientID: "owner", Epoch: 1}
	for _, path := range []string{inside, ignored, outside} {
		if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte("before"), 0600); err != nil {
			t.Fatal(err)
		}
		if _, err := docs.Open(owner, path); err != nil {
			t.Fatal(err)
		}
	}
	var sources atomic.Int32
	var first atomic.Bool
	start, scanning, release := make(chan struct{}), make(chan struct{}), make(chan struct{})
	feed := testFeed(func(change coreprotocol.FileChange) {
		if change.Resync && first.CompareAndSwap(false, true) {
			close(scanning)
			<-release
		}
	}, nil, nil)
	feed.Documents = func(root string) func(fsnotify.Event) {
		sources.Add(1)
		return docs.WatchProject(root)
	}
	w, err := feed.Start(root, &Promotion{Analysis: start})
	if err != nil {
		t.Fatal(err)
	}
	defer w.Close()
	resume := sync.OnceFunc(func() { close(release) })
	defer resume()
	update := func(path, text string) {
		t.Helper()
		wake, cancel, err := docs.SubscribeDocument(owner, path)
		if err != nil {
			t.Fatal(err)
		}
		defer cancel()
		began := time.Now()
		stage := path + ".tmp"
		if err := os.WriteFile(stage, []byte(text), 0600); err != nil {
			t.Fatal(err)
		}
		if err := os.Rename(stage, path); err != nil {
			t.Fatal(err)
		}
		deadline := time.After(time.Second)
		for {
			snap, err := docs.Snapshot(path)
			if err != nil {
				t.Fatal(err)
			}
			if string(snap.Text) == text && string(snap.Saved) == text && !snap.Dirty && !snap.Conflict {
				t.Logf("%s: %v", text, time.Since(began))
				return
			}
			select {
			case <-wake:
			case <-deadline:
				t.Fatalf("late update for %s: got %q", text, snap.Text)
			}
		}
	}
	update(inside, "unlisted")
	update(ignored, "filtered")
	update(outside, "external")
	close(start)
	select {
	case <-scanning:
	case <-time.After(3 * time.Second):
		t.Fatal("no traversal")
	}
	update(inside, "while scanning")
	resume()
	select {
	case <-w.scope.promoted:
	case <-time.After(3 * time.Second):
		t.Fatal("no promotion")
	}
	update(inside, "promoted")
	update(outside, "external after promotion")
	if n := sources.Load(); n != 1 {
		t.Fatalf("promotion opened %d root sources, want one", n)
	}
}
