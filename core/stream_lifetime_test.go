package core

import (
	"context"
	"net"
	"os"
	"path/filepath"
	"testing"
	"testing/synctest"
	"time"

	"crude/core/coreprotocol"
	"crude/core/corewire"
	"crude/workspace/document"
	"crude/workspace/eventbus"
	"crude/workspace/terminalruntime"
)

func TestServiceMailboxCancellationRetiresBlockedSenders(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		a := &actor{stop: make(chan struct{}), serviceEvents: make(chan any, 256)}
		defer close(a.stop)
		bus := eventbus.New()
		bus.SetSink(a)
		for i := range cap(a.serviceEvents) {
			bus.Send(i)
		}
		ctx, cancel := context.WithCancel(t.Context())
		result := make(chan bool, 1)
		go func() { result <- bus.SendContext(ctx, "stale") }()
		synctest.Wait()
		if len(result) != 0 {
			t.Fatal("full mailbox discarded a live event")
		}
		cancel()
		synctest.Wait()
		select {
		case delivered := <-result:
			if delivered {
				t.Fatal("cancelled handoff reported delivery")
			}
		default:
			t.Fatal("cancelled producer still waiting for the actor")
		}
		for i := range cap(a.serviceEvents) {
			if got := <-a.serviceEvents; got != i {
				t.Fatal("cancelled sender displaced an admitted event:", got)
			}
		}
	})
}

type observedAckStream struct {
	corewire.Stream
	read chan struct{}
}

func (s observedAckStream) Read(b []byte) (int, error) {
	n, err := s.Stream.Read(b)
	if n > 0 {
		select {
		case s.read <- struct{}{}:
		default:
		}
	}
	return n, err
}

func TestIdleDocumentResetAndExplicitCloseReleaseResources(t *testing.T) {
	r, root := resourceRuntime(t)
	client, ws := topicResourceConnection(t, r, root, "idle-document")
	r.mu.Lock()
	c := r.clients[client.Owner().ClientID]
	r.mu.Unlock()
	path := filepath.Join(root, "idle.txt")
	const saved = "savepoint"
	if err := os.WriteFile(path, []byte(saved), 0600); err != nil {
		t.Fatal(err)
	}
	var doc document.Snapshot
	resourceTopicCall(t, client, ws, coreprotocol.DocumentOpen, &coreprotocol.DocumentOpenRequest{Path: path}, &doc)
	a, b := net.Pipe()
	shell := corewire.NewMux(a, corewire.CarrierLocal, true)
	server := corewire.NewMux(b, corewire.CarrierLocal, false)
	defer shell.Close()
	defer server.Close()
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	peer, err := shell.OpenStream(ctx, corewire.ClassInteractive)
	if err != nil {
		t.Fatal(err)
	}
	stream, err := server.AcceptStream(ctx)
	if err != nil {
		t.Fatal(err)
	}
	topic := observedAckStream{stream, make(chan struct{}, 1)}
	joined := make(chan struct{})
	go func() {
		defer close(joined)
		c.serveDocumentTopic(ctx, topic, corewire.NewReader(topic, corewire.MaxMessage), coreprotocol.Open{WorkspaceID: ws, Key: doc.ID})
	}()
	raw, err := corewire.NewReader(peer, corewire.MaxMessage).Next()
	if err != nil {
		t.Fatal(err)
	}
	var header coreprotocol.TopicHeader
	var update coreprotocol.DocumentUpdate
	rest, err := coreprotocol.DecodePrefix(raw, &header)
	if err != nil || coreprotocol.Decode(rest, &update) != nil || update.Snapshot == nil || string(update.Snapshot.Saved) != saved {
		t.Fatal("document did not arrive with its savepoint")
	}
	if err := send(peer, &coreprotocol.TopicAck{Seq: header.Seq}); err != nil {
		t.Fatal(err)
	}
	select {
	case <-topic.read: // RST cannot discard the pending ACK
	case <-ctx.Done():
		t.Fatal("missing ACK")
	}
	if err := peer.Close(); err != nil {
		t.Fatal(err)
	}
	select {
	case <-joined:
	case <-time.After(time.Second):
		t.Error("idle document producer waited for another edit after its peer left")
		cancel()
		<-joined
	}
	key := ws + "/" + doc.ID
	c.topicMu.Lock()
	view := c.documentTopicViews[key]
	c.topicMu.Unlock()
	if view == nil || string(view.current.saved) != saved {
		t.Fatal("a stream reset discarded the open document's resume state")
	}
	resourceTopicCall(t, client, ws, coreprotocol.DocumentClose, &coreprotocol.DocumentReadRequest{ID: doc.ID}, nil)
	c.topicMu.Lock()
	defer c.topicMu.Unlock()
	if c.documentTopicViews[key] != nil {
		t.Error("explicit document close retained the saved bytes")
	}
}

func TestTerminalCloseReleasesPeerGridAfterUnmount(t *testing.T) {
	r, root := resourceRuntime(t)
	owner, ws := topicResourceConnection(t, r, root, "controller")
	peer, _ := topicResourceConnection(t, r, root, "viewer")
	r.mu.Lock()
	c := r.clients[peer.Owner().ClientID]
	r.mu.Unlock()
	var terminal terminalruntime.Info
	resourceTopicCall(t, owner, ws, coreprotocol.TerminalCreate, &terminalruntime.CreateOptions{Command: "/bin/sleep", Args: []string{"60"}, Cols: 120, Rows: 40}, &terminal)
	grid := make(chan error, 1)
	sub := peer.SubscribeTerminal(t.Context(), ws, terminal.ID, func(p terminalruntime.Projection, err error) {
		select {
		case grid <- err:
		default:
		}
	})
	defer sub.Close()
	select {
	case err := <-grid:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("no grid received")
	}
	sub.Close()
	c.topicMu.Lock()
	running := c.topicRunning[ws+"/terminal/"+terminal.ID]
	c.topicMu.Unlock()
	if running != nil {
		select {
		case <-running:
		case <-time.After(3 * time.Second):
			t.Fatal("unmounted grid did not stop streaming")
		}
	}
	key := ws + "/" + terminal.ID
	c.topicMu.Lock()
	view := c.terminalViews[key]
	c.topicMu.Unlock()
	if view == nil || len(view.current.projection.Grid.Cells) != 40 {
		t.Fatal("unmount discarded the live grid's resume state")
	}
	resourceTopicCall(t, owner, ws, coreprotocol.TerminalClose, &coreprotocol.TerminalIDRequest{ID: terminal.ID}, nil)
	c.topicMu.Lock()
	defer c.topicMu.Unlock()
	if c.terminalViews[key] != nil {
		t.Error("closed terminal retained the peer's grid and row encoder")
	}
}
