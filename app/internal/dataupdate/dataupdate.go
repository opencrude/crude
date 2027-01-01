// Package dataupdate surveys and upgrades saved databases before core startup.
package dataupdate

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/shirou/gopsutil/v4/disk"

	"crude/core/coreprotocol"
	"crude/internal/buildinfo"
	"crude/internal/damagedsession"
	"crude/internal/dataformat"
	"crude/internal/fileuri"
	"crude/internal/sqlitedriver"
)

// Store is one kind of saved database and every place under the data
// folder where Crude keeps it, including deleted workspaces that can be
// restored. Each format owns its versions and steps; this list owns where the
// files are.
type Store struct {
	Session  bool   // standalone session and subagent databases only
	Name     string // user words
	Format   dataformat.Format
	Patterns []string
	Lock     func(path string) (func() error, error)
	// Files replaces Format for records that are plain files.
	Files *FileFormat
}

// FileFormat versions records that are plain files, one record in a file.
type FileFormat struct {
	Current int
	// Version reads the version of one record. A file it cannot read stays as
	// it is: its owner reports a damaged record where the user can act on it.
	Version func(path string) (int, error)
	// Update takes one record to Current and puts the record as it was in
	// backup. A failure leaves the old record.
	Update func(ctx context.Context, path, backup string, progress func(fraction float64)) error
}

func (s Store) current() int {
	if s.Files != nil {
		return s.Files.Current
	}
	return s.Format.Current
}

func (s Store) pending(found dataformat.Inspection) bool {
	if s.Files != nil {
		return found.Version < s.Files.Current
	}
	return found.Pending(s.Format)
}

// dataFile is one database the survey found.
type dataFile struct {
	store int
	path  string
	rel   string
	size  int64
	found dataformat.Inspection
	err   error
}

// steps reports whether the file needs update steps (and a backup first), not
// only its version stamp.
func (f dataFile) steps(stores []Store) bool {
	return f.found.Version >= 1 && f.found.Version < stores[f.store].current()
}

func openDataFile(path string, readOnly bool) (*sql.DB, error) {
	options := "_pragma=busy_timeout(5000)&_pragma=foreign_keys(ON)"
	if readOnly {
		options = "mode=ro&" + options
	} else {
		options = "mode=rw&" + options
	}
	db, err := sql.Open("sqlite", fileuri.SQLiteDSN(path, options))
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	return db, nil
}

// surveyData reads the format of every database under dataDir without
// changing any of them.
func surveyData(ctx context.Context, dataDir string, stores []Store) ([]dataFile, error) {
	var files []dataFile
	realRoot, err := filepath.EvalSymlinks(dataDir)
	if os.IsNotExist(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	for index, store := range stores {
		for _, pattern := range store.Patterns {
			matches, err := filepath.Glob(filepath.Join(dataDir, filepath.FromSlash(pattern)))
			if err != nil {
				return nil, err
			}
			for _, path := range matches {
				rel, err := filepath.Rel(dataDir, path)
				if err != nil {
					return nil, err
				}
				f := dataFile{store: index, path: path, rel: filepath.ToSlash(rel)}
				info, err := os.Lstat(path)
				if err != nil {
					f.err = err
				} else if !info.Mode().IsRegular() {
					f.err = errors.New("not a regular database file")
				} else if real, err := filepath.EvalSymlinks(path); err != nil || real != filepath.Join(realRoot, rel) {
					f.err = errors.New("the database path contains a link")
				} else {
					f.size = info.Size()
				}
				files = append(files, f)
			}
		}
	}
	sort.Slice(files, func(i, j int) bool {
		if files[i].store != files[j].store {
			return files[i].store < files[j].store
		}
		return files[i].rel < files[j].rel
	})
	// Reading a header is fast but the folder can hold thousands of databases.
	work := make(chan int)
	var workers sync.WaitGroup
	for range runtime.NumCPU() {
		workers.Go(func() {
			for i := range work {
				f := &files[i]
				if f.err != nil {
					continue
				}
				if files := stores[f.store].Files; files != nil {
					var err error
					if f.found.Version, err = files.Version(f.path); err != nil {
						f.found.Empty = true // nothing to update
					}
					f.found.Stamped = true
					continue
				}
				db, err := openDataFile(f.path, true)
				if err == nil {
					f.found, err = stores[f.store].Format.Inspect(ctx, db)
					if err == nil && f.found.Pending(stores[f.store].Format) {
						err = db.QueryRowContext(ctx, `SELECT p.page_count * s.page_size FROM pragma_page_count p, pragma_page_size s`).Scan(&f.size)
					}
					err = errors.Join(err, db.Close())
				}
				f.err = err
			}
		})
	}
	for i := range files {
		if ctx.Err() != nil {
			break
		}
		work <- i
	}
	close(work)
	workers.Wait()
	return files, ctx.Err()
}

// dataUpdatePlan is what one update run does.
type dataUpdatePlan struct {
	damage       damagedsession.Set
	damagedFiles []dataFile
	work         []dataFile // files to update, in order
	newer        []dataFile
	unreadable   []dataFile
	unsupported  []dataFile
	backupBytes  int64
	largest      int64
}

func corruptDatabase(err error) bool {
	const (
		sqliteCorrupt = 11
		sqliteNotADB  = 26
	)
	code, ok := sqlitedriver.ErrorCode(err)
	return ok && (code&0xff == sqliteCorrupt || code&0xff == sqliteNotADB)
}

func planDataUpdate(files []dataFile, stores []Store) dataUpdatePlan {
	var plan dataUpdatePlan
	// Classify all families before offering any member for migration. Only
	// positive SQLite damage or an empty session is local. Access and I/O
	// errors, links, newer versions and unknown schemas still stop admission.
	for _, f := range files {
		if stores[f.store].Session && ((f.err == nil && f.found.Empty) || corruptDatabase(f.err)) {
			plan.damagedFiles = append(plan.damagedFiles, f)
			plan.damage.Add(f.path)
		}
	}
	for _, f := range files {
		store := stores[f.store]
		switch {
		case f.err != nil && store.Session && corruptDatabase(f.err):
			continue
		case f.err != nil:
			plan.unreadable = append(plan.unreadable, f)
		case f.found.Version > store.current():
			plan.newer = append(plan.newer, f)
		case f.found.Empty:
		case f.found.Version < 1:
			plan.unsupported = append(plan.unsupported, f)
		case store.Session && plan.damage.Contains(f.path):
			continue
		case store.pending(f.found):
			plan.work = append(plan.work, f)
			plan.backupBytes += f.size
			plan.largest = max(plan.largest, f.size)
		}
	}
	return plan
}

// dataUpdateWeight is the progress weight of one file: its backup and its
// update for files with steps, a small constant for a version stamp.
func dataUpdateWeight(f dataFile, stores []Store) int64 {
	if f.steps(stores) {
		return 2*f.size + 1
	}
	return 4 << 10
}

func problemDetail(err error) string {
	text := strings.TrimSpace(err.Error())
	if line, _, found := strings.Cut(text, "\n"); found {
		text = line
	}
	if len(text) > 240 {
		text = text[:240] + "…"
	}
	return text
}

// Progress is the startup owner's handshake. It supplies user cancellation and
// retry without giving this worker access to listeners or the runtime.
type Progress interface {
	Publish(coreprotocol.DataUpdate, bool)
	Retry() <-chan struct{}
	Stopped() <-chan struct{}
	IdleFor() time.Duration
}

// Runner runs the data update of one core start.
type Runner struct {
	Damage   damagedsession.Set // output of the last successful survey
	DataDir  string
	Stores   []Store
	Progress Progress
	Log      func(level, msg string, pairs ...any)
	Theme    string
	NerdFont *bool // the font choice of the person
	// Grace bounds how long a refusal waits for a shell that shows it.
	Grace time.Duration
	// FreeSpace reports the free bytes of the disk that holds a path.
	FreeSpace func(ctx context.Context, path string) (int64, error)
	// Show starts to answer shells with the update's progress. A core with
	// nothing to update never calls it, so its shells connect as usual.
	Show func()
}

func (r *Runner) showUpdate() {
	if r.Show != nil {
		r.Show()
	}
}

func diskFreeSpace(ctx context.Context, path string) (int64, error) {
	usage, err := disk.UsageWithContext(ctx, path)
	if err != nil {
		return 0, err
	}
	return int64(usage.Free), nil
}

// ErrNewer means the core must refuse startup without changing saved data.
var ErrNewer = errors.New("saved data comes from a newer Crude")

// Run updates every database that needs it and returns the final status. It
// returns ErrNewer, without changing anything, when a database comes from
// a newer Crude.
func (r *Runner) Run(ctx context.Context) (coreprotocol.DataUpdate, error) {
	status := coreprotocol.DataUpdate{Phase: coreprotocol.DataUpdateChecking, Version: buildinfo.Version, Theme: r.Theme, NerdFont: r.NerdFont}
	r.Progress.Publish(status, false)
	for {
		files, err := surveyData(ctx, r.DataDir, r.Stores)
		if err != nil {
			return status, err
		}
		plan := planDataUpdate(files, r.Stores)
		if len(plan.newer) > 0 {
			status.Phase, status.Final = coreprotocol.DataUpdateNewer, true
			status.Newer = nil
			for _, f := range plan.newer {
				r.Log("WARN", "newer_data_file", "file", f.rel, "version", f.found.Version)
				if len(status.Newer) != 0 {
					continue
				}
				status.Newer = append(status.Newer, coreprotocol.DataUpdateProblem{Path: f.rel,
					Detail: fmt.Sprintf("format %d; this Crude reads format %d", f.found.Version, r.Stores[f.store].current())})
			}
			r.Log("WARN", "newer_data", "files", len(plan.newer), "first", plan.newer[0].rel)
			r.Progress.Publish(status, false)
			r.showUpdate()
			r.waitForShells(ctx)
			return status, ErrNewer
		}
		if len(plan.unsupported)+len(plan.unreadable) > 0 {
			for _, f := range plan.unsupported {
				r.problem(&status, f, "Crude does not recognize this database format.")
			}
			for _, f := range plan.unreadable {
				r.problem(&status, f, problemDetail(f.err))
			}
			return r.block(ctx, status)
		}
		if plan.backupBytes > 0 {
			needed := plan.backupBytes + plan.largest
			freeSpace := r.FreeSpace
			if freeSpace == nil {
				freeSpace = diskFreeSpace
			}
			free, err := freeSpace(ctx, r.DataDir)
			if err != nil {
				return status, fmt.Errorf("check space for the backup: %w", err)
			}
			if free < needed {
				status.Phase, status.Needed, status.Free = coreprotocol.DataUpdateNoSpace, needed, free
				r.Log("WARN", "data_update_no_space", "needed", needed, "free", free)
				r.Progress.Publish(status, false)
				r.showUpdate()
				select {
				case <-ctx.Done():
					return status, ctx.Err()
				case <-r.Progress.Stopped():
					return status, context.Canceled
				case <-r.Progress.Retry():
					status.Needed, status.Free = 0, 0
					continue
				}
			}
		}
		r.Damage = plan.damage
		for _, f := range plan.damagedFiles {
			detail := "empty session database"
			if f.err != nil {
				detail = problemDetail(f.err)
			}
			r.Log("WARN", "damaged_session", "file", f.rel, "error", detail)
		}
		return r.apply(ctx, status, plan)
	}
}

func (r *Runner) apply(ctx context.Context, status coreprotocol.DataUpdate, plan dataUpdatePlan) (coreprotocol.DataUpdate, error) {
	status.Phase, status.Files = coreprotocol.DataUpdateUpdating, len(plan.work)
	status.Stores = make([]coreprotocol.DataUpdateStore, len(r.Stores))
	for i, store := range r.Stores {
		status.Stores[i].Name = store.Name
	}
	for _, f := range plan.work {
		status.Total += dataUpdateWeight(f, r.Stores)
		status.Stores[f.store].Files++
	}
	backupDir := ""
	if plan.backupBytes > 0 {
		parent := filepath.Join(r.DataDir, "backups")
		if err := os.MkdirAll(parent, 0700); err != nil {
			return status, err
		}
		if info, err := os.Lstat(parent); err != nil || !info.IsDir() {
			return status, errors.New("the backup folder is not a directory")
		}
		var err error
		backupDir, err = os.MkdirTemp(parent, "update-"+time.Now().Format("20060102-150405")+"-")
		if err != nil {
			return status, err
		}
		status.Backup = backupDir
	}
	if len(plan.work) > 0 {
		r.Log("INFO", "data_update_start", "files", len(plan.work), "bytes", plan.backupBytes, "backup", backupDir)
		r.Progress.Publish(status, true)
		r.showUpdate()
	}
	var published time.Time
	publish := func(force bool) {
		if force || time.Since(published) >= 50*time.Millisecond {
			published = time.Now()
			r.Progress.Publish(status, true)
		}
	}
	for _, f := range plan.work {
		if err := ctx.Err(); err != nil {
			return status, err
		}
		select {
		case <-r.Progress.Stopped():
			return status, context.Canceled
		default:
		}
		store := r.Stores[f.store]
		status.Step = store.Name
		base, weight := status.Done, dataUpdateWeight(f, r.Stores)
		publish(true)
		err := r.updateFile(ctx, f, backupDir, func(done int64) {
			status.Done = base + min(done, weight)
			publish(false)
		})
		status.Done, status.FilesDone = base+weight, status.FilesDone+1
		if err != nil {
			if ctx.Err() != nil {
				return status, ctx.Err()
			}
			status.Stores[f.store].Failed++
			r.problem(&status, f, problemDetail(err))
			return r.block(ctx, status)
		} else {
			status.Stores[f.store].Done++
		}
		publish(true)
	}
	status.Phase, status.Step, status.Final = coreprotocol.DataUpdateFinished, "", true
	if len(plan.work) > 0 {
		r.Log("INFO", "data_update_done", "files", len(plan.work), "problems", len(status.Problems))
	}
	r.Progress.Publish(status, false)
	return status, nil
}

// Send the first actionable path. Log every path locally, so the handshake
// never grows with the number of damaged databases.
func (r *Runner) problem(s *coreprotocol.DataUpdate, f dataFile, detail string) {
	r.Log("WARN", "data_update_failed", "file", f.rel, "error", detail)
	if len(s.Problems) == 0 {
		s.Problems = []coreprotocol.DataUpdateProblem{{Path: f.rel, Detail: detail}}
	}
}
func (r *Runner) block(ctx context.Context, s coreprotocol.DataUpdate) (coreprotocol.DataUpdate, error) {
	s.Phase, s.Final = coreprotocol.DataUpdateBlocked, true
	r.Progress.Publish(s, false)
	r.showUpdate()
	r.waitForShells(ctx)
	return s, fmt.Errorf("data update stopped: %s: %s", s.Problems[0].Path, s.Problems[0].Detail)
}

// updateFile backs up one database when it needs steps, then updates it in
// one transaction. A failure leaves the database as it was.
func (r *Runner) updateFile(ctx context.Context, f dataFile, backupDir string, progress func(done int64)) (err error) {
	if lock := r.Stores[f.store].Lock; lock != nil {
		unlock, lockErr := lock(f.path)
		if lockErr != nil {
			return lockErr
		}
		defer func() { err = errors.Join(err, unlock()) }()
	}
	backup := filepath.Join(backupDir, filepath.FromSlash(f.rel))
	report := func(fraction float64) { progress(int64(fraction * float64(dataUpdateWeight(f, r.Stores)))) }
	if files := r.Stores[f.store].Files; files != nil {
		return files.Update(ctx, f.path, backup, report)
	}
	db, err := openDataFile(f.path, false)
	if err != nil {
		return err
	}
	defer func() { _ = db.Close() }()
	_, err = r.Stores[f.store].Format.Update(ctx, db, f.path, backup, report)
	return err
}

// waitForShells keeps a refusal visible until no shell has shown it for the
// grace period, or until a stop.
func (r *Runner) waitForShells(ctx context.Context) {
	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-r.Progress.Stopped():
			return
		case <-ticker.C:
			if r.Progress.IdleFor() >= r.Grace {
				return
			}
		}
	}
}
