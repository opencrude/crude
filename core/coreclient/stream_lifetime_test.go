package coreclient

import (
	"context"
	"errors"
	"net"
	"testing"
	"testing/synctest"
	"time"

	"crude/core/coreprotocol"
	"crude/core/corewire"
	"crude/workspace/fileio"
	"crude/workspace/terminalruntime"
)

func TestSearchCancellationStopsExactCoreScan(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var scan coreprotocol.Open
		cancelled := make(chan struct{})
		joined := false
		client := dial(t, &fakeCore{t: t, handle: func(open coreprotocol.Open, payload []byte, stream corewire.Stream) {
			switch open.Method {
			case coreprotocol.FilesSearch:
				scan = open
				_ = sendValues(stream, &coreprotocol.Reply{Admitted: true})
				select {
				case <-cancelled:
				case <-t.Context().Done():
					return
				}
				if joinedReply(t, stream, nil, &coreprotocol.Fault{Code: "cancelled"}) {
					joined = true
					_ = stream.CloseWrite()
				}
			case coreprotocol.CancelRequest:
				var in coreprotocol.CancelRequestPayload
				if err := coreprotocol.Decode(payload, &in); err != nil || open.WorkspaceID != "ws" || in.RequestID != scan.ID {
					t.Errorf("cancel did not name the active scan: %v %+v", err, in)
				}
				close(cancelled)
				if joinedReply(t, stream, &coreprotocol.BoolResult{OK: true}, nil) {
					_ = stream.CloseWrite()
				}
			default:
				t.Errorf("unexpected method %s", open.Method)
			}
		}})
		ctx, cancel := context.WithCancel(t.Context())
		view := WorkspaceView{Client: client, ID: "ws"}
		result := make(chan error, 1)
		go func() {
			_, err := view.SearchProject(ctx, "needle", fileio.ProjectSearchOptions{})
			result <- err
		}()
		synctest.Wait()
		if scan.ID == "" {
			t.Fatal("search not admitted")
		}
		cancel()
		synctest.Wait()
		if err := <-result; !errors.Is(err, context.Canceled) || !joined {
			t.Fatalf("abandoned core scan: joined=%t, err=%v", joined, err)
		}
	})
}

func TestClosedClientRefusesNewTerminalWorkers(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		client := dial(t, &fakeCore{t: t})
		if err := client.Close(); err != nil {
			t.Fatal(err)
		}
		late := func(error) { t.Error("an input worker called a detached owner") }
		stream := client.OpenTerminalInput(t.Context(), "ws", "term", late)
		if err := stream.Submit(terminalruntime.Input{Kind: "key"}); !errors.Is(err, ErrClosed) {
			t.Error("closed input accepted a key:", err)
		}
		stream.Close()
	})
}

func TestCancelledSubscriptionsDoNotWaitForCarrierClassification(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		a, b := net.Pipe()
		wire := corewire.NewMux(a, corewire.CarrierLocal, true)
		peer := corewire.NewMux(b, corewire.CarrierLocal, false)
		defer wire.Close()
		defer peer.Close()
		c := &Client{carrier: wire, ready: make(chan struct{}), done: make(chan struct{})}
		close(c.ready)
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		var subs []*Subscription
		for i := range 64 {
			sub := c.Subscribe(ctx, "ws", coreprotocol.TopicDocument, string(rune('A'+i)), func(coreprotocol.TopicHeader, []byte) error {
				t.Error("reset delivered a document")
				return nil
			})
			subs = append(subs, sub)
			s, err := peer.AcceptStream(ctx)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := corewire.NewReader(s, 4096).Next(); err != nil {
				t.Fatal(err)
			}
			_ = s.Close()
		}
		synctest.Wait()
		start := time.Now()
		cancel()
		synctest.Wait()
		pending := 0
		for _, sub := range subs {
			select {
			case <-sub.Done():
			default:
				pending++
			}
		}
		c.wg.Wait()
		if pending != 0 {
			t.Fatalf("%d cancelled subscriptions waited %v for carrier status", pending, time.Since(start))
		}
	})
}
