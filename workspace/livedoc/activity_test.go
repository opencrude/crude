package livedoc

import (
	"errors"
	"testing"

	"crude/workspace/document"
)

func TestTryUnsavedCountCountsOnlyDirtyDocuments(t *testing.T) {
	s := &Service{docs: map[string]*liveDocument{
		"saved":   {snapshot: document.Snapshot{Path: "saved.txt"}},
		"edited":  {snapshot: document.Snapshot{Path: "edited.txt", Dirty: true}},
		"unnamed": {snapshot: document.Snapshot{Dirty: true}},
	}}
	if count, ok := s.TryUnsavedCount(); count != 2 || !ok {
		t.Fatalf("unsaved = %d, %v", count, ok)
	}
	s.docs["edited"].snapshot.Dirty = false
	s.docs["unnamed"].snapshot.Dirty = false
	if count, ok := s.TryUnsavedCount(); count != 0 || !ok {
		t.Fatalf("saved documents did not read as observed zero: %d, %v", count, ok)
	}
}

func TestTryUnsavedCountDoesNotWaitOrGuess(t *testing.T) {
	s := &Service{}
	s.mu.Lock()
	if _, ok := s.TryUnsavedCount(); ok {
		t.Fatal("a held document lock was reported as a measured zero")
	}
	s.mu.Unlock()
	s.stateErr = errors.New("recovery not available")
	if _, ok := s.TryUnsavedCount(); ok {
		t.Fatal("failed recovery cannot establish that all files were saved")
	}
}
