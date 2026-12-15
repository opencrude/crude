package turnloop

import (
	"context"
	"errors"

	"crude/agent/provider"
)

// MemoryRanking holds one optional selection, not an accepted exposure. Only
// the run goroutine can admit it, after checking for new instructions.
type MemoryRanking struct {
	cancel context.CancelFunc
	done   chan struct{}
	admit  func() (string, error)
	err    error
}

// StartMemoryRanking runs a bounded scorer over a detached input snapshot.
// Explicit decisions retain their immediate next-request contract.
func StartMemoryRanking(parent context.Context, background bool, score func(context.Context) (func() (string, error), error)) *MemoryRanking {
	ctx, cancel := context.WithCancel(parent)
	r := &MemoryRanking{cancel: cancel, done: make(chan struct{})}
	run := func() {
		defer close(r.done)
		defer cancel()
		r.admit, r.err = score(ctx)
	}
	if background {
		go run()
	} else {
		run()
	}
	return r
}

// Poll returns the scorer's result without waiting for a provider.
func (r *MemoryRanking) Poll() (admit func() (string, error), err error, ready bool) {
	select {
	case <-r.done:
		return r.admit, r.err, true
	default:
		return nil, nil, false
	}
}

func (r *MemoryRanking) discard() {
	if r != nil {
		r.cancel()
		<-r.done
	}
}

func rankingFailureReason(err error) string {
	switch {
	case errors.Is(err, context.DeadlineExceeded):
		return "The ranking model took too long. Crude will try again on a later step."
	case errors.Is(err, provider.ErrRankingReply):
		return "The model did not return complete scores. Crude will try again on a later step."
	case provider.Permanent(err):
		return "Check the ranking connection in Memory Agent settings."
	default:
		return "Crude could not rank memories. It will try again on a later step."
	}
}
