package provider

import (
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
)

// A connection that the server drops before any answer, on every attempt, is
// a failure. It once read as the end of an empty, complete response, so a turn
// during a network outage ended as if the model had finished.
func TestDroppedConnectionIsNotTheEndOfAResponse(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// Read the request first, so that closing ends the connection
		// instead of resetting it.
		_, _ = io.Copy(io.Discard, r.Body)
		conn, _, err := w.(http.Hijacker).Hijack()
		if err != nil {
			t.Error(err)
			return
		}
		_ = conn.Close()
	}))
	defer srv.Close()
	p := FromPreset("openai-chat", "key", srv.URL)
	c, err := p.Client(WithMaxAttempts(2))
	if err != nil {
		t.Fatal(err)
	}
	stream, err := c.Stream(t.Context(), &ChatRequest{Model: "m", Messages: []ChatMessage{NewTextMessage("user", "hi")}})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = stream.Close() }()
	_, err = stream.Next()
	if _, exhausted := errors.AsType[*ExhaustedError](err); errors.Is(err, io.EOF) || !exhausted || !errors.Is(err, io.ErrUnexpectedEOF) {
		t.Fatalf("want an exhausted transport failure, got %v", err)
	}
}
