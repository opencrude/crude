// Package projectstore owns saved workspace paths, catalog reads and cold storage moves.
package projectstore

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"crude/internal/fileuri"

	"crude/internal/buildinfo"
	"crude/internal/retry"
	"crude/internal/sqlitedriver"
	"crude/workspace/fileio"

	"golang.org/x/sync/semaphore"
)

// ID returns the stable 16-hex workspace folder name for a project
// directory (SHA-256 of the absolute path, first 8 bytes).
func ID(projectDir string) string {
	// Canonicalize to absolute path to avoid hash collisions from
	// relative paths or trailing slashes.
	abs, err := filepath.Abs(projectDir)
	if err != nil {
		abs = projectDir
	}
	return IDFromAbsolute(abs)
}

// IDFromAbsolute identifies an already canonical core path without resolving
// it on the shell's host, which can use a different operating system.
func IDFromAbsolute(root string) string {
	h := sha256.Sum256([]byte(root))
	return fmt.Sprintf("%x", h[:8]) // 16 hex chars
}

// Root returns the base directory for all workspace folders.
// Layout: ~/.crude/workspaces/
func Root() (string, error) {
	home, err := buildinfo.Home()
	if err != nil {
		return "", fmt.Errorf("home dir: %w", err)
	}
	return filepath.Join(home, buildinfo.DataDir(), "workspaces"), nil
}

// Dir returns the dedicated folder for a specific project.
// Layout: ~/.crude/workspaces/<hash>/
// The folder is created if it doesn't exist.
func Dir(projectDir string) (string, error) {
	root, err := Root()
	if err != nil {
		return "", err
	}
	id := ID(projectDir)
	dir := filepath.Join(root, id)
	if err := os.MkdirAll(dir, 0700); err != nil {
		return "", fmt.Errorf("create workspace dir: %w", err)
	}
	return dir, nil
}

// DBPath returns the path to the workspace-level SQLite database.
// Layout: ~/.crude/workspaces/<hash>/workspace.db
func DBPath(projectDir string) (string, error) {
	dir, err := Dir(projectDir)
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, "workspace.db"), nil
}

// LocalHistoryDir returns the external per-workspace history store. It is
// deliberately outside the project tree so snapshots never create repository
// artifacts or trigger project watchers.
func LocalHistoryDir(projectDir string) (string, error) {
	dir, err := Dir(projectDir)
	if err != nil {
		return "", err
	}
	historyDir := filepath.Join(dir, "local-history")
	if err := os.MkdirAll(historyDir, 0o700); err != nil {
		return "", fmt.Errorf("create local history dir: %w", err)
	}
	return historyDir, nil
}

// SessionDir returns the dedicated directory for a single session inside
// a workspace. Layout: ~/.crude/workspaces/<hash>/sessions/<sessionID>/
func SessionDir(projectDir, sessionID string) (string, error) {
	wsDir, err := Dir(projectDir)
	if err != nil {
		return "", err
	}
	dir := filepath.Join(wsDir, "sessions", sessionID)
	if err := os.MkdirAll(dir, 0700); err != nil {
		return "", fmt.Errorf("create session dir: %w", err)
	}
	return dir, nil
}

// SessionDBPath returns the path to a session database inside a workspace.
// Layout: ~/.crude/workspaces/<hash>/sessions/<sessionID>.db
func SessionDBPath(projectDir, sessionID string) (string, error) {
	wsDir, err := Dir(projectDir)
	if err != nil {
		return "", err
	}
	return filepath.Join(wsDir, "sessions", sessionID+".db"), nil
}

// Info describes a known workspace for the launcher selector.
type Info struct {
	ID           string // hash directory name
	ProjectDir   string // absolute project path (best-effort)
	ProjectName  string // display name (basename of project dir); never the raw hash
	DisplayPath  string // display-only path relative to the catalog host's home, when applicable
	SessionCount int
	LastAccessed int64    // unix nano of most recent successful shell attachment, 0 if unknown
	Activity     Activity // optional retained snapshot for detached catalog consumers
}

// ShortPath is for display only. ProjectDir remains the exact path for opening,
// searching, or copying a workspace, including on a different host.
func (info Info) ShortPath() string {
	if info.DisplayPath != "" {
		return info.DisplayPath
	}
	return info.ProjectDir
}

// homeRelativeWorkspacePath runs where the catalog is read, with that host's
// path rules. The profile's data directory is not the user's display home.
func homeRelativeWorkspacePath(path, home string) string {
	if !filepath.IsAbs(path) || !filepath.IsAbs(home) {
		return ""
	}
	rel, err := filepath.Rel(home, path)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return ""
	}
	if rel == "." {
		return "~"
	}
	return "~" + string(filepath.Separator) + rel
}

// DisplayName returns a human-readable label for a workspace row.
// Prefer a stored ProjectName, then the project directory basename. Never
// returns the raw workspace hash id; empty/unknown metadata yields a
// stable placeholder instead.
func DisplayName(info Info) string {
	name := strings.TrimSpace(info.ProjectName)
	if name != "" && name != info.ID {
		return name
	}
	if dir := strings.TrimSpace(info.ProjectDir); dir != "" {
		base := filepath.Base(dir)
		if base != "" && base != "." && base != string(filepath.Separator) {
			return base
		}
	}
	return "unnamed workspace"
}

// ListWorkspaces enumerates all workspace folders under ~/.crude/workspaces/
// and returns their directory names (the hashes). This is used by the app
// layer to present a list of known workspaces for resumption.
func ListWorkspaces() ([]string, error) {
	root, err := Root()
	if err != nil {
		return nil, err
	}
	entries, err := os.ReadDir(root)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}
	var ids []string
	for _, e := range entries {
		if e.IsDir() {
			ids = append(ids, e.Name())
		}
	}
	return ids, nil
}

// ListRecent enumerates available workspaces with display metadata.
func ListRecent() ([]Info, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	return List(ctx)
}

// Only one scan borrows the two SQL workers at a time. A superseding read
// can reuse verified misses even if the previous caller cancelled mid-scan.
var catalogScan = semaphore.NewWeighted(1)

// missingFolders names the saved workspaces whose project folder is gone, by
// workspace ID. catalogScan protects it. Never cache visible rows, counts or
// recency. A file beside the workspaces keeps it for the next core: a computer
// with thousands of them needed nine seconds to open every database again.
var missingFolders missingCatalog

type missingCatalog struct {
	root    string // the folder of the workspaces that folders belongs to
	folders map[string]missingFolder
}

type missingFolder struct {
	Project string `json:"project"`
	// Database is the revision of the database that named the project.
	Database string `json:"database"`
}

// load reads the file of root once. It is a hint: without it, or when it cannot
// be read, List opens the databases.
func (c *missingCatalog) load(root string) {
	if c.root == root {
		return
	}
	*c = missingCatalog{root: root}
	if data, err := os.ReadFile(missingCatalogPath(root)); err == nil && json.Unmarshal(data, &c.folders) != nil {
		c.folders = nil
	}
}

// keep replaces the folders, and the file when they changed.
func (c *missingCatalog) keep(folders map[string]missingFolder) {
	if maps.Equal(c.folders, folders) {
		return
	}
	c.folders = folders
	if data, err := json.Marshal(folders); err == nil {
		_ = fileio.WriteAtomicChecked(missingCatalogPath(c.root), data, 0600, nil)
	}
}

func missingCatalogPath(root string) string {
	return filepath.Join(filepath.Dir(root), "missing-workspaces.json")
}

// stillMissing reports whether the workspace id at path is the one that the
// record describes. The id is a digest of the project path, so a damaged or
// foreign record cannot hide another project.
func (m missingFolder) stillMissing(id, path string) bool {
	if ID(m.Project) != id {
		return false
	}
	if _, err := os.Stat(m.Project); !os.IsNotExist(err) {
		return false
	}
	db, err := os.Stat(path)
	if err != nil || !fileio.FileVersionMatches(path, db, m.Database) {
		return false
	}
	// Committed changes can be in the WAL without touching the main file.
	wal, err := os.Stat(path + "-wal")
	return os.IsNotExist(err) || err == nil && wal.Size() == 0
}

// databaseRevision identifies the database at path for a later scan.
func databaseRevision(path string) (os.FileInfo, string) {
	info, err := os.Stat(path)
	if err != nil {
		return nil, ""
	}
	revision, err := fileio.FileChangeVersion(path, info)
	if err != nil {
		return nil, ""
	}
	return info, revision
}

// List is the cancelable catalog read shared by shell
// home, workspace navigation and the core resource lane.
func List(ctx context.Context) ([]Info, error) {
	if err := catalogScan.Acquire(ctx, 1); err != nil {
		return nil, err
	}
	defer catalogScan.Release(1)
	ids, err := ListWorkspaces()
	if err != nil {
		return nil, err
	}
	root, err := Root()
	if err != nil {
		return nil, err
	}
	if len(ids) == 0 {
		return nil, nil
	}
	missingFolders.load(root)
	// Recheck the actual project path on every refresh. A restored folder
	// goes through the normal SQL reader immediately, as does a replaced DB.
	next := make(map[string]missingFolder, min(len(ids), len(missingFolders.folders)))
	pending := ids[:0]
	for _, id := range ids {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		path := filepath.Join(root, id, "workspace.db")
		if hint, ok := missingFolders.folders[id]; ok && hint.stillMissing(id, path) {
			next[id] = hint
			continue
		}
		pending = append(pending, id)
	}
	ids = pending
	defer func() { missingFolders.keep(next) }() // also what a canceled scan found
	type workspaceResult struct {
		id   string
		info *Info
		db   string // the revision that info came from, or empty
	}
	jobs := make(chan string)
	results := make(chan workspaceResult, len(ids))
	// SQLite schema loading is CPU-bound. Twenty-four simultaneous opens made
	// every healthy database miss the unchanged 150 ms bound under -race (and
	// caused a second wave of light reads), publishing an empty catalog.
	workerCount := min(2, len(ids))
	var workers sync.WaitGroup
	workers.Add(workerCount)
	for range workerCount {
		go func() {
			defer workers.Done()
			for id := range jobs {
				if ctx.Err() != nil {
					return
				}
				dbPath := filepath.Join(root, id, "workspace.db")
				before, revision := databaseRevision(dbPath)
				info := ReadInfo(ctx, dbPath, 150*time.Millisecond)
				if info != nil && !fileio.FileVersionMatches(dbPath, before, revision) {
					revision = ""
				}
				select {
				case results <- workspaceResult{id: id, info: info, db: revision}:
				case <-ctx.Done():
					return
				}
			}
		}()
	}
	go func() {
		defer func() { close(jobs); workers.Wait(); close(results) }()
		for _, id := range ids {
			select {
			case jobs <- id:
			case <-ctx.Done():
				return
			}
		}
	}()

	displayHome, _ := os.UserHomeDir()
	byPath := make(map[string]Info, len(ids))
	for result := range results {
		if ctx.Err() != nil {
			continue
		}
		info := Info{ID: result.id}
		if result.info != nil {
			info = *result.info
			info.ID = result.id
		}
		projectDir := CanonicalPath(info.ProjectDir)
		if projectDir == "" {
			continue
		}
		stat, statErr := os.Stat(projectDir)
		if statErr != nil || !stat.IsDir() {
			// Recent workspaces are actionable resources, not tombstones. Keep
			// their DBs on disk for recovery but omit paths that no longer exist.
			if os.IsNotExist(statErr) && result.db != "" && ID(projectDir) == result.id {
				next[result.id] = missingFolder{projectDir, result.db}
			}
			continue
		}
		info.ProjectDir = projectDir
		info.ProjectName = DisplayName(info)
		info.DisplayPath = homeRelativeWorkspacePath(projectDir, displayHome)
		if existing, ok := byPath[projectDir]; !ok || info.LastAccessed > existing.LastAccessed {
			byPath[projectDir] = info
		}
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	infos := make([]Info, 0, len(byPath))
	for _, info := range byPath {
		infos = append(infos, info)
	}
	sort.SliceStable(infos, func(i, j int) bool {
		if infos[i].LastAccessed != infos[j].LastAccessed {
			return infos[i].LastAccessed > infos[j].LastAccessed
		}
		if infos[i].ProjectName != infos[j].ProjectName {
			return infos[i].ProjectName < infos[j].ProjectName
		}
		return infos[i].ProjectDir < infos[j].ProjectDir
	})
	return infos, nil
}

// ReadInfo gives each SQL query a deadline and joins its handle
// before returning. A timed-out outer read must not leave a detached SQLite
// opener creating WAL/SHM files after workspace shutdown or storage deletion.
// Cancellation bounds cooperative queries; it is not a hard OS-syscall timeout.
func ReadInfo(parent context.Context, dbPath string, limit time.Duration) *Info {
	ctx, cancel := context.WithTimeout(parent, limit)
	info := readWorkspaceMeta(ctx, dbPath)
	timedOut := ctx.Err() != nil
	cancel()
	if info != nil || !timedOut || parent.Err() != nil {
		return info
	}
	// Retry once, only after the first reader has closed all of its
	// resources and released its lease. The retry reads the same row: the
	// session count costs almost nothing next to opening the database, and a
	// retry without it showed known projects with no sessions under load.
	retryCtx, stop := context.WithTimeout(parent, limit)
	defer stop()
	return readWorkspaceMeta(retryCtx, dbPath)
}

// readWorkspaceMeta opens a workspace.db read-only and extracts project info.
// It must not migrate or otherwise write; listing known workspaces from the
// launcher must not mutate ~/.crude (including other projects' DBs).
// All queries are context-bound so a stalled read can be cancelled (which
// also releases the file handle; see readWorkspaceMetaBounded).
func readWorkspaceMeta(ctx context.Context, dbPath string) *Info {
	unlock, err := lockWorkspaceStorage(ctx, false)
	if err != nil {
		return nil
	}
	defer unlock()
	return readWorkspaceMetaUnlocked(ctx, dbPath)
}

func readWorkspaceMetaUnlocked(ctx context.Context, dbPath string) *Info {
	if _, err := os.Stat(dbPath); err != nil {
		return nil
	}
	// Short busy timeout + read-only: a live IDE holding the WAL must not stall
	// the launcher (or unit tests) for the default 5s sessiondb busy wait.
	// Avoid immutable=1 so recent WAL-backed project_dir writes remain visible.
	// Escape filesystem delimiters before adding SQLite's options. A literal
	// '#' or '?' in CRUDE_HOME belongs to the path, not a URI fragment/query.
	dsn := fileuri.SQLiteDSN(dbPath, "mode=ro&_pragma=busy_timeout(1)")
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil
	}
	db.SetMaxOpenConns(1)
	defer db.Close()

	info := &Info{}
	var accessed string
	// One statement owns one consistent metadata/count observation and releases
	// its rows before returning. No second query can wait on our one connection.
	if err := workspaceMetaRow(ctx, db, `SELECT
		COALESCE((SELECT value FROM workspace_metadata WHERE key = 'project_dir'), ''),
		COALESCE((SELECT value FROM workspace_metadata WHERE key = 'last_accessed_at'), ''),
		(SELECT COUNT(*) FROM workspace_sessions WHERE db_missing = 0)
	`, &info.ProjectDir, &accessed, &info.SessionCount); err != nil || info.ProjectDir == "" {
		return nil
	}
	info.LastAccessed, _ = strconv.ParseInt(accessed, 10, 64)
	info.ProjectName = DisplayName(*info)
	return info
}

// A read-only query is safe to retry on positive SQLite lock evidence. A one-ms
// engine busy timeout alone made transient schema/WAL locks erase known projects
// from the catalog. Keep the original query deadline and same owned handle;
// neither extend the budget nor spin/reopen databases while a writer is active.
func workspaceMetaRow(ctx context.Context, db *sql.DB, query string, dest ...any) error {
	for attempt := 1; ; attempt++ {
		err := db.QueryRowContext(ctx, query).Scan(dest...)
		code, ok := sqlitedriver.ErrorCode(err)
		if !ok || code&0xff != 5 && code&0xff != 6 {
			return err
		}
		if err := retry.Wait(ctx, retry.Exponential(attempt, 2*time.Millisecond, 10*time.Millisecond)); err != nil {
			return err
		}
	}
}

// CanonicalPath normalizes a path without resolving or following symlinks.
func CanonicalPath(p string) string {
	if p == "" {
		return ""
	}
	abs, err := filepath.Abs(p)
	if err != nil {
		return filepath.Clean(p)
	}
	return filepath.Clean(abs)
}
