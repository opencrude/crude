package core

import (
	"context"
	"errors"
	"path/filepath"
	"sync"
	"time"

	"crude/text/textencoding"
)

// A first save and the native notification it causes use different workers.
// For a watched file, start a subsequent encoding review only after the
// notification has passed through the project watcher. This is ordering, not
// evidence of who wrote the file: no event or reviewed-write check is skipped.
type firstSaveOrder struct {
	mu       sync.Mutex
	reliable bool
	pending  map[string]*firstSaveNotice // retained document ID, not client ID
}

type firstSaveNotice struct {
	path     string
	encoding textencoding.Encoding
	done     chan struct{}
	err      error // set before closing done
}

func (s *firstSaveOrder) track(id, root, path string, encoding textencoding.Encoding) *firstSaveNotice {
	rel, err := filepath.Rel(root, path)
	if err != nil || rel == "." || !filepath.IsLocal(rel) || skipCoreWatchPath(root, path) || coreWatchIsGit(rel) {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.reliable || s.pending[id] != nil {
		return nil
	}
	if s.pending == nil {
		s.pending = make(map[string]*firstSaveNotice)
	}
	// Resource writes run in order. A retained document can create a path
	// only once; a failed create removes its reservation.
	n := &firstSaveNotice{path: coreWatchPathKey(path), encoding: encoding, done: make(chan struct{})}
	s.pending[id] = n
	return n
}

func (s *firstSaveOrder) discard(id string, n *firstSaveNotice) {
	if n == nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.pending[id] == n {
		delete(s.pending, id)
		close(n.done)
	}
}

func (s *firstSaveOrder) created(ctx context.Context, path string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.pending) == 0 || ctx.Err() != nil {
		return
	}
	key := coreWatchPathKey(path)
	for id, n := range s.pending {
		if n.path == key {
			delete(s.pending, id)
			close(n.done)
		}
	}
}

func (s *firstSaveOrder) coverage(reliable bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.reliable = reliable
	if !reliable {
		for id, n := range s.pending {
			delete(s.pending, id)
			n.err = errors.New("file observation stopped after the first save")
			close(n.done)
		}
	}
}

func (s *firstSaveOrder) beforeConversion(ctx context.Context, id string, encoding textencoding.Encoding) error {
	s.mu.Lock()
	n := s.pending[id]
	s.mu.Unlock()
	if n == nil || n.encoding == encoding {
		return ctx.Err()
	}
	// The deadline bounds the wait, not acceptance. Missing evidence never
	// starts a write. No document mutex is held while the observer catches up.
	timer := time.NewTimer(2 * time.Second)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-n.done:
		if n.err != nil {
			return n.err
		}
		return ctx.Err()
	case <-timer.C:
		// This attempt fails. The next one starts an ordinary review, which
		// still refuses when the creation is reported during it, so a lost
		// notification cannot block conversion for the life of the document.
		err := errors.New("the file watcher has not reported the new file yet. Try saving again")
		s.mu.Lock()
		if s.pending[id] == n {
			delete(s.pending, id)
			n.err = err
			close(n.done)
		}
		s.mu.Unlock()
		return err
	}
}
