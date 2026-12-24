package remote

import (
	"context"
	"net"
	"runtime"
	"strconv"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"
	"weak"

	"crude/core/coreclient"
	"crude/core/coreprotocol"
	"crude/core/shellport"
	"crude/workspace"
	"crude/workspace/eventbus"
	"crude/workspace/fileio"
)

type stalledFailureSink struct {
	waiting  atomic.Int32
	failures chan shellport.ReplicaFailureMsg
}

func (s *stalledFailureSink) Send(msg any) { s.SendContext(context.Background(), msg) }
func (s *stalledFailureSink) SendContext(ctx context.Context, msg any) bool {
	s.waiting.Add(1)
	defer s.waiting.Add(-1)
	select {
	case s.failures <- msg.(shellport.ReplicaFailureMsg):
		return true
	case <-ctx.Done():
		return false
	}
}

func TestReconnectRetiresClosedDocumentFailures(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		a, b := net.Pipe()
		holdingCore(t, a, "", nil, func(_ coreprotocol.Open, _ []byte) coreprotocol.Value {
			// A malformed reopen reply must report a failure only while mounted.
			return &coreprotocol.Empty{}
		})
		client, err := coreclient.Dial(t.Context(), coreclient.SingleCarrier(b), "reopen")
		if err != nil {
			t.Fatal(err)
		}
		ctx, cancel := context.WithCancel(t.Context())
		w := &Workspace{client: client, id: "ws", ctx: ctx, cancel: cancel, busSet: make(chan struct{}), stop: make(chan struct{}), liveDocumentTopics: make(map[string]*liveDocumentTopic)}
		w.documents = newDocumentService(w)
		defer w.Close()
		sink := &stalledFailureSink{failures: make(chan shellport.ReplicaFailureMsg)}
		bus := eventbus.New()
		bus.SetSink(sink)
		w.SetEventBus(bus)
		close(w.busSet)
		for i := range 16 {
			id := strconv.Itoa(i)
			w.liveDocumentTopics[id] = &liveDocumentTopic{path: id, cancel: func() {}}
			w.startDocumentTopics(client)
			synctest.Wait()
			if i == 0 {
				if got := <-sink.failures; got.Operation != "Reopen document" || got.Error == "" {
					t.Fatalf("missing active reopen failure: %+v", got)
				}
			}
			if err := w.CloseDocument(ctx, id); err != nil {
				t.Fatal(err)
			}
			synctest.Wait()
		}
		if n := sink.waiting.Load(); n != 0 {
			t.Fatalf("%d retired documents still waiting to deliver errors to Update", n)
		}
	})
}

type stalledSearchSink struct {
	active  atomic.Int32
	results chan workspace.ProjectSearchResult
}

func (s *stalledSearchSink) Send(msg any) {
	s.SendContext(context.Background(), msg)
}

func (s *stalledSearchSink) SendContext(ctx context.Context, msg any) bool {
	s.active.Add(1)
	defer s.active.Add(-1)
	select {
	case s.results <- msg.(workspace.ProjectSearchCompletedMsg).Result:
		return true
	case <-ctx.Done():
		return false
	}
}

func searchDeliveryFixture(t testing.TB) (*Workspace, *stalledSearchSink) {
	t.Helper()
	a, b := net.Pipe()
	holdingCore(t, a, "", nil, func(open coreprotocol.Open, payload []byte) coreprotocol.Value {
		if open.Method != coreprotocol.FilesSearch {
			return &coreprotocol.Empty{}
		}
		var request coreprotocol.FileSearchRequest
		if err := coreprotocol.Decode(payload, &request); err != nil {
			t.Error(err)
		}
		return &coreprotocol.FileSearchResult{Matches: []fileio.ProjectSearchMatch{{LineText: request.Query}}}
	})
	client, err := coreclient.Dial(t.Context(), coreclient.SingleCarrier(b), "search")
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	w := &Workspace{client: client, id: "ws", ctx: ctx, cancel: cancel, busSet: make(chan struct{}), stop: make(chan struct{})}
	w.documents = newDocumentService(w)
	t.Cleanup(func() {
		if err := w.Close(); err != nil {
			t.Error(err)
		}
	})
	sink := &stalledSearchSink{results: make(chan workspace.ProjectSearchResult)}
	bus := eventbus.New()
	bus.SetSink(sink)
	w.SetEventBus(bus)
	close(w.busSet)
	return w, sink
}

func BenchmarkSearchReplacement(b *testing.B) {
	w, sink := searchDeliveryFixture(b)
	go func() {
		for {
			select {
			case <-sink.results:
			case <-w.stop:
				return
			}
		}
	}()
	b.ReportAllocs()
	b.ResetTimer()
	for i := range b.N {
		w.StartProjectSearch("needle", fileio.ProjectSearchOptions{})
		if i%64 == 63 {
			w.CancelProjectSearch()
		}
	}
	b.StopTimer()
	w.CancelProjectSearch()
	w.search.Close()
}

func TestSearchBacklogAtStalledSink(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w, sink := searchDeliveryFixture(t)
		for i := range 256 {
			w.StartProjectSearch(strconv.Itoa(i), fileio.ProjectSearchOptions{})
			synctest.Wait()
		}
		n := sink.active.Load()
		t.Logf("blocked after 256 searches: %d", n)
		for range n {
			result := <-sink.results
			if result.Err != nil || len(result.Matches) != 1 || result.Matches[0].LineText != "255" {
				t.Fatalf("wrong search reached Update: %+v", result)
			}
		}
		if n != 1 {
			t.Fatalf("want only current result; got %d blocked senders", n)
		}
	})
}

func FuzzSearchDeliveryLifetime(f *testing.F) {
	f.Add([]byte("sssssscsscscs"))
	f.Add([]byte("sssssssssssssss"))
	f.Fuzz(func(t *testing.T, events []byte) {
		synctest.Test(t, func(t *testing.T) {
			w, sink := searchDeliveryFixture(t)
			// Complete each individual RPC while Update is stalled. Cancelling
			// the next scan must also retire the previous delivery.
			for i, op := range events[:min(len(events), 64)] {
				want := int32(1)
				if op == 'c' {
					w.CancelProjectSearch()
					want = 0
				} else {
					w.StartProjectSearch(strconv.Itoa(i), fileio.ProjectSearchOptions{})
				}
				synctest.Wait()
				if n := sink.active.Load(); n != want {
					t.Errorf("after %d actions, %d blocked search results; want %d", i+1, n, want)
					for range n {
						<-sink.results
					}
					return
				}
			}
			id := w.StartProjectSearch("latest", fileio.ProjectSearchOptions{})
			synctest.Wait()
			select {
			case result := <-sink.results:
				if result.RequestID != id || result.Err != nil || len(result.Matches) != 1 || result.Matches[0].LineText != "latest" {
					t.Fatalf("wrong search reached Update: %+v", result)
				}
			default:
				t.Fatal("latest search did not reach Update")
			}
			w.StartProjectSearch("closing", fileio.ProjectSearchOptions{})
			synctest.Wait()
			_ = w.Close()
			if sink.active.Load() != 0 {
				t.Error("workspace close left a search result waiting on Update")
				<-sink.results
			}
		})
	})
}

func TestClosedReplicaCanBeCollected(t *testing.T) {
	closed := func() weak.Pointer[Workspace] {
		ctx, cancel := context.WithCancel(context.Background())
		w := &Workspace{ctx: ctx, cancel: cancel, busSet: make(chan struct{}), stop: make(chan struct{})}
		w.documents = newDocumentService(w)
		w.StartReplica()
		if err := w.Close(); err != nil {
			t.Fatal(err)
		}
		return weak.Make(w)
	}()
	runtime.GC()
	if closed.Value() != nil {
		t.Fatal("detached replica retained after Close")
	}
}

func TestReconnectCannotInstallAfterClose(t *testing.T) {
	a, b := net.Pipe()
	holdingCore(t, a, "", nil, func(_ coreprotocol.Open, _ []byte) coreprotocol.Value {
		return &coreprotocol.AttachResult{WorkspaceID: "ws"}
	})
	client, err := coreclient.Dial(t.Context(), coreclient.SingleCarrier(b), "reconnect")
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	attached := make(chan struct{})
	w := &Workspace{ctx: ctx, cancel: cancel, stop: make(chan struct{}), logger: nopLogger{}, dial: func(attempt context.Context, _ string) (*coreclient.Client, error) {
		context.AfterFunc(attempt, func() { close(attached) })
		return client, nil
	}}
	w.connMu.Lock()
	done := make(chan bool, 1)
	go func() { _, ok := w.reconnect(); done <- ok }()
	select {
	case <-attached: // successful RPC returned; publication waits for connMu
	case <-time.After(5 * time.Second):
		w.connMu.Unlock()
		t.Fatal("attachment failed to finish")
	}
	cancel()
	close(w.stop)
	w.connMu.Unlock()
	ok := <-done
	w.wg.Wait()
	if ok || w.client != nil || client.Err() == nil {
		t.Fatal("reconnect installed a new carrier after shutdown")
	}
}

func TestWorkspaceIdentityDuringReconnect(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		a, b := net.Pipe()
		attaching := make(chan struct{})
		holdingCore(t, a, "", nil, func(_ coreprotocol.Open, _ []byte) coreprotocol.Value {
			close(attaching)
			return &coreprotocol.AttachResult{WorkspaceID: "ws"}
		})
		client, err := coreclient.Dial(t.Context(), coreclient.SingleCarrier(b), "reconnect")
		if err != nil {
			t.Fatal(err)
		}
		defer client.Close()
		ctx, cancel := context.WithCancel(t.Context())
		w := &Workspace{id: "ws", namespace: "remote", ctx: ctx, cancel: cancel, stop: make(chan struct{}), logger: nopLogger{},
			dial: func(context.Context, string) (*coreclient.Client, error) { return client, nil }}
		w.documents = newDocumentService(w)
		defer w.Close()
		observed := make(chan bool, 1)
		go func() {
			<-attaching
			observed <- w.WorkspaceID() == "ws" && w.DraftWorkspaceID() == "remote:ws"
		}()
		if _, ok := w.reconnect(); !ok || !<-observed {
			t.Fatal("reconnect changed the workspace or draft identity")
		}
	})
}
