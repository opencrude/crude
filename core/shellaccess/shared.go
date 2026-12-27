package shellaccess

import (
	"context"
	"sync"
	"sync/atomic"
	"time"

	"crude/internal/elevation"
	"crude/types/usertext"
)

// Idle ends an administrator approval that nothing has used for this long.
// Like the sudo timestamp, the time starts again after each use.
const Idle = 15 * time.Minute

// Shared keeps one operating system approval for this account's administrator
// rights, as sudo does. Everything that a person allows afterwards uses the
// same helper, so the system asks once. Each use holds its own lease: closing
// a lease stops only the processes that it started. The approval ends when it
// is idle, when a person takes access back, or with the core. It is never
// saved, and another account always needs its own approval.
type Shared struct {
	authorize func(context.Context, string) (elevation.Grant, error)
	idle      time.Duration
	prompt    chan struct{} // one system prompt at a time

	mu     sync.Mutex
	grant  elevation.Grant
	leases int
	uses   uint64 // fences an idle timer against a later use
	closed bool
}

// NewShared returns an owner without an approval.
func NewShared() *Shared {
	return &Shared{authorize: Authorize, idle: Idle, prompt: make(chan struct{}, 1)}
}

// Acquire returns a lease on the approval. It asks the operating system only
// when there is no live approval; callers that wait meanwhile share the answer.
func (s *Shared) Acquire(ctx context.Context) (elevation.Grant, error) {
	select {
	case s.prompt <- struct{}{}:
		defer func() { <-s.prompt }()
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	if l := s.lease(nil); l != nil {
		return l, nil
	}
	g, err := s.authorize(ctx, "")
	if err != nil {
		return nil, err
	}
	if l := s.lease(g); l != nil {
		return l, nil
	}
	_ = g.Close()
	return nil, usertext.InputError("Crude is closing. Start it again, then request access.")
}

// lease counts one more use of the live approval, or of fresh when it is set.
func (s *Shared) lease(fresh elevation.Grant) *lease {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return nil
	}
	if fresh != nil {
		s.grant, s.leases = fresh, 0
	} else if s.grant == nil || ended(s.grant) {
		return nil
	}
	s.leases++
	s.uses++
	l := &lease{shared: s, grant: s.grant, processes: make(map[*leasedProcess]struct{}), stop: make(chan struct{}), done: make(chan struct{})}
	go func() {
		defer close(l.done)
		select {
		case <-l.grant.Done():
		case <-l.stop:
		}
	}()
	return l
}

func ended(g elevation.Grant) bool {
	select {
	case <-g.Done():
		return true
	default:
		return false
	}
}

func (s *Shared) release(g elevation.Grant) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.grant != g {
		return // the helper was lost and replaced
	}
	s.leases--
	if s.leases > 0 {
		return
	}
	s.uses++
	uses := s.uses
	time.AfterFunc(s.idle, func() { s.end(uses) })
}

// End forgets an approval that nothing uses, as sudo -k does. Other live uses
// keep it.
func (s *Shared) End() {
	s.mu.Lock()
	uses := s.uses
	s.mu.Unlock()
	s.end(uses)
}

func (s *Shared) end(uses uint64) {
	s.mu.Lock()
	g := s.grant
	if g == nil || s.leases > 0 || s.uses != uses {
		s.mu.Unlock()
		return
	}
	s.grant = nil
	s.mu.Unlock()
	_ = g.Close()
}

// Close ends the approval and everything that uses it.
func (s *Shared) Close() {
	s.mu.Lock()
	g := s.grant
	s.grant, s.closed = nil, true
	s.mu.Unlock()
	if g != nil {
		_ = g.Close()
	}
}

// lease is one use of a shared approval.
type lease struct {
	shared     *Shared
	grant      elevation.Grant
	mu         sync.Mutex
	processes  map[*leasedProcess]struct{}
	closed     bool
	stop, done chan struct{}
}

func (l *lease) Done() <-chan struct{} { return l.done }

func (l *lease) Start(ctx context.Context, launch elevation.Launch) (elevation.Process, error) {
	p, err := l.grant.Start(ctx, launch)
	if err != nil {
		return nil, err
	}
	owned := &leasedProcess{Process: p, lease: l}
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.closed {
		_ = p.Close()
		return nil, usertext.InputError("Access ended before the command started.")
	}
	l.processes[owned] = struct{}{}
	return owned, nil
}

func (l *lease) Close() error {
	l.mu.Lock()
	if l.closed {
		l.mu.Unlock()
		return nil
	}
	l.closed = true
	processes := l.processes
	l.processes = nil
	l.mu.Unlock()
	for p := range processes {
		p.ended.Store(true)
		_ = p.Process.Close()
	}
	close(l.stop)
	l.shared.release(l.grant)
	return nil
}

func (l *lease) forget(p *leasedProcess) {
	l.mu.Lock()
	defer l.mu.Unlock()
	delete(l.processes, p)
}

type leasedProcess struct {
	elevation.Process
	lease *lease
	ended atomic.Bool // the lease stopped it
}

// Wait names the reason when the access ended and the helper confirmed it.
func (p *leasedProcess) Wait() (int, error) {
	defer p.lease.forget(p)
	code, err := p.Process.Wait()
	if err == nil && p.ended.Load() {
		return code, elevation.ErrAccessEnded
	}
	return code, err
}

func (p *leasedProcess) Close() error {
	defer p.lease.forget(p)
	return p.Process.Close()
}
