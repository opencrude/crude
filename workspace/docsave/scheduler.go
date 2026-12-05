package docsave

import (
	"sync"
	"time"
)

// Due requests a snapshot of the still-current buffer. The timer never owns
// editor bytes or decides whether a save is authorized.
type Due struct {
	BufferID string
	Path     string
	Revision uint64
	Epoch    uint64
}

type deadline struct {
	timer *time.Timer
	due   Due
}

// Scheduler retains one replaceable deadline per open buffer. It is shared
// by connected shells and local saves without sharing their disk authority.
type Scheduler struct {
	mu        sync.Mutex
	deadlines map[string]*deadline
	epoch     uint64
	deliver   func(Due)
	closed    bool
}

// NewScheduler delivers due notifications from timer goroutines.
func NewScheduler(deliver func(Due)) *Scheduler {
	return &Scheduler{deadlines: make(map[string]*deadline), deliver: deliver}
}

// SetDelivery replaces the destination for later timer notifications.
func (s *Scheduler) SetDelivery(deliver func(Due)) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.deliver = deliver
}

// Schedule replaces the current deadline for the exact buffer.
func (s *Scheduler) Schedule(bufferID, path string, revision uint64, delay time.Duration) {
	if s == nil || bufferID == "" || path == "" || delay <= 0 {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return
	}
	s.epoch++
	due := Due{BufferID: bufferID, Path: path, Revision: revision, Epoch: s.epoch}
	if current := s.deadlines[bufferID]; current != nil && current.timer.Stop() {
		current.due = due
		current.timer.Reset(delay)
		return
	}
	record := &deadline{due: due}
	record.timer = time.AfterFunc(delay, func() { s.publish(bufferID, record) })
	s.deadlines[bufferID] = record
}

func (s *Scheduler) publish(bufferID string, record *deadline) {
	s.mu.Lock()
	valid := !s.closed && s.deadlines[bufferID] == record
	deliver, due := s.deliver, record.due
	s.mu.Unlock()
	if valid && deliver != nil {
		// AcceptDue fences replacement or cancellation after this check.
		deliver(due)
	}
}

// AcceptDue consumes a still-current notification exactly once.
func (s *Scheduler) AcceptDue(due Due) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	record := s.deadlines[due.BufferID]
	if s.closed || record == nil || record.due != due {
		return false
	}
	record.timer.Stop()
	delete(s.deadlines, due.BufferID)
	return true
}

// Cancel drops the retained deadline and fences an already posted notification.
func (s *Scheduler) Cancel(bufferID string) {
	if s == nil || bufferID == "" {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if record := s.deadlines[bufferID]; record != nil {
		record.timer.Stop()
		delete(s.deadlines, bufferID)
	}
}

// PendingDeadlines reports how many buffers hold an armed autosave deadline.
func (s *Scheduler) PendingDeadlines() int {
	if s == nil {
		return 0
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.deadlines)
}

// Closed reports whether this scheduling owner has shut down.
func (s *Scheduler) Closed() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.closed
}

// Close cancels all deadlines without admitting further work.
func (s *Scheduler) Close() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.closed = true
	for id, record := range s.deadlines {
		record.timer.Stop()
		delete(s.deadlines, id)
	}
}
