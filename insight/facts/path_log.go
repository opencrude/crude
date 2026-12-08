package facts

import (
	"crypto/rand"
	"slices"

	"crude/types/insight"
)

// maxRemovedPaths bounds the removal history. A reader whose cursor is older
// than the forgotten removals receives one complete reset instead.
const maxRemovedPaths = 4096

// PathLog keeps one diagnostic result per file path and the revision of its
// last change. A reader keeps a cursor and copies only the files that changed
// after it, as Zed's diagnostics view updates only the paths it was told
// about. The core exports its results through one log; each shell mirrors
// that log with Apply, so both sides share revisions and one implementation.
// A PathLog is not safe for concurrent use; its owner serializes access.
type PathLog struct {
	id       string
	revision uint64
	// floor is the newest revision whose removals were forgotten. A cursor
	// at or before it cannot learn every removal and is reset.
	floor   uint64
	entries map[string]pathEntry
	removed map[string]uint64
}

type pathEntry struct {
	batch    insight.Diagnostics
	key      string
	revision uint64
}

// NewPathLog returns an empty log with a new identity.
func NewPathLog() *PathLog {
	return &PathLog{id: rand.Text(), entries: map[string]pathEntry{}, removed: map[string]uint64{}}
}

// Cursor names the log's current position.
func (l *PathLog) Cursor() insight.DiagnosticCursor {
	return insight.DiagnosticCursor{Log: l.id, Revision: l.revision}
}

// Len is the number of files with a retained result.
func (l *PathLog) Len() int { return len(l.entries) }

// Key returns the owner's change key for path.
func (l *PathLog) Key(path string) (string, bool) {
	e, ok := l.entries[path]
	return e.key, ok
}

// Get returns a detached copy of the result for path.
func (l *PathLog) Get(path string) (insight.Diagnostics, bool) {
	e, ok := l.entries[path]
	if !ok {
		return insight.Diagnostics{}, false
	}
	return insight.CloneDiagnostics(e.batch), true
}

// All returns detached copies of every retained result.
func (l *PathLog) All() map[string]insight.Diagnostics {
	out := make(map[string]insight.Diagnostics, len(l.entries))
	for path, e := range l.entries {
		out[path] = insight.CloneDiagnostics(e.batch)
	}
	return out
}

// Paths returns the retained paths in no fixed order.
func (l *PathLog) Paths() []string {
	out := make([]string, 0, len(l.entries))
	for path := range l.entries {
		out = append(out, path)
	}
	return out
}

// Range calls fn with each retained result in no fixed order. fn must not
// keep or change the batch; it is the log's own copy.
func (l *PathLog) Range(fn func(path string, batch *insight.Diagnostics)) {
	for path, e := range l.entries {
		fn(path, &e.batch)
	}
}

// Put records a new result for path. The owner's key identifies the result;
// an unchanged key is not a change and does not advance the revision.
func (l *PathLog) Put(path, key string, batch insight.Diagnostics) bool {
	if e, ok := l.entries[path]; ok && e.key == key {
		return false
	}
	l.revision++
	l.entries[path] = pathEntry{batch: insight.CloneDiagnostics(batch), key: key, revision: l.revision}
	delete(l.removed, path)
	return true
}

// Remove forgets the result for path.
func (l *PathLog) Remove(path string) bool {
	if _, ok := l.entries[path]; !ok {
		return false
	}
	l.revision++
	delete(l.entries, path)
	l.removed[path] = l.revision
	l.pruneRemoved()
	return true
}

func (l *PathLog) pruneRemoved() {
	if len(l.removed) <= maxRemovedPaths {
		return
	}
	revisions := make([]uint64, 0, len(l.removed))
	for _, revision := range l.removed {
		revisions = append(revisions, revision)
	}
	slices.Sort(revisions)
	l.floor = revisions[len(revisions)/2]
	for path, revision := range l.removed {
		if revision <= l.floor {
			delete(l.removed, path)
		}
	}
}

// Since lists what changed after cursor. A cursor of another log, or one
// older than the forgotten removals, receives a reset with every result.
func (l *PathLog) Since(cursor insight.DiagnosticCursor) insight.DiagnosticChanges {
	out := insight.DiagnosticChanges{Cursor: l.Cursor()}
	if cursor.Log != l.id || cursor.Revision < l.floor || cursor.Revision > l.revision {
		out.Reset = true
		cursor.Revision = 0
	}
	if cursor.Revision == l.revision && !out.Reset {
		return out
	}
	for path, e := range l.entries {
		if e.revision > cursor.Revision {
			if out.Changed == nil {
				out.Changed = make(map[string]insight.Diagnostics)
			}
			out.Changed[path] = insight.CloneDiagnostics(e.batch)
		}
	}
	if !out.Reset {
		for path, revision := range l.removed {
			if revision > cursor.Revision {
				out.Removed = append(out.Removed, path)
			}
		}
		slices.Sort(out.Removed)
	}
	return out
}

// Apply mirrors changes read from another log at its cursor. Afterwards this
// log has the same identity and revision, so its own readers keep cursors in
// the source's terms. It reports the paths whose result changed or went away.
func (l *PathLog) Apply(changes insight.DiagnosticChanges) []string {
	var paths []string
	if changes.Reset || changes.Cursor.Log != l.id {
		for path := range l.entries {
			if _, kept := changes.Changed[path]; !kept {
				paths = append(paths, path)
			}
		}
		clear(l.entries)
		clear(l.removed)
		l.id, l.floor = changes.Cursor.Log, changes.Cursor.Revision
	}
	for path, batch := range changes.Changed {
		l.entries[path] = pathEntry{batch: insight.CloneDiagnostics(batch), key: batch.ID, revision: changes.Cursor.Revision}
		delete(l.removed, path)
		paths = append(paths, path)
	}
	for _, path := range changes.Removed {
		if _, ok := l.entries[path]; ok {
			delete(l.entries, path)
			paths = append(paths, path)
		}
		l.removed[path] = changes.Cursor.Revision
	}
	l.revision = changes.Cursor.Revision
	l.pruneRemoved()
	slices.Sort(paths)
	return slices.Compact(paths)
}
