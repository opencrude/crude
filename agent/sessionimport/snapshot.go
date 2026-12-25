package sessionimport

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"sync"
)

// storeCopy is a private copy of an agent's SQLite store. SQLite can write to
// a database that a reader only queries: it replays the write-ahead log into
// the file and creates the -shm file. So Crude never opens another agent's
// database; it copies the database and its log and reads the copy.
type storeCopy struct {
	dir   string
	stamp string
	users int
	stale bool
}

var copies = struct {
	sync.Mutex
	byRoot map[string]*storeCopy
}{byRoot: make(map[string]*storeCopy)}

// copyAttempts is how many times a copy is made again when the agent wrote
// to its store while Crude copied it.
const copyAttempts = 3

// errStoreChanging reports a store that changed during every copy.
var errStoreChanging = errors.New("the agent is writing to this store; try again when it is done")

// readRoot returns the folder that a reader reads for a root of a store:
// the root itself for a store of files, or a private copy for a SQLite
// store. release ends the use of the copy.
func readRoot(ctx context.Context, spec ReaderSpec, root string) (string, func(), error) {
	if spec.Store == "" {
		return root, func() {}, nil
	}
	db := filepath.Join(root, spec.Store)
	stamp, err := storeStamp(db)
	if err != nil {
		return "", nil, err
	}
	copies.Lock()
	if c := copies.byRoot[root]; c != nil && c.stamp == stamp && !c.stale {
		c.users++
		copies.Unlock()
		return c.dir, func() { releaseCopy(c) }, nil
	}
	copies.Unlock()
	c, err := makeCopy(ctx, spec, root, db, stamp)
	if err != nil {
		return "", nil, err
	}
	copies.Lock()
	if old := copies.byRoot[root]; old != nil {
		old.stale = true
		if old.users == 0 {
			_ = os.RemoveAll(old.dir)
		}
	}
	copies.byRoot[root] = c
	c.users++
	copies.Unlock()
	return c.dir, func() { releaseCopy(c) }, nil
}

func releaseCopy(c *storeCopy) {
	copies.Lock()
	defer copies.Unlock()
	c.users--
	if c.stale && c.users == 0 {
		_ = os.RemoveAll(c.dir)
	}
}

// storeStamp identifies the state of a database and its log by their sizes
// and times.
func storeStamp(db string) (string, error) {
	info, err := os.Stat(db)
	if err != nil {
		return "", err
	}
	stamp := strconv.FormatInt(info.Size(), 10) + ":" + strconv.FormatInt(info.ModTime().UnixNano(), 10)
	if wal, err := os.Stat(db + "-wal"); err == nil {
		stamp += "/" + strconv.FormatInt(wal.Size(), 10) + ":" + strconv.FormatInt(wal.ModTime().UnixNano(), 10)
	} else if !errors.Is(err, fs.ErrNotExist) {
		return "", err
	}
	return stamp, nil
}

func makeCopy(ctx context.Context, spec ReaderSpec, root, db, stamp string) (*storeCopy, error) {
	for range copyAttempts {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		dir, err := os.MkdirTemp("", "crude-import-*")
		if err != nil {
			return nil, err
		}
		target := filepath.Join(dir, spec.Store)
		err = copyFile(ctx, db, target)
		if err == nil {
			err = copyFile(ctx, db+"-wal", target+"-wal")
			if errors.Is(err, fs.ErrNotExist) {
				err = nil
			}
		}
		if err == nil {
			for _, name := range spec.Sidecars {
				if err = reachSidecar(ctx, filepath.Join(root, name), filepath.Join(dir, name)); err != nil {
					break
				}
			}
		}
		if err != nil {
			_ = os.RemoveAll(dir)
			return nil, err
		}
		after, err := storeStamp(db)
		if err != nil {
			_ = os.RemoveAll(dir)
			return nil, err
		}
		if after == stamp {
			return &storeCopy{dir: dir, stamp: stamp}, nil
		}
		_ = os.RemoveAll(dir)
		stamp = after
	}
	return nil, fmt.Errorf("%s: %w", filepath.Base(db), errStoreChanging)
}

// reachSidecar makes a folder of the store reachable from the copy: a link
// where the system allows one, or else a copy of its files.
func reachSidecar(ctx context.Context, from, to string) error {
	info, err := os.Stat(from)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if !info.IsDir() {
		return nil
	}
	if os.Symlink(from, to) == nil {
		return nil
	}
	return filepath.WalkDir(from, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(from, path)
		if err != nil {
			return err
		}
		target := filepath.Join(to, rel)
		if d.IsDir() {
			return os.MkdirAll(target, 0o700)
		}
		if !d.Type().IsRegular() {
			return nil
		}
		return copyFile(ctx, path, target)
	})
}

func copyFile(ctx context.Context, from, to string) error {
	in, err := os.Open(from)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.OpenFile(to, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, contextReader{ctx: ctx, r: in}); err != nil {
		_ = out.Close()
		return err
	}
	return out.Close()
}

type contextReader struct {
	ctx context.Context
	r   io.Reader
}

func (c contextReader) Read(p []byte) (int, error) {
	if err := c.ctx.Err(); err != nil {
		return 0, err
	}
	return c.r.Read(p)
}
