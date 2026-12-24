package kernelruntime

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestRingBoundsByCount(t *testing.T) {
	r := newEventRing(3, 1<<20)
	for i := range 5 {
		r.add(Event{MsgType: "stream", Content: json.RawMessage(fmt.Sprintf(`{"i":%d}`, i))})
	}
	events, truncated := r.after(0, 100)
	if !truncated || len(events) != 3 || events[0].Seq != 3 || events[2].Seq != 5 {
		t.Fatalf("events %+v truncated %v", events, truncated)
	}
	if events, truncated := r.after(2, 100); truncated || len(events) != 3 {
		t.Fatalf("after 2: %d %v", len(events), truncated)
	}
	if events, truncated := r.after(4, 100); truncated || len(events) != 1 || events[0].Seq != 5 {
		t.Fatalf("after 4: %+v %v", events, truncated)
	}
	if events, _ := r.after(5, 100); len(events) != 0 {
		t.Fatal("events after the newest one")
	}
	if events, _ := r.after(9, 100); len(events) != 0 {
		t.Fatal("events after a future sequence")
	}
	if events, _ := r.after(0, 2); len(events) != 2 || events[1].Seq != 4 {
		t.Fatalf("limit: %+v", events)
	}
}

func TestRingBoundsByBytes(t *testing.T) {
	r := newEventRing(1000, 3*(eventOverhead+1000+len("stream")))
	payload := json.RawMessage(`"` + strings.Repeat("x", 998) + `"`)
	for range 10 {
		r.add(Event{MsgType: "stream", Content: payload})
	}
	if r.len() != 3 || r.bytes > r.maxBytes {
		t.Fatalf("len %d bytes %d", r.len(), r.bytes)
	}
	huge := r.add(Event{MsgType: "display_data", Content: json.RawMessage(`"` + strings.Repeat("y", 10000) + `"`)})
	if !strings.Contains(string(huge.Content), "crude_dropped") || r.len() < 1 {
		t.Fatalf("oversized event kept its content: %d bytes", len(huge.Content))
	}
	events, truncated := r.after(0, 100)
	if !truncated || events[len(events)-1].Seq != 11 {
		t.Fatalf("newest event missing: %+v", events)
	}
	// Compaction keeps sequences contiguous.
	r2 := newEventRing(10, 1<<30)
	for range 5000 {
		r2.add(Event{MsgType: "x"})
	}
	events, _ = r2.after(4995, 100)
	if len(events) != 5 || events[0].Seq != 4996 {
		t.Fatalf("after compaction: %+v", events)
	}
}

// newTestKernel registers a kernel without a process, for event tests.
func newTestKernel(s *Service, opts Options) *kernel {
	k := &kernel{
		svc:        s,
		id:         randomHex(8),
		notebook:   "/nb.ipynb",
		spec:       Spec{Name: "fake", DisplayName: "Fake"},
		generation: 1,
		state:      KernelIdle,
		runs:       map[string]*run{},
		ring:       newEventRing(opts.MaxEvents, opts.MaxEventBytes),
		notify:     make(chan struct{}),
		gone:       make(chan struct{}),
	}
	s.mu.Lock()
	s.kernels[k.id] = k
	s.mu.Unlock()
	return k
}

func (k *kernel) testEmit(msgType string) {
	k.mu.Lock()
	defer k.mu.Unlock()
	k.emitLocked(Event{MsgType: msgType, Content: json.RawMessage(`{}`)})
}

func TestEventsLongPoll(t *testing.T) {
	s := New(Options{})
	defer s.Close()
	k := newTestKernel(s, Options{})
	ctx := context.Background()

	start := time.Now()
	page, err := s.Events(ctx, EventsRequest{Kernel: k.id, WaitMs: 50})
	if err != nil || len(page.Events) != 0 || page.Next != 0 || time.Since(start) < 40*time.Millisecond {
		t.Fatalf("empty poll: %+v %v after %v", page, err, time.Since(start))
	}
	if page.Info.ID != k.id || page.Info.State != KernelIdle {
		t.Fatalf("page info %+v", page.Info)
	}

	// Many pollers wait for the same event and all wake.
	const pollers = 8
	var wg sync.WaitGroup
	results := make(chan EventsPage, pollers)
	for range pollers {
		wg.Go(func() {
			page, err := s.Events(ctx, EventsRequest{Kernel: k.id, WaitMs: 10000})
			if err != nil {
				t.Error(err)
			}
			results <- page
		})
	}
	time.Sleep(50 * time.Millisecond)
	k.testEmit("stream")
	wg.Wait()
	close(results)
	for page := range results {
		if len(page.Events) != 1 || page.Events[0].Seq != 1 || page.Next != 1 {
			t.Fatalf("poller page %+v", page)
		}
	}

	// A poller that is behind gets events at once.
	k.testEmit("stream")
	k.testEmit("stream")
	page, _ = s.Events(ctx, EventsRequest{Kernel: k.id, After: 1, WaitMs: 10000, Limit: 1})
	if len(page.Events) != 1 || page.Events[0].Seq != 2 || page.Next != 2 {
		t.Fatalf("limit page %+v", page)
	}

	// The caller's context ends a poll.
	cctx, cancel := context.WithTimeout(ctx, 30*time.Millisecond)
	defer cancel()
	if _, err := s.Events(cctx, EventsRequest{Kernel: k.id, After: 3, WaitMs: 10000}); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("cancelled poll: %v", err)
	}

	// Removal wakes pollers.
	done := make(chan EventsPage, 1)
	go func() {
		page, _ := s.Events(ctx, EventsRequest{Kernel: k.id, After: 3, WaitMs: 10000})
		done <- page
	}()
	time.Sleep(30 * time.Millisecond)
	s.remove(k)
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("removing the kernel did not wake its poller")
	}
	if _, err := s.Events(ctx, EventsRequest{Kernel: k.id}); !errors.Is(err, ErrKernelNotFound) {
		t.Fatalf("removed kernel: %v", err)
	}
}

func TestEventsTruncated(t *testing.T) {
	s := New(Options{})
	defer s.Close()
	k := newTestKernel(s, Options{MaxEvents: 4})
	for range 10 {
		k.testEmit("stream")
	}
	page, err := s.Events(context.Background(), EventsRequest{Kernel: k.id, After: 2})
	if err != nil {
		t.Fatal(err)
	}
	if !page.Truncated || len(page.Events) != 4 || page.Events[0].Seq != 7 || page.Next != 10 {
		t.Fatalf("page %+v", page)
	}
	page, _ = s.Events(context.Background(), EventsRequest{Kernel: k.id, After: 6})
	if page.Truncated || len(page.Events) != 4 {
		t.Fatalf("not truncated: %+v", page)
	}
}

func TestEventsCloseWakesPollers(t *testing.T) {
	s := New(Options{})
	k := newTestKernel(s, Options{})
	done := make(chan error, 1)
	go func() {
		_, err := s.Events(context.Background(), EventsRequest{Kernel: k.id, WaitMs: 20000})
		done <- err
	}()
	time.Sleep(30 * time.Millisecond)
	s.Close()
	select {
	case err := <-done:
		if err == nil {
			t.Fatal("poll succeeded after Close")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("Close did not wake a poller")
	}
	if _, err := s.Specs(context.Background()); !errors.Is(err, ErrClosed) {
		t.Fatalf("specs after close: %v", err)
	}
}

func TestRunRetentionInInfo(t *testing.T) {
	s := New(Options{})
	defer s.Close()
	k := newTestKernel(s, Options{})
	k.mu.Lock()
	for i := range maxRetainedRuns + 20 {
		r := &run{info: RunInfo{RunID: fmt.Sprint(i), Generation: 1}}
		k.addRunLocked(r)
		if i >= 3 {
			k.finishRunLocked(r, RunDone)
		}
	}
	info := k.infoLocked()
	k.mu.Unlock()
	if len(info.Runs) != 3+maxInfoFinished {
		t.Fatalf("info runs %d", len(info.Runs))
	}
	for i := range 3 {
		if info.Runs[i].State != RunQueued {
			t.Fatalf("active run %d dropped: %+v", i, info.Runs[i])
		}
	}
	if len(k.runs) != 3+maxRetainedRuns {
		t.Fatalf("retained runs %d", len(k.runs))
	}
}

func TestRunSourceLifetime(t *testing.T) {
	s := New(Options{})
	defer s.Close()
	k := newTestKernel(s, Options{})
	p := newProcess(k.generation)
	l, addr := listenPeer(t)
	p.shell = newSocket(zmtpDealer, addr, nil)
	defer p.shell.Close()
	peer := acceptPeer(t, l, "ROUTER")
	k.proc = p
	defer func() { k.proc = nil }()

	// The first cell waits for startup. Later executions send immediately.
	// The retained run metadata, not copies of these cells, serves rejoining
	// shells while the kernel is busy and after it finishes.
	var retained int
	for i := range 12 {
		code := fmt.Sprintf("# cell %d\n", i) + strings.Repeat("x", 32<<10)
		info, err := s.Execute(t.Context(), ExecuteRequest{Kernel: k.id, CellID: "cell", SourceDigest: "digest", Code: code})
		if err != nil {
			t.Fatal(err)
		}
		if i == 0 {
			k.becomeReady(p, kernelInfoReply{}, "started")
		}
		m, err := decodeMessage(p.key, peer.recv(t))
		var content struct{ Code string }
		if err != nil || m.Header.MsgID != info.RunID || json.Unmarshal(m.Content, &content) != nil || content.Code != code {
			t.Fatalf("run %d: kernel received the wrong cell: %v", i, err)
		}
		retained += len(k.runs[info.RunID].code)
		k.receive(p, "shell", message{Header: header{MsgType: "execute_reply"}, Parent: m.Header, Content: json.RawMessage(`{"status":"ok"}`)})
		k.receive(p, "iopub", message{Header: header{MsgType: "status"}, Parent: m.Header, Content: json.RawMessage(`{"execution_state":"idle"}`)})
	}
	page, err := s.Events(t.Context(), EventsRequest{Kernel: k.id})
	if err != nil || len(page.Info.Runs) != 12 {
		t.Fatalf("rejoin: runs=%d err=%v", len(page.Info.Runs), err)
	}
	finished := 0
	for _, info := range page.Info.Runs {
		if info.SourceDigest != "digest" || info.State != RunDone {
			t.Fatalf("lost run identity or completion: %+v", info)
		}
		finished += len(k.runs[info.RunID].code)
	}
	if retained != 0 || finished != 0 {
		t.Fatalf("run records retained %d source bytes after sending and %d after completion", retained, finished)
	}
}

func TestUnsentRunReleasesSourceOnShutdown(t *testing.T) {
	s := New(Options{})
	defer s.Close()
	k := newTestKernel(s, Options{})
	info, err := s.Execute(t.Context(), ExecuteRequest{Kernel: k.id, Code: "queued", CellID: "cell"})
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Shutdown(t.Context(), k.id); err != nil {
		t.Fatal(err)
	}
	r := k.runs[info.RunID]
	if r.info.State != RunAborted || r.code != "" {
		t.Fatalf("queued run after shutdown: state=%s retained=%d", r.info.State, len(r.code))
	}
}

// A caller learns the newest sequence by asking for events after the largest
// value. That must answer with no events, not overflow the window index.
func TestRingAfterPastNewestReturnsNothing(t *testing.T) {
	r := newEventRing(8, 1<<20)
	for i := range 3 {
		r.add(Event{MsgType: "stream", Content: json.RawMessage(fmt.Sprintf(`{"i":%d}`, i))})
	}
	for _, after := range []uint64{3, 4, 1 << 40, ^uint64(0)} {
		if events, truncated := r.after(after, 100); len(events) != 0 || truncated {
			t.Fatalf("after %d: %+v %v", after, events, truncated)
		}
	}
	if last := r.last(); last != 3 {
		t.Fatalf("last = %d", last)
	}
}
