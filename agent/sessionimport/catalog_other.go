//go:build !js

package sessionimport

import (
	"container/heap"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"go.kenn.io/agentsview/parser"
)

// Page returns one page of the listing. It holds only Limit entries in
// memory, whatever the number of sessions: the listing is walked once and
// each entry is compared with the page so far. Reading a session's title
// costs a read of the session, so it is done for the entries of the page,
// or for every entry when the query filters by text or folder; what was
// read is kept while the session does not change.
func (c *Catalog) Page(ctx context.Context, q Query) (Page, error) {
	limit := q.Limit
	if limit <= 0 {
		limit = 50
	}
	after, err := decodeCursor(q.After)
	if err != nil {
		return Page{}, err
	}
	text := strings.ToLower(strings.TrimSpace(q.Text))
	workspace := ""
	if q.Workspace != "" {
		workspace = filepath.Clean(q.Workspace)
	}
	page := &entryHeap{}
	var problems []Problem
	var opened []*openStore
	defer func() {
		for _, store := range opened {
			store.release()
		}
	}()
	stores := make(map[string]*openStore)
	for _, source := range c.Sources {
		if len(q.Sources) > 0 && !slices.Contains(q.Sources, source.ID) {
			continue
		}
		for _, spec := range source.Readers {
			for _, root := range c.rootsFor(source.ID, spec) {
				store, err := openStoreAt(ctx, source, spec, root)
				if err != nil {
					if ctx.Err() != nil {
						return Page{}, ctx.Err()
					}
					problems = append(problems, Problem{Source: source.ID, Path: root, Text: err.Error()})
					continue
				}
				opened = append(opened, store)
				for _, ref := range store.refs {
					entry := store.entry(ref)
					if after != nil && !entryBefore(*after, entry) {
						continue
					}
					if text != "" || workspace != "" {
						if err := store.head(ctx, &entry); err != nil {
							if ctx.Err() != nil {
								return Page{}, ctx.Err()
							}
							if !errors.Is(err, errNoMessages) {
								problems = append(problems, Problem{Source: source.ID, Path: store.displayPath(ref), Text: err.Error()})
							}
							continue
						}
						if !matches(entry, text, workspace) {
							continue
						}
					}
					stores[entry.Locator] = store
					heap.Push(page, entry)
					if page.Len() > limit {
						heap.Pop(page)
					}
				}
			}
		}
	}
	entries := make([]Entry, page.Len())
	for i := len(entries) - 1; i >= 0; i-- {
		entries[i] = heap.Pop(page).(Entry)
	}
	for i := range entries {
		if entries[i].Title != "" || entries[i].ID != "" {
			continue
		}
		store := stores[entries[i].Locator]
		if err := store.head(ctx, &entries[i]); err != nil {
			if ctx.Err() != nil {
				return Page{}, ctx.Err()
			}
			// A session with no messages yet stays listed without a title.
			if !errors.Is(err, errNoMessages) {
				problems = append(problems, Problem{Source: entries[i].Source, Path: store.root, Text: err.Error()})
			}
		}
	}
	out := Page{Entries: entries, Problems: problems}
	if len(entries) == limit {
		out.Next = encodeCursor(entries[len(entries)-1])
	}
	return out, nil
}

// Read reads a whole session of a listing entry.
func (c *Catalog) Read(ctx context.Context, entry Entry) (*Session, error) {
	n := slices.IndexFunc(c.Sources, func(s Source) bool { return s.ID == entry.Source })
	if n < 0 {
		return nil, fmt.Errorf("unknown source %q", entry.Source)
	}
	source := c.Sources[n]
	reader, root, key, err := splitLocator(entry.Locator)
	if err != nil {
		return nil, err
	}
	var spec *ReaderSpec
	for i := range source.Readers {
		if source.Readers[i].Reader == reader && slices.Contains(c.rootsFor(source.ID, source.Readers[i]), root) {
			spec = &source.Readers[i]
		}
	}
	if spec == nil {
		// A crafted locator cannot make Crude read another folder.
		return nil, errors.New("the session is not in a folder of its source")
	}
	store, err := openStoreAt(ctx, source, *spec, root)
	if err != nil {
		return nil, err
	}
	defer store.release()
	for _, ref := range store.refs {
		if ref.Key == key {
			return store.read(ctx, ref)
		}
	}
	return nil, errors.New("the session is no longer in " + source.Name + "'s files")
}

// openStore is a root of a store, opened for one listing or read.
type openStore struct {
	source   Source
	spec     ReaderSpec
	root     string
	provider parser.Provider
	refs     []parser.SourceRef
	release  func()
}

func openStoreAt(ctx context.Context, source Source, spec ReaderSpec, root string) (*openStore, error) {
	path, release, err := readRoot(ctx, spec, root)
	if err != nil {
		return nil, err
	}
	// A private copy of a database is not marked as a stable snapshot: the
	// reader must still replay the copied write-ahead log.
	provider, ok := parser.NewProvider(parser.AgentType(spec.Reader), parser.ProviderConfig{Roots: []string{path}})
	if !ok {
		release()
		return nil, fmt.Errorf("no reader named %q", spec.Reader)
	}
	refs, err := provider.Discover(ctx)
	if err != nil {
		release()
		return nil, err
	}
	return &openStore{source: source, spec: spec, root: root, provider: provider, refs: refs, release: release}, nil
}

// entry is the listing entry of a session, before its title is read.
func (s *openStore) entry(ref parser.SourceRef) Entry {
	entry := Entry{Source: s.source.ID, Locator: s.spec.Reader + "\n" + s.root + "\n" + ref.Key}
	path, _, virtual := strings.Cut(ref.DisplayPath, "#")
	if ref.DiscoveryMTimeNS > 0 {
		entry.Updated = time.Unix(0, ref.DiscoveryMTimeNS)
	}
	if info, err := os.Stat(path); err == nil {
		if entry.Updated.IsZero() {
			entry.Updated = info.ModTime()
		}
		if !virtual {
			entry.Size = info.Size()
		}
	}
	return entry
}

// displayPath is where a session is, as the person knows it: in the agent's
// own store, not in Crude's private copy.
func (s *openStore) displayPath(ref parser.SourceRef) string {
	if s.spec.Store != "" {
		return filepath.Join(s.root, s.spec.Store)
	}
	path, _, _ := strings.Cut(ref.DisplayPath, "#")
	return path
}

// head fills an entry's ID, title and folder.
func (s *openStore) head(ctx context.Context, entry *Entry) error {
	key := entry.Locator + "\x00" + strconv.FormatInt(entry.Updated.UnixNano(), 10) + "\x00" + strconv.FormatInt(entry.Size, 10)
	if h, ok := heads.get(key); ok {
		entry.ID, entry.Title, entry.Workspace = h.ID, h.Title, h.Workspace
		return nil
	}
	_, _, refKey, _ := splitLocator(entry.Locator)
	for _, ref := range s.refs {
		if ref.Key != refKey {
			continue
		}
		session, err := s.read(ctx, ref)
		if err != nil {
			return err
		}
		h := head{ID: session.ID, Title: session.Title, Workspace: session.Workspace}
		heads.put(key, h)
		entry.ID, entry.Title, entry.Workspace = h.ID, h.Title, h.Workspace
		return nil
	}
	return errors.New("the session is no longer in " + s.source.Name + "'s files")
}

// errNoMessages reports a session file that holds no conversation yet.
var errNoMessages = errors.New("the session has no messages")

func (s *openStore) read(ctx context.Context, ref parser.SourceRef) (*Session, error) {
	out, err := s.provider.Parse(ctx, parser.ParseRequest{Source: ref, ForceParse: true})
	if err != nil {
		return nil, err
	}
	if len(out.Results) == 0 {
		for _, sourceErr := range out.SourceErrors {
			return nil, sourceErr.Err
		}
		return nil, errNoMessages
	}
	session := convert(s.source, s.spec, out.Results[0].Result, len(out.Results)-1)
	if !out.ResultSetComplete {
		session.Incomplete = append(session.Incomplete, s.source.Name+"'s reader could not read all of this session.")
	}
	for _, sourceErr := range out.SourceErrors {
		session.Incomplete = append(session.Incomplete, sourceErr.Err.Error())
	}
	if s.spec.Store != "" {
		// The session was read from a private copy; name the agent's own
		// store.
		session.Files = []string{filepath.Join(s.root, s.spec.Store)}
	}
	return session, nil
}

func splitLocator(locator string) (reader, root, key string, err error) {
	parts := strings.SplitN(locator, "\n", 3)
	if len(parts) != 3 || parts[0] == "" || parts[1] == "" {
		return "", "", "", errors.New("the session's location is not valid")
	}
	return parts[0], parts[1], parts[2], nil
}

// head is what a listing shows of a session.
type head struct{ ID, Title, Workspace string }

// headCacheSize bounds the titles kept between listings.
const headCacheSize = 8192

var heads = &headCache{m: make(map[string]head)}

type headCache struct {
	sync.Mutex
	m map[string]head
}

func (c *headCache) get(key string) (head, bool) {
	c.Lock()
	defer c.Unlock()
	h, ok := c.m[key]
	return h, ok
}

func (c *headCache) put(key string, h head) {
	c.Lock()
	defer c.Unlock()
	if len(c.m) >= headCacheSize {
		clear(c.m)
	}
	c.m[key] = h
}

func (c *Catalog) rootsFor(source string, spec ReaderSpec) []string {
	paths := spec.rootPaths(c.Env)
	for _, path := range c.ExtraRoots[source] {
		if !slices.Contains(paths, path) {
			paths = append(paths, path)
		}
	}
	return paths
}
