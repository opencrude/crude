package sessionimport

import (
	"cmp"
	"container/heap"
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"
)

// Entry is a session in a source's listing. Title and Workspace are filled
// for the entries of a page; reading them costs a read of the session's
// first records.
type Entry struct {
	Source    string    `json:"source"`
	ID        string    `json:"id"`
	Title     string    `json:"title,omitempty"`
	Workspace string    `json:"workspace,omitempty"`
	Updated   time.Time `json:"updated,omitzero"`
	// Size is the byte size of the session's main file, or 0 when the
	// session lives in a database.
	Size int64 `json:"size,omitempty"`
	// Locator tells the source's reader where the session is: a file path,
	// or a database path and an id. It is opaque to callers.
	Locator string `json:"locator"`
}

// Problem is a session or a store that a source could not read. A listing
// reports it instead of leaving the session out without a word.
type Problem struct {
	Source string `json:"source"`
	Path   string `json:"path"`
	Text   string `json:"text"`
}

// Query selects a page of the listing.
type Query struct {
	// Sources limits the listing to these source ids; empty is all.
	Sources []string
	// Workspace keeps the sessions of this folder and its subfolders; empty
	// is all.
	Workspace string
	// Text keeps the sessions whose title, folder or id contains it, in any
	// case.
	Text string
	// After is the Next of the page before; empty starts at the newest.
	After string
	// Limit is the page size; 0 is 50.
	Limit int
}

// Page is one page of the listing, newest first.
type Page struct {
	Entries []Entry
	// Next continues the listing after this page; empty at its end.
	Next     string
	Problems []Problem
}

// Catalog lists and reads the sessions of all sources.
type Catalog struct {
	Env     Environment
	Sources []Source
}

// NewCatalog returns a catalog of every source in sources.json.
func NewCatalog(env Environment) *Catalog {
	return &Catalog{Env: env, Sources: Sources()}
}

type reader interface {
	// entries reports each session under root with its Locator, ID,
	// Updated and Size. It reads as little as it can.
	entries(ctx context.Context, root string, emit func(Entry), problem func(path, text string)) error
	// head fills an entry's Title and Workspace from the session's first
	// records.
	head(ctx context.Context, entry *Entry) error
	// read reads a whole session.
	read(ctx context.Context, entry Entry) (*Session, error)
}

var readers = map[string]reader{}

func register(format string, r reader) { readers[format] = r }

// Page returns one page of the listing. It holds only Limit entries in
// memory, whatever the number of sessions: the listing is walked once and
// each entry is compared with the page so far.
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
	for _, source := range c.Sources {
		if len(q.Sources) > 0 && !slices.Contains(q.Sources, source.ID) {
			continue
		}
		r, ok := readers[source.Format]
		if !ok {
			problems = append(problems, Problem{Source: source.ID, Text: "Crude cannot read the " + source.Format + " format."})
			continue
		}
		for _, root := range source.rootPaths(c.Env) {
			report := func(path, text string) {
				problems = append(problems, Problem{Source: source.ID, Path: path, Text: text})
			}
			err := r.entries(ctx, root, func(entry Entry) {
				entry.Source = source.ID
				if after != nil && !entryBefore(*after, entry) {
					return
				}
				if text != "" || workspace != "" {
					if err := r.head(ctx, &entry); err != nil {
						report(entry.Locator, err.Error())
						return
					}
					if !matches(entry, text, workspace) {
						return
					}
				}
				heap.Push(page, entry)
				if page.Len() > limit {
					heap.Pop(page)
				}
			}, report)
			if err != nil {
				if ctx.Err() != nil {
					return Page{}, ctx.Err()
				}
				report(root, err.Error())
			}
		}
	}
	entries := make([]Entry, page.Len())
	for i := len(entries) - 1; i >= 0; i-- {
		entries[i] = heap.Pop(page).(Entry)
	}
	for i := range entries {
		if entries[i].Title != "" || entries[i].Workspace != "" {
			continue
		}
		source, _ := SourceByID(entries[i].Source)
		if err := readers[source.Format].head(ctx, &entries[i]); err != nil {
			problems = append(problems, Problem{Source: source.ID, Path: entries[i].Locator, Text: err.Error()})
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
	source, ok := SourceByID(entry.Source)
	if !ok {
		return nil, fmt.Errorf("unknown source %q", entry.Source)
	}
	r, ok := readers[source.Format]
	if !ok {
		return nil, fmt.Errorf("Crude cannot read the %s format", source.Format)
	}
	if !c.located(source, entry.Locator) {
		return nil, errors.New("the session is not in a folder of its source")
	}
	session, err := r.read(ctx, entry)
	if err != nil {
		return nil, err
	}
	session.Source = source.ID
	return session, nil
}

// located reports whether a locator is inside one of a source's roots, so
// that a crafted locator cannot make Crude read another file.
func (c *Catalog) located(source Source, locator string) bool {
	path, _, _ := strings.Cut(locator, "#")
	path = filepath.Clean(path)
	for _, root := range source.rootPaths(c.Env) {
		if path == root {
			return true
		}
		if rel, err := filepath.Rel(root, path); err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) && !filepath.IsAbs(rel) {
			return true
		}
	}
	return false
}

func matches(entry Entry, text, workspace string) bool {
	if workspace != "" {
		if entry.Workspace == "" {
			return false
		}
		rel, err := filepath.Rel(workspace, filepath.Clean(entry.Workspace))
		if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
			return false
		}
	}
	if text == "" {
		return true
	}
	return strings.Contains(strings.ToLower(entry.Title), text) ||
		strings.Contains(strings.ToLower(entry.Workspace), text) ||
		strings.Contains(strings.ToLower(entry.ID), text)
}

// entryBefore orders the listing: newest first, then source and locator, so
// that the order is total and a cursor never repeats or skips an entry.
func entryBefore(a, b Entry) bool {
	if !a.Updated.Equal(b.Updated) {
		return a.Updated.After(b.Updated)
	}
	return cmp.Or(cmp.Compare(a.Source, b.Source), cmp.Compare(a.Locator, b.Locator)) < 0
}

// entryHeap keeps the first entries of the order; its top is the last.
type entryHeap []Entry

func (h entryHeap) Len() int           { return len(h) }
func (h entryHeap) Less(i, j int) bool { return entryBefore(h[j], h[i]) }
func (h entryHeap) Swap(i, j int)      { h[i], h[j] = h[j], h[i] }
func (h *entryHeap) Push(x any)        { *h = append(*h, x.(Entry)) }
func (h *entryHeap) Pop() any {
	old := *h
	last := old[len(old)-1]
	*h = old[:len(old)-1]
	return last
}

func encodeCursor(e Entry) string {
	raw := strconv.FormatInt(e.Updated.UnixNano(), 10) + "\x00" + e.Source + "\x00" + e.Locator
	return base64.RawURLEncoding.EncodeToString([]byte(raw))
}

func decodeCursor(cursor string) (*Entry, error) {
	if cursor == "" {
		return nil, nil
	}
	raw, err := base64.RawURLEncoding.DecodeString(cursor)
	if err != nil {
		return nil, errors.New("the listing position is not valid")
	}
	parts := strings.SplitN(string(raw), "\x00", 3)
	if len(parts) != 3 {
		return nil, errors.New("the listing position is not valid")
	}
	nanos, err := strconv.ParseInt(parts[0], 10, 64)
	if err != nil {
		return nil, errors.New("the listing position is not valid")
	}
	return &Entry{Updated: time.Unix(0, nanos), Source: parts[1], Locator: parts[2]}, nil
}
