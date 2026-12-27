package fileio

import (
	"context"
	"os"
	"sync"
)

var mutationLease = func() chan struct{} {
	lease := make(chan struct{}, 1)
	lease <- struct{}{}
	return lease
}()

// mutationHooks run after each change that Crude makes to files. Every writer
// takes the lease, so no writer has to remember to report its change.
var mutationHooks struct {
	mu   sync.Mutex
	next int
	run  map[int]func()
}

// OnMutation calls fn after each change that Crude makes to files, until stop.
// fn must return at once; it says only that something changed.
func OnMutation(fn func()) (stop func()) {
	h := &mutationHooks
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.run == nil {
		h.run = make(map[int]func())
	}
	h.next++
	id := h.next
	h.run[id] = fn
	return func() {
		h.mu.Lock()
		defer h.mu.Unlock()
		delete(h.run, id)
	}
}

func releaseMutation() {
	mutationLease <- struct{}{}
	h := &mutationHooks
	h.mu.Lock()
	defer h.mu.Unlock()
	for _, fn := range h.run {
		fn()
	}
}

func WriteFile(path string, data []byte, perm os.FileMode) error {
	unlock := LockFileMutation(path)
	defer unlock()
	return os.WriteFile(path, data, perm)
}

func LockMutationContext(ctx context.Context) (func(), error) {
	select {
	case <-mutationLease:
		return releaseMutation, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

func TryLockMutation() (func(), bool) {
	select {
	case <-mutationLease:
		return releaseMutation, true
	default:
		return nil, false
	}
}

// LockFileMutation serializes Crude-owned mutations through the same lease.
func LockFileMutation(string) func() {
	unlock, _ := LockMutationContext(context.Background())
	return unlock
}

// LockTreeMutation uses the same authority as individual file commits.
func LockTreeMutation() func() {
	return LockFileMutation("")
}
