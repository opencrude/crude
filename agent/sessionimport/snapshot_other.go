//go:build !js

package sessionimport

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"sync"
	"time"

	"crude/internal/buildinfo"
	"crude/internal/fileuri"
)

// storeView is a private view of an agent's SQLite store. SQLite can write to
// a database that a reader only queries: it replays the write-ahead log into
// the file and creates the -shm file. So Crude never opens another agent's
// database at its own path. The view has its own copy of the log, and the
// database itself either as a second name of the same file, which the readers
// open read-only, or as a whole copy (shareFile). A database of an agent can
// have many gigabytes: copying it took longer than reading it.
type storeView struct {
	db    string // the agent's database
	dir   string
	stamp string
	// shared says that the view has the file of the database, and state is its
	// revision when the log was copied.
	shared bool
	state  string
	// open keeps the index that SQLite makes of the log. Without it, each
	// reader read the whole log again.
	open  *sql.DB
	users int
	gone  chan struct{}
}

// viewSlot holds the one view of a database. SQLite keeps one index of the log
// for a file in a process, so two views of a shared file would mix their logs.
type viewSlot struct {
	turn chan struct{} // held while a view is chosen or made
	view *storeView
	rest time.Time // when a listing can copy the whole database again
}

// views are the slots by the path of the database. Its lock also covers the
// users of every view.
var views = struct {
	sync.Mutex
	byFile map[string]*viewSlot
}{byFile: make(map[string]*viewSlot)}

const (
	// viewAttempts is how many times a view is made again when the agent wrote
	// to its database meanwhile.
	viewAttempts = 3
	// clockStep is more than one step of the clock that stamps files. A second
	// write in the same step leaves the time as it is.
	clockStep = 50 * time.Millisecond
	// headSize covers the version numbers of a database and the header of a
	// write-ahead log. SQLite gives the log new salts when it starts again.
	headSize = 32
	// viewWait bounds the wait for a reader of an earlier state.
	viewWait = 5 * time.Second
	// copyRest is how many times longer than a whole copy a listing waits
	// before the next one. An agent that works changes its database all the
	// time.
	copyRest = 20
)

// errStoreChanging reports a store that changed during every attempt.
var errStoreChanging = errors.New("the agent is writing to this store; try again when it is done")

// viewStore opens the view of a root of a store: a private one of a SQLite
// store, or the root itself of a store of files. Its user calls release.
func viewStore(ctx context.Context, spec ReaderSpec, root string) (*storeView, error) {
	if spec.Store == "" {
		return &storeView{dir: root}, nil
	}
	// SQLite follows a link to the database and finds the log beside the file.
	db, err := filepath.EvalSymlinks(filepath.Join(root, spec.Store))
	if err != nil {
		return nil, err
	}
	views.Lock()
	slot := views.byFile[db]
	if slot == nil {
		slot = &viewSlot{turn: make(chan struct{}, 1)}
		views.byFile[db] = slot
	}
	views.Unlock()
	select {
	case slot.turn <- struct{}{}:
		defer func() { <-slot.turn }()
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	v := slot.view
	if v == nil || !v.use() {
		if err := v.end(ctx); err != nil {
			return nil, err
		}
		slot.view = nil
		began := time.Now()
		if v, err = makeView(ctx, spec, root, db); err != nil {
			return nil, err
		}
		slot.view = v
		if !v.shared {
			views.Lock()
			slot.rest = time.Now().Add(copyRest * time.Since(began))
			views.Unlock()
		}
	}
	return v, nil
}

// copiesRest reports a database that a listing copied a short time ago.
func copiesRest(db string) bool {
	if file, err := filepath.EvalSymlinks(db); err == nil {
		db = file
	}
	views.Lock()
	defer views.Unlock()
	slot := views.byFile[db]
	return slot != nil && time.Now().Before(slot.rest)
}

// use adds a user when the view is good for one more: another reader has it
// open now, or the store did not change since.
func (v *storeView) use() bool {
	views.Lock()
	users := v.users
	if users > 0 {
		v.users++
	}
	views.Unlock()
	if users > 0 {
		if v.steady() == nil {
			return true
		}
		v.release()
		return false
	}
	if stamp, err := storeStamp(v.db); v.removed() || err != nil || stamp != v.stamp {
		return false
	}
	views.Lock()
	v.users++
	views.Unlock()
	return true
}

func (v *storeView) removed() bool {
	select {
	case <-v.gone:
		return true
	default:
		return false
	}
}

// end removes a view before another one of the same database is made. Readers
// of a state that is over stop at their next session.
func (v *storeView) end(ctx context.Context) error {
	if v == nil {
		return nil
	}
	views.Lock()
	if v.users == 0 {
		v.remove()
	}
	views.Unlock()
	select {
	case <-v.gone:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	case <-time.After(viewWait):
		return errStoreChanging
	}
}

// release ends one use. A whole copy of the database stays until the database
// changes; the other views cost only their log.
func (v *storeView) release() {
	views.Lock()
	defer views.Unlock()
	v.users--
	if v.users == 0 && v.shared {
		v.remove()
	}
}

// remove deletes the view. The caller holds the lock of views, or made the view
// and did not publish it.
func (v *storeView) remove() {
	if v.removed() {
		return
	}
	if v.open != nil {
		_ = v.open.Close()
	}
	_ = os.RemoveAll(v.dir)
	close(v.gone)
}

// steady reports errStoreChanging when what was read from the view can be a mix
// of two states.
func (v *storeView) steady() error {
	if !v.shared {
		return nil
	}
	if state, _, err := databaseState(v.db); err != nil || state != v.state {
		return errStoreChanging
	}
	return nil
}

// databaseState identifies the state of a database file without its log.
func databaseState(db string) (string, time.Time, error) {
	info, err := os.Stat(db)
	if err != nil {
		return "", time.Time{}, err
	}
	return strconv.FormatInt(info.Size(), 10) + ":" + strconv.FormatInt(info.ModTime().UnixNano(), 10), info.ModTime(), nil
}

// storeStamp identifies the state of a database and its log by their sizes
// and times.
func storeStamp(db string) (string, error) {
	stamp, _, err := databaseState(db)
	if err != nil {
		return "", err
	}
	if log, _, err := databaseState(db + "-wal"); err == nil {
		stamp += "/" + log
	} else if !errors.Is(err, fs.ErrNotExist) {
		return "", err
	}
	return stamp, nil
}

func makeView(ctx context.Context, spec ReaderSpec, root, db string) (*storeView, error) {
	base, err := viewFolder()
	if err != nil {
		return nil, err
	}
	for range viewAttempts {
		stamp, err := storeStamp(db)
		if err != nil {
			return nil, err
		}
		dir, err := os.MkdirTemp(base, "store-*")
		if err != nil {
			return nil, err
		}
		v := &storeView{db: db, dir: dir, stamp: stamp, users: 1, gone: make(chan struct{})}
		err = v.fill(ctx, filepath.Join(dir, spec.Store))
		for _, name := range spec.Sidecars {
			if err == nil {
				err = reachSidecar(ctx, filepath.Join(root, name), filepath.Join(dir, name))
			}
		}
		if err == nil {
			v.index(ctx, filepath.Join(dir, spec.Store))
			return v, nil
		}
		v.remove()
		if !errors.Is(err, errStoreChanging) {
			return nil, err
		}
	}
	return nil, fmt.Errorf("%s: %w", filepath.Base(db), errStoreChanging)
}

// fill makes the database and its log in the view. The log is valid with the
// database that it was written for: the database must stay the same until the
// log is copied, and the log must not start again. New records at its end do
// no harm, since SQLite reads only whole transactions.
func (v *storeView) fill(ctx context.Context, target string) error {
	db := v.db
	before, written, err := databaseState(db)
	if err != nil {
		return err
	}
	if age := time.Since(written); age >= 0 && age < clockStep {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(clockStep):
		}
		if before, _, err = databaseState(db); err != nil {
			return err
		}
	}
	if shareFile(db, target) {
		v.shared, v.state = true, before
	} else if err := copyFile(ctx, db, target); err != nil {
		return err
	}
	if err := copyLog(ctx, db+"-wal", target+"-wal"); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	after, _, err := databaseState(db)
	if err != nil {
		return err
	}
	if after != before {
		return errStoreChanging
	}
	return nil
}

// index opens the view with the driver of the readers. They report a database
// that cannot be opened.
func (v *storeView) index(ctx context.Context, db string) {
	open, err := sql.Open("sqlite3", fileuri.SQLiteDSN(db, "mode=ro"))
	if err != nil {
		return
	}
	open.SetMaxOpenConns(1)
	var tables int
	if err := open.QueryRowContext(ctx, "SELECT count(*) FROM sqlite_schema").Scan(&tables); err != nil {
		_ = open.Close()
		return
	}
	v.open = open
}

// shareFile gives a database a second name. Only a database with a write-ahead
// log is shared, since its readers never make the agent wait. Windows updates
// the time of an open file late, so a change could stay unseen there.
func shareFile(from, to string) bool {
	return runtime.GOOS != "windows" && keepsLog(from) && os.Link(from, to) == nil
}

// keepsLog reads the version numbers in the header of a database: 2 is the
// write-ahead log.
func keepsLog(db string) bool {
	head, err := readHead(db)
	return err == nil && len(head) == headSize && head[18] == 2 && head[19] == 2
}

// copyLog copies a write-ahead log, or reports errStoreChanging when SQLite
// started the log again during the copy.
func copyLog(ctx context.Context, from, to string) error {
	if err := copyFile(ctx, from, to); err != nil {
		return err
	}
	if !sameLog(from, to) {
		return errStoreChanging
	}
	return nil
}

// sameLog reports whether a copy has the records of the log that is there now.
func sameLog(log, copied string) bool {
	now, err := readHead(log)
	if err != nil {
		return false // the agent removed it
	}
	then, err := readHead(copied)
	return err == nil && bytes.Equal(now, then)
}

func readHead(path string) ([]byte, error) {
	file, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer file.Close()
	return io.ReadAll(io.LimitReader(file, headSize))
}

// viewFolder is where the views are: with Crude's own data, since a temporary
// folder can be in memory or on another disk. The first use removes what a
// process that was killed left there.
func viewFolder() (string, error) {
	home, err := buildinfo.Home()
	if err != nil {
		return "", err
	}
	dir := filepath.Join(home, buildinfo.DataDir(), "store-views")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", err
	}
	clearOnce.Do(func() {
		clearOld(filepath.Join(dir, "store-*"))
		// Until 0.9.30 whole copies stayed in the temporary folder.
		clearOld(filepath.Join(os.TempDir(), "crude-import-*"))
	})
	return dir, nil
}

var (
	clearOnce sync.Once
	started   = time.Now()
)

// clearOld removes the folders from before this process.
func clearOld(pattern string) {
	folders, _ := filepath.Glob(pattern)
	for _, folder := range folders {
		if info, err := os.Lstat(folder); err == nil && info.IsDir() && info.ModTime().Before(started) {
			_ = os.RemoveAll(folder)
		}
	}
}

// reachSidecar makes a folder of the store reachable from the view: a link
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
	info, err := in.Stat()
	if err != nil {
		return err
	}
	out, err := os.OpenFile(to, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, contextReader{ctx: ctx, r: in}); err != nil {
		_ = out.Close()
		return err
	}
	if err := out.Close(); err != nil {
		return err
	}
	// Some readers date a session by its database.
	return os.Chtimes(to, info.ModTime(), info.ModTime())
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
