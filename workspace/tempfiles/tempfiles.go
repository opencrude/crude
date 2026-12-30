// Package tempfiles owns the temporary folders of agents: who uses one now,
// and when the folder of an agent that nobody came back to goes.
//
// A restart, a stopped agent and a crash remove nothing. A folder in use never
// goes. An unused one stays for Rest at least, then until Life is over or all
// unused folders together are larger than Budget; the longest unused go first.
package tempfiles

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"time"
)

const (
	// Rest is how long a folder stays after its last use, whatever its size.
	Rest = 3 * 24 * time.Hour
	// Life is how long an unused folder stays at most.
	Life = 14 * 24 * time.Hour
	// Budget is how much the folders that are older than Rest may hold.
	Budget int64 = 4 << 30

	firstSweep = 2 * time.Minute // a workspace that opens needs its disk for other work
	sweepEvery = 6 * time.Hour

	// trashName is the folder of a workspace where a discarded folder waits to
	// be deleted. The move is one step, so an interrupted deletion never leaves
	// an agent with half of its files.
	trashName = "removed-temporary-files"
)

// ErrInUse says that an agent or one of its programs uses the folder.
var ErrInUse = errors.New("an agent uses these temporary files")

var claims = struct {
	sync.Mutex
	folders map[string]int
	moved   int
}{folders: make(map[string]int)}

func claimKey(dir string) string {
	if abs, err := filepath.Abs(dir); err == nil {
		dir = abs
	}
	if runtime.GOOS == "windows" {
		dir = strings.ToLower(dir)
	}
	return filepath.Clean(dir)
}

// Claim makes a folder and keeps it from every cleanup until release. The
// release also records the last use, because the files alone cannot: an
// unpacked archive brings its own old dates.
func Claim(dir string) (release func(), err error) {
	key := claimKey(dir)
	claims.Lock()
	defer claims.Unlock()
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	claims.folders[key]++
	return sync.OnceFunc(func() {
		claims.Lock()
		defer claims.Unlock()
		if claims.folders[key]--; claims.folders[key] <= 0 {
			delete(claims.folders, key)
		}
		now := time.Now()
		_ = os.Chtimes(dir, now, now)
	}), nil
}

// claimedLocked reports a claim on dir or on a folder inside it.
func claimedLocked(dir string) bool {
	key := claimKey(dir)
	for folder := range claims.folders {
		if folder == key || strings.HasPrefix(folder, key+string(filepath.Separator)) {
			return true
		}
	}
	return false
}

func claimed(dir string) bool {
	claims.Lock()
	defer claims.Unlock()
	return claimedLocked(dir)
}

// Folder is the temporary folder of one saved session.
func Folder(workspaceDir, session string) string {
	return filepath.Join(workspaceDir, "sessions", session, "tmp")
}

// Discard removes one folder and says how much space that freed. It refuses a
// folder that an agent uses.
func Discard(ctx context.Context, workspaceDir, dir string) (int64, error) {
	size, _ := measure(ctx, dir, time.Time{})
	if err := discard(ctx, workspaceDir, dir, func() bool { return true }); err != nil {
		return 0, err
	}
	return size, nil
}

func discard(ctx context.Context, workspaceDir, dir string, unused func() bool) error {
	trash := filepath.Join(workspaceDir, trashName)
	claims.Lock()
	if claimedLocked(dir) || !unused() {
		claims.Unlock()
		return ErrInUse
	}
	claims.moved++
	target := filepath.Join(trash, fmt.Sprintf("%d-%d", time.Now().UnixNano(), claims.moved))
	err := os.MkdirAll(trash, 0o700)
	if err == nil {
		// Windows refuses this while a program has a file of the folder open.
		err = os.Rename(dir, target)
	}
	claims.Unlock()
	if err != nil {
		return fmt.Errorf("%w: %w", ErrInUse, err)
	}
	if err := removeTree(ctx, target); err != nil {
		return err
	}
	_ = os.Remove(trash) // stays while it holds more
	return nil
}

// Result is what one sweep removed.
type Result struct {
	Removed int
	Freed   int64
}

type folder struct {
	path string
	size int64
	used time.Time
	life time.Duration
}

// Sweep removes the unused folders whose time is over, first what an earlier
// sweep could not finish.
func Sweep(ctx context.Context, workspaceDir string, now time.Time) (Result, error) {
	return sweep(ctx, workspaceDir, now, Budget)
}

func sweep(ctx context.Context, workspaceDir string, now time.Time, budget int64) (Result, error) {
	var result Result
	failures := []error{emptyTrash(ctx, workspaceDir)}
	sessions, err := os.ReadDir(filepath.Join(workspaceDir, "sessions"))
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return result, err
	}
	var unused []folder
	var total int64
	consider := func(f folder, stamps ...string) (stays bool) {
		if ctx.Err() != nil || claimed(f.path) {
			return true
		}
		if f.used = newest(now, append(stamps, f.path)...); f.used.IsZero() {
			// Every date is in the future. Start the clock, or it stays forever.
			_ = os.Chtimes(f.path, now, now)
			return true
		}
		if now.Sub(f.used) <= Rest {
			return true
		}
		size, used := measure(ctx, f.path, now)
		f.size = size
		if used.After(f.used) {
			f.used = used
		}
		if now.Sub(f.used) <= Rest {
			return true
		}
		total += size
		unused = append(unused, f)
		return false
	}
	for _, session := range sessions {
		dir := Folder(workspaceDir, session.Name())
		if !realDirectory(dir) {
			continue
		}
		saved := filepath.Join(workspaceDir, "sessions", session.Name()+".db")
		life := Life
		if _, err := os.Lstat(saved); errors.Is(err, fs.ErrNotExist) {
			life = Rest // no agent can come back to it
		}
		if !consider(folder{path: dir, life: life}, saved, saved+"-wal", filepath.Join(dir, "agent")) {
			continue // its sub-agents are part of it
		}
		// The folder stays with its agent. Finished sub-agents have their own.
		children := filepath.Join(dir, "agent", "agents")
		entries, _ := os.ReadDir(children)
		for _, child := range entries {
			if path := filepath.Join(children, child.Name()); realDirectory(path) {
				consider(folder{path: path, life: Life})
			}
		}
	}
	// Folders whose time is over make room for the others.
	over := func(f folder) bool { return now.Sub(f.used) > f.life }
	slices.SortFunc(unused, func(a, b folder) int {
		if over(a) != over(b) {
			if over(a) {
				return -1
			}
			return 1
		}
		return a.used.Compare(b.used)
	})
	for _, f := range unused {
		if err := ctx.Err(); err != nil {
			return result, errors.Join(append(failures, err)...)
		}
		if !over(f) && total <= budget {
			break
		}
		// An agent can have opened, worked and closed since the measurement.
		err := discard(ctx, workspaceDir, f.path, func() bool { return !newest(time.Now(), f.path, filepath.Join(f.path, "agent")).After(f.used) })
		if err != nil {
			failures = append(failures, err)
		}
		if errors.Is(err, ErrInUse) {
			continue
		}
		total -= f.size
		result.Removed++
		result.Freed += f.size
	}
	return result, errors.Join(failures...)
}

// Keep sweeps a workspace while it is open: soon after the start and then a few
// times a day, as a core can run for weeks. Stop returns within one file.
func Keep(workspaceDir string, report func(Result, error)) (stop func()) {
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		timer := time.NewTimer(firstSweep)
		defer timer.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-timer.C:
			}
			if result, err := Sweep(ctx, workspaceDir, time.Now()); ctx.Err() == nil {
				report(result, err)
			}
			timer.Reset(sweepEvery)
		}
	}()
	return func() { cancel(); <-done }
}

func emptyTrash(ctx context.Context, workspaceDir string) error {
	trash := filepath.Join(workspaceDir, trashName)
	if !realDirectory(trash) {
		return nil
	}
	return removeTree(ctx, trash)
}

// newest is the latest date of these paths that is not in the future.
func newest(now time.Time, paths ...string) time.Time {
	var at time.Time
	for _, path := range paths {
		if info, err := os.Lstat(path); err == nil && info.ModTime().After(at) && !info.ModTime().After(now) {
			at = info.ModTime()
		}
	}
	return at
}

// measure adds up the files of a folder and finds the latest change up to now.
// It never follows a link.
func measure(ctx context.Context, dir string, now time.Time) (size int64, changed time.Time) {
	_ = filepath.WalkDir(dir, func(_ string, item fs.DirEntry, err error) error {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if err != nil {
			return nil
		}
		info, err := item.Info()
		if err != nil {
			return nil
		}
		if !item.IsDir() {
			size += info.Size()
		}
		if at := info.ModTime(); at.After(changed) && !at.After(now) {
			changed = at
		}
		return nil
	})
	return size, changed
}

// removeTree deletes path and all below it, one file at a time, so that a core
// that stops does not wait for a large folder. A link goes, never its target.
func removeTree(ctx context.Context, path string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	info, err := os.Lstat(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if info.Mode().Type() == fs.ModeDir {
		if info.Mode().Perm()&0o700 != 0o700 { // package caches are read-only
			_ = os.Chmod(path, 0o700) //nolint:gosec // The owner needs the search bit of a folder to empty it.
		}
		entries, err := os.ReadDir(path)
		if err != nil {
			return err
		}
		// One locked file does not keep the others.
		var first error
		for _, entry := range entries {
			if err := removeTree(ctx, filepath.Join(path, entry.Name())); err != nil && first == nil {
				first = err
			}
		}
		if first != nil {
			return first
		}
	}
	return os.Remove(path)
}

func realDirectory(path string) bool {
	info, err := os.Lstat(path)
	return err == nil && info.Mode().Type() == fs.ModeDir
}
