package lsp

import (
	"errors"
	"fmt"
	"testing"
)

type cleanupFixture struct {
	done   chan struct{}
	result error
	reads  int
}

func (*cleanupFixture) Error() string                  { return "cleanup is still running" }
func (c *cleanupFixture) CleanupDone() <-chan struct{} { return c.done }
func (c *cleanupFixture) CleanupResult() error {
	c.reads++
	return c.result
}

func TestResolvePendingCleanupRequiresEveryExactResult(t *testing.T) {
	first := &cleanupFixture{done: make(chan struct{})}
	second := &cleanupFixture{done: make(chan struct{})}
	other := errors.New("pipe close failed")
	original := errors.Join(fmt.Errorf("first process: %w", first), second, other)
	if result, complete := ResolvePendingCleanup(original); complete || !errors.Is(result, other) || first.reads != 0 || second.reads != 0 {
		t.Fatal("unfinished cleanup was accepted or its result was read")
	}
	close(first.done)
	if _, complete := ResolvePendingCleanup(original); complete || second.reads != 0 {
		t.Fatal("one finished process stood in for another")
	}
	close(second.done)
	result, complete := ResolvePendingCleanup(original)
	if !complete || !errors.Is(result, other) {
		t.Fatalf("the independent failure was lost: complete=%v error=%v", complete, result)
	}
}

func TestResolvePendingCleanupRetainsFinalFailureAndOriginalOutcome(t *testing.T) {
	want := errors.New("job could not be joined")
	pending := &cleanupFixture{done: make(chan struct{}), result: want}
	original := fmt.Errorf("server: %w", pending)
	close(pending.done)
	result, complete := ResolvePendingCleanup(original)
	if !complete || !errors.Is(result, want) || !errors.Is(original, pending) {
		t.Fatalf("late result or original timeout was lost: complete=%v result=%v original=%v", complete, result, original)
	}
	if result, complete := ResolvePendingCleanup(want); complete || result != want {
		t.Fatal("an ordinary error became a successful cleanup")
	}
}
