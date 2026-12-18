package docsave

import (
	"context"
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"io"
	"net"
	"os"
	"path/filepath"
	"testing"
	"time"

	"crude/workspace/document"
)

func TestPermissionBoundToOneSave(t *testing.T) {
	r := Request{BufferID: "a", Revision: 1, Path: filepath.Join(t.TempDir(), "one"), Reason: Manual, Data: []byte("hello")}
	client, helper := net.Pipe()
	defer client.Close()
	defer helper.Close()
	session := newSession(client, requestDigest(r), func() { _ = client.Close() })
	defer session.Close()
	p := &permission{session: session, digest: requestDigest(r)}
	for _, mutate := range []func(*Request){
		func(q *Request) { q.Revision++ }, func(q *Request) { q.Reason = AfterDelay },
		func(q *Request) { q.Reason = Recreate },
		func(q *Request) { q.Data = []byte("changed") }, func(q *Request) { q.Path += "other" },
		func(q *Request) { q.ExpectedExist = true }, func(q *Request) { q.ExpectedHash[0]++ },
	} {
		q := r
		mutate(&q)
		if !errors.Is(p.commit(t.Context(), q).Err, document.ErrRevision) {
			t.Fatal("accepted a different save")
		}
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if !errors.Is(p.commit(ctx, r).Err, context.Canceled) {
		t.Fatal("cancelled save admitted")
	}
	data, err := r.MarshalMsg(nil)
	if err != nil {
		t.Fatal(err)
	}
	go func() { _, _ = io.CopyN(io.Discard, helper, int64(len(data)+4)); _ = helper.Close() }()
	if result := p.commit(t.Context(), r); !errors.Is(result.Err, ErrUncertain) || result.Committed {
		t.Fatal("missing reply treated as refusal or success")
	}
	if session.Active() {
		t.Fatal("a broken helper pipe kept the session")
	}
}

// fakeHelper answers each framed save like the elevated helper, after it
// writes the requested bytes itself.
func fakeHelper(t *testing.T, conn net.Conn, saves chan<- Request) {
	t.Helper()
	go func() {
		defer close(saves)
		for {
			var size [4]byte
			if _, err := io.ReadFull(conn, size[:]); err != nil {
				return
			}
			data := make([]byte, binary.BigEndian.Uint32(size[:]))
			if _, err := io.ReadFull(conn, data); err != nil {
				return
			}
			var r Request
			if _, err := r.UnmarshalMsg(data); err != nil {
				return
			}
			status := saved
			if os.WriteFile(r.Path, r.Data, 0o600) != nil {
				status = refused
			}
			saves <- r
			if _, err := conn.Write([]byte{status}); err != nil {
				return
			}
		}
	}()
}

// Approved access serves later manual saves of the window without another
// prompt, like a sudo timestamp, and ends when it is idle.
func TestSessionServesLaterManualSavesUntilIdle(t *testing.T) {
	previous := idleLimit
	idleLimit = 200 * time.Millisecond
	t.Cleanup(func() { idleLimit = previous })
	dir := t.TempDir()
	first := Request{BufferID: "a", Revision: 1, Path: filepath.Join(dir, "hosts"), Reason: Manual, Data: []byte("first")}
	client, helper := net.Pipe()
	defer helper.Close()
	saves := make(chan Request, 4)
	fakeHelper(t, helper, saves)
	session := newSession(client, requestDigest(first), func() { _ = client.Close() })
	if result := (&permission{session: session, digest: requestDigest(first)}).commit(t.Context(), first); !result.Committed || result.Err != nil {
		t.Fatalf("approved save: %+v", result)
	}
	second := Request{BufferID: "b", Revision: 4, Path: filepath.Join(dir, "other"), ExpectedHash: sha256.Sum256(nil), Reason: Manual, Data: []byte("second")}
	if result := (&permission{session: session}).commit(t.Context(), second); !result.Committed || result.Err != nil {
		t.Fatalf("later save in the same window: %+v", result)
	}
	if got := []string{(<-saves).Path, (<-saves).Path}; got[0] != first.Path || got[1] != second.Path {
		t.Fatalf("helper saves %q", got)
	}
	automatic := second
	automatic.Reason = AfterDelay
	if result := (&permission{session: session}).commit(t.Context(), automatic); !errors.Is(result.Err, document.ErrRevision) {
		t.Fatalf("an automatic save used administrator access: %+v", result)
	}
	deadline := time.Now().Add(5 * time.Second)
	for session.Active() && time.Now().Before(deadline) {
		time.Sleep(20 * time.Millisecond)
	}
	if session.Active() {
		t.Fatal("idle access did not end")
	}
	if result := (&permission{session: session}).commit(t.Context(), second); !errors.Is(result.Err, errSessionEnded) || result.Committed {
		t.Fatalf("ended access still saved: %+v", result)
	}
	if _, open := <-saves; open {
		t.Fatal("the helper received a save after the access ended")
	}
}
