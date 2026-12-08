package facts

import (
	"fmt"
	"slices"
	"testing"

	"crude/types/insight"
)

func logBatch(id string) insight.Diagnostics {
	return insight.Diagnostics{ID: id, Diagnostics: []insight.LSPDiagnostic{{Message: id}}}
}

// Each reader copies only what changed after its own cursor; a mirror keeps
// the source's identity and revisions.
func TestPathLogReadersCopyOnlyChangesAndMirrorsAgree(t *testing.T) {
	source := NewPathLog()
	source.Put("/a", "1", logBatch("a1"))
	source.Put("/b", "1", logBatch("b1"))
	first := source.Since(insight.DiagnosticCursor{})
	if !first.Reset || len(first.Changed) != 2 {
		t.Fatalf("a new reader must receive every file: %+v", first)
	}
	if source.Put("/a", "1", logBatch("a1")) {
		t.Fatal("an unchanged key advanced the log")
	}
	if again := source.Since(first.Cursor); again.Reset || len(again.Changed)+len(again.Removed) != 0 {
		t.Fatalf("an unchanged log replayed files: %+v", again)
	}
	source.Put("/a", "2", logBatch("a2"))
	source.Remove("/b")
	delta := source.Since(first.Cursor)
	if delta.Reset || len(delta.Changed) != 1 || delta.Changed["/a"].ID != "a2" || !slices.Equal(delta.Removed, []string{"/b"}) {
		t.Fatalf("delta = %+v", delta)
	}
	delta.Changed["/a"].Diagnostics[0].Message = "caller"
	if got, _ := source.Get("/a"); got.Diagnostics[0].Message != "a2" {
		t.Fatal("a reader aliased the log")
	}

	mirror := NewPathLog()
	if paths := mirror.Apply(source.Since(mirror.Cursor())); !slices.Equal(paths, []string{"/a"}) || mirror.Cursor() != source.Cursor() {
		t.Fatalf("mirror reset paths=%v cursor=%+v want %+v", paths, mirror.Cursor(), source.Cursor())
	}
	reader := mirror.Since(insight.DiagnosticCursor{}).Cursor
	source.Put("/c", "1", logBatch("c1"))
	source.Remove("/a")
	if paths := mirror.Apply(source.Since(mirror.Cursor())); !slices.Equal(paths, []string{"/a", "/c"}) {
		t.Fatalf("mirror delta paths = %v", paths)
	}
	shell := mirror.Since(reader)
	if shell.Reset || shell.Changed["/c"].ID != "c1" || !slices.Equal(shell.Removed, []string{"/a"}) {
		t.Fatalf("a shell reading the mirror lost the change: %+v", shell)
	}
}

// A cursor of another log, a future cursor, or one older than the forgotten
// removals gets a reset rather than a partial answer.
func TestPathLogResetsCursorsItCannotAnswer(t *testing.T) {
	log, other := NewPathLog(), NewPathLog()
	log.Put("/kept", "1", logBatch("kept"))
	if changes := log.Since(other.Cursor()); !changes.Reset || len(changes.Changed) != 1 {
		t.Fatal("another log's cursor was answered partially")
	}
	if changes := log.Since(insight.DiagnosticCursor{Log: log.Cursor().Log, Revision: 99}); !changes.Reset {
		t.Fatal("a future cursor was answered partially")
	}
	old := log.Cursor()
	for i := range maxRemovedPaths + 2 {
		path := fmt.Sprintf("/f%d", i)
		log.Put(path, "1", logBatch(path))
		log.Remove(path)
	}
	if changes := log.Since(old); !changes.Reset || len(changes.Changed) != 1 || changes.Changed["/kept"].ID != "kept" {
		t.Fatalf("a cursor older than forgotten removals was not reset: reset=%v changed=%d", changes.Reset, len(changes.Changed))
	}
}

// Every reader picks the same entry for a path: an answer, then a result that
// is not stale, then the most recent change.
func TestPreferPicksOneEntryPerPath(t *testing.T) {
	answered := Header{DocumentID: "b", Answered: true, Changed: 1}
	pending := Header{DocumentID: "a", Changed: 9}
	stale := Header{DocumentID: "c", Answered: true, State: insight.Stale, Changed: 8}
	newer := Header{DocumentID: "d", Answered: true, Changed: 5}
	if !Prefer(answered, pending) || Prefer(stale, answered) || !Prefer(newer, answered) || Prefer(answered, newer) {
		t.Fatal("Prefer order changed")
	}
}
