package langserver

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"sync"
)

// Reviewed edits are a single mutation across multiple files. Target events and
// later events are delivered in order after the transaction. Other changes
// invalidate semantic state immediately and revoke the transaction's fence.
type reviewedWatchRegistry struct {
	mu      sync.Mutex
	current *WatchTx
	gap     bool
	closed  bool
}

// WatchTx holds watcher events for an exact reviewed edit until commit or release.
type WatchTx struct {
	registry *reviewedWatchRegistry
	targets  map[string]*reviewedWatchTarget
	events   []reviewedWatchEvent
	refusal  error // First observation that stopped this review, under registry.mu.
	draining bool
	space    chan struct{}
}

type reviewedWatchTarget struct {
	committing, committed, removed, observed bool
}

type reviewedWatchEvent struct {
	ctx         context.Context
	path        string
	kind        int
	ready       chan struct{}
	invalidated bool
}

const maxReviewedWatchEvents = 1024

// noteChange records what the watcher saw, not who changed the file. Later
// notifications must not replace the first reason the review stopped.
func (tx *WatchTx) noteChange(path string, kind int, target *reviewedWatchTarget) {
	if tx.refusal != nil {
		return
	}
	change := "a change"
	switch kind {
	case 1:
		change = "a file creation"
	case 2:
		change = "a write"
	case lspFileDeleted:
		change = "a removal"
	}
	when := "outside the reviewed files"
	if target != nil {
		switch {
		case target.committed:
			when = "after the reviewed write"
		case target.committing:
			when = "during the reviewed write"
		default:
			when = "before the reviewed write"
		}
	}
	tx.refusal = fmt.Errorf("the file watcher reported %s for %q %s", change, filepath.Base(path), when)
}

func (r *reviewedWatchRegistry) begin(paths []string) (*WatchTx, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.closed || r.gap {
		return nil, errors.New("project file observation is incomplete; review the edit again after observation returns")
	}
	if r.current != nil {
		return nil, errors.New("another reviewed edit is still finishing")
	}
	tx := &WatchTx{registry: r, targets: make(map[string]*reviewedWatchTarget, len(paths)), space: make(chan struct{})}
	for _, raw := range paths {
		path := filepath.Clean(raw)
		if tx.targets[path] != nil {
			return nil, errors.New("duplicate reviewed edit target")
		}
		tx.targets[path] = &reviewedWatchTarget{}
	}
	r.current = tx
	return tx, nil
}

func (r *reviewedWatchRegistry) deferEvent(ctx context.Context, path string, kind int, invalidate func()) bool {
	path = filepath.Clean(path)
	alreadyInvalidated := false
	for {
		r.mu.Lock()
		tx := r.current
		if tx == nil || ctx.Err() != nil {
			r.mu.Unlock()
			return false
		}
		target := tx.targets[path]
		if target == nil && !tx.draining && len(tx.events) == 0 {
			// Delivery need not wait, but even the first unrelated change
			// invalidates the transaction before a final success check.
			tx.noteChange(path, kind, target)
			r.mu.Unlock()
			return false
		}
		if len(tx.events) >= maxReviewedWatchEvents {
			if !tx.draining && tx.refusal == nil {
				tx.refusal = errors.New("too many file changes arrived to verify the reviewed edit")
			}
			space := tx.space
			r.mu.Unlock()
			if !alreadyInvalidated && invalidate != nil {
				invalidate()
				alreadyInvalidated = true
			}
			select {
			case <-ctx.Done():
				return false
			case <-space:
				continue
			}
		}
		ambiguous := tx.draining || target == nil
		// An atomic replacement produces create, or remove then create on
		// Windows. Admit that sequence only for a target whose exact writer
		// commit has started. The writer still checks staged file identity and
		// the complete postimage before claiming success; a pathname event
		// alone is never proof that an external mutation belongs to us.
		if !tx.draining {
			if target == nil || target.observed || (!target.committing && !target.committed) ||
				(kind != 1 && (kind != 3 || target.removed)) {
				tx.noteChange(path, kind, target)
				ambiguous = true
			} else if kind == 3 {
				target.removed = true
			} else {
				target.observed = true
			}
		}
		event := reviewedWatchEvent{ctx: ctx, path: path, kind: kind, invalidated: alreadyInvalidated}
		if ambiguous && invalidate != nil && !alreadyInvalidated {
			event.ready, event.invalidated = make(chan struct{}), true
		}
		tx.events = append(tx.events, event)
		r.mu.Unlock()
		if event.ready != nil {
			invalidate()
			close(event.ready)
		}
		return true
	}
}

func (r *reviewedWatchRegistry) setReliable(reliable bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.gap = !reliable
	if !reliable && r.current != nil && r.current.refusal == nil {
		r.current.refusal = errors.New("the file watcher lost track of project changes during the reviewed edit")
	}
}

// BeginCommit reserves the watched path for its checked mutation.
func (tx *WatchTx) BeginCommit(path string) error {
	r := tx.registry
	r.mu.Lock()
	defer r.mu.Unlock()
	target := tx.targets[filepath.Clean(path)]
	if tx.refusal != nil {
		return tx.refusal
	}
	if r.current != tx || target == nil || target.committing || target.committed {
		return errors.New("project files changed during the reviewed edit")
	}
	target.committing = true
	return nil
}

// Check rejects a watched path whose edit precondition is no longer valid.
func (tx *WatchTx) Check() error {
	r := tx.registry
	r.mu.Lock()
	defer r.mu.Unlock()
	if tx.refusal != nil {
		return tx.refusal
	}
	if r.current != tx {
		return errors.New("project files changed during the reviewed edit")
	}
	return nil
}

// EndCommit settles the watched path according to the actual commit result.
func (tx *WatchTx) EndCommit(path string, committed bool) {
	r := tx.registry
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.current == tx {
		target := tx.targets[filepath.Clean(path)]
		target.committing, target.committed = false, committed
	}
}

func (r *reviewedWatchRegistry) finish(tx *WatchTx) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.current != tx {
		return false
	}
	tx.draining = true
	if len(tx.events) == 0 {
		r.current = nil
		close(tx.space)
		return false
	}
	return true
}

func (r *reviewedWatchRegistry) nextReplay() (reviewedWatchEvent, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	tx := r.current
	if tx == nil || !tx.draining {
		return reviewedWatchEvent{}, false
	}
	if len(tx.events) == 0 {
		r.current = nil
		close(tx.space)
		return reviewedWatchEvent{}, false
	}
	event := tx.events[0]
	tx.events[0] = reviewedWatchEvent{}
	tx.events = tx.events[1:]
	close(tx.space)
	tx.space = make(chan struct{})
	return event, true
}

func (r *reviewedWatchRegistry) close() {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.closed = true
	if r.current != nil {
		if r.current.refusal == nil {
			r.current.refusal = errors.New("the file watcher stopped during the reviewed edit")
		}
		close(r.current.space)
		r.current = nil
	}
}

// ReplayReviewedWatch queues retained notifications on the manager’s joined worker.
//
// Replay remains on the manager's joined worker. The registry continues to
// queue later events for these targets until all earlier ones have been sent.
func (m *Manager) ReplayReviewedWatch(tx *WatchTx) {
	if !m.reviewWatch.finish(tx) {
		return
	}
	m.mu.Lock()
	if !m.closed {
		m.signalLocked()
	}
	m.mu.Unlock()
}

// BeginReviewedWatch starts observing the files of one reviewed edit. Changes
// the editor did not cause refuse the edit instead of racing it. Only one
// reviewed edit can finish at a time.
func (m *Manager) BeginReviewedWatch(paths []string) (*WatchTx, error) {
	return m.reviewWatch.begin(paths)
}
