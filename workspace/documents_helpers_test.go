package workspace

import (
	"os"
	"path/filepath"
	"testing"

	"crude/workspace/docsave"
	"crude/workspace/document"
	"crude/workspace/langserver"
	"crude/workspace/livedoc"
)

// Document fixtures for connected workspace tests. The livedoc package keeps
// its own copies for its white-box tests.

func documentFixture(t *testing.T, text string) (*livedoc.Service, document.Snapshot, document.Owner, document.Owner) {
	t.Helper()
	root := t.TempDir()
	path := filepath.Join(root, "text.txt")
	if err := os.WriteFile(path, []byte(text), 0600); err != nil {
		t.Fatal(err)
	}
	saves := docsave.New()
	lsp := langserver.New(nil)
	s := livedoc.New(root, saves, lsp)
	t.Cleanup(func() { s.Close(); lsp.Close(); saves.Close() })
	a, b := document.Owner{ClientID: "a", Epoch: 1}, document.Owner{ClientID: "b", Epoch: 1}
	snap, err := s.Open(a, "text.txt")
	if err != nil {
		t.Fatal(err)
	}
	peer, err := s.Open(b, path)
	if err != nil || peer.ID != snap.ID {
		t.Fatalf("identity=%v err=%v", peer, err)
	}
	return s, snap, a, b
}

func documentEdit(t *testing.T, s *livedoc.Service, owner document.Owner, id, request string, revision uint64, start, end int, text string) document.Receipt {
	t.Helper()
	r, err := s.Apply(document.Change{Owner: owner, DocumentID: id, RequestID: request, BaseRevision: revision, Edits: []document.Edit{{Start: start, End: end, Text: text}}})
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func documentText(t *testing.T, s *livedoc.Service, id, want string) document.Snapshot {
	t.Helper()
	snap, err := s.Snapshot(id)
	if err != nil || string(snap.Text) != want {
		t.Fatalf("text=%q want=%q err=%v", snap.Text, want, err)
	}
	return snap
}
