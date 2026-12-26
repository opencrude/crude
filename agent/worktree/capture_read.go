package worktree

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"os"
	pathpkg "path"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
)

// captureWorkers bounds the files that a capture reads at once. Opening a
// file costs far more on Windows (NTFS and real-time scanning) than reading
// it, so a checkout of thousands of files is read in parallel. The bound keeps
// the memory of files in flight and the open handles small.
func captureWorkers() int {
	return max(4, min(16, 2*runtime.GOMAXPROCS(0)))
}

// captureScan is the shared state of the reads of one capture.
type captureScan struct {
	mu sync.Mutex
	// folder remembers whether a folder is a symbolic link, so the parents
	// of thousands of files are checked once each.
	folder map[string]bool
	// limit bounds the bytes that the reads hold together. A file counts its
	// size before it is read and each byte it grew while it was read, so the
	// workers hold at most one read call each beyond what the capture may
	// keep. Paths in uncounted, which an accepted document replaces, do not
	// count. Zero means no limit.
	limit     int64
	used      atomic.Int64
	uncounted map[string]Document
}

func (c *captureScan) linked(dir string) bool {
	c.mu.Lock()
	known, ok := c.folder[dir]
	c.mu.Unlock()
	if ok {
		return known
	}
	fi, err := os.Lstat(dir)
	linked := err == nil && fi.Mode()&os.ModeSymlink != 0
	c.mu.Lock()
	c.folder[dir] = linked
	c.mu.Unlock()
	return linked
}

// reserve counts n more bytes for path and reports whether the capture is
// still within its limit.
func (c *captureScan) reserve(path string, n int64) bool {
	if c == nil || c.limit <= 0 {
		return true
	}
	if _, ok := c.uncounted[path]; ok {
		return true
	}
	return c.used.Add(n) <= c.limit
}

// recheck reports a folder that became a link, or stopped being one, while
// the files were read. The files behind such a folder may be outside the
// checkout, so the capture is not used.
func (c *captureScan) recheck() error {
	for dir, linked := range c.folder {
		fi, err := os.Lstat(dir)
		now := err == nil && fi.Mode()&os.ModeSymlink != 0
		if now != linked {
			return errors.New("a folder changed to or from a link while Crude read the files; try again")
		}
	}
	return nil
}

// readAll reads paths of root as read does, on a few workers, within the
// capture's byte budget. The result maps each path to its file, or to nil
// for a path that has none. The first error stops the other workers.
func (s *Service) readAll(ctx context.Context, root, common string, paths []string, docs map[string]Document) (map[string]*File, error) {
	out := make(map[string]*File, len(paths))
	if len(paths) == 0 {
		return out, nil
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	scan := &captureScan{folder: map[string]bool{}, limit: s.options.MaxBytes, uncounted: docs}
	jobs := make(chan string)
	var (
		mu       sync.Mutex
		firstErr error
		wg       sync.WaitGroup
	)
	fail := func(err error) {
		mu.Lock()
		if firstErr == nil {
			firstErr = err
		}
		mu.Unlock()
		cancel()
	}
	for range min(captureWorkers(), len(paths)) {
		wg.Go(func() {
			for p := range jobs {
				if ctx.Err() != nil {
					continue
				}
				f, err := s.readIn(root, common, p, scan)
				if err != nil {
					fail(err)
					continue
				}
				mu.Lock()
				out[p] = f
				mu.Unlock()
			}
		})
	}
	sorted := slices.Sorted(slices.Values(paths))
send:
	for _, p := range sorted {
		select {
		case jobs <- p:
		case <-ctx.Done():
			break send
		}
	}
	close(jobs)
	wg.Wait()
	if firstErr != nil {
		return nil, firstErr
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if err := scan.recheck(); err != nil {
		return nil, err
	}
	return out, nil
}

// parentLinked reports whether a folder on the way from root to path is a
// symbolic link. Such a folder is an entry of its own; the files behind it are
// not part of the checkout.
func parentLinked(root, path string, scan *captureScan) bool {
	parent := root
	parts := strings.Split(path, "/")
	for _, part := range parts[:len(parts)-1] {
		parent = filepath.Join(parent, part)
		if scan != nil {
			if scan.linked(parent) {
				return true
			}
			continue
		}
		if fi, err := os.Lstat(parent); err == nil && fi.Mode()&os.ModeSymlink != 0 {
			return true
		}
	}
	return false
}

// writeBaseline writes the files of a baseline into a new, private checkout.
// Nothing else writes there, so the only links on the way to a file are the
// baseline's own: a file under a link of the baseline is refused before
// anything is written. Folders are made once each, then the files are written
// on a few workers.
func writeBaseline(ctx context.Context, root string, baseline map[string]File) error {
	paths := slices.Sorted(maps.Keys(baseline))
	folders := map[string]bool{}
	for _, p := range paths {
		if err := safeRelative(p); err != nil {
			return err
		}
		for dir := pathpkg.Dir(p); dir != "."; dir = pathpkg.Dir(dir) {
			if baseline[dir].Type == linkType {
				return fmt.Errorf("symlink state unsupported: %s", p)
			}
			folders[dir] = true
		}
	}
	for _, dir := range slices.Sorted(maps.Keys(folders)) {
		if err := ctx.Err(); err != nil {
			return err
		}
		target := filepath.Join(root, filepath.FromSlash(dir))
		if err := os.MkdirAll(target, 0o755); err != nil {
			return err
		}
		// Folders are made parents first, so each one is checked once before
		// anything is written below it: a link that appeared there refuses
		// the checkout, as the check of every path did before.
		if fi, err := os.Lstat(target); err != nil {
			return err
		} else if !fi.IsDir() {
			return fmt.Errorf("symlink state unsupported: %s", dir)
		}
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	jobs := make(chan string)
	var (
		mu       sync.Mutex
		firstErr error
		wg       sync.WaitGroup
	)
	for range min(captureWorkers(), max(1, len(paths))) {
		wg.Go(func() {
			for p := range jobs {
				if ctx.Err() != nil {
					continue
				}
				if err := writeBaselineFile(filepath.Join(root, filepath.FromSlash(p)), baseline[p]); err != nil {
					mu.Lock()
					if firstErr == nil {
						firstErr = err
					}
					mu.Unlock()
					cancel()
				}
			}
		})
	}
send:
	for _, p := range paths {
		select {
		case jobs <- p:
		case <-ctx.Done():
			break send
		}
	}
	close(jobs)
	wg.Wait()
	if firstErr != nil {
		return firstErr
	}
	return ctx.Err()
}

func writeBaselineFile(target string, f File) error {
	if f.Type == linkType {
		return os.Symlink(string(f.Data), target)
	}
	if err := os.WriteFile(target, f.Data, os.FileMode(f.Mode)); err != nil {
		return err
	}
	return os.Chmod(target, os.FileMode(f.Mode))
}
