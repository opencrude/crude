package clientstate

import (
	"errors"
	"path/filepath"
	"testing"
)

func TestDocumentNotesCannotOverwriteAnotherProfileOrRevision(t *testing.T) {
	s, err := Open(filepath.Join(t.TempDir(), "state.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	a := DocumentNotes{s, attach(t, s, "left"), "project"}
	b := DocumentNotes{s, attach(t, s, "right"), "project"}
	ctx := t.Context()
	data := []byte(`[{"page":7}]`)
	if err := a.Save(ctx, "book", 0, data); err != nil {
		t.Fatal(err)
	}
	if err := a.Save(ctx, "book", 0, []byte(`[]`)); !errors.Is(err, ErrConflict) {
		t.Fatal(err)
	}
	if v, rev, err := b.Load(ctx, "book"); err != nil || rev != 0 || v != nil {
		t.Fatal("wrong profile read the document")
	}
	if v, rev, err := a.Load(ctx, "book"); err != nil || rev != 1 || string(v) != string(data) {
		t.Fatal("lost notes", err)
	}
	a.Attachment.Epoch++
	if err := a.Save(ctx, "book", 1, []byte(`[]`)); !errors.Is(err, ErrStaleEpoch) {
		t.Fatal(err)
	}
}
