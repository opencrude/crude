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

	"golang.org/x/text/unicode/norm"

	"crude/workspace/fileio"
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
	// of thousands of files are checked once each. It only says which files
	// belong to the checkout; verifyOpened checks what each open reached.
	folder map[string]bool
	// base is the resolved path of the root, or empty when unknown.
	base string
	// limit bounds the bytes that the reads hold together. A file counts its
	// size before it is read and each byte it grew while it was read, so the
	// workers hold at most one read call each beyond what the capture may
	// keep. Paths in uncounted, which an accepted document replaces, do not
	// count. Zero means no limit.
	limit     int64
	used      atomic.Int64
	uncounted map[string]Document
	// beforeOpen and afterOpen, when set by a test, run around the open of a
	// file.
	beforeOpen, afterOpen func(path string)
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
// the files were read, so a file that was left out is not lost.
func (c *captureScan) recheck() error {
	for dir, linked := range c.folder {
		fi, err := os.Lstat(dir)
		now := err == nil && fi.Mode()&os.ModeSymlink != 0
		if now != linked {
			return errChangedWhileRead
		}
	}
	return nil
}

// readAll reads paths of root as read does, on a few workers, within the
// capture's byte budget. The result maps each path to its file, or to nil
// for a path that has none. The first error stops the other workers.
func (s *Service) readAll(ctx context.Context, root, common string, paths []string, docs map[string]Document) (map[string]*File, error) {
	out := make(map[string]*File, len(paths))
	scan := newCaptureScan(root)
	scan.limit, scan.uncounted = s.options.MaxBytes, docs
	var mu sync.Mutex
	err := forEachPath(ctx, slices.Sorted(slices.Values(paths)), func(p string) error {
		f, err := s.readIn(root, common, p, scan)
		if err != nil {
			return err
		}
		mu.Lock()
		out[p] = f
		mu.Unlock()
		return nil
	})
	if err == nil {
		err = scan.recheck()
	}
	if err != nil {
		return nil, err
	}
	return out, nil
}

func newCaptureScan(root string) *captureScan {
	scan := &captureScan{folder: map[string]bool{}}
	if dir, err := os.Open(root); err == nil {
		scan.base, _ = fileio.OpenedPath(dir)
		dir.Close()
	}
	return scan
}

// forEachPath runs do for each path on a few workers, in order of paths. The
// first error stops the other workers.
func forEachPath(ctx context.Context, paths []string, do func(string) error) error {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	jobs := make(chan string)
	var (
		mu       sync.Mutex
		firstErr error
		wg       sync.WaitGroup
	)
	for range min(captureWorkers(), len(paths)) {
		wg.Go(func() {
			for p := range jobs {
				if ctx.Err() != nil {
					continue
				}
				if err := do(p); err != nil {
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

// verifyOpened checks that opening path of root reached the file there, and
// not one that a link led to after the check. It asks the system where the
// open handle is, so a link that was there only for the open is caught too.
func verifyOpened(f *os.File, root, path string, examined os.FileInfo, scan *captureScan) error {
	opened, err := f.Stat()
	if err != nil {
		return err
	}
	if !opened.Mode().IsRegular() {
		return errChangedWhileRead
	}
	at, err := fileio.OpenedPath(f)
	if err == nil && scan.base != "" {
		if samePath(at, filepath.Join(scan.base, filepath.FromSlash(path))) {
			return nil
		}
		// A checkout reads through a Windows junction, so its files are
		// elsewhere. Anything else means that a link led the open away.
		if !behindJunction(root, path) {
			return errChangedWhileRead
		}
	}
	// Where the system cannot say where the handle is, check each part.
	if parentLinked(root, path, nil) || !os.SameFile(examined, opened) {
		return errChangedWhileRead
	}
	return nil
}

func samePath(a, b string) bool {
	switch runtime.GOOS {
	case "windows":
		return strings.EqualFold(a, b)
	case "darwin":
		return strings.EqualFold(norm.NFC.String(a), norm.NFC.String(b))
	}
	return a == b
}

// behindJunction reports a Windows junction, or another reparse point that is
// not a symbolic link, on the way to path.
func behindJunction(root, path string) bool {
	parent := root
	parts := strings.Split(path, "/")
	for _, part := range parts[:len(parts)-1] {
		parent = filepath.Join(parent, part)
		if fi, err := os.Lstat(parent); err == nil && fi.Mode()&os.ModeIrregular != 0 {
			return true
		}
	}
	return false
}

// writeBaseline writes the files of a baseline into a new, private checkout.
// A file under a link of the baseline is refused before anything is written.
// Folders and files are made through a root anchored at the checkout, so a
// link that appears there while Crude writes cannot send their writes outside
// it. Links are made by path after a check of their folders: nothing else
// writes a new checkout before its first use.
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
	anchor, err := os.OpenRoot(root)
	if err != nil {
		return err
	}
	defer anchor.Close()
	// Parents sort before their children, so each folder is checked before
	// anything is made below it.
	for _, dir := range slices.Sorted(maps.Keys(folders)) {
		if err := ctx.Err(); err != nil {
			return err
		}
		if err := anchor.Mkdir(dir, 0o755); err != nil && !errors.Is(err, os.ErrExist) {
			return err
		}
		if fi, err := anchor.Lstat(dir); err != nil {
			return err
		} else if !fi.IsDir() {
			return fmt.Errorf("symlink state unsupported: %s", dir)
		}
	}
	return forEachPath(ctx, paths, func(p string) error {
		return writeBaselineFile(anchor, root, p, baseline[p])
	})
}

func writeBaselineFile(anchor *os.Root, root, path string, f File) error {
	if f.Type == linkType {
		// os.Root makes links only with a privilege that os.Symlink does
		// not need in Windows developer mode.
		if parentLinked(root, path, nil) {
			return fmt.Errorf("symlink state unsupported: %s", path)
		}
		return os.Symlink(string(f.Data), filepath.Join(root, filepath.FromSlash(path)))
	}
	mode := os.FileMode(f.Mode)
	if err := anchor.WriteFile(path, f.Data, mode); err != nil {
		return err
	}
	// On Windows a mode only marks a file read-only, so a new writable file
	// has it already; elsewhere the umask may have changed it.
	if runtime.GOOS == "windows" && mode&0o200 != 0 {
		return nil
	}
	return anchor.Chmod(path, mode)
}
