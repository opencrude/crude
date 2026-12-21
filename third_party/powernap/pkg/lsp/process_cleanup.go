package lsp

import (
	"errors"
	"fmt"
)

// PendingCleanup is an exact process lifetime whose bounded join timed out.
// CleanupDone closes only after the owner has finished its complete cleanup.
// CleanupResult is read only after CleanupDone closes.
type PendingCleanup interface {
	error
	CleanupDone() <-chan struct{}
	CleanupResult() error
}

type pendingProcessCleanup struct {
	tree   *processTree
	reason string
}

func (p *pendingProcessCleanup) Error() string { return p.reason }
func (p *pendingProcessCleanup) CleanupDone() <-chan struct{} {
	return p.tree.done
}
func (p *pendingProcessCleanup) CleanupResult() error {
	p.tree.mu.Lock()
	defer p.tree.mu.Unlock()
	return p.tree.err
}

// ResolvePendingCleanup replaces completed pending process joins with their
// actual results. It never treats a timeout, connection close or a different
// process as proof of cleanup. Other errors remain in the returned result.
// The boolean is false if there was no pending join or any join is unfinished.
func ResolvePendingCleanup(err error) (error, bool) {
	result, found, complete := resolvePendingCleanup(err)
	if !found || !complete {
		return err, false
	}
	return result, true
}

func resolvePendingCleanup(err error) (result error, found, complete bool) {
	if err == nil {
		return nil, false, true
	}
	if pending, ok := err.(PendingCleanup); ok {
		done := pending.CleanupDone()
		if done == nil {
			return err, true, false
		}
		select {
		case <-done:
			return pending.CleanupResult(), true, true
		default:
			return err, true, false
		}
	}
	if joined, ok := err.(interface{ Unwrap() []error }); ok {
		var results []error
		for _, child := range joined.Unwrap() {
			next, childFound, childComplete := resolvePendingCleanup(child)
			found = found || childFound
			if !childComplete {
				return err, found, false
			}
			results = append(results, next)
		}
		if found {
			return errors.Join(results...), true, true
		}
		return err, false, true
	}
	if wrapped, ok := err.(interface{ Unwrap() error }); ok {
		next, childFound, childComplete := resolvePendingCleanup(wrapped.Unwrap())
		if !childFound || !childComplete {
			return err, childFound, childComplete
		}
		if next == nil {
			return nil, true, true
		}
		return fmt.Errorf("%s: %w", err.Error(), next), true, true
	}
	return err, false, true
}
