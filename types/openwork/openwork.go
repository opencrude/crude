// Package openwork is the shared record of what is open in a project. Every
// window of every person who uses the project reads it at its start and reports
// what its user did. The core cannot know who sits at a window, so there is one
// rule: the latest action on a file or an agent wins.
//
// A window reports actions, not its whole state. A window that only stays open
// can therefore never bring back what somebody closed elsewhere.
package openwork

import (
	"cmp"
	"errors"
	"maps"
	"slices"
)

// Limits of one project's record. The oldest entries go first.
const (
	maxFiles  = 512
	maxAgents = 2048
	maxKey    = 4096
	maxValue  = 256 << 10
	maxBytes  = 4 << 20
)

// Entry is one open file or one agent choice. The windows own the meaning of
// a value; the core stores it unread.
type Entry struct {
	Value string `json:"value,omitempty"`
	// At orders the actions; the core numbers them.
	At uint64 `json:"at"`
}

// Record is what a new window opens.
type Record struct {
	Last uint64 `json:"last"`
	// Files has the open files with the place that was last shown in each.
	Files map[string]Entry `json:"files,omitempty"`
	// Agents has the choice for each agent: open or put away.
	Agents map[string]Entry `json:"agents,omitempty"`
	// Layout is the pane layout of the window that was used last, and Window
	// its sidebar and panel sizes for a window that has none of its own.
	Layout string `json:"layout,omitempty"`
	Window string `json:"window,omitempty"`
}

// Change is what the user of one window did since its last report.
type Change struct {
	// Open has the files that the user opened or selected.
	Open map[string]string `json:"open,omitempty"`
	// Place has the files whose place moved. It never opens a file.
	Place map[string]string `json:"place,omitempty"`
	Close []string          `json:"close,omitempty"`
	// Agents has the agents that the user opened or put away. An empty value
	// removes the choice.
	Agents map[string]string `json:"agents,omitempty"`
	Layout string            `json:"layout,omitempty"`
	Window string            `json:"window,omitempty"`
}

// Empty reports a change with nothing to record.
func (c Change) Empty() bool {
	return len(c.Open)+len(c.Place)+len(c.Close)+len(c.Agents)+len(c.Layout)+len(c.Window) == 0
}

var errInvalid = errors.New("the report of a window is not valid")

func (c Change) check() error {
	total := 0
	for _, values := range []map[string]string{c.Open, c.Place, c.Agents, {"layout": c.Layout, "window": c.Window}} {
		for key, value := range values {
			total += len(key) + len(value)
			if key == "" || len(key) > maxKey || len(value) > maxValue {
				return errInvalid
			}
		}
	}
	if total > maxBytes || len(c.Close) > maxFiles*4 {
		return errInvalid
	}
	return nil
}

// Apply records a change. r stays as it was when the change is not valid.
func (r *Record) Apply(c Change) error {
	if err := c.check(); err != nil {
		return err
	}
	r.Last++
	if r.Files == nil {
		r.Files = make(map[string]Entry)
	}
	if r.Agents == nil {
		r.Agents = make(map[string]Entry)
	}
	for _, path := range c.Close {
		delete(r.Files, path)
	}
	for path, value := range c.Place {
		if entry, open := r.Files[path]; open {
			entry.Value = value
			r.Files[path] = entry
		}
	}
	for path, value := range c.Open {
		r.Files[path] = Entry{Value: value, At: r.Last}
	}
	for id, value := range c.Agents {
		if value == "" {
			delete(r.Agents, id)
			continue
		}
		r.Agents[id] = Entry{Value: value, At: r.Last}
	}
	if c.Layout != "" {
		r.Layout = c.Layout
	}
	if c.Window != "" {
		r.Window = c.Window
	}
	dropOldest(r.Files, maxFiles)
	dropOldest(r.Agents, maxAgents)
	return nil
}

func dropOldest(entries map[string]Entry, limit int) {
	if len(entries) <= limit {
		return
	}
	for _, key := range Oldest(entries)[:len(entries)-limit] {
		delete(entries, key)
	}
}

// Oldest lists the keys in the order of their last action.
func Oldest(entries map[string]Entry) []string {
	return slices.SortedFunc(maps.Keys(entries), func(a, b string) int {
		return cmp.Or(cmp.Compare(entries[a].At, entries[b].At), cmp.Compare(a, b))
	})
}
