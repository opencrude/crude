//go:build !js

package sessionimport

import (
	"bufio"
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"slices"
	"sort"
	"strings"
	"syscall"
	"time"

	"go.kenn.io/agentsview/parser"
)

// Refresh scans only on request. Overlapping callers join the active scan;
// a waiter can cancel independently or retry if the first caller leaves.
func (i *Index) Refresh(ctx context.Context, c *Catalog) (RefreshResult, error) {
	roots := c.indexRoots()
	for {
		if err := ctx.Err(); err != nil {
			return RefreshResult{}, err
		}
		i.mu.Lock()
		run := i.running
		if run != nil {
			i.mu.Unlock()
			select {
			case <-ctx.Done():
				return RefreshResult{}, ctx.Err()
			case <-run.done:
				if !reflect.DeepEqual(run.roots, roots) || errors.Is(run.err, context.Canceled) || errors.Is(run.err, context.DeadlineExceeded) {
					continue
				}
				return run.result, run.err
			}
		}
		run = &refreshRun{roots: roots, done: make(chan struct{})}
		i.running = run
		i.mu.Unlock()
		run.result, run.err = i.scan(ctx, roots)
		i.mu.Lock()
		i.running = nil
		close(run.done)
		i.mu.Unlock()
		return run.result, run.err
	}
}

type indexScan struct {
	unreadable []failedPath
	updates    []Entry
	ctx        context.Context
	previous   *indexSnapshot
	old        map[string]*Entry
	byStore    map[string][]*Entry
	page       Page
	result     RefreshResult
	stamps     map[string]string
	folders    map[string]string
}

func (i *Index) scan(ctx context.Context, roots []*indexRoot) (RefreshResult, error) {
	prior := i.snapshot()
	s := &indexScan{ctx: ctx, previous: prior, old: make(map[string]*Entry, len(prior.page.Entries)), byStore: make(map[string][]*Entry), stamps: map[string]string{}, folders: map[string]string{}}
	s.page.Entries = make([]Entry, 0, len(prior.page.Entries))
	s.updates = make([]Entry, 0, 1)
	for n := range prior.page.Entries {
		e := &prior.page.Entries[n]
		s.old[e.Locator] = e
		if prior.stamps[e.Store] != "" {
			s.byStore[e.Store] = append(s.byStore[e.Store], e)
		}
	}
	files := make([]indexFile, 0, len(prior.page.Entries))
	for _, r := range roots {
		if err := ctx.Err(); err != nil {
			return RefreshResult{}, err
		}
		if _, err := os.Stat(r.path); err != nil {
			if errors.Is(err, os.ErrNotExist) {
				if r.extra && len(s.page.Problems) < 100 {
					s.page.Problems = append(s.page.Problems, Problem{Kind: "missing", Source: r.source.ID, Path: r.path, Text: err.Error()})
				}
			} else {
				s.problem(r, r.path, err)
			}
			continue
		}
		switch r.spec.Reader {
		case "pi", "codex", "claude":
			if err := s.files(r, r.path, 0, &files); err != nil {
				s.problem(r, r.path, err)
			}
		default:
			store, err := s.discover(r, &files)
			if err != nil {
				s.problem(r, r.path, err)
				continue
			}
			if store != nil {
				defer store.release()
			}
		}
	}
	// Publish the newest page across sources before reading the remaining rows.
	cold := len(prior.page.Entries) == 0
	if cold {
		sort.Slice(files, func(a, b int) bool { return files[a].modified.After(files[b].modified) })
		// Keep the first page first. Then finish one store at a time.
		if len(files) > 50 {
			rest := files[50:]
			sort.SliceStable(rest, func(a, b int) bool { return rest[a].root.id < rest[b].root.id })
		}
	}
	var buf []byte
	for n, f := range files {
		if cold && n > 50 && files[n-1].root != f.root {
			i.current.Store(s.snapshot(time.Time{}))
		}
		if err := ctx.Err(); err != nil {
			return RefreshResult{}, err
		}
		s.result.Scanned++
		var e Entry
		switch {
		case f.cached != nil:
			e = *f.cached
		case f.store != nil:
			e = *f.entry
			if err := s.storeHead(f, &e); err != nil {
				if !errors.Is(err, errNoMessages) {
					s.problem(f.root, f.path, err)
					delete(s.stamps, f.root.id)
				}
				continue
			}
		default:
			e = Entry{Source: f.root.source.ID, Home: f.root.path, Store: f.root.id, Locator: f.root.prefix + f.path, Modified: f.modified, Updated: f.modified, Size: f.size}
			if old := s.old[e.Locator]; old != nil && old.Size == e.Size && old.Modified.Equal(e.Modified) {
				e = *old
			} else {
				if buf == nil {
					buf = make([]byte, 4096)
				}
				if err := f.head(&e, buf); err != nil {
					if !errors.Is(err, errNoMessages) {
						s.problem(f.root, f.path, err)
					}
					continue
				}
				s.result.Changed++
			}
		}
		s.add(f.root, e)
		if cold && len(s.page.Entries) == 50 {
			i.current.Store(s.snapshot(time.Time{}))
		}
	}
	if err := ctx.Err(); err != nil {
		return RefreshResult{}, err
	}
	s.keepUnreadable()
	s.result.Removed = len(s.old)
	s.result.Refreshed = time.Now().UTC()
	s.result.Problems = slices.Clone(s.page.Problems)
	sortEntries(s.page.Entries)
	final := &indexSnapshot{page: s.page, refreshed: s.result.Refreshed, stamps: s.stamps, records: prior.records}
	if prior.records == 0 || prior.records >= 128 || s.result.Removed > 0 || len(s.updates) > min(256, len(s.page.Entries)/8) {
		s.updates = nil
	}
	if err := i.persist(final, s.updates); err != nil {
		return RefreshResult{}, err
	}
	i.current.Store(final)
	return s.result, nil
}

func (s *indexScan) snapshot(at time.Time) *indexSnapshot {
	page := Page{Entries: slices.Clone(s.page.Entries), Problems: slices.Clone(s.page.Problems)}
	sortEntries(page.Entries)
	return &indexSnapshot{page: page, refreshed: at}
}

func (s *indexScan) problem(r *indexRoot, path string, err error) {
	kind := "unreadable"
	switch {
	case errors.Is(err, errStoreChanging), errors.Is(err, syscall.EBUSY), runtime.GOOS == "windows" && errors.Is(err, syscall.Errno(32)): // ERROR_SHARING_VIOLATION
		kind = "busy"
	case errors.Is(err, errHeader):
		kind = "unknown_format"
	case errors.Is(err, bufio.ErrTooLong), errors.Is(err, syscall.EFBIG):
		kind = "too_large"
	}
	if len(s.page.Problems) < 100 {
		s.page.Problems = append(s.page.Problems, Problem{Source: r.source.ID, Path: path, Kind: kind, Text: err.Error()})
	}
	// Only successful enumeration proves absence. Delay recovery until all
	// other folders have been processed, so partially read stores never repeat.
	s.unreadable = append(s.unreadable, failedPath{root: r, path: path})
}

type failedPath struct {
	root *indexRoot
	path string
}

func (s *indexScan) keepUnreadable() {
	for _, failure := range s.unreadable {
		r := failure.root
		prefix := r.prefix + failure.path
		for key, e := range s.old {
			if e.Store != r.id {
				continue
			}
			if failure.path == r.path || key == prefix || strings.HasPrefix(key, prefix+string(filepath.Separator)) || r.spec.Store != "" {
				s.add(r, *e)
			}
		}
	}
}

func (s *indexScan) add(r *indexRoot, e Entry) {
	old := s.old[e.Locator]
	delete(s.old, e.Locator)
	e.AccountID = ""
	e.Programs = slices.Clone(r.programs)
	if len(e.Programs) == 1 {
		e.AccountID = e.Programs[0].AccountID
	}
	if len(e.Programs) > 0 {
		state := s.folders[e.Workspace]
		if state == "" {
			state = "unknown"
			if filepath.IsAbs(e.Workspace) && !strings.HasPrefix(e.Workspace, `\\`) {
				info, err := os.Stat(e.Workspace)
				if err == nil && info.IsDir() {
					state = "yes"
				} else if err == nil || errors.Is(err, os.ErrNotExist) {
					state = "no"
				}
			}
			s.folders[e.Workspace] = state
		}
		for n := range e.Programs {
			e.Programs[n].FolderPresent = state
		}
	}
	if s.previous.records != 0 && len(s.updates) <= 256 && (old == nil || !old.Modified.Equal(e.Modified) || old.Size != e.Size || !old.Updated.Equal(e.Updated) || old.Title != e.Title || old.ID != e.ID || old.Parent != e.Parent || old.Workspace != e.Workspace || !slices.Equal(old.Programs, e.Programs)) {
		s.updates = append(s.updates, e)
	}
	s.page.Entries = append(s.page.Entries, e)
}

// Databases are a single source unit including their WAL. Never query a live
// database. When either member of the pair changes, list the sessions again and
// read those whose own time changed: a listing holds no content, and an opening
// always reads the store.
func (s *indexScan) discover(r *indexRoot, files *[]indexFile) (*openStore, error) {
	var modified time.Time
	if r.spec.Store != "" {
		db := filepath.Join(r.path, r.spec.Store)
		stamp, err := storeStamp(db)
		if err != nil {
			return nil, err
		}
		if before := s.previous.stamps[r.id]; stamp == before || len(s.byStore[r.id]) > 0 && copiesRest(db) {
			s.stamps[r.id] = before
			for _, e := range s.byStore[r.id] {
				*files = append(*files, indexFile{root: r, cached: e, modified: e.Modified})
			}
			return nil, nil
		}
		for _, path := range []string{db, db + "-wal"} {
			if info, err := os.Stat(path); err == nil && info.ModTime().After(modified) {
				modified = info.ModTime()
			}
		}
	}
	store, err := openStoreAt(s.ctx, r.source, r.spec, r.path)
	if err != nil {
		return nil, err
	}
	if r.spec.Store != "" {
		s.stamps[r.id] = store.view.stamp
	}
	for n := range store.refs {
		ref := &store.refs[n]
		e := store.entry(*ref)
		e.Home = r.path
		e.Store = r.id
		e.Modified = modified
		path := store.displayPath(*ref)
		if r.spec.Store == "" {
			e.Modified = e.Updated
			if info, err := os.Stat(path); err == nil {
				e.Modified = info.ModTime()
			}
		}
		if r.spec.Store != "" && ref.DiscoveryMTimeNS > 0 {
			// The file has one time for all its sessions. The reader says when
			// this one changed, or the project that it belongs to.
			e.Modified = e.Updated
		}
		if e.Updated.IsZero() {
			e.Updated = e.Modified
		}
		*files = append(*files, indexFile{root: r, path: path, modified: e.Modified, store: store, ref: ref, entry: &e})
	}
	return store, nil
}

// Keep only the reader's session header and first user text. Some providers
// have no standalone header API; do not convert their tools, media or raw
// records just to obtain a title.
func (s *indexScan) storeHead(f indexFile, e *Entry) error {
	database := f.root.spec.Store != ""
	if old := s.old[e.Locator]; old != nil && old.Size == e.Size && old.Modified.Equal(e.Modified) && (database && f.ref.DiscoveryMTimeNS > 0 || !database && old.Updated.Equal(e.Updated)) {
		*e = *old
		return nil
	}
	out, err := f.store.parse(s.ctx, *f.ref)
	if err != nil {
		return err
	}
	if len(out.Results) == 0 {
		for _, se := range out.SourceErrors {
			return se.Err
		}
		return errNoMessages
	}
	parsed := out.Results[0].Result
	ps := parsed.Session
	e.ID = sourceSessionID(f.root.spec.Reader, ps)
	e.Workspace = firstNonEmpty(ps.Cwd, ps.StartCwd)
	e.Title = shortTitle(ps.SessionName)
	if database && !ps.EndedAt.IsZero() {
		e.Updated = ps.EndedAt // all chats of a project had the time of the project
	}
	// OpenCode names a parent only for a subagent.
	if ps.RelationshipType == parser.RelSubagent || f.root.spec.Reader == "opencode" {
		e.Parent = stripReaderPrefix(f.root.spec.Reader, ps.ParentSessionID)
	}
	if e.Title == "" {
		asked := false
		for _, m := range parsed.Messages {
			if m.IsSystem || m.Role != parser.RoleUser {
				continue
			}
			asked = true
			if e.Title = metadataPrompt(f.root.spec.Reader, m.Content); e.Title != "" {
				break
			}
		}
		if !asked {
			return errNoMessages // the program opened it, and nobody wrote in it
		}
	}
	s.result.Changed++
	return nil
}

type indexFile struct {
	root          *indexRoot
	path          string
	size          int64
	modified      time.Time
	store         *openStore
	ref           *parser.SourceRef
	entry, cached *Entry
}

func (s *indexScan) files(r *indexRoot, dir string, depth int, out *[]indexFile) error {
	ctx := s.ctx
	f, err := os.Open(dir)
	if err != nil {
		return err
	}
	defer f.Close()
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		infos, err := f.Readdir(256)
		if err != nil {
			if errors.Is(err, io.EOF) {
				return nil
			}
			return err
		}
		for _, info := range infos {
			name := info.Name()
			if info.IsDir() {
				if r.spec.Reader == "pi" && name == "subagent-artifacts" || r.spec.Reader == "claude" && depth >= 1 {
					continue
				}
				child := dir + string(filepath.Separator) + name
				if err := s.files(r, child, depth+1, out); err != nil {
					if ctx.Err() != nil {
						return ctx.Err()
					}
					if !errors.Is(err, os.ErrNotExist) {
						s.problem(r, child, err)
					}
				}
				continue
			}
			saved := strings.HasSuffix(name, ".jsonl") || r.spec.Reader == "codex" && strings.HasSuffix(name, ".jsonl.zst")
			if !info.Mode().IsRegular() || !saved {
				continue
			}
			path := dir + string(filepath.Separator) + name
			switch r.spec.Reader {
			case "claude":
				if depth != 1 || strings.HasPrefix(name, "agent-") {
					continue
				}
			case "codex":
				if _, _, ok := parser.CodexSessionPathInfo(r.path, path); !ok {
					continue
				}
			}
			*out = append(*out, indexFile{root: r, path: path, size: info.Size(), modified: info.ModTime()})
		}
	}
}
