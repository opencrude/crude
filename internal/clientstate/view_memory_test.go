package clientstate

import (
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"testing"
)

// A new terminal or paired device has no authority to restore a different
// profile's view, even when both attach to exactly the same workspace.
func TestViewMemoryIsPrivatePerClient(t *testing.T) {
	ctx := context.Background()
	s, err := Open(filepath.Join(t.TempDir(), "private.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = s.Close() }()
	left, right := attach(t, s, "left-terminal"), attach(t, s, "right-terminal")
	if _, err := s.LoadViewMemory(ctx, left, "workspace"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("first load: %v", err)
	}
	if err := s.SaveViewMemory(ctx, left, "workspace", json.RawMessage(`{"minimized":["a"]}`)); err != nil {
		t.Fatal(err)
	}
	if err := s.SaveViewMemory(ctx, right, "workspace", json.RawMessage(`{"minimized":[]}`)); err != nil {
		t.Fatal(err)
	}
	got, err := s.LoadViewMemory(ctx, left, "workspace")
	if err != nil || string(got) != `{"minimized":["a"]}` {
		t.Fatalf("left kept %s err=%v", got, err)
	}
	fresh := attach(t, s, "new-terminal")
	if got, err := s.LoadViewMemory(ctx, fresh, "workspace"); !errors.Is(err, ErrNotFound) || got != nil {
		t.Fatalf("a new profile inherited another client's workspace: %s, %v", got, err)
	}
	if _, err := s.LoadViewMemory(ctx, fresh, "other"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("another workspace leaked a record: %v", err)
	}
	if err := s.Release(ctx, left.ClientID, left.Epoch); err != nil {
		t.Fatal(err)
	}
	if err := s.SaveViewMemory(ctx, left, "workspace", json.RawMessage(`{}`)); !errors.Is(err, ErrStaleEpoch) {
		t.Fatalf("released epoch wrote: %v", err)
	}
	if err := s.SaveViewMemory(ctx, right, "workspace", json.RawMessage(`not json`)); !errors.Is(err, ErrInvalid) {
		t.Fatalf("invalid payload: %v", err)
	}
}
