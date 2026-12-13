package core

import (
	"os"
	"path/filepath"
	"testing"
	"time"
	"unicode/utf8"

	"crude/workspace/promptrefs"

	"crude/agent/prompthistory"
	"crude/agent/sessiondb"
	"crude/core/coreprotocol"
	"crude/types/control"
	"crude/workspace"
)

func TestCoreHistoryImmutableCrossSession(t *testing.T) {
	h := prompthistory.New()
	path := filepath.Join(t.TempDir(), "history.json")
	a := promptrefs.New("a", t.TempDir(), nil)
	b := promptrefs.New("b", t.TempDir(), nil)
	ref, err := a.CreateReference(sessiondb.CreateRequest{Kind: sessiondb.KindPastedTextFile, Content: "immutable source"})
	if err != nil {
		t.Fatal(err)
	}
	text := "Ω " + ref.DisplayName()
	in := coreprotocol.HistoryCommand{SessionID: "a", Text: text, Attachments: []coreprotocol.HistoryAttachment{{Start: 2, End: utf8.RuneCountInString(text), Reference: referenceView(ref)}}}
	// A client path is ignored in favor of the server reference identity.
	in.Attachments[0].Reference.Reference.FilePath = "/arbitrary/client/path"
	_, err = runHistoryCommand(t.Context(), h, path, "project", a, coreprotocol.HistoryRecord, in)
	if err != nil {
		t.Fatal(err)
	}
	entry := h.Entries()[0]
	if err := os.WriteFile(ref.FilePath, []byte("changed source"), 0600); err != nil {
		t.Fatal(err)
	}
	value, err := runHistoryCommand(t.Context(), h, path, "project", b, coreprotocol.HistoryRestore, coreprotocol.HistoryCommand{SessionID: "b", EntryID: entry.ID})
	if err != nil {
		t.Fatal(err)
	}
	restored := value.(*coreprotocol.HistoryRestoreResult)
	if restored.Text != text || len(restored.Attachments) != 1 || !restored.Attachments[0].Valid(restored.Text) {
		t.Fatalf("bad restore: %+v", restored)
	}
	created := restored.References[0].Reference
	bytes, err := os.ReadFile(created.FilePath)
	if err != nil || string(bytes) != "immutable source" || created.SessionID != "b" {
		t.Fatalf("nonimmutable restore: %q %v", bytes, err)
	}
	if err := os.Remove(entry.Attachments[0].Reference.FilePath); err != nil {
		t.Fatal(err)
	}
	before := len(b.ListReferences())
	if _, err := runHistoryCommand(t.Context(), h, path, "project", b, coreprotocol.HistoryRestore, coreprotocol.HistoryCommand{SessionID: "b", EntryID: entry.ID}); err == nil {
		t.Fatal("missing media downgraded")
	}
	if len(b.ListReferences()) != before {
		t.Fatal("failed import mutated destination")
	}
	in.Attachments[0].Start = 1
	if _, err := runHistoryCommand(t.Context(), h, path, "project", a, coreprotocol.HistoryRecord, in); err == nil {
		t.Fatal("accepted invalid span")
	}
	in.Attachments[0].Start = 2
	in.Attachments[0].Reference.Revision = "stale"
	if _, err := runHistoryCommand(t.Context(), h, path, "project", a, coreprotocol.HistoryRecord, in); err == nil {
		t.Fatal("stale reference downgraded")
	}
}

func TestCoreHistoryImportsOnlyExactSelectedSnapshot(t *testing.T) {
	h := prompthistory.New()
	path := filepath.Join(t.TempDir(), "history.json")
	source := promptrefs.New("source", t.TempDir(), nil)
	destination := promptrefs.New("destination", t.TempDir(), nil)
	one, err := source.CreateReference(sessiondb.CreateRequest{Kind: sessiondb.KindPastedText, Content: "not selected"})
	if err != nil {
		t.Fatal(err)
	}
	two, err := source.CreateReference(sessiondb.CreateRequest{Kind: sessiondb.KindPastedTextFile, Content: "EXACT HISTORICAL SNAPSHOT"})
	if err != nil {
		t.Fatal(err)
	}
	text := one.Label + " " + two.Label
	_, err = runHistoryCommand(t.Context(), h, path, "project", source, coreprotocol.HistoryRecord, coreprotocol.HistoryCommand{SessionID: "source", Text: text, Attachments: []coreprotocol.HistoryAttachment{
		{Start: 0, End: len(one.Label), Reference: referenceView(one)},
		{Start: len(one.Label) + 1, End: len(text), Reference: referenceView(two)},
	}})
	if err != nil {
		t.Fatal(err)
	}
	entry := h.Entries()[0]
	if err := os.WriteFile(two.FilePath, []byte("WRONG CURRENT CONTENT"), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, index := range []int{-1, 2} {
		if _, err := runHistoryCommand(t.Context(), h, path, "project", destination, coreprotocol.HistoryImportAttachment, coreprotocol.HistoryCommand{SessionID: "destination", EntryID: entry.ID, AttachmentIndex: index}); err == nil {
			t.Fatal("invalid history index imported a reference")
		}
	}
	if len(destination.ListReferences()) != 0 {
		t.Fatal("invalid history preview mutated destination")
	}
	value, err := runHistoryCommand(t.Context(), h, path, "project", destination, coreprotocol.HistoryImportAttachment, coreprotocol.HistoryCommand{SessionID: "destination", EntryID: entry.ID, AttachmentIndex: 1})
	if err != nil {
		t.Fatal(err)
	}
	ref := value.(*coreprotocol.ReferenceView).Reference
	data, err := os.ReadFile(ref.FilePath)
	if err != nil || string(data) != "EXACT HISTORICAL SNAPSHOT" || ref.ID == two.ID || ref.SessionID != "destination" || len(destination.ListReferences()) != 1 {
		t.Fatalf("single attachment resolved by current-session identity instead of retained history: %+v %q %v", ref, data, err)
	}
	if err := os.WriteFile(ref.FilePath, []byte("edited imported copy"), 0o600); err != nil {
		t.Fatal(err)
	}
	data, err = os.ReadFile(entry.Attachments[1].Reference.FilePath)
	if err != nil || string(data) != "EXACT HISTORICAL SNAPSHOT" {
		t.Fatal("import mutated history media")
	}
	if err := os.Remove(entry.Attachments[1].Reference.FilePath); err != nil {
		t.Fatal(err)
	}
	if _, err := runHistoryCommand(t.Context(), h, path, "project", destination, coreprotocol.HistoryImportAttachment, coreprotocol.HistoryCommand{SessionID: "destination", EntryID: entry.ID, AttachmentIndex: 1}); err == nil || len(destination.ListReferences()) != 1 {
		t.Fatal("missing history media imported a broken reference")
	}
}

func TestApplicationPromptHistoryWithoutWorkspace(t *testing.T) {
	r, err := New(func(string) (*workspace.Workspace, error) {
		t.Error("prompt history opened a project")
		return nil, nil
	}, filepath.Join(t.TempDir(), "receipts.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	path := filepath.Join(t.TempDir(), "history.json")
	h := prompthistory.New()
	h.RecordForSession("first", "a", "identical text", time.Now())
	h.RecordForSession("second", "b", "identical text", time.Now())
	if err := h.Save(path); err != nil {
		t.Fatal(err)
	}
	if err := r.SetPromptHistory(h, path); err != nil {
		t.Fatal(err)
	}
	c, err := r.Connect("app-only")
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	var history coreprotocol.HistoryListResult
	decodeResource(t, callCore(t, c, "history", "", coreprotocol.HistoryList, coreprotocol.HistoryCommand{}), &history)
	if len(history.Entries) != 2 || history.Entries[0].Project != "first" || history.Entries[1].Project != "second" {
		t.Fatalf("wrong application history: %+v", history)
	}
	callCore(t, c, "remove", "", coreprotocol.HistoryDelete, coreprotocol.HistoryCommand{EntryIDs: []string{history.Entries[0].ID}})
	reopened, err := prompthistory.LoadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if got := reopened.Entries(); len(got) != 1 || got[0].Project != "second" {
		t.Fatalf("removal affected another project: %+v", got)
	}
}

func TestRemoveSavedPromptControlUsesHistoryDeletion(t *testing.T) {
	h := prompthistory.New()
	path := filepath.Join(t.TempDir(), "history.json")
	h.RecordForSession(t.TempDir(), "origin", "forget this", time.Now())
	if err := h.Save(path); err != nil {
		t.Fatal(err)
	}
	a := actor{runtime: &Runtime{history: h, historyPath: path}}
	run, _, ok := a.prepareSavedPromptControl(control.Request{ID: "remove", CommandID: "history.remove_saved_prompt", Input: controlJSON(map[string]string{"id": h.Entries()[0].ID})})
	if !ok || run == nil {
		t.Fatal("control did not accept a removal")
	}
	if got := run(t.Context()); got.State != control.Committed {
		t.Fatalf("removal failed: %+v", got)
	}
	reopened, err := prompthistory.LoadFile(path)
	if err != nil || reopened.Len() != 0 || h.Len() != 0 {
		t.Fatal("prompt survived removal", err)
	}
}
