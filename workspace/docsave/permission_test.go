package docsave

import (
	"context"
	"errors"
	"io"
	"net"
	"path/filepath"
	"testing"

	"crude/workspace/document"
)

func TestPermissionBoundToOneSave(t *testing.T) {
	r := Request{BufferID: "a", Revision: 1, Path: filepath.Join(t.TempDir(), "one"), Reason: Manual, Data: []byte("hello")}
	client, helper := net.Pipe()
	defer client.Close()
	defer helper.Close()
	p := &permission{Conn: client, digest: requestDigest(r)}
	for _, mutate := range []func(*Request){
		func(q *Request) { q.Revision++ }, func(q *Request) { q.Reason = AfterDelay },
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
}
