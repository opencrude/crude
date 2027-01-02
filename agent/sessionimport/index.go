package sessionimport

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/tinylib/msgp/msgp"
)

// Program reports evidence for continuing in a saved program. Availability
// fields are "yes", "no" or "unknown"; presence is not a successful load.
type Program struct {
	AccountID                              string
	Installed, FolderPresent, Load, Resume string
}

// AccountHome is a program association on the core, never a launch command.
// Variable and Directory identify an explicit override of a reader's root.
type AccountHome struct {
	Source, Variable, Directory string
	Program                     Program
}

// IndexPage includes counts before paging and the last successful refresh.
type IndexPage struct {
	Page
	Counts    []SourceCount
	Refreshed time.Time
}

// SourceCount describes one source before and after the query filters.
type SourceCount struct {
	Source          string
	Total, Matching int
}

// RefreshResult counts examined, reread and removed sessions.
type RefreshResult struct {
	Scanned, Changed, Removed int
	Problems                  []Problem
	Refreshed                 time.Time
}

// Folder is a recorded working directory, not a workspace or a trust grant.
type Folder struct {
	Path    string
	Count   int
	Updated time.Time
	Missing bool // the computer of the core does not have the folder any more
}

// FolderPage lists matching folders by latest session first.
type FolderPage struct {
	Folders   []Folder
	Next      string
	Refreshed time.Time
}

// Index belongs to one workspace. No worker survives its caller. Readers use
// immutable snapshots, including during discovery and persistence.
type Index struct {
	file    string
	load    sync.Once
	current atomic.Pointer[indexSnapshot]
	mu      sync.Mutex
	running *refreshRun
}

type indexSnapshot struct {
	records   int
	page      Page
	refreshed time.Time
	stamps    map[string]string
}

type refreshRun struct {
	roots  []*indexRoot
	done   chan struct{}
	result RefreshResult
	err    error
}

// NewIndex defers even the cache read until the first request. The file is
// disposable metadata only, never a source of authority to open a path.
func NewIndex(dir string) *Index {
	i := &Index{}
	if dir != "" {
		i.file = filepath.Join(dir, "history-index-v3.msgp")
	}
	return i
}

func (i *Index) snapshot() *indexSnapshot {
	i.load.Do(func() {
		var snap indexSnapshot
		if i.file != "" {
			if data, err := os.ReadFile(i.file); err == nil {
				if err = snap.decode(data); err != nil {
					snap = indexSnapshot{}
				}
			}
		}
		i.current.Store(&snap)
	})
	return i.current.Load()
}

// Each record is a refresh timestamp, database watermarks and a page. The
// first record is a checkpoint. Small updates append changed rows only;
// deletions and compaction publish a new checkpoint by rename. A torn or
// incompatible cache is disposable and rebuilt on the next explicit refresh.
func (s *indexSnapshot) decode(data []byte) error {
	var positions map[string]int
	for len(data) > 0 {
		var err error
		s.refreshed, data, err = msgp.ReadTimeBytes(data)
		if err != nil {
			return err
		}
		var n uint32
		n, data, err = msgp.ReadMapHeaderBytes(data)
		if err != nil {
			return err
		}
		s.stamps = make(map[string]string)
		for range n {
			var k, v string
			k, data, err = msgp.ReadStringBytes(data)
			if err != nil {
				return err
			}
			v, data, err = msgp.ReadStringBytes(data)
			if err != nil {
				return err
			}
			s.stamps[k] = v
		}
		var page Page
		data, err = page.UnmarshalMsg(data)
		if err != nil {
			return err
		}
		s.records++
		if s.records == 1 {
			s.page = page
			continue
		}
		if positions == nil {
			positions = make(map[string]int, len(s.page.Entries))
			for n, e := range s.page.Entries {
				positions[e.Locator] = n
			}
		}
		s.page.Problems = page.Problems
		for _, e := range page.Entries {
			if n, ok := positions[e.Locator]; ok {
				s.page.Entries[n] = e
			} else {
				positions[e.Locator] = len(s.page.Entries)
				s.page.Entries = append(s.page.Entries, e)
			}
		}
	}
	if s.records == 0 {
		return errors.New("empty history index")
	}
	if positions != nil {
		sortEntries(s.page.Entries)
	}
	return nil
}

func sortEntries(entries []Entry) {
	sort.Slice(entries, func(a, b int) bool { return entryBefore(entries[a], entries[b]) })
}

func (i *Index) persist(s *indexSnapshot, updates []Entry) error {
	if i.file == "" {
		return nil
	}
	page := s.page
	if updates != nil {
		page.Entries = updates
	}
	data := msgp.AppendTime(make([]byte, 0, page.Msgsize()+1024), s.refreshed)
	data = msgp.AppendMapHeader(data, uint32(len(s.stamps)))
	for k, v := range s.stamps {
		data = msgp.AppendString(data, k)
		data = msgp.AppendString(data, v)
	}
	data, err := page.MarshalMsg(data)
	if err != nil {
		return err
	}
	if updates != nil {
		f, err := os.OpenFile(i.file, os.O_APPEND|os.O_WRONLY, 0600)
		if err != nil {
			if errors.Is(err, os.ErrNotExist) {
				return i.persist(s, nil)
			}
			return err
		}
		_, err = f.Write(data)
		closeErr := f.Close()
		if err != nil {
			return err
		}
		if closeErr != nil {
			return closeErr
		}
		s.records++
		return nil
	}
	dir := filepath.Dir(i.file)
	if err = os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	f, err := os.CreateTemp(dir, ".history-index-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	_, err = f.Write(data)
	closeErr := f.Close()
	if err != nil {
		return err
	}
	if closeErr != nil {
		return closeErr
	}
	s.records = 1
	return os.Rename(f.Name(), i.file)
}

func pageSize(q Query) int {
	if q.Limit <= 0 {
		return 50
	}
	return min(q.Limit, 500)
}

func (s *indexSnapshot) selectEntries(ctx context.Context, q Query, scope indexScope, visit func(Entry)) ([]SourceCount, error) {
	text := strings.ToLower(strings.TrimSpace(q.Text))
	counts := map[string]*SourceCount{}
	for n := range s.page.Entries {
		if n%128 == 0 && ctx.Err() != nil {
			return nil, ctx.Err()
		}
		e := &s.page.Entries[n]
		if scope != nil && scope[e.Store] == nil {
			continue
		}
		count := counts[e.Source]
		if count == nil {
			count = &SourceCount{Source: e.Source}
			counts[e.Source] = count
		}
		count.Total++
		if len(q.Sources) != 0 && !slices.Contains(q.Sources, e.Source) || !matches(*e, text, q.Workspace) {
			continue
		}
		count.Matching++
		visit(*e)
	}
	out := make([]SourceCount, 0, len(counts))
	for _, count := range counts {
		out = append(out, *count)
	}
	sort.Slice(out, func(a, b int) bool { return out[a].Source < out[b].Source })
	return out, ctx.Err()
}

// Browse reads one page from the cache without touching any foreign store.
func (i *Index) Browse(ctx context.Context, q Query) (IndexPage, error) {
	return i.BrowseFor(ctx, nil, q)
}

// BrowseFor limits cached metadata to the caller's current store roots.
func (i *Index) BrowseFor(ctx context.Context, c *Catalog, q Query) (IndexPage, error) {
	scope := c.scope()
	after, err := decodeCursor(q.After)
	if err != nil {
		return IndexPage{}, err
	}
	snap := i.snapshot()
	out := IndexPage{Refreshed: snap.refreshed}
	for _, problem := range snap.page.Problems {
		if scope.allowsProblem(problem) {
			out.Problems = append(out.Problems, problem)
		}
	}
	limit := pageSize(q)
	out.Counts, err = snap.selectEntries(ctx, q, scope, func(e Entry) {
		if out.Next != "" || after != nil && !entryBefore(*after, e) {
			return
		}
		if len(out.Entries) == limit {
			out.Next = encodeCursor(out.Entries[limit-1])
			return
		}
		e.Programs = slices.Clone(e.Programs)
		out.Entries = append(out.Entries, e)
	})
	return out, err
}

// Folders groups the same filtered snapshot as Browse, including folders
// which do not yet have a Crude workspace.
func (i *Index) Folders(ctx context.Context, q Query) (FolderPage, error) {
	return i.FoldersFor(ctx, nil, q)
}

// FoldersFor limits cached metadata to the caller's current store roots.
func (i *Index) FoldersFor(ctx context.Context, c *Catalog, q Query) (FolderPage, error) {
	scope := c.scope()
	after, err := decodeCursor(q.After)
	if err != nil {
		return FolderPage{}, err
	}
	snap := i.snapshot()
	out := FolderPage{Refreshed: snap.refreshed}
	limit := pageSize(q)
	seen := map[string]int{}
	var last string
	_, err = snap.selectEntries(ctx, q, scope, func(e Entry) {
		if e.Workspace == "" {
			return
		}
		key := filepath.Clean(e.Workspace)
		if n, ok := seen[key]; ok {
			if n >= 0 {
				out.Folders[n].Count++
			}
			return
		}
		seen[key] = -1
		if after != nil && !entryBefore(*after, e) {
			return
		}
		if len(out.Folders) == limit {
			out.Next = last
			return
		}
		seen[key] = len(out.Folders)
		out.Folders = append(out.Folders, Folder{Path: e.Workspace, Count: 1, Updated: e.Updated})
		last = encodeCursor(e)
	})
	return out, err
}
