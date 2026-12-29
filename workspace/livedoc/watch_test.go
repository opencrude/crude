package livedoc

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"testing"
	"time"

	"github.com/fsnotify/fsnotify"

	"crude/workspace/document"
)

func TestDocumentWatchCloseWithUnreadTopic(t *testing.T) {
	s, snap, owner, peer := documentFixture(t, "original")
	wake, release, err := s.SubscribeDocument(peer, snap.ID)
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	edit := documentEdit(t, s, owner, snap.ID, "type", snap.Revision, 0, 0, "new ")
	documentEdit(t, s, owner, snap.ID, "again", edit.Revision, 0, 0, "more ")
	if len(wake) != 1 {
		t.Fatal("subscriber did not retain a single conflated wake")
	}
	documentText(t, s, snap.ID, "more new original")
	closed := make(chan struct{})
	go func() { s.Close(); close(closed) }()
	select {
	case <-closed:
	case <-time.After(time.Second):
		t.Fatal("shutdown waited for an unread document topic")
	}
}

func TestDocumentWatchTruncateThenRewriteIsOneEdit(t *testing.T) {
	s, snap, owner, _ := documentFixture(t, "alpha\nbeta\ngamma\n")
	// Deliver the two file-system observations deterministically, even
	// when the native watcher coalesces them into one event.
	s.watch.close()
	pending := make(map[string]pendingTruncation)
	if err := os.Truncate(snap.Path, 0); err != nil {
		t.Fatal(err)
	}
	s.reconcilePath(snap.Path, fsnotify.Write, pending)
	if current := documentText(t, s, snap.ID, string(snap.Text)); current.Revision != snap.Revision {
		t.Fatal("an intermediate truncate reached the document journal")
	}
	if err := os.WriteFile(snap.Path, []byte("alpha\nBETA\ngamma\n"), 0600); err != nil {
		t.Fatal(err)
	}
	s.reconcilePath(snap.Path, fsnotify.Write, pending)
	got, err := s.Sync(owner, snap.ID, snap.Revision)
	if err != nil || len(pending) != 0 || len(got.Changes) != 1 || !slices.Equal(got.Changes[0].Edits, []document.Edit{{Start: 6, End: 10, Text: "BETA"}}) {
		t.Fatalf("rewrite lost its minimal edit: %+v %v", got, err)
	}
}

func TestDocumentWatchAcceptsAnEmptyFile(t *testing.T) {
	s, snap, _, _ := documentFixture(t, "before")
	if err := os.Truncate(snap.Path, 0); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(3 * time.Second)
	for {
		current, err := s.Snapshot(snap.ID)
		if err != nil {
			t.Fatal(err)
		}
		if len(current.Text) == 0 {
			if current.Dirty || current.Conflict || current.Removed || current.Revision != snap.Revision+1 {
				t.Fatalf("empty file was not a clean edit: %+v", current)
			}
			return
		}
		if time.Now().After(deadline) {
			t.Fatal("a lasting empty file was ignored")
		}
		time.Sleep(time.Millisecond)
	}
}

func TestDocumentWatchCleanAtomicReplacementDirtyConflictAndJoin(t *testing.T) {
	s, snap, a, _ := documentFixture(t, "original")
	tmp := filepath.Join(filepath.Dir(snap.Path), "replacement")
	if err := os.WriteFile(tmp, []byte("external"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(tmp, snap.Path); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(3 * time.Second)
	for {
		current, err := s.Snapshot(snap.ID)
		if err != nil {
			t.Fatal(err)
		}
		if string(current.Text) == "external" {
			if current.Dirty || current.Revision != 2 {
				t.Fatal(current)
			}
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("watcher did not reconcile atomic replacement")
		}
		time.Sleep(time.Millisecond)
	}
	documentEdit(t, s, a, snap.ID, "local", 2, 0, 8, "unsaved")
	if err := os.WriteFile(snap.Path, []byte("peer disk"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := s.ReconcileDisk(context.Background(), snap.ID); err != nil {
		t.Fatal(err)
	}
	current := documentText(t, s, snap.ID, "unsaved")
	if !current.Conflict || !current.Dirty || string(current.Saved) != "external" {
		t.Fatal(current)
	}
	s.Close()
	select {
	case <-s.watch.done:
	default:
		t.Fatal("close did not join watcher")
	}
}

func TestDocumentWatchRemovedDirectoryReleasesAndReopens(t *testing.T) {
	for _, rename := range []bool{false, true} {
		t.Run(map[bool]string{false: "remove", true: "rename"}[rename], func(t *testing.T) {
			root := t.TempDir()
			dir := filepath.Join(root, "folder")
			path := filepath.Join(dir, "text.txt")
			if err := os.Mkdir(dir, 0o700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(path, []byte("original"), 0o600); err != nil {
				t.Fatal(err)
			}
			s := New(root, nil, nil)
			t.Cleanup(s.Close)
			owner := document.Owner{ClientID: "author", Epoch: 1}
			snap, err := s.Open(owner, path)
			if err != nil {
				t.Fatal(err)
			}
			if rename {
				if err := os.Rename(dir, filepath.Join(root, "moved")); err != nil {
					t.Fatal(err)
				}
			} else {
				if err := os.Remove(path); err != nil {
					t.Fatal(err)
				}
				if err := os.Remove(dir); err != nil {
					t.Fatal(err)
				}
			}
			deadline := time.Now().Add(3 * time.Second)
			for {
				current := documentText(t, s, snap.ID, "original")
				s.watch.mu.Lock()
				watching := slices.Contains(s.watch.watcher.WatchList(), dir)
				s.watch.mu.Unlock()
				if !watching && current.Conflict {
					break
				}
				if time.Now().After(deadline) {
					t.Fatalf("removed directory retained a stale watch or healthy descendant: watching=%v conflict=%v", watching, current.Conflict)
				}
				time.Sleep(time.Millisecond)
			}
			if err := os.Mkdir(dir, 0o700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(path, []byte("original"), 0o600); err != nil {
				t.Fatal(err)
			}
			if _, err := s.Open(owner, path); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(path, []byte("fresh watcher content"), 0o600); err != nil {
				t.Fatal(err)
			}
			deadline = time.Now().Add(3 * time.Second)
			for {
				current, err := s.Snapshot(snap.ID)
				if err != nil {
					t.Fatal(err)
				}
				if string(current.Text) == "fresh watcher content" && !current.Conflict {
					break
				}
				if time.Now().After(deadline) {
					t.Fatalf("reopened directory did not regain a working watch: %+v", current)
				}
				time.Sleep(time.Millisecond)
			}
		})
	}
}

func TestDocumentServiceFormatIsOwnUndoAndNeverSaves(t *testing.T) {
	s, _, a, _ := documentFixture(t, "unused")
	path := filepath.Join(s.root, "source.go")
	input := []byte("package p\nfunc f(){println(1)}\n")
	if err := os.WriteFile(path, input, 0600); err != nil {
		t.Fatal(err)
	}
	snap, err := s.Open(a, path)
	if err != nil {
		t.Fatal(err)
	}
	formatted, err := s.Format(context.Background(), a, snap.ID, "format-exact", snap.Revision)
	if err != nil || !formatted.Dirty || formatted.Revision != 2 {
		t.Fatal(formatted, err)
	}
	if _, err = s.Undo(a, snap.ID, "undo-format", formatted.Revision); err != nil {
		t.Fatal(err)
	}
	documentText(t, s, snap.ID, string(input))
	disk, err := os.ReadFile(path)
	if err != nil || string(disk) != string(input) {
		t.Fatal(string(disk), err)
	}
}

// Nothing reports the change, as on a disk that sends no notifications. The
// open file still shows it.
func TestOpenFileFollowsTheDiskWithoutNotifications(t *testing.T) {
	t.Setenv("CRUDE_FILE_EVENTS", "off")
	s, snap, _, _ := documentFixture(t, "alpha\n")
	if err := os.WriteFile(snap.Path, []byte("alpha\nfrom outside\n"), 0600); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(4 * documentLook)
	for {
		current, err := s.Snapshot(snap.ID)
		if err != nil {
			t.Fatal(err)
		}
		if string(current.Text) == "alpha\nfrom outside\n" {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("the open file still shows %q", current.Text)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// A storm fills the inbox with one report for each file, and then with none.
func TestDocumentWatchInboxStaysSmall(t *testing.T) {
	events, failures := make(chan fsnotify.Event), make(chan error)
	w := &documentWatch{ready: make(chan struct{}, 1)}
	done := make(chan struct{})
	go func() { defer close(done); w.pump(&fsnotify.Watcher{Events: events, Errors: failures}) }()
	for range 5000 {
		events <- fsnotify.Event{Name: "same", Op: fsnotify.Write}
	}
	events <- fsnotify.Event{Name: "same", Op: fsnotify.Remove}
	events <- fsnotify.Event{Name: "other", Op: fsnotify.Chmod}
	w.inboxMu.Lock()
	if len(w.inbox) != 2 && len(w.inbox) != 1 || w.inbox["same"] != fsnotify.Write|fsnotify.Remove || w.lost {
		t.Errorf("5000 writes of one file wait as %v", w.inbox)
	}
	w.inboxMu.Unlock()
	for i := range 3 * maxWatchReports {
		events <- fsnotify.Event{Name: strconv.Itoa(i), Op: fsnotify.Write}
	}
	close(events)
	close(failures)
	<-done
	if !w.lost || len(w.inbox) != 0 {
		t.Errorf("a storm of %d files waits as %d reports, lost %v", 3*maxWatchReports, len(w.inbox), w.lost)
	}
}

// An unrelated build must not evict real edits from the bounded inbox.
func TestProjectNoiseDoesNotFloodTheOpenDocumentInbox(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, "project", "active")
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "screen.txt")
	if err := os.WriteFile(path, []byte("original"), 0600); err != nil {
		t.Fatal(err)
	}
	s := New(root, nil, nil)
	defer s.Close()
	report := s.WatchProject(root)
	if _, err := s.Open(document.Owner{ClientID: "editor", Epoch: 1}, path); err != nil {
		t.Fatal(err)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	for i := range 5000 {
		report(fsnotify.Event{Name: filepath.Join(root, "build", strconv.Itoa(i)), Op: fsnotify.Create})
	}
	s.watch.inboxMu.Lock()
	defer s.watch.inboxMu.Unlock()
	if s.watch.lost || len(s.watch.inbox) != 0 {
		t.Fatal("unrelated project edits consumed open document capacity")
	}
}

func TestProjectWatchGapAndShutdown(t *testing.T) {
	s, snap, owner, _ := documentFixture(t, "before")
	if s.WatchProject(filepath.Join(s.root, "different")) != nil {
		t.Fatal("attached another project")
	}
	report := s.WatchProject(s.root)
	wake, release, err := s.SubscribeDocument(owner, snap.ID)
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	if err := os.WriteFile(snap.Path, []byte("after"), 0600); err != nil {
		t.Fatal(err)
	}
	report(fsnotify.Event{})
	select {
	case <-wake:
	case <-time.After(time.Second):
		t.Fatal("a gap did not reconcile the open file")
	}
	documentText(t, s, snap.ID, "after")
	s.Close()
	report(fsnotify.Event{Name: snap.Path, Op: fsnotify.Write})
	if len(s.watch.inbox) != 0 || s.watch.lost {
		t.Fatal("a late event reached the closed service")
	}
}

func TestDocumentWatchFolderWriteDoesNotReadChildren(t *testing.T) {
	s, snap, owner, _ := documentFixture(t, "before")
	s.watch.close()
	wake, release, err := s.SubscribeDocument(owner, snap.ID)
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	pending := make(map[string]pendingTruncation)
	s.reconcilePath(filepath.Dir(snap.Path), fsnotify.Write, pending)
	if len(wake) != 0 {
		t.Fatal("a folder timestamp change woke an unchanged document")
	}
	if err := os.WriteFile(snap.Path, []byte("after"), 0600); err != nil {
		t.Fatal(err)
	}
	s.reconcilePath(snap.Path, fsnotify.Write, pending)
	documentText(t, s, snap.ID, "after")
	if err := os.Remove(snap.Path); err != nil {
		t.Fatal(err)
	}
	s.reconcilePath(filepath.Dir(snap.Path), fsnotify.Write|fsnotify.Rename, pending)
	if d := documentText(t, s, snap.ID, "after"); !d.Removed || !d.Conflict {
		t.Fatal(d)
	}
}
