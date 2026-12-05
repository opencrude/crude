package core

import (
	"fmt"
	"testing"
	"time"

	"crude/core/coreprotocol"
)

func TestWorkspacePublicationClockSleepsUntilAcceptedMutation(t *testing.T) {
	r := failureRuntime(t)
	c, ws := resourceConnection(t, r, t.TempDir(), "publication-clock")
	c.mu.Lock()
	a := c.attached[ws]
	c.mu.Unlock()
	if err := a.inspect(t.Context(), func() {
		if err := a.flushTopic(); err != nil {
			t.Fatal(err)
		}
		if a.topic.ready != nil {
			t.Error("idle workspace has a publication wakeup")
		}
		before := a.revision
		for i := range 100 {
			a.broadcast(coreprotocol.Change{Files: []coreprotocol.FileChange{{Path: fmt.Sprintf("accepted-%d", i)}}})
		}
		if a.revision != before+100 || len(a.topic.pending.Files) != 100 {
			t.Error("publication pacing delayed or dropped authoritative mutations")
		}
		if a.topic.ready == nil {
			t.Error("mutation did not arm its publication opportunity")
		}
		if err := a.flushTopic(); err != nil {
			t.Fatal(err)
		}
		if a.topic.ready != nil {
			t.Error("completed publication kept an idle clock armed")
		}
		entry, _, _ := a.topic.hub.Next(a.topic.hub.Sequence() - 1)
		var update coreprotocol.WorkspaceUpdate
		if err := coreprotocol.Decode(entry.Body, &update); err != nil {
			t.Fatal(err)
		}
		if len(update.Files) != 100 {
			t.Fatal("published facts lost", len(update.Files))
		}
		for i, file := range update.Files {
			if file.Path != fmt.Sprintf("accepted-%d", i) {
				t.Fatal("publication reordered accepted facts")
			}
		}
	}); err != nil {
		t.Fatal(err)
	}
	// Exercise the real actor select, not only the timer's bookkeeping. A new
	// burst must publish without a snapshot/read command triggering a flush.
	// The workspace's own file watcher shares the publication window, so the
	// burst may arrive in a batch with unrelated watcher facts. Read every
	// publication after the burst, in order, as a subscriber does.
	var cursor uint64
	if err := a.inspect(t.Context(), func() {
		cursor = a.topic.hub.Sequence()
		a.broadcast(coreprotocol.Change{Files: []coreprotocol.FileChange{{Path: "next-burst"}}})
	}); err != nil {
		t.Fatal(err)
	}
	deadline := time.NewTimer(time.Second)
	defer deadline.Stop()
	for delivered := false; !delivered; {
		entry, wake, _ := a.topic.hub.Next(cursor)
		if entry.Sequence != 0 {
			cursor = entry.Sequence
			var update coreprotocol.WorkspaceUpdate
			if err := coreprotocol.Decode(entry.Body, &update); err != nil {
				t.Fatal(err)
			}
			for _, file := range update.Files {
				delivered = delivered || file.Path == "next-burst"
			}
			continue
		}
		select {
		case <-wake:
		case <-deadline.C:
			t.Fatal("on-demand publication did not reach subscriber")
		}
	}
	if err := a.inspect(t.Context(), func() {
		if a.topic.ready != nil || a.topic.dirty {
			t.Error("publication timer remained live after burst")
		}
	}); err != nil {
		t.Fatal(err)
	}
}
