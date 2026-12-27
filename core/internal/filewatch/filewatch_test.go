package filewatch

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"testing"
	"time"

	"crude/core/coreprotocol"
	"crude/insight/textindex"
)

// eachChange hands each change of a batch to notify, in order, until the
// watch generation ends, as the production receiver does.
func eachChange(notify func(context.Context, string, int)) func(context.Context, []Change) {
	if notify == nil {
		return nil
	}
	return func(ctx context.Context, changes []Change) {
		for _, change := range changes {
			if ctx.Err() != nil {
				return
			}
			notify(ctx, change.Path, change.Kind)
		}
	}
}

// Exercise the production feed with separate test sinks for delivery and LSP.
func testFeed(publish func(coreprotocol.FileChange), notify func(context.Context, string, int), reliable func(bool)) Feed {
	return Feed{Publish: publish, Notify: eachChange(notify), Coverage: func(c Coverage) {
		if reliable != nil {
			reliable(c.Complete())
		}
	}}
}
func startRecursiveWatch(root string, publish func(coreprotocol.FileChange), notify func(context.Context, string, int), reliable func(bool)) (*Watch, error) {
	return testFeed(publish, notify, reliable).Start(root, nil)
}
func startDirectoryScope(root string, publish func(coreprotocol.FileChange), notify func(context.Context, string, int), reliable func(bool), analysis <-chan struct{}, index *textindex.Index) (*Watch, error) {
	return testFeed(publish, notify, reliable).Start(root, &Promotion{Analysis: analysis, Demand: index.Demand(), OnDemandReady: index.Start})
}

func testWatchRoot(t *testing.T, path string) watchRoot {
	t.Helper()
	pin, err := pinWatchRoot(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = pin.handle.Close() })
	return pin
}

func TestCoreWatchWalkPreservesOrderAndSkip(t *testing.T) {
	root := t.TempDir()
	for _, name := range []string{"branch", "ignored"} {
		if err := os.Mkdir(filepath.Join(root, name), 0700); err != nil {
			t.Fatal(err)
		}
	}
	for _, name := range []string{"branch/child", "ignored/child", "z"} {
		if err := os.WriteFile(filepath.Join(root, filepath.FromSlash(name)), nil, 0600); err != nil {
			t.Fatal(err)
		}
	}
	var visited []string
	err := walk(root, func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(root, path)
		if err != nil {
			return err
		}
		visited = append(visited, filepath.ToSlash(rel))
		if entry.IsDir() && rel == "ignored" {
			return filepath.SkipDir
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	want := []string{".", "branch", "branch/child", "ignored", "z"}
	if !slices.Equal(visited, want) {
		t.Fatalf("walk = %q, want %q", visited, want)
	}
}

func TestObservationDoesNotWaitBehindWatchDelivery(t *testing.T) {
	root := t.TempDir()
	first, second := filepath.Join(root, "first.go"), filepath.Join(root, "second.go")
	observed := make(chan string, 16)
	entered := make(chan struct{}, 1)
	w, err := (Feed{
		Observe: func(_ context.Context, path string) [2]string {
			observed <- path
			return [2]string{"retired"}
		},
		Notify: eachChange(func(ctx context.Context, path string, _ int) {
			if PathKey(path) == PathKey(first) {
				select {
				case entered <- struct{}{}:
				default:
				}
				<-ctx.Done() // simulate a server that has not read its notice
			}
		}),
		Coverage: func(Coverage) {},
	}).Start(root, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(w.Close)
	deadline := time.After(3 * time.Second)
	select {
	case <-w.Ready():
	case <-deadline:
		t.Fatal("watch did not start")
	}
	if err := os.WriteFile(first, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	select {
	case <-entered:
	case <-deadline:
		t.Fatal("the first change did not reach delivery")
	}
	if err := os.WriteFile(second, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	for {
		select {
		case path := <-observed:
			if PathKey(path) == PathKey(second) {
				return
			}
		case <-deadline:
			t.Fatal("the second observation waited for the first delivery")
		}
	}
}

func TestCoreFileWatchMetadataAndLifetime(t *testing.T) {
	root := t.TempDir()
	for _, dir := range []string{".git", ".claude/worktrees/ignored", "nested"} {
		if err := os.MkdirAll(filepath.Join(root, dir), 0700); err != nil {
			t.Fatal(err)
		}
	}
	events := make(chan coreprotocol.FileChange, 64)
	w, err := startRecursiveWatch(root, func(change coreprotocol.FileChange) { events <- change }, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(w.Close)
	select {
	case <-w.ready:
	case <-time.After(3 * time.Second):
		t.Fatal("watch startup did not complete")
	}
	git := filepath.Join(root, ".git", "HEAD")
	if err := os.WriteFile(git, []byte("ref: refs/heads/main"), 0600); err != nil {
		t.Fatal(err)
	}
	deadline := time.NewTimer(3 * time.Second)
	defer deadline.Stop()
	for {
		select {
		case event := <-events:
			if event.Path == git {
				if !event.Git {
					t.Fatal("git metadata lost")
				}
				w.Close()
				w.Close()
				return
			}
		case <-deadline.C:
			t.Fatal("no Git metadata feed")
		}
	}
}

func TestCoreFileWatchConcurrentCloseJoinsCallbacks(t *testing.T) {
	root := t.TempDir()
	entered := make(chan struct{}, 1)
	w, err := startRecursiveWatch(root, nil, func(ctx context.Context, _ string, _ int) {
		select {
		case entered <- struct{}{}:
		default:
		}
		<-ctx.Done()
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	<-w.ready
	if err := os.WriteFile(filepath.Join(root, "file"), []byte("x"), 0600); err != nil {
		t.Fatal(err)
	}
	select {
	case <-entered:
	case <-time.After(3 * time.Second):
		t.Fatal("callback did not start")
	}
	var group sync.WaitGroup
	for range 8 {
		group.Go(w.Close)
	}
	done := make(chan struct{})
	go func() { group.Wait(); close(done) }()
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("concurrent close did not join")
	}
	select {
	case <-entered:
		t.Fatal("callback ran after close")
	default:
	}
}

func TestCoreFileWatchSkipsWorktreesNotGit(t *testing.T) {
	root := t.TempDir()
	for _, test := range []struct {
		path string
		skip bool
	}{{".claude/worktrees", true}, {".claude/worktrees/a/b", true}, {".claude/settings.json", false}, {".git/refs/heads", false}, {"worktrees/project", false}} {
		if got := skipPath(root, filepath.Join(root, test.path)); got != test.skip {
			t.Errorf("%s skip=%v", test.path, got)
		}
	}
}

func TestCoreFileWatchOrderedChangesAndCooperativeShutdown(t *testing.T) {
	root := t.TempDir()
	got := make(chan watchNotification, 32)
	started := make(chan struct{}, 1)
	w, err := startRecursiveWatch(root, nil, func(ctx context.Context, path string, kind int) {
		got <- watchNotification{path, kind}
		if kind == 3 {
			started <- struct{}{}
			<-ctx.Done()
		}
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer w.Close()
	<-w.ready
	path := filepath.Join(root, "file")
	if err := os.WriteFile(path, []byte("a"), 0600); err != nil {
		t.Fatal(err)
	}
	wait := func(kind int) {
		t.Helper()
		timer := time.NewTimer(3 * time.Second)
		defer timer.Stop()
		for {
			select {
			case v := <-got:
				if v.path == path && v.kind == kind {
					return
				}
			case <-timer.C:
				t.Fatalf("missing kind %d", kind)
			}
		}
	}
	wait(1)
	if err := os.WriteFile(path, []byte("b"), 0600); err != nil {
		t.Fatal(err)
	}
	wait(2)
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	wait(3)
	<-started
	done := make(chan struct{})
	go func() { w.Close(); close(done) }()
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("shutdown did not cancel callback")
	}
}

// A populated directory moved into the project is observed without a gap:
// its watch is added and its files are reported as created. Moving it out is
// one delete. A gap would recheck the whole project and restart its servers.
func TestCoreFileWatchPopulatedMoveReportsSubtreeWithoutGap(t *testing.T) {
	root := t.TempDir()
	outside := t.TempDir()
	src := filepath.Join(outside, "tree")
	if err := os.MkdirAll(filepath.Join(src, "nested"), 0700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(src, "nested", "file")
	if err := os.WriteFile(path, []byte("a"), 0600); err != nil {
		t.Fatal(err)
	}
	gaps := make(chan bool, 16)
	changes := make(chan watchNotification, 64)
	w, err := startRecursiveWatch(root, nil, func(_ context.Context, p string, k int) { changes <- watchNotification{p, k} }, func(v bool) { gaps <- v })
	if err != nil {
		t.Fatal(err)
	}
	defer w.Close()
	<-w.ready
	if first, second := <-gaps, <-gaps; first || !second {
		t.Fatalf("startup reliability = %v, %v", first, second)
	}
	dest := filepath.Join(root, "tree")
	if err := os.Rename(src, dest); err != nil {
		t.Fatal(err)
	}
	moved := filepath.Join(dest, "nested", "file")
	awaitWatchChange(t, changes, gaps, moved, 1)
	if err := os.WriteFile(moved, []byte("b"), 0600); err != nil {
		t.Fatal(err)
	}
	awaitWatchChange(t, changes, gaps, moved, 2)
	if err := os.Rename(dest, src); err != nil {
		t.Fatal(err)
	}
	awaitWatchChange(t, changes, gaps, dest, 3)
}

// awaitWatchChange waits for one notification and fails on any gap.
func awaitWatchChange(t *testing.T, changes <-chan watchNotification, gaps <-chan bool, path string, kind int) {
	t.Helper()
	timer := time.NewTimer(3 * time.Second)
	defer timer.Stop()
	for {
		select {
		case v := <-changes:
			if v.path == path && v.kind == kind {
				// The two sinks are independent. If the marker and a prior
				// coverage change are both ready, select may pick the marker.
				for {
					select {
					case reliable := <-gaps:
						if !reliable {
							t.Fatalf("an orderly directory change made a gap before %s", path)
						}
					default:
						return
					}
				}
			}
		case v := <-gaps:
			if !v {
				t.Fatalf("an orderly directory change made a gap while waiting for %s", path)
			}
		case <-timer.C:
			t.Fatalf("no change %d for %s", kind, path)
		}
	}
}

// Found live: Python creating __pycache__, cargo creating target/ and a
// developer's mkdir each made a gap, and each gap rechecked every closed file
// and restarted the project's servers. Files written into a new directory
// before its watch was added are reported, not lost, and nothing is a gap.
func TestCoreFileWatchNewDirectoryIsNotAGap(t *testing.T) {
	root := t.TempDir()
	gaps := make(chan bool, 16)
	changes := make(chan watchNotification, 256)
	w, err := startRecursiveWatch(root, nil, func(_ context.Context, p string, k int) { changes <- watchNotification{p, k} }, func(v bool) { gaps <- v })
	if err != nil {
		t.Fatal(err)
	}
	defer w.Close()
	<-w.ready
	if first, second := <-gaps, <-gaps; first || !second {
		t.Fatalf("startup reliability = %v, %v", first, second)
	}
	dir := filepath.Join(root, "__pycache__", "deep")
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	inner := filepath.Join(dir, "mod.pyc")
	if err := os.WriteFile(inner, []byte("x"), 0600); err != nil {
		t.Fatal(err)
	}
	awaitWatchChange(t, changes, gaps, inner, 1)
	if err := os.RemoveAll(filepath.Join(root, "__pycache__")); err != nil {
		t.Fatal(err)
	}
	awaitWatchChange(t, changes, gaps, filepath.Join(root, "__pycache__"), 3)
}

// A directory that arrives with more entries than the bound (an unpacked
// archive or a package install) is still a gap: the producers reindex.
func TestCoreFileWatchLargeNewSubtreeIsAGap(t *testing.T) {
	root := t.TempDir()
	outside := filepath.Join(t.TempDir(), "big")
	if err := os.MkdirAll(outside, 0700); err != nil {
		t.Fatal(err)
	}
	for i := 0; i <= subtreeLimit; i++ {
		if err := os.WriteFile(filepath.Join(outside, fmt.Sprintf("f-%04d", i)), nil, 0600); err != nil {
			t.Fatal(err)
		}
	}
	gaps := make(chan bool, 16)
	w, err := startRecursiveWatch(root, nil, func(context.Context, string, int) {}, func(v bool) { gaps <- v })
	if err != nil {
		t.Fatal(err)
	}
	defer w.Close()
	<-w.ready
	if first, second := <-gaps, <-gaps; first || !second {
		t.Fatalf("startup reliability = %v, %v", first, second)
	}
	if err := os.Rename(outside, filepath.Join(root, "big")); err != nil {
		t.Fatal(err)
	}
	select {
	case v := <-gaps:
		if v {
			t.Fatal("a large subtree restored observation without a gap first")
		}
	case <-time.After(3 * time.Second):
		t.Fatal("a subtree larger than the bound made no gap")
	}
}

func TestCoreFileWatchAdmissionFailureStaysUnreliable(t *testing.T) {
	root := filepath.Join(t.TempDir(), "missing")
	states := make(chan bool, 8)
	w, err := startRecursiveWatch(root, nil, nil, func(v bool) { states <- v })
	if err == nil {
		w.Close()
		t.Fatal("missing workspace admitted")
	}

	close(states)
	for state := range states {
		if state {
			t.Fatal("failed admission claimed restored observation")
		}
	}
}

func TestWatchPermissionFailureRequiresProofOfDisappearance(t *testing.T) {
	root := t.TempDir()
	transient := filepath.Join(root, "transient")
	if err := os.Mkdir(transient, 0700); err != nil {
		t.Fatal(err)
	}
	denied := &fs.PathError{Op: "open", Path: transient, Err: fs.ErrPermission}
	if got := watchEntryError(transient, denied); !errors.Is(got, fs.ErrPermission) {
		t.Fatalf("present denied branch lost its coverage warning: %v", got)
	}
	if err := os.Remove(transient); err != nil {
		t.Fatal(err)
	}
	if got := watchEntryError(transient, denied); !errors.Is(got, fs.ErrNotExist) {
		t.Fatalf("vanished branch would trigger a resync: %v", got)
	}
	unexpected := errors.New("observer failed")
	if got := watchEntryError(transient, unexpected); !errors.Is(got, unexpected) {
		t.Fatalf("unexpected error hidden: %v", got)
	}
}

// A build or package manager can remove a directory right after creating it,
// before its watch is added. That is not loss of the workspace: observation
// stays reliable and the next source change arrives.
func TestCoreFileWatchVanishedDirectoryKeepsObservation(t *testing.T) {
	root := t.TempDir()
	gaps := make(chan bool, 64)
	changes := make(chan watchNotification, 256)
	w, err := startRecursiveWatch(root, nil, func(_ context.Context, path string, kind int) {
		changes <- watchNotification{path, kind}
	}, func(reliable bool) { gaps <- reliable })
	if err != nil {
		t.Fatal(err)
	}
	defer w.Close()
	<-w.ready
	if first, second := <-gaps, <-gaps; first || !second {
		t.Fatalf("startup reliability = %v, %v", first, second)
	}
	for i := range 20 {
		transient := filepath.Join(root, fmt.Sprintf("transient-%d", i))
		if err := os.Mkdir(transient, 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.Remove(transient); err != nil {
			t.Fatal(err)
		}
	}
	path := filepath.Join(root, "later.go")
	if err := os.WriteFile(path, []byte("package later\n"), 0600); err != nil {
		t.Fatal(err)
	}
	awaitWatchChange(t, changes, gaps, path, 1)
}

func TestCoreFileWatchQueueSaturationRequestsRecovery(t *testing.T) {
	root := t.TempDir()
	states := make(chan bool, 8192)
	started := make(chan struct{}, 1)
	w, err := startRecursiveWatch(root, nil, func(ctx context.Context, _ string, _ int) {
		select {
		case started <- struct{}{}:
		default:
		}
		<-ctx.Done()
	}, func(v bool) { states <- v })
	if err != nil {
		t.Fatal(err)
	}
	defer w.Close()
	<-w.ready
	if first, second := <-states, <-states; first || !second {
		t.Fatalf("startup states: %v %v", first, second)
	}
	for i := range queueSize * 3 {
		if err := os.WriteFile(filepath.Join(root, fmt.Sprintf("f-%04d", i)), []byte("x"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	select {
	case <-started:
	case <-time.After(3 * time.Second):
		t.Fatal("notification did not start")
	}
	deadline := time.NewTimer(10 * time.Second)
	defer deadline.Stop()
	falseCount := 0
	for {
		select {
		case v := <-states:
			if !v {
				falseCount++
			} else if falseCount >= 2 {
				return
			}
		case <-deadline.C:
			t.Fatalf("only %d saturated gaps recovered", falseCount)
		}
	}
}

// The scope watcher (used while the recursive watcher is still being
// promoted) and the recursive watcher must agree on whether a path is git
// metadata. A nested .git path such as .git/refs/heads/main was previously
// reported as non-git by the scope watcher, disagreeing with the recursive
// watcher that reports it as git. isGit now covers .git and every
// path nested under it.
func TestCoreWatchIsGitCoversNestedGitPaths(t *testing.T) {
	for _, test := range []struct {
		rel string
		git bool
	}{
		{".git", true},
		{".git/HEAD", true},
		{".git/refs/heads/main", true},
		{".git/objects/pack/pack-abc.pack", true},
		{".git/logs/HEAD", true},
		{"README.md", false},
		{"src/main.go", false},
		{"foo/.git", false}, // a nested repo's .git is out of scope; only root .git counts
	} {
		if got := isGit(test.rel); got != test.git {
			t.Errorf("isGit(%q) = %v, want %v", test.rel, got, test.git)
		}
	}
}

// Events that arrive while Notify works go out together, so a branch switch
// or an agent's mass edit reaches each language server as a few
// notifications instead of one per file (gopls took 19 s to report a
// 1,001-file edit sent as 873 notifications). Nothing waits for more events:
// the first change is delivered at once.
func TestNotifyBatchesEventsQueuedDuringDelivery(t *testing.T) {
	root := t.TempDir()
	first, sentinel := filepath.Join(root, "first.go"), filepath.Join(root, "sentinel.go")
	const burst = 40
	var mu sync.Mutex
	var batches [][]Change
	entered, queued, release := make(chan struct{}), make(chan struct{}), make(chan struct{})
	w, err := (Feed{
		// The watcher queues each event right after observing it, in order:
		// once the sentinel is observed, the whole burst is in the queue.
		Observe: func(_ context.Context, path string) [2]string {
			if PathKey(path) == PathKey(sentinel) {
				select {
				case <-queued:
				default:
					close(queued)
				}
			}
			return [2]string{}
		},
		Notify: func(_ context.Context, changes []Change) {
			mu.Lock()
			batches = append(batches, slices.Clone(changes))
			n := len(batches)
			mu.Unlock()
			if n == 1 {
				close(entered)
				<-release
			}
		},
		Coverage: func(Coverage) {},
	}).Start(root, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(w.Close)
	deadline := time.After(5 * time.Second)
	select {
	case <-w.Ready():
	case <-deadline:
		t.Fatal("watch did not start")
	}
	if err := os.WriteFile(first, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	select {
	case <-entered:
	case <-deadline:
		t.Fatal("the first change was not delivered at once")
	}
	for i := range burst {
		if err := os.WriteFile(filepath.Join(root, fmt.Sprintf("file%02d.go", i)), []byte("package p\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(sentinel, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	select {
	case <-queued:
	case <-deadline:
		t.Fatal("the burst was not observed")
	}
	close(release)
	for {
		mu.Lock()
		count := len(batches)
		var second []Change
		if count > 1 {
			second = batches[1]
		}
		mu.Unlock()
		if count > 1 {
			// Everything queued during the first delivery left together.
			files := map[string]bool{}
			for _, change := range second {
				if PathKey(change.Path) != PathKey(sentinel) {
					files[PathKey(change.Path)] = true
				}
			}
			if len(files) != burst {
				t.Fatalf("the next notification held %d of %d queued files", len(files), burst)
			}
			return
		}
		select {
		case <-deadline:
			t.Fatal("the queued events were not delivered")
		case <-time.After(5 * time.Millisecond):
		}
	}
}

// While events keep getting lost, every reader of the project reads it again
// at most once each second, whatever the number of changes. The last repair
// comes after the last loss.
func TestLostEventsDoNotRepairInALoop(t *testing.T) {
	root := t.TempDir()
	var mu sync.Mutex
	gaps, usable := 0, false
	w, err := startRecursiveWatch(root, nil, func(ctx context.Context, _ string, _ int) { <-ctx.Done() }, func(v bool) {
		mu.Lock()
		defer mu.Unlock()
		if usable = v; !v {
			gaps++
		}
	})
	if err != nil {
		t.Fatal(err)
	}
	defer w.Close()
	<-w.ready
	began := time.Now()
	var writers sync.WaitGroup
	for writer := range 4 {
		writers.Go(func() {
			for i := 0; time.Since(began) < 3*time.Second; i++ {
				_ = os.WriteFile(filepath.Join(root, fmt.Sprintf("f-%d-%d", writer, i%500)), []byte("x"), 0600)
			}
		})
	}
	writers.Wait()
	mu.Lock()
	during := gaps
	mu.Unlock()
	t.Logf("%d gaps in %v", during, time.Since(began))
	if limit := int(time.Since(began)/lostLeast) + 3; during > limit {
		t.Errorf("%d gaps, at most %d expected", during, limit)
	}
	deadline := time.Now().Add(15 * time.Second)
	for {
		mu.Lock()
		done := usable
		mu.Unlock()
		if done {
			return
		}
		if time.Now().After(deadline) {
			t.Fatal("the watch did not recover after the storm")
		}
		time.Sleep(20 * time.Millisecond)
	}
}
