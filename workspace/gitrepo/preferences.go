package gitrepo

import (
	"sync/atomic"
	"time"
)

// Preferences are the person's choices for what a Service does when nobody
// names a way: the background fetch, a pull and a commit.
type Preferences struct {
	// FetchEvery is the time between background fetches. 0 stops them.
	FetchEvery time.Duration
	// Pull is PullMerge, PullRebase or PullFastForward.
	Pull PullStrategy
	// SignOff adds a Signed-off-by line to each commit.
	SignOff bool
}

// DefaultPreferences are the choices of a service without SetPreferences.
func DefaultPreferences() Preferences {
	return Preferences{FetchEvery: gitAutoFetchInterval, Pull: PullMerge}
}

type preferences struct {
	value atomic.Pointer[Preferences]
	// fetch wakes the background fetch after its time changed.
	fetch chan struct{}
}

func newPreferences() *preferences {
	p := &preferences{fetch: make(chan struct{}, 1)}
	value := DefaultPreferences()
	p.value.Store(&value)
	return p
}

// Preferences returns the current choices.
func (s *Service) Preferences() Preferences { return *s.preferences.value.Load() }

// SetPreferences changes the choices, also for the repositories inside.
func (s *Service) SetPreferences(value Preferences) {
	if s == nil {
		return
	}
	if old := s.preferences.value.Swap(&value); old.FetchEvery != value.FetchEvery {
		select {
		case s.preferences.fetch <- struct{}{}:
		default:
		}
	}
}
