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
	"sync/atomic"
	"testing"
	"time"

	"crude/core/coreprotocol"
)

func readTestFolder(path string) ([]coreprotocol.ClientDirectoryEntry, error) {
	entries, err := os.ReadDir(path)
	if err != nil {
		return nil, err
	}
	var out []coreprotocol.ClientDirectoryEntry
	for _, entry := range entries {
		info, err := entry.Info()
		if err != nil {
			continue
		}
		out = append(out, coreprotocol.ClientDirectoryEntry{Name: entry.Name(), Path: filepath.Join(path, entry.Name()), IsDir: entry.IsDir(), ModTime: info.ModTime(), Size: info.Size()})
	}
	return out, nil
}

// testShell reads a folder again when it hears about it, as a shell does.
type testShell struct {
	mu    sync.Mutex
	l     *Listings
	owner coreprotocol.Owner
	rows  map[string][]string
	heard int
}

func (s *testShell) browse(t *testing.T, path string) {
	t.Helper()
	entries, err := s.l.Browse(t.Context(), s.owner, path, nil)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return
	}
	names := []string{}
	for _, entry := range entries {
		names = append(names, entry.Name)
	}
	slices.Sort(names)
	s.mu.Lock()
	s.rows[path] = names
	s.mu.Unlock()
}

func newTestListings(t *testing.T, root string) (*Listings, *testShell) {
	t.Helper()
	shell := &testShell{owner: coreprotocol.Owner{ClientID: "shell", Epoch: 1}, rows: map[string][]string{}}
	heard := make(chan []coreprotocol.FileChange, 1024)
	l := NewListings(root, readTestFolder, func(changes ...coreprotocol.FileChange) { heard <- changes })
	shell.l = l
	l.Attach(shell.owner)
	done := make(chan struct{})
	go func() {
		defer close(done)
		for changes := range heard {
			folders := map[string]bool{}
			shell.mu.Lock()
			shell.heard += len(changes)
			for _, change := range changes {
				for path := range shell.rows {
					if change.Resync || filepath.Dir(change.Path) == path {
						folders[path] = true
					}
				}
			}
			shell.mu.Unlock()
			for path := range folders {
				shell.browse(t, path)
			}
		}
	}()
	t.Cleanup(func() { l.Close(); close(heard); <-done })
	return l, shell
}

func (s *testShell) shows(path string, names ...string) func() bool {
	return func() bool {
		s.mu.Lock()
		defer s.mu.Unlock()
		return slices.Equal(s.rows[path], names)
	}
}

// Nothing but the clock tells the shell about a change here.
func TestListingsFindChangesThatNobodyReports(t *testing.T) {
	root := t.TempDir()
	l, shell := newTestListings(t, root)
	shell.browse(t, root)
	watchAwait(t, "an empty folder", shell.shows(root))
	if err := os.Mkdir(filepath.Join(root, "made"), 0o755); err != nil {
		t.Fatal(err)
	}
	watchAwait(t, "a new folder", shell.shows(root, "made"))
	if err := os.Rename(filepath.Join(root, "made"), filepath.Join(root, "other")); err != nil {
		t.Fatal(err)
	}
	watchAwait(t, "a new name", shell.shows(root, "other"))
	// The system reported none of it, so the watch must recover.
	select {
	case <-l.Missed():
	case <-time.After(10 * time.Second):
		t.Error("the lost reports ask for no recovery")
	}
}

// A shown folder can go away and come back with other files.
func TestListingsFollowAFolderThatComesBack(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, "dir")
	_, shell := newTestListings(t, root)
	for round := range 3 {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		name := fmt.Sprintf("file%d", round)
		if err := os.WriteFile(filepath.Join(dir, name), nil, 0o600); err != nil {
			t.Fatal(err)
		}
		if round == 0 {
			shell.browse(t, dir)
		}
		watchAwait(t, "the files of round "+name, shell.shows(dir, name))
		if err := os.RemoveAll(dir); err != nil {
			t.Fatal(err)
		}
	}
}

// One slow read says that the computer was busy, not that the disk is slow.
func TestListingsStayQuickAfterOneSlowRead(t *testing.T) {
	root := t.TempDir()
	l, shell := newTestListings(t, root)
	shell.browse(t, root)
	looked := make(chan struct{}, 1)
	var reads atomic.Int32
	l.mu.Lock()
	l.shown[PathKey(root)].mu.Lock()
	l.read = func(path string) ([]coreprotocol.ClientDirectoryEntry, error) {
		if reads.Add(1) == 1 {
			defer func() { looked <- struct{}{} }()
			time.Sleep(200 * time.Millisecond)
		}
		return readTestFolder(path)
	}
	l.shown[PathKey(root)].mu.Unlock()
	l.mu.Unlock()
	<-looked
	if err := os.WriteFile(filepath.Join(root, "file"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	watchAwait(t, "the file after a slow read", shell.shows(root, "file"))
}

// Wake makes Crude's own change show at once, without the clock.
func TestListingsShowOwnChangesAtOnce(t *testing.T) {
	root := t.TempDir()
	l, shell := newTestListings(t, root)
	shell.browse(t, root)
	time.Sleep(50 * time.Millisecond)
	if err := os.WriteFile(filepath.Join(root, "mine"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	began := time.Now()
	l.Wake()
	watchAwait(t, "the new file", shell.shows(root, "mine"))
	if took := time.Since(began); took > 700*time.Millisecond {
		t.Errorf("it took %v, as long as the clock", took)
	}
}

// A report arrives for a change that the shell already knows, or in the middle
// of a read. The next real change still reaches the shell.
func TestListingsNeverLoseAChangeAfterAReport(t *testing.T) {
	root := t.TempDir()
	l, shell := newTestListings(t, root)
	shell.browse(t, root)
	for i := range 40 {
		name := filepath.Join(root, "file")
		if err := os.WriteFile(name, nil, 0o600); err != nil {
			t.Fatal(err)
		}
		if i%2 == 0 {
			l.publish(coreprotocol.FileChange{Path: l.Told(name), Created: true})
		}
		l.Wake()
		watchAwait(t, "the file", shell.shows(root, "file"))
		if err := os.Remove(name); err != nil {
			t.Fatal(err)
		}
		if i%3 == 0 {
			l.publish(coreprotocol.FileChange{Path: l.Told(name), Removed: true})
		}
		l.Wake()
		watchAwait(t, "no file", shell.shows(root))
	}
}

// A storm costs few looks and few reports, whatever its size.
func TestListingsStayCheapInAStorm(t *testing.T) {
	root := t.TempDir()
	reads, reports := 0, 0
	var mu sync.Mutex
	l := NewListings(root, func(path string) ([]coreprotocol.ClientDirectoryEntry, error) {
		mu.Lock()
		reads++
		n := reads
		mu.Unlock()
		time.Sleep(2 * time.Millisecond)
		out := make([]coreprotocol.ClientDirectoryEntry, 5000)
		for i := range out {
			out[i] = coreprotocol.ClientDirectoryEntry{Name: fmt.Sprintf("%d-%d", n, i)} // every name is new
		}
		return out, nil
	}, func(changes ...coreprotocol.FileChange) {
		mu.Lock()
		reports += len(changes)
		mu.Unlock()
	})
	defer l.Close()
	owner := coreprotocol.Owner{ClientID: "shell", Epoch: 1}
	l.Attach(owner)
	if _, err := l.Browse(t.Context(), owner, root, nil); err != nil {
		t.Fatal(err)
	}
	for began := time.Now(); time.Since(began) < time.Second; {
		l.Wake()
		l.Told(filepath.Join(root, fmt.Sprint(time.Now().UnixNano())))
	}
	mu.Lock()
	defer mu.Unlock()
	l.mu.Lock()
	defer l.mu.Unlock()
	if reads > 60 || reports > reads || len(l.heard) > maxHeard || len(l.unseen) > maxUnseen {
		t.Errorf("%d reads, %d reports, %d heard, %d unseen in one second", reads, reports, len(l.heard), len(l.unseen))
	}
}

// Two shells show a folder. Both stay current, and the last one to leave ends
// the interest.
func TestListingsServeEveryShell(t *testing.T) {
	root := t.TempDir()
	l, first := newTestListings(t, root)
	first.browse(t, root)
	second := coreprotocol.Owner{ClientID: "second", Epoch: 1}
	if _, err := l.Browse(t.Context(), second, root, nil); !errors.Is(err, context.Canceled) {
		t.Errorf("a shell that is not attached reads %v", err)
	}
	l.Attach(second)
	if err := os.WriteFile(filepath.Join(root, "file"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	// The second shell reads the change first. The first one must still hear it.
	if entries, err := l.Browse(t.Context(), second, root, nil); err != nil || len(entries) != 1 {
		t.Fatalf("%v %v", entries, err)
	}
	watchAwait(t, "the file in the first shell", first.shows(root, "file"))
	l.Detach(second)
	if !l.Wanted(root) {
		t.Error("the folder of the first shell is forgotten")
	}
	l.Detach(first.owner)
	if l.Wanted(root) || len(l.shown) != 0 {
		t.Error("a folder that nobody shows is still read")
	}
}
