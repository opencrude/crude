package tempfiles

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"
)

const day = 24 * time.Hour

type fixture struct {
	t   *testing.T
	dir string
	now time.Time
}

func newFixture(t *testing.T) *fixture {
	return &fixture{t: t, dir: t.TempDir(), now: time.Now()}
}

func (f *fixture) age(path string, age time.Duration) {
	f.t.Helper()
	if err := os.Chtimes(path, f.now.Add(-age), f.now.Add(-age)); err != nil {
		f.t.Fatal(err)
	}
}

// add makes a file in a temporary folder and gives all of it one age.
func (f *fixture) add(age time.Duration, size int64, parts ...string) string {
	f.t.Helper()
	path := filepath.Join(append([]string{f.dir, "sessions"}, parts...)...)
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		f.t.Fatal(err)
	}
	file, err := os.Create(path)
	if err != nil {
		f.t.Fatal(err)
	}
	if err := errors.Join(file.Truncate(size), file.Close()); err != nil { // a sparse file uses no space
		f.t.Fatal(err)
	}
	for p := path; p != filepath.Join(f.dir, "sessions", parts[0]); p = filepath.Dir(p) {
		f.age(p, age)
	}
	return path
}

// agent is a saved session whose database has the age of its files.
func (f *fixture) agent(name string, age time.Duration, size int64) string {
	f.t.Helper()
	path := f.add(age, size, name, "tmp", "agent", "work.bin")
	f.database(name, age)
	return path
}

func (f *fixture) database(name string, age time.Duration) {
	f.t.Helper()
	db := filepath.Join(f.dir, "sessions", name+".db")
	if err := os.WriteFile(db, nil, 0o600); err != nil {
		f.t.Fatal(err)
	}
	f.age(db, age)
}

func (f *fixture) sweep(budget int64) Result {
	f.t.Helper()
	result, err := sweep(f.t.Context(), f.dir, f.now, budget)
	if err != nil {
		f.t.Fatal(err)
	}
	return result
}

func (f *fixture) want(there bool, paths ...string) {
	f.t.Helper()
	for _, path := range paths {
		if _, err := os.Lstat(path); (err == nil) != there {
			f.t.Fatalf("%s is there = %t, want %t", path, err == nil, there)
		}
	}
}

func TestUnusedFoldersGoByAgeAndThenBySize(t *testing.T) {
	f := newFixture(t)
	recent, weekend, old := f.agent("recent", 2*day, 900), f.agent("weekend", 5*day, 40), f.agent("old", 15*day, 1)
	older, oldest := f.agent("older", 8*day, 40), f.agent("oldest", 9*day, 40)
	// An agent came back: its database is new, its files are not.
	back := f.agent("back", 30*day, 900)
	f.database("back", time.Hour)
	// A program changed a file after the agent closed.
	running := f.agent("running", 30*day, 1)
	f.age(running, time.Hour)
	// Nobody can come back to a session without a database.
	orphan := f.add(4*day, 1, "orphan", "tmp", "agent", "work.bin")

	if result := f.sweep(120); result.Removed != 2 {
		t.Fatalf("removed %+v, want the folder over the limit of age and the orphan", result)
	}
	f.want(true, recent, weekend, older, oldest, back, running)
	f.want(false, old, orphan)
	if result := f.sweep(119); result.Removed != 1 || result.Freed != 40 {
		t.Fatalf("removed %+v, want only the longest unused one", result)
	}
	f.want(true, recent, weekend, older, back, running)
	f.want(false, oldest)
	// What agents of the last days use does not count against the others.
	if result := f.sweep(80); result.Removed != 0 {
		t.Fatalf("removed %+v, although the unused folders fit", result)
	}
	f.want(false, filepath.Join(f.dir, trashName))
}

func TestAFolderInUseStaysAndItsUseStartsTheClockAgain(t *testing.T) {
	f := newFixture(t)
	path := f.agent("open", 60*day, 10)
	release, err := Claim(filepath.Dir(path))
	if err != nil {
		t.Fatal(err)
	}
	second, err := Claim(filepath.Dir(path)) // a second owner, as while one session replaces another
	if err != nil {
		t.Fatal(err)
	}
	f.sweep(0)
	release()
	release() // a repeated release does not end the claim of the other owner
	f.sweep(0)
	if _, err := Discard(t.Context(), f.dir, Folder(f.dir, "open")); !errors.Is(err, ErrInUse) {
		t.Fatalf("the cleanup of the user took a folder in use: %v", err)
	}
	f.want(true, path)
	second()
	f.now = time.Now()
	f.sweep(0) // all dates of its content are old, but it was in use a moment ago
	f.want(true, path)
	f.now = f.now.Add(Rest + time.Hour)
	f.sweep(0)
	f.want(false, path)
}

func TestFinishedSubAgentsGoWhileTheirParentWorks(t *testing.T) {
	f := newFixture(t)
	own := f.agent("root", time.Hour, 10)
	old := f.add(15*day, 10, "root", "tmp", "agent", "agents", "one", "notes.md")
	recent := f.add(5*day, 10, "root", "tmp", "agent", "agents", "two", "notes.md")
	working := f.add(15*day, 10, "root", "tmp", "agent", "agents", "three", "notes.md")
	f.age(filepath.Dir(filepath.Dir(filepath.Dir(old))), time.Hour)
	release, err := Claim(filepath.Dir(working))
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	f.sweep(Budget)
	f.want(true, own, recent, working)
	f.want(false, filepath.Dir(old))
}

// A stopped core, a crash or a locked file can interrupt a deletion. The agent
// then has all of its files or none, and the next sweep finishes the work.
func TestInterruptedDeletionIsFinishedLater(t *testing.T) {
	f := newFixture(t)
	path := f.agent("old", 30*day, 10)
	ctx, cancel := context.WithCancel(t.Context())
	err := discard(ctx, f.dir, Folder(f.dir, "old"), func() bool { cancel(); return true })
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("the deletion was not interrupted: %v", err)
	}
	f.want(false, path, Folder(f.dir, "old"))
	f.want(true, filepath.Join(f.dir, trashName))
	f.sweep(Budget)
	f.want(false, filepath.Join(f.dir, trashName))
}

func TestStrangeDatesReadOnlyFoldersAndLinks(t *testing.T) {
	f := newFixture(t)
	// A date in the future would keep a folder forever. It starts the clock.
	future := f.agent("future", -300*day, 10)
	f.sweep(Budget)
	f.want(true, future)
	f.now = f.now.Add(Life + time.Hour)
	f.sweep(Budget)
	f.want(false, future)

	outside := filepath.Join(t.TempDir(), "keep.txt")
	if err := os.WriteFile(outside, []byte("mine"), 0o600); err != nil {
		t.Fatal(err)
	}
	f.now = time.Now()
	cache := f.agent("cache", 30*day, 10)
	link := filepath.Join(filepath.Dir(cache), "link")
	if err := os.Symlink(filepath.Dir(outside), link); err != nil && runtime.GOOS != "windows" { // Windows can refuse links
		t.Fatal(err)
	}
	for p := filepath.Dir(cache); filepath.Base(p) != "cache"; p = filepath.Dir(p) {
		f.age(p, 30*day)
	}
	if err := os.Chmod(filepath.Dir(cache), 0o500); err != nil { // as a Go module cache
		t.Fatal(err)
	}
	if _, err := os.Lstat(link); err == nil {
		f.now = f.now.Add(Life + day) // the new link has the date of today
	}
	f.sweep(Budget)
	f.want(false, cache, filepath.Join(f.dir, trashName))
	f.want(true, outside)
}

func TestKeepStopsAtOnce(t *testing.T) {
	stop := Keep(t.TempDir(), func(Result, error) { t.Error("a sweep ran before the workspace settled") })
	done := make(chan struct{})
	go func() { stop(); close(done) }()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("the cleanup holds the shutdown")
	}
}
