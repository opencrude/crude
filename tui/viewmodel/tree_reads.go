package viewmodel

import (
	"context"
	"errors"
	"path/filepath"
	"slices"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"

	"crude/internal/retry"
	"crude/tui/filetree"
)

const (
	// maxTreeReads is how many folders of the tree are read at once.
	maxTreeReads = 8
	// maxTreeReadFailures ends the retries of one folder. The next change in
	// it starts them again.
	maxTreeReadFailures = 6
	// A folder that keeps changing is read again after treeReadRest times the
	// last read, within these limits. The first change is read at once.
	treeReadRest    = 10
	treeReadLeast   = 100 * time.Millisecond
	treeReadLongest = 2 * time.Second
)

// treeReads reads the open folders of one tree again when they change. Every
// folder is read at most once at a time and waits at most once, whatever the
// number of changes. All of it runs on Update; only the reads do not.
type treeReads struct {
	model    *filetree.Model
	active   map[string]time.Time // being read, since
	waiting  map[string]time.Time // to read, not before
	rested   map[string]time.Time // read a moment ago: not again before
	failures map[string]int
	wake     time.Time // when the next wake comes; zero for none
	started  int
}

// treeReadsDueMsg starts the folders that waited.
type treeReadsDueMsg struct {
	reads *treeReads
	at    time.Time
}

func newTreeReads(model *filetree.Model) *treeReads {
	return &treeReads{model: model, active: map[string]time.Time{}, waiting: map[string]time.Time{}, rested: map[string]time.Time{}, failures: map[string]int{}}
}

// want reads folders again that the tree has loaded. Nil means all of them.
func (r *treeReads) want(folders map[string]bool, now time.Time) tea.Cmd {
	for _, path := range r.model.LoadedDirectories(folders) {
		due := r.rested[path]
		if due.IsZero() {
			due = now
		}
		if old, ok := r.waiting[path]; !ok || due.Before(old) {
			r.waiting[path] = due
		}
	}
	return r.start(now)
}

// start begins the reads that are due, the ones in view first.
func (r *treeReads) start(now time.Time) tea.Cmd {
	for path, until := range r.rested {
		if !until.After(now) {
			delete(r.rested, path)
		}
	}
	var due []string
	var next time.Time
	for path, at := range r.waiting {
		_, busy := r.active[path]
		switch {
		case busy: // its end starts it
		case !at.After(now):
			due = append(due, path)
		case next.IsZero() || at.Before(next):
			next = at
		}
	}
	shown := make(map[string]bool, len(due))
	for _, path := range due {
		node := r.model.NodeByPath(path)
		shown[path] = node != nil && node.IsExpanded
	}
	slices.SortFunc(due, func(a, b string) int {
		if shown[a] != shown[b] {
			if shown[a] {
				return -1
			}
			return 1
		}
		return strings.Compare(a, b)
	})
	var commands []tea.Cmd
	for _, path := range due {
		if len(r.active) >= maxTreeReads {
			break
		}
		delete(r.waiting, path)
		if command := r.model.RequestRemoteDirectory(path); command != nil {
			r.active[path] = now
			r.started++
			commands = append(commands, command)
		}
	}
	// A wake that comes later does not serve a folder that is due sooner.
	if !next.IsZero() && (r.wake.IsZero() || next.Before(r.wake)) {
		r.wake = next
		commands = append(commands, tea.Tick(max(time.Millisecond, next.Sub(now)), func(time.Time) tea.Msg { return treeReadsDueMsg{r, next} }))
	}
	return tea.Batch(commands...)
}

// woke starts what is due. An earlier wake replaced the one that is not the
// next any longer.
func (r *treeReads) woke(at, now time.Time) tea.Cmd {
	if !at.Equal(r.wake) {
		return nil
	}
	r.wake = time.Time{}
	return r.start(now)
}

// settle ends the read of a folder. A failed read of a folder that the tree
// still has is tried again, later each time. gaveUp reports the last failure.
func (r *treeReads) settle(path string, err error, now time.Time) (command tea.Cmd, gaveUp bool) {
	began, ours := r.active[path]
	if ours {
		delete(r.active, path)
		r.rested[path] = now.Add(min(max(now.Sub(began)*treeReadRest, treeReadLeast), treeReadLongest))
	}
	switch node := r.model.NodeByPath(path); {
	case err == nil:
		delete(r.failures, path)
		if at, again := r.waiting[path]; again && ours && at.Before(r.rested[path]) {
			r.waiting[path] = r.rested[path]
		}
	case node == nil:
		delete(r.failures, path)
		delete(r.waiting, path)
	case !ours && errors.Is(err, context.Canceled): // the person went elsewhere
	default:
		r.failures[path]++
		if r.failures[path] > maxTreeReadFailures {
			delete(r.failures, path)
			gaveUp = true
			break
		}
		r.waiting[path] = now.Add(retry.Exponential(r.failures[path], 250*time.Millisecond, 8*time.Second))
	}
	return r.start(now), gaveUp
}

// treeReader is the reader of the tree that is shown.
func (m *App) treeReader() *treeReads {
	if m.tree.reads == nil || m.tree.reads.model != m.Tree.Model {
		m.tree.reads = newTreeReads(m.Tree.Model)
	}
	return m.tree.reads
}

func (m *App) settleTreeRead(result filetree.RemoteDirectoryMsg) tea.Cmd {
	command, gaveUp := m.treeReader().settle(result.Path, result.Err, time.Now())
	if gaveUp {
		if node := m.Tree.Model.NodeByPath(result.Path); node == m.Tree.Model.Root || node != nil && node.IsExpanded {
			m.Feedback.NotifyFailure("Could not read "+filepath.Base(result.Path), result.Err)
		}
	}
	return command
}
