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

// settleRecall ends a recall whose choice is ready within wait. It returns the
// context message with the chosen memories, if any, and whether the recall
// ended. The person is told about a failed choice once.
func (a *Agent) settleRecall(ctx context.Context, recall *MemoryRecall, wait time.Duration, emit func(AgentEvent), warned *bool) (*provider.ChatMessage, bool) {
	if !recall.settled(ctx, wait) {
		return nil, false
	}
	admit, err := recall.admit, recall.err
	block := ""
	if admit != nil && err == nil && ctx.Err() == nil {
		block, err = admit()
	}
	if err != nil && ctx.Err() == nil && !errors.Is(err, context.Canceled) && !*warned {
		*warned = true
		a.logger.Warn("MEMORY", "recall_skipped", "error", err.Error())
		emit(AgentEvent{Type: "memory_recall_unavailable", Data: map[string]any{"reason": recallFailureReason(err)}})
	}
	if block == "" {
		return nil, true
	}
	notice := provider.NewTextMessage("user", block)
	notice.Origin, notice.Visibility = provider.OriginRuntimeContext, provider.VisibilityContextOnly
	return &notice, true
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
