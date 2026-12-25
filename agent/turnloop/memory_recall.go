package turnloop

import (
	"context"
	"errors"
	"time"

	"crude/agent/provider"
)

// memoryRecallWait is how long the first request of a new conversation waits for
// the memories of its task: the agent knows nothing yet, and what it does first
// sets the direction. Later the choice runs beside the agent and joins its next
// request. The median choice took 3.2 seconds.
const memoryRecallWait = 4 * time.Second

// MemoryRecall is one choice of memories in progress. Only the run goroutine
// adds its result to the context.
type MemoryRecall struct {
	cancel context.CancelFunc
	done   chan struct{}
	admit  func() (string, error)
	err    error
}

// StartMemoryRecall runs choose beside the agent. choose returns nil when no
// memory helps; the function it returns gives the text for the context.
func StartMemoryRecall(parent context.Context, choose func(context.Context) (func() (string, error), error)) *MemoryRecall {
	ctx, cancel := context.WithCancel(parent)
	r := &MemoryRecall{cancel: cancel, done: make(chan struct{})}
	go func() {
		defer close(r.done)
		defer cancel()
		r.admit, r.err = choose(ctx)
	}()
	return r
}

// settled reports whether the choice ends within wait.
func (r *MemoryRecall) settled(ctx context.Context, wait time.Duration) bool {
	select {
	case <-r.done:
		return true
	default:
	}
	if wait <= 0 {
		return false
	}
	timer := time.NewTimer(wait)
	defer timer.Stop()
	select {
	case <-r.done:
		return true
	case <-timer.C:
	case <-ctx.Done():
	}
	return false
}

func (r *MemoryRecall) discard() {
	if r != nil {
		r.cancel()
		<-r.done
	}
}

func recallFailureReason(err error) string {
	switch {
	case errors.Is(err, context.DeadlineExceeded):
		return "The Memory Agent took too long. Crude will try again on your next message."
	case provider.Permanent(err):
		return "Check the account and model of the Memory Agent in Settings."
	default:
		return "The Memory Agent did not answer. Crude will try again on your next message."
	}
}
