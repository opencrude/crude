package localhistory

import (
	"fmt"
	"testing"
	"time"
)

func TestTurnReceiptsKeepOnlyAttributedNetChanges(t *testing.T) {
	s, root := newTestStore(t)
	ctx := t.Context()
	start, err := s.Snapshot(ctx, SnapshotOptions{Kind: "before_message"})
	if err != nil {
		t.Fatal(err)
	}
	if err = s.BeginMessageScope("s", "m", start.ID, time.Now()); err != nil {
		t.Fatal(err)
	}
	entry := func(text string) *OperationState {
		if text == "" {
			return nil
		}
		return &OperationState{Type: EntryFile, Mode: 0644, Data: []byte(text)}
	}
	record := func(id, run, agent, path, before, after string) {
		t.Helper()
		op := AgentOperation{ID: id, RunID: run, SessionID: "s", MessageID: "m", AgentID: agent, Source: "edit_file", Paths: []OperationPath{{Path: path, Before: entry(before), After: entry(after)}}}
		if err := s.RecordAgentOperation(ctx, op); err != nil {
			t.Fatal(err)
		}
		if err := s.CompleteAgentOperation(id, id != "abort"); err != nil {
			t.Fatal(err)
		}
	}
	record("first", "r", "a", "file", "original\n", "intermediate\n")
	record("second", "r", "a", "file", "intermediate\n", "final\nnew\n")
	record("other", "r", "b", "file", "final\nnew\n", "foreign\n")
	record("third", "r", "a", "file", "foreign\n", "foreign\nextra\n")
	record("abort", "r", "a", "never", "", "secret\n")
	record("wrong-run", "x", "a", "other", "", "other\n")
	record("add", "r", "a", "temporary", "", "tmp\n")
	record("remove", "r", "a", "temporary", "tmp\n", "")
	record("binary", "r", "a", "bytes", "", "a\x00b")
	writeTestFile(t, root, "file", []byte("later outside edit\n"), 0644)
	q := AgentReceiptQuery{SessionID: "s", AgentID: "a", RunID: "r", SummaryOnly: true}
	read := func() RunChangePage {
		t.Helper()
		p, err := s.AgentReceipts(ctx, q)
		if err != nil {
			t.Fatal(err)
		}
		return p
	}
	if p := read(); p.Files != 2 || p.Added != 3 || p.Removed != 1 || !p.Partial || len(p.Changes) != 0 {
		t.Fatalf("wrong summary: %+v", p)
	}
	q.SummaryOnly = false
	if p := read(); len(p.Changes) != 3 || p.Changes[1].OperationID != "first" || p.Changes[2].OperationID != "third" {
		t.Fatalf("wrong audit: %+v", p)
	}
	q.OperationID, q.Path = "first", "file"
	if f := read().Changes[0].File; f == nil || string(f.Before) != "original\n" || string(f.After) != "final\nnew\n" {
		t.Fatalf("wrong versions: %+v", f)
	}
	q.OperationID = "other"
	if _, err = s.AgentReceipts(ctx, q); err == nil {
		t.Fatal("served another agent's edit")
	}
	q = AgentReceiptQuery{SessionID: "s", AgentID: "a", MessageID: "m", SummaryOnly: true}
	if p := read(); p.Files != 3 || p.Added != 4 {
		t.Fatalf("resumed prompt: %+v", p)
	}
	for i := range 41 {
		id := fmt.Sprintf("row%02d", i)
		record(id, "long", "a", id, "", "added\n")
	}
	q = AgentReceiptQuery{SessionID: "s", AgentID: "a", RunID: "long"}
	first := read()
	if len(first.Changes) != 40 || first.After == 0 {
		t.Fatal("missing pagination")
	}
	q.After = first.After
	if p := read(); len(p.Changes) != 1 || p.Changes[0].Path != "row40" || p.After != 0 {
		t.Fatalf("wrong next page: %+v", p)
	}
}
