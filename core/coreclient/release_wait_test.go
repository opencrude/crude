package coreclient

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"testing"
	"time"

	"crude/core/coreprotocol"
	"crude/core/corewire"
)

// The core ends a stream one round trip after the caller has the whole result.
// Every request and every opened file waited for that, which doubled their time
// on a slow link.
func TestAKnownResultDoesNotWaitForTheCoreToEndTheStream(t *testing.T) {
	end := make(chan struct{})
	acked := make(chan uint64, 8)
	content := []byte("whole file")
	f := &fakeCore{t: t, handle: func(open coreprotocol.Open, _ []byte, s corewire.Stream) {
		if open.Kind == coreprotocol.StreamBulk {
			digest := sha256.Sum256(content)
			_ = sendValues(s, &coreprotocol.BulkReady{Size: int64(len(content))})
			m := corewire.NewMessage()
			m.B, _ = (&coreprotocol.BulkHeader{Seq: 1}).MarshalMsg(m.B)
			m.B = append(m.B, content...)
			_ = m.Send(s)
			_ = sendValues(s, &coreprotocol.BulkHeader{Seq: 2, Offset: int64(len(content)), Final: true, Digest: hex.EncodeToString(digest[:])})
		} else {
			_ = sendValues(s, &coreprotocol.Reply{Admitted: true})
			_ = sendValues(s, &coreprotocol.Reply{Final: true}, &coreprotocol.ReceiptRequest{RequestID: open.ID})
		}
		reader := corewire.NewReader(s, corewire.MaxMessage)
		for {
			body, err := reader.Next()
			if err != nil {
				break
			}
			var ack coreprotocol.TopicAck
			if coreprotocol.Decode(body, &ack) == nil && ack.Seq != 0 {
				acked <- ack.Seq
			}
		}
		<-end // a long way back
		_ = s.CloseWrite()
	}}
	c := dial(t, f)
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()

	var out coreprotocol.ReceiptRequest
	call, stop := context.WithCancel(ctx)
	if _, err := c.CallWith(call, "workspace", "read", &coreprotocol.Empty{}, &out, CallOptions{ID: "same"}); err != nil || out.RequestID != "same" {
		t.Fatalf("result: %+v %v", out, err)
	}
	stop() // a caller cancels its context when it returns
	if err := c.CallCancellable(ctx, "workspace", "search", &coreprotocol.Empty{}, &out); err != nil {
		t.Fatal(err)
	}
	data, _, err := c.DownloadBulk(ctx, "workspace", coreprotocol.FilesRead, &coreprotocol.Empty{}, nil, 1<<20)
	if err != nil || string(data) != string(content) {
		t.Fatalf("file: %q %v", data, err)
	}
	for range 3 {
		select {
		case <-acked:
		case <-ctx.Done():
			t.Fatal("a result was not acknowledged")
		}
	}
	// The core still holds both results, so they still count.
	c.window.mu.Lock()
	held := c.window.count
	c.window.mu.Unlock()
	if held != 2 {
		t.Fatalf("%d slots are held for 2 results that the core did not release", held)
	}
	early, stopEarly := context.WithTimeout(ctx, 20*time.Millisecond)
	defer stopEarly()
	if _, err := c.CallWith(early, "workspace", "read", &coreprotocol.Empty{}, &out, CallOptions{ID: "same"}); err == nil {
		t.Fatal("a later call with the same identity overtook the release")
	}
	close(end)
	for {
		c.window.mu.Lock()
		held, bytes := c.window.count, c.window.bytes
		c.window.mu.Unlock()
		if held == 0 && bytes == 0 {
			break
		}
		if ctx.Err() != nil {
			t.Fatalf("%d slots and %d bytes were not freed", held, bytes)
		}
		time.Sleep(time.Millisecond)
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.released) != 0 {
		t.Fatal("an acknowledged result was released again:", f.released)
	}
}
