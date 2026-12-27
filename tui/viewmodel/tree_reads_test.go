package viewmodel

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"

	"crude/tui/filetree"
)

func readsFixture(t *testing.T, folders int) (*treeReads, string, *int) {
	t.Helper()
	root := t.TempDir()
	asked := 0
	model := filetree.NewRemoteModel(root, func(context.Context, string) tea.Cmd {
		asked++
		return func() tea.Msg { return nil }
	})
	var entries []filetree.DirectoryEntry
	for i := range folders {
		name := fmt.Sprintf("dir%03d", i)
		entries = append(entries, filetree.DirectoryEntry{Name: name, Path: filepath.Join(root, name), IsDir: true})
	}
	model.SetDirectoryEntries(root, entries)
	for _, entry := range entries {
		model.SetDirectoryEntries(entry.Path, nil)
	}
	asked = 0
	return newTreeReads(model), root, &asked
}

// A thousand changes of one folder during its read cost one more read.
func TestTreeReadsJoinChanges(t *testing.T) {
	reads, root, asked := readsFixture(t, 0)
	now := time.Now()
	for range 1000 {
		reads.want(map[string]bool{root: true}, now)
	}
	if *asked != 1 || len(reads.waiting) != 1 {
		t.Fatalf("%d reads, %d wait", *asked, len(reads.waiting))
	}
	now = now.Add(20 * time.Millisecond)
	reads.settle(root, nil, now)
	if *asked != 1 || reads.wake.IsZero() {
		t.Fatalf("the folder was read again without a rest: %d reads", *asked)
	}
	now = now.Add(20 * treeReadRest * time.Millisecond)
	reads.woke(reads.wake, now)
	if *asked != 2 || len(reads.waiting) != 0 {
		t.Fatalf("%d reads, %d wait", *asked, len(reads.waiting))
	}
	reads.settle(root, nil, now)
	// After a quiet time the next change is read at once.
	reads.want(map[string]bool{root: true}, now.Add(time.Minute))
	if *asked != 3 {
		t.Fatal("a single change waits")
	}
}

// All folders of a large tree are read a few at a time.
func TestTreeReadsAreFewAtOnce(t *testing.T) {
	reads, _, asked := readsFixture(t, 300)
	now := time.Now()
	reads.want(nil, now)
	for *asked < 301 {
		if len(reads.active) > maxTreeReads || len(reads.active) == 0 {
			t.Fatalf("%d reads at once after %d", len(reads.active), *asked)
		}
		for path := range reads.active {
			reads.settle(path, nil, now)
			break
		}
	}
	if len(reads.waiting) != 0 {
		t.Fatalf("%d folders wait", len(reads.waiting))
	}
}

// A failed read is tried again a few times, later each time, then stops. The
// next change starts it again.
func TestTreeReadsRetryAndStop(t *testing.T) {
	reads, root, asked := readsFixture(t, 0)
	now := time.Now()
	reads.want(map[string]bool{root: true}, now)
	last := time.Duration(0)
	for try := range maxTreeReadFailures + 1 {
		_, gaveUp := reads.settle(root, errors.New("busy"), now)
		if gaveUp != (try == maxTreeReadFailures) {
			t.Fatalf("try %d: gave up %v", try, gaveUp)
		}
		if gaveUp {
			break
		}
		wait := reads.waiting[root].Sub(now)
		if wait <= 0 || try < 4 && wait < last {
			t.Fatalf("try %d waits %v after %v", try, wait, last)
		}
		last = wait
		now = now.Add(wait)
		reads.woke(reads.wake, now)
		if *asked != try+2 {
			t.Fatalf("try %d: %d reads", try, *asked)
		}
	}
	if len(reads.waiting)+len(reads.active)+len(reads.failures) != 0 {
		t.Fatalf("work stays behind: %+v", reads)
	}
	reads.want(map[string]bool{root: true}, now.Add(time.Minute))
	if len(reads.active) != 1 {
		t.Fatal("a new change does not start the reads again")
	}
	// A folder that is gone needs no read.
	gone := filepath.Join(root, "gone")
	reads.active[gone] = now
	if _, gaveUp := reads.settle(gone, errors.New("no such folder"), now); gaveUp || len(reads.failures) != 0 {
		t.Fatal("a deleted folder is read again")
	}
}

// A folder that waits long after failures does not delay another one.
func TestTreeReadsWakeForTheNextFolder(t *testing.T) {
	reads, root, asked := readsFixture(t, 1)
	other := filepath.Join(root, "dir000")
	now := time.Now()
	reads.want(map[string]bool{root: true}, now)
	reads.failures[root] = maxTreeReadFailures - 1
	reads.settle(root, errors.New("busy"), now)
	late := reads.wake
	if late.Sub(now) < time.Second {
		t.Fatalf("the retry comes after %v", late.Sub(now))
	}
	reads.want(map[string]bool{other: true}, now)
	reads.want(map[string]bool{other: true}, now)
	reads.settle(other, nil, now.Add(time.Millisecond))
	if wait := reads.wake.Sub(now); wait > treeReadLeast+10*time.Millisecond {
		t.Fatalf("the second read of an open folder waits %v", wait)
	}
	before := *asked
	reads.woke(reads.wake, reads.wake)
	if *asked != before+1 || !reads.wake.Equal(late) {
		t.Fatalf("%d reads, next wake %v", *asked-before, reads.wake.Sub(now))
	}
	reads.woke(late, late)
	if *asked != before+2 || !reads.wake.IsZero() {
		t.Fatalf("%d reads after the retry", *asked-before)
	}
}
