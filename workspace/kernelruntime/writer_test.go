package kernelruntime

import (
	"context"
	"testing"
	"time"
)

// TestRunWriterFollowsLivePollers checks that the owner of a run writes its
// outputs while it polls, that a live watcher takes over when the owner stops
// polling, and that the writer is fixed when the run finishes.
func TestRunWriterFollowsLivePollers(t *testing.T) {
	old := pollerGrace
	pollerGrace = 50 * time.Millisecond
	defer func() { pollerGrace = old }()

	s := New(Options{})
	defer s.Close()
	k := newTestKernel(s, Options{})
	ctx := context.Background()

	run, err := s.Execute(ctx, ExecuteRequest{Kernel: k.id, CellID: "c1", Code: "1", Owner: "shell-b"})
	if err != nil {
		t.Fatal(err)
	}
	if run.Owner != "shell-b" || run.Writer != "shell-b" {
		t.Fatalf("new run owner=%q writer=%q, want shell-b", run.Owner, run.Writer)
	}

	writer := func(owner string) string {
		t.Helper()
		page, err := s.Events(ctx, EventsRequest{Kernel: k.id, After: ^uint64(0), Owner: owner})
		if err != nil {
			t.Fatal(err)
		}
		for _, r := range page.Info.Runs {
			if r.RunID == run.RunID {
				return r.Writer
			}
		}
		t.Fatalf("run %s is not in the snapshot", run.RunID)
		return ""
	}

	// The watcher "shell-a" polls; the owner polled a moment ago.
	if got := writer("shell-a"); got != "shell-b" {
		t.Fatalf("writer while the owner is live = %q, want shell-b", got)
	}

	// The owner stops polling: the live watcher takes over.
	time.Sleep(3 * pollerGrace)
	if got := writer("shell-a"); got != "shell-a" {
		t.Fatalf("writer after the owner stopped = %q, want shell-a", got)
	}

	// The owner comes back while it waits in a long poll.
	done := make(chan struct{})
	go func() {
		defer close(done)
		_, _ = s.Events(ctx, EventsRequest{Kernel: k.id, After: k.ring.last(), WaitMs: 2000, Owner: "shell-b"})
	}()
	deadline := time.Now().Add(time.Second)
	for writer("shell-a") != "shell-b" {
		if time.Now().After(deadline) {
			t.Fatal("the owner did not take back the run while it polls")
		}
		time.Sleep(5 * time.Millisecond)
	}

	// The run finishes while the owner polls: the writer stays the owner
	// after the owner goes away.
	k.mu.Lock()
	k.finishRunLocked(k.runs[run.RunID], RunDone)
	k.mu.Unlock()
	<-done
	time.Sleep(3 * pollerGrace)
	if got := writer("shell-a"); got != "shell-b" {
		t.Fatalf("writer of a finished run = %q, want shell-b", got)
	}
}

// TestRunWithoutOwnerHasNoWriter keeps the old behavior for clients that
// send no token.
func TestRunWithoutOwnerHasNoWriter(t *testing.T) {
	s := New(Options{})
	defer s.Close()
	k := newTestKernel(s, Options{})
	run, err := s.Execute(context.Background(), ExecuteRequest{Kernel: k.id, CellID: "c1", Code: "1"})
	if err != nil {
		t.Fatal(err)
	}
	if run.Writer != "" || run.Owner != "" {
		t.Fatalf("run without a token: owner=%q writer=%q", run.Owner, run.Writer)
	}
}
