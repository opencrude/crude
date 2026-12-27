package core

import (
	"fmt"
	"testing"

	"crude/core/coreprotocol"
)

// One publication names each file once, and a storm becomes one request to read
// the open folders.
func TestPublicationOfFileChangesIsBounded(t *testing.T) {
	var s workspaceTopicState
	ids := [2]string{"old", "new"}
	s.addFiles([]coreprotocol.FileChange{{Path: "a", Created: true}, {Path: "b"}, {Path: "a", RetiredDiagnosticIDs: ids}, {Path: "a", Removed: true}})
	files := s.pending.Files
	if len(files) != 2 || files[0] != (coreprotocol.FileChange{Path: "a", Created: true, Removed: true, RetiredDiagnosticIDs: ids}) || files[1].Path != "b" {
		t.Fatalf("%+v", files)
	}
	for i := range 100_000 {
		s.addFiles([]coreprotocol.FileChange{{Path: fmt.Sprint(i)}})
	}
	if files := s.pending.Files; len(files) != 1 || !files[0].Resync {
		t.Fatalf("a storm publishes %d entries", len(files))
	}
}
