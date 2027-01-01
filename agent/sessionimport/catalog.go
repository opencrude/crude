package sessionimport

import (
	"cmp"
	"encoding/base64"
	"errors"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

// Entry is a session in a source's listing. Title and Workspace are filled
// for the entries of a page; reading them costs a read of the session's
// first records.
type Entry struct {
	// Store identifies a reader and root. Home is the root on the core.
	Store     string    `json:"store,omitempty"`
	Home      string    `json:"home,omitempty"`
	AccountID string    `json:"account_id,omitempty"`
	Modified  time.Time `json:"modified,omitzero"`
	Imported  string    `json:"imported,omitempty"`
	Programs  []Program `json:"programs,omitempty"`
	Source    string    `json:"source"`
	ID        string    `json:"id"`
	Title     string    `json:"title,omitempty"`
	// Parent is the ID of the session that started this one as a subagent.
	Parent    string    `json:"parent,omitempty"`
	Workspace string    `json:"workspace,omitempty"`
	Updated   time.Time `json:"updated,omitzero"`
	// Size is the byte size of the session's main file, or 0 when the
	// session lives in a database.
	Size int64 `json:"size,omitempty"`
	// Locator tells the catalog where the session is: the reader, the root
	// of the store and the reader's key of the session. It is opaque to
	// callers.
	Locator string `json:"locator"`
}

// Problem is a session or a store that a source could not read. A listing
// reports it instead of leaving the session out without a word.
type Problem struct {
	// Kind is missing, unreadable, busy, unknown_format or too_large. Text carries diagnostic detail.
	Kind   string `json:"kind,omitempty"`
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
	// ExtraRoots are literal reader directories, never program bindings.
	ExtraRoots map[string][]string
	Accounts   []AccountHome
	Env        Environment
	Sources    []Source
}

// NewCatalog returns a catalog of every source in sources.json.
func NewCatalog(env Environment) *Catalog {
	return &Catalog{Env: env, Sources: Sources()}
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
