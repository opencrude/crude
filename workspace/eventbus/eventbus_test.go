package eventbus

import (
	"fmt"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"
)

// fileChange stands in for a workspace message that reports its own detail.
type fileChange struct {
	path   string
	change int
}

func (m fileChange) EventDetail() string {
	return fmt.Sprintf("file=%s change=%d", m.path, m.change)
}

type recordingSink struct {
	mu       sync.Mutex
	messages []any
}

func (s *recordingSink) Send(msg any) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.messages = append(s.messages, msg)
}

func (s *recordingSink) snapshot() []any {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]any(nil), s.messages...)
}

func TestBusSinkReplacementAndClear(t *testing.T) {
	bus := New()
	bus.Send("before attachment")
	first, second := &recordingSink{}, &recordingSink{}
	bus.SetSink(first)
	msg := fileChange{path: "example.go", change: 2}
	bus.Send(msg)
	bus.SetSink(second)
	bus.Send(42)
	bus.SetSink(nil)
	bus.Send("after clear")

	if got := first.snapshot(); !reflect.DeepEqual(got, []any{msg}) {
		t.Fatalf("first sink received %#v, want only %#v", got, msg)
	}
	if got := second.snapshot(); !reflect.DeepEqual(got, []any{42}) {
		t.Fatalf("second sink received %#v, want only 42", got)
	}
	events := bus.RecentEvents(10)
	if len(events) != 4 {
		t.Fatalf("logged %d events, want 4 including unattached sends", len(events))
	}
	if !strings.Contains(events[0], "string") || !strings.Contains(events[2], "file=example.go change=2") {
		t.Fatalf("unexpected newest-first event details: %v", events)
	}
}

type reentrantSink struct {
	bus         *Bus
	replacement Sink
	logged      []string
}

func (s *reentrantSink) Send(any) {
	s.logged = s.bus.RecentEvents(1)
	s.bus.SetSink(s.replacement)
	s.bus.Send("nested")
}

func TestBusSinkMayReenter(t *testing.T) {
	bus := New()
	replacement := &recordingSink{}
	sink := &reentrantSink{bus: bus, replacement: replacement}
	bus.SetSink(sink)
	done := make(chan struct{})
	go func() {
		bus.Send(fileChange{path: "outer.go"})
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("sink reentry blocked; delivery must not hold the bus lock")
	}
	if len(sink.logged) != 1 || !strings.Contains(sink.logged[0], "file=outer.go") {
		t.Fatalf("outer message was not logged before delivery: %v", sink.logged)
	}
	if got := replacement.snapshot(); !reflect.DeepEqual(got, []any{"nested"}) {
		t.Fatalf("replacement received %#v, want nested message", got)
	}
}

// TestBusConcurrentSendAndRecentEvents exercises the workspace→TUI ingress
// path under -race. Callback goroutines must not corrupt the ring-buffer log.
func TestBusConcurrentSendAndRecentEvents(t *testing.T) {
	bus := New()
	const workers = 32
	const perWorker = 50

	var wg sync.WaitGroup
	wg.Add(workers)
	for w := range workers {
		go func(id int) {
			defer wg.Done()
			for i := range perWorker {
				bus.Send(fileChange{path: fmt.Sprintf("/tmp/w%d-%d.go", id, i), change: i % 3})
				_ = bus.RecentEvents(16)
			}
		}(w)
	}
	wg.Wait()

	events := bus.RecentEvents(logCapacity)
	if len(events) == 0 {
		t.Fatal("expected logged events after concurrent Send")
	}
	if len(events) > logCapacity {
		t.Fatalf("RecentEvents returned %d entries, capacity is %d", len(events), logCapacity)
	}
}

// TestBusConcurrentSetSinkAndSend verifies replacement does not race delivery
// and each message reaches exactly one of the attached sinks.
func TestBusConcurrentSetSinkAndSend(t *testing.T) {
	bus := New()
	first, second := &recordingSink{}, &recordingSink{}
	bus.SetSink(first)
	var wg sync.WaitGroup
	const n = 100

	wg.Add(2)
	go func() {
		defer wg.Done()
		for range n {
			bus.SetSink(second)
			bus.SetSink(first)
		}
	}()
	go func() {
		defer wg.Done()
		for range n {
			bus.Send(fileChange{path: "x", change: 1})
			_ = bus.RecentEvents(8)
		}
	}()
	wg.Wait()
	if got := len(first.snapshot()) + len(second.snapshot()); got != n {
		t.Fatalf("delivered %d messages, want %d", got, n)
	}
}
