package remote

import (
	"context"
	"errors"
	"testing"
	"time"

	"crude/workspace/docsave"

	"crude/workspace"
)

type documentMessageSink struct{ messages chan any }

func (sink documentMessageSink) Send(msg any) { sink.messages <- msg }

func TestClosedDocumentServiceRefusesSnapshotRPC(t *testing.T) {
	s := newDocumentService(nil)
	s.Close()
	if result := s.Save(context.Background(), docsave.Request{}); !errors.Is(result.Err, context.Canceled) {
		t.Fatalf("closed service attempted RPC: %v", result.Err)
	}
}

func TestDocumentTimerPostsOrdinaryDueMessageWithoutRPC(t *testing.T) {
	bus := workspace.NewEventBus()
	messages := make(chan any, 4)
	bus.SetSink(documentMessageSink{messages})
	w := &Workspace{busSet: make(chan struct{}), stop: make(chan struct{})}
	w.SetEventBus(bus)
	w.StartReplica()
	s := newDocumentService(w)
	t.Cleanup(s.Close)
	// There is deliberately no client: scheduling must work without an RPC.
	s.Schedule("buffer", "remote-path", 9, time.Millisecond)
	select {
	case msg := <-messages:
		due, ok := msg.(docsave.Due)
		if !ok || due.BufferID != "buffer" || due.Path != "remote-path" || due.Revision != 9 || !s.AcceptDue(due) {
			t.Fatalf("incorrect timer delivery: %#v", msg)
		}
	case <-time.After(time.Second):
		t.Fatal("timer did not deliver due message")
	}
}
