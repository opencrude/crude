package workspace

import (
	"errors"
	"path/filepath"
	"testing"
	"time"

	"crude/agent/memory"
	"crude/agent/prompthistory"
)

func TestPromptDeletionFollowsEvidenceAcrossRevisions(t *testing.T) {
	ctx := t.Context()
	project := t.TempDir()
	db, err := OpenWorkspaceDB(project)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	history := prompthistory.New()
	path := filepath.Join(t.TempDir(), "history.json")
	history.RecordForSession(project, "origin", "remove this statement", time.Now())
	id := history.Entries()[0].ID
	history.RecordForSession(project, "other", "remove this statement", time.Now())
	if err := history.Save(path); err != nil {
		t.Fatal(err)
	}
	st := db.Memory
	var first memory.TurnRecord
	for i, session := range []string{"origin", "other", "origin"} {
		text := "remove this statement"
		message := "m1"
		if i == 2 {
			text = "do not remove this statement"
			message = "m2"
		}
		ev := memory.Evidence{SessionID: session, MessageID: message, Kind: memory.EvidenceUser, Outcome: memory.OutcomeUnmeasured, Summary: text}
		turn := memory.TurnRecord{SessionID: session, Turn: i + 1, UserText: text, Observations: []memory.Observation{{Evidence: ev, Turn: i + 1}}}
		if i == 0 {
			first = turn
		}
		if err := st.RecordTurn(ctx, turn); err != nil {
			t.Fatal(err)
		}
		record, err := st.Remember(ctx, memory.Record{Kind: memory.KindFact, Title: session + message, Content: "evidence only", Evidence: []memory.Evidence{ev}})
		if err != nil {
			t.Fatal(err)
		}
		if i == 0 {
			record.Evidence = nil
			record.Content = "changed content"
			if _, err := st.Update(ctx, record.ID, record, memory.ActorUser, ""); err != nil {
				t.Fatal(err)
			}
		}
	}
	if err := DeletePrompts(ctx, history, path, []string{id, "stale"}); err == nil || history.Len() != 2 {
		t.Fatal("stale selection was not rejected")
	}
	if err := DeletePrompts(ctx, history, path, []string{id}); err != nil {
		t.Fatal(err)
	}
	if err := st.RecordTurn(ctx, first); err != nil {
		t.Fatal(err)
	}
	late := memory.Record{Kind: memory.KindFact, Title: "Late write", Content: "must not return", Evidence: []memory.Evidence{first.Observations[0].Evidence}}
	if _, err := st.Remember(ctx, late); !errors.Is(err, memory.ErrRetired) {
		t.Fatalf("late write after removal: %v", err)
	}
	rows, err := st.List(ctx, memory.ListQuery{Status: "all"})
	if err != nil || len(rows) != 2 {
		t.Fatalf("wrong remaining records: %v %v", rows, err)
	}
	for _, row := range rows {
		if row.Title == "originm1" {
			t.Fatal("prior revision survived")
		}
	}
	obs, err := st.ObservationsForSession(ctx, "origin", 0, 10)
	if err != nil || len(obs) != 1 || obs[0].MessageID != "m2" {
		t.Fatal(obs, err)
	}
	loaded, err := prompthistory.LoadFile(path)
	if err != nil || loaded.Len() != 1 || loaded.Entries()[0].SessionID != "other" {
		t.Fatal("wrong history after restart", err)
	}
}
