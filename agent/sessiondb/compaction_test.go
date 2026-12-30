package sessiondb

import (
	"encoding/json"
	"path/filepath"
	"testing"
	"time"

	"crude/agent/provider"
)

func TestCommitContextCompactionArchivesPreviousGenerationAtomically(t *testing.T) {
	db := OpenAndMigrateAt(t.TempDir())
	t.Cleanup(func() { _ = db.Close() })
	if err := CreateSessionRow(db, "session"); err != nil {
		t.Fatal(err)
	}
	old := provider.NewTextMessage("user", "exact old active context")
	if err := SaveContextState(db, "session", "root", ContextState{
		AgentID: "root", Generation: 3, Reason: "turn_complete", Messages: []provider.ChatMessage{old},
	}); err != nil {
		t.Fatal(err)
	}
	started := time.Now().Add(-time.Second)
	if err := SaveCompactionRecord(db, CompactionRecord{
		OperationID: "compact-1", SessionID: "session", AgentID: "root", Trigger: "manual", Role: "root",
		State: CompactionExtracting, AccountID: "work", StageName: "state", StageIndex: 3, CompletedStages: 2,
		StartedAt: started, UpdatedAt: started,
	}); err != nil {
		t.Fatal(err)
	}
	checkpoint := provider.NewTextMessage("user", "<context_checkpoint/>")
	if err := CommitContextCompaction(db, "session", "root", ContextState{
		AgentID: "root", Revision: 1, Generation: 4, Reason: "manual_compaction", Messages: []provider.ChatMessage{checkpoint},
	}, CompactionRecord{
		OperationID: "compact-1", SessionID: "session", AgentID: "root", Trigger: "manual", Role: "root",
		State: CompactionCompleted, StageIndex: 4, CompletedStages: 4, BeforeTokens: 155955, AfterTokens: 10476,
	}); err != nil {
		t.Fatal(err)
	}
	state, ok, err := LoadContextState(db, "session", "root")
	if err != nil || !ok || state.Generation != 4 || len(state.Messages) != 1 || state.Messages[0].ContentString() != checkpoint.ContentString() {
		t.Fatalf("active context=%+v ok=%v err=%v", state, ok, err)
	}
	var archived []byte
	if err := db.QueryRow(`SELECT messages_json FROM agent_context_generations WHERE session_id = ? AND agent_id = ? AND generation = 3`, "session", "root").Scan(&archived); err != nil {
		t.Fatal(err)
	}
	var oldMessages []provider.ChatMessage
	if err := json.Unmarshal(archived, &oldMessages); err != nil || len(oldMessages) != 1 || oldMessages[0].ContentString() != old.ContentString() {
		t.Fatalf("archived generation=%+v err=%v", oldMessages, err)
	}
	records, err := ListCompactionRecords(db, "session", "root")
	if err != nil || len(records) != 1 || records[0].State != CompactionCompleted || records[0].BeforeTokens != 155955 || records[0].AfterTokens != 10476 || records[0].AccountID != "work" {
		t.Fatalf("records=%+v err=%v", records, err)
	}
}

func TestInterruptRunningCompactionsPreservesTerminalRecords(t *testing.T) {
	db := OpenAndMigrateAt(t.TempDir())
	t.Cleanup(func() { _ = db.Close() })
	if err := CreateSessionRow(db, "session"); err != nil {
		t.Fatal(err)
	}
	for _, record := range []CompactionRecord{
		{OperationID: "running", SessionID: "session", AgentID: "root", Trigger: "automatic", Role: "root", State: CompactionRetrying},
		{OperationID: "done", SessionID: "session", AgentID: "root", Trigger: "manual", Role: "root", State: CompactionCompleted},
	} {
		if err := SaveCompactionRecord(db, record); err != nil {
			t.Fatal(err)
		}
	}
	if err := InterruptRunningCompactions(db, "session"); err != nil {
		t.Fatal(err)
	}
	records, err := ListCompactionRecords(db, "session", "root")
	if err != nil {
		t.Fatal(err)
	}
	states := map[string]string{}
	for _, record := range records {
		states[record.OperationID] = record.State
	}
	if states["running"] != CompactionInterrupted || states["done"] != CompactionCompleted {
		t.Fatalf("states=%v", states)
	}
}

func TestInterruptedCompactionKeepsExactPersistedSourceContext(t *testing.T) {
	db := OpenAndMigrateAt(t.TempDir())
	t.Cleanup(func() { _ = db.Close() })
	if err := CreateSessionRow(db, "session"); err != nil {
		t.Fatal(err)
	}
	source := []provider.ChatMessage{
		provider.NewTextMessage("user", "current request"),
		provider.NewTextMessage("assistant", "in-flight evidence before compact"),
	}
	if err := BeginContextCompaction(db, "session", "root", ContextState{
		AgentID: "root", Generation: 7, Reason: "compaction_source", Messages: source,
	}, CompactionRecord{
		OperationID: "compact-crash", SessionID: "session", AgentID: "root",
		Trigger: "automatic", Role: "root", State: CompactionExtracting,
	}); err != nil {
		t.Fatal(err)
	}
	if err := InterruptRunningCompactions(db, "session"); err != nil {
		t.Fatal(err)
	}
	state, ok, err := LoadContextState(db, "session", "root")
	if err != nil || !ok || state.Generation != 7 || len(state.Messages) != len(source) || state.Messages[1].ContentString() != source[1].ContentString() {
		t.Fatalf("restored source=%+v ok=%v err=%v", state, ok, err)
	}
	records, err := ListCompactionRecords(db, "session", "root")
	if err != nil || len(records) != 1 || records[0].State != CompactionInterrupted {
		t.Fatalf("records=%+v err=%v", records, err)
	}
}

// Two operations can start in the same clock tick, as on Windows, where
// the clock is coarse. The history keeps the order they were saved in,
// not the order of their random operation IDs.
func TestCompactionHistoryKeepsSaveOrderWithinOneClockTick(t *testing.T) {
	db := OpenAndMigrateAt(t.TempDir())
	t.Cleanup(func() { _ = db.Close() })
	if err := CreateSessionRow(db, "session"); err != nil {
		t.Fatal(err)
	}
	tick := time.Unix(0, 1_700_000_000_000_000_000)
	for _, id := range []string{"compact-z-first", "compact-a-second"} {
		record := CompactionRecord{OperationID: id, SessionID: "session", AgentID: "root", Trigger: "requested", Role: "root",
			State: CompactionCompleted, StartedAt: tick, UpdatedAt: tick}
		if err := SaveCompactionRecord(db, record); err != nil {
			t.Fatal(err)
		}
	}
	records, err := ListCompactionRecords(db, "session", "root")
	if err != nil {
		t.Fatal(err)
	}
	if len(records) != 2 || records[0].OperationID != "compact-z-first" || records[1].OperationID != "compact-a-second" {
		t.Fatalf("history order = %+v", records)
	}
}

func TestCompactionNoteReopenAndSettle(t *testing.T) {
	for _, terminal := range []string{CompactionFailed, CompactionCancelled, CompactionCompleted} {
		t.Run(terminal, func(t *testing.T) {
			dir := t.TempDir()
			db := OpenAndMigrateAt(dir)
			if err := CreateSessionRow(db, "session"); err != nil {
				t.Fatal(err)
			}
			n := CompactionNote{OwnerID: "agent", IncidentID: "incident", OperationID: "selected", Text: "  own\n<&>  "}
			if err := SaveCompactionNote(t.Context(), db, n); err != nil {
				t.Fatal(err)
			}
			r := CompactionRecord{SessionID: "session", AgentID: n.OwnerID, OperationID: n.OperationID, Role: "root", Trigger: "requested", State: CompactionRetrying}
			if err := SaveCompactionRecord(db, r); err != nil {
				t.Fatal(err)
			}
			if err := Close(db); err != nil {
				t.Fatal(err)
			}
			db = OpenAndMigrateAt(dir)
			defer func() { _ = Close(db) }()
			if err := InterruptRunningCompactions(db, "session"); err != nil {
				t.Fatal(err)
			}
			if got, err := LoadCompactionNote(t.Context(), db, n.OwnerID, "other"); err != nil || got.Text != "" {
				t.Fatal("wrong owner", err)
			}
			other := r
			other.OperationID = "other"
			other.State = terminal
			if err := SaveCompactionRecord(db, other); err != nil {
				t.Fatal(err)
			}
			if got, err := LoadCompactionNote(t.Context(), db, n.OwnerID, n.IncidentID); err != nil || got != n {
				t.Fatal("lost note across retry or reopen", err)
			}
			r.State = terminal
			if err := SaveCompactionRecord(db, r); err != nil {
				t.Fatal(err)
			}
			if got, err := LoadCompactionNote(t.Context(), db, n.OwnerID, n.IncidentID); err != nil || got.Text != "" {
				t.Fatal("leaked into next checkpoint", err)
			}
		})
	}
}

func TestCompactionNoteDoesNotFork(t *testing.T) {
	db := OpenAndMigrateAt(t.TempDir())
	defer func() { _ = Close(db) }()
	if err := CreateSessionRow(db, "source"); err != nil {
		t.Fatal(err)
	}
	n := CompactionNote{OwnerID: "source", IncidentID: "active", OperationID: "selected", Text: "private"}
	if err := SaveCompactionNote(t.Context(), db, n); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "fork.db")
	if err := Fork(db, path, ForkIdentity{SessionID: "fork", AgentName: "new", CreatedAt: time.Now().UnixNano()}); err != nil {
		t.Fatal(err)
	}
	fork, err := OpenAndMigrate(path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = Close(fork) }()
	if raw, err := LoadRuntimeState(t.Context(), fork, compactionNoteKey); err != nil || len(raw) != 0 {
		t.Fatal("fork inherited a pending self-note", err)
	}
	if got, err := LoadCompactionNote(t.Context(), db, n.OwnerID, n.IncidentID); err != nil || got != n {
		t.Fatal("fork changed the source", err)
	}
}
