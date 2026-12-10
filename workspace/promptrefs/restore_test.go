package promptrefs

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"crude/agent/prompthistory"
	"crude/agent/sessiondb"
)

func TestRestorePromptRebindsCollidingLabelsAndPreservesBinary(t *testing.T) {
	db, dir := setupRefStoreDB(t)
	t.Cleanup(func() { _ = db.Close() })
	store := New("sess1", dir, db)
	path := filepath.Join(dir, "picture.png")
	if err := os.WriteFile(path, []byte("image contents"), 0600); err != nil {
		t.Fatal(err)
	}
	existing, err := store.CreateReference(sessiondb.CreateRequest{Kind: sessiondb.KindPastedImage, FilePath: path})
	if err != nil {
		t.Fatal(err)
	}
	old := existing
	old.ID, old.SessionID, old.Mime = "other-session-image", "source", "image/png"
	text := "inspect " + old.DisplayName() + " and array[0]"
	entry := prompthistory.Entry{Text: text, Attachments: []prompthistory.Attachment{{Start: 8, End: 8 + len([]rune(old.DisplayName())), Reference: old}}}
	got, ids, err := store.RestorePrompt(entry)
	if err != nil {
		t.Fatal(err)
	}
	if got == text || !strings.Contains(got, "array[0]") || len(ids) != 1 {
		t.Fatalf("collision not rebound or literal brackets changed: %q", got)
	}
	refs := store.ListReferences()
	if len(refs) != 2 {
		t.Fatalf("restore did not import an independent reference: %+v", refs)
	}
	for _, ref := range refs {
		if ref.ID == existing.ID {
			continue
		}
		if ref.SessionID != "sess1" || ref.FilePath == path || ref.Mime != "image/png" || !strings.Contains(got, ref.DisplayName()) {
			t.Fatalf("restored attachment is not sendable in destination: %+v", ref)
		}
		data, err := os.ReadFile(ref.FilePath)
		if err != nil || string(data) != "image contents" {
			t.Fatalf("session-owned snapshot was not retained: %q %v", data, err)
		}
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if _, _, err := store.RestorePrompt(entry); err == nil || len(store.ListReferences()) != 2 {
		t.Fatal("missing media must fail before changing references")
	}
}

func TestRestorePromptLabelsCannotCollideWithLiteralProse(t *testing.T) {
	probe := New("probe", t.TempDir(), nil)
	generated, err := probe.CreateReference(sessiondb.CreateRequest{Kind: sessiondb.KindPastedText, Content: "probe"})
	if err != nil {
		t.Fatal(err)
	}
	store := New("destination", t.TempDir(), nil)
	old := sessiondb.Reference{ID: "source", Kind: sessiondb.KindPastedText, Label: "[source]", Content: "original"}
	entry := prompthistory.Entry{Text: "[source] and literal " + generated.DisplayName(), Attachments: []prompthistory.Attachment{{Start: 0, End: 8, Reference: old}}}
	text, ids, err := store.RestorePrompt(entry)
	if err != nil || len(ids) != 1 {
		t.Fatalf("restore failed: %q %v %v", text, ids, err)
	}
	ref, ok := store.Reference(ids[0].ReferenceID)
	if !ok || ref.DisplayName() == generated.DisplayName() || strings.Count(text, ref.DisplayName()) != 1 || !strings.Contains(text, "literal "+generated.DisplayName()) {
		t.Fatalf("restored chip consumed literal prose: %q %+v", text, ref)
	}
}

func TestRestoreCodeSelectionKeepsCaptionAndDoesNotBindProse(t *testing.T) {
	store := New("destination", t.TempDir(), nil)
	const label = "[one.py:11]"
	old := sessiondb.Reference{ID: "original", Kind: sessiondb.KindCodeSelection,
		Label: label, Title: "one.py:11", Content: "print(1)"}
	entry := prompthistory.Entry{Text: label + " and literal " + label, Attachments: []prompthistory.Attachment{
		{Start: 0, End: len(label), Reference: old},
	}}
	text, ids, err := store.RestorePrompt(entry)
	if err != nil || len(ids) != 1 {
		t.Fatalf("restore failed: %q, %v, %v", text, ids, err)
	}
	ref, ok := store.Reference(ids[0].ReferenceID)
	if !ok || ref.ID == old.ID || ref.Content != old.Content ||
		text != "[one.py:11 (recalled 1)] and literal [one.py:11]" ||
		ref.Caption() != "one.py:11 (recalled 1)" {
		t.Fatalf("inline text and chip do not agree on the restored reference: %q, %+v", text, ref)
	}
}

func TestRestoreNumberedCodeReferenceUsesItsSourceCaption(t *testing.T) {
	store := New("destination", t.TempDir(), nil)
	const generated = "[Code4]"
	const description = "01_one_weight.py:1"
	old := sessiondb.Reference{ID: "original", Kind: sessiondb.KindCodeSelection,
		Label: generated, Title: description, Content: "print(1)", SourcePath: "/sample/01_one_weight.py",
		SourceLine: 1, SourceColumn: 1}
	entry := prompthistory.Entry{Text: generated + " and literal " + generated,
		Attachments: []prompthistory.Attachment{{Start: 0, End: len(generated), Reference: old}}}
	text, ids, err := store.RestorePrompt(entry)
	if err != nil || len(ids) != 1 {
		t.Fatalf("restore failed: %v, references %v", err, ids)
	}
	ref, _ := store.Reference(ids[0].ReferenceID)
	if text != "["+description+"] and literal "+generated || ref.Caption() != description ||
		ref.SourcePath != old.SourcePath || ref.SourceLine != old.SourceLine || ref.SourceColumn != old.SourceColumn {
		t.Fatalf("restore did not keep one caption and exact source: text=%q ref=%+v", text, ref)
	}
}
