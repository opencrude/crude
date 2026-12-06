package sessiondb

import (
	"reflect"
	"testing"

	"crude/agent/provider"
	"crude/types/recovery"
)

func TestFencedColdReadPreservesArchiveAndTranscript(t *testing.T) {
	path, messages := longTranscript(t, 600)
	db := openTranscript(t, path)
	archive := []provider.ChatMessage{messages[len(messages)-1]}
	checkpoint := RecoveryCheckpoint{Status: recovery.Status{
		ID: "unfinished", AgentID: "root", Generation: 1, State: recovery.Interrupted,
	}, Archive: archive, ContextOwnerID: "session", ContextGeneration: 1, ContextReason: "fixture"}
	if err := SaveRecoveryCheckpoint(db, "session", checkpoint); err != nil {
		t.Fatal(err)
	}
	standard, err := ReadResumeHistory(t.Context(), db, path, "session", 0)
	if err != nil {
		t.Fatal(err)
	}
	fenced, err := readResumeHistoryParallel(t.Context(), db, path, "session")
	if err != nil {
		t.Fatal(err)
	}
	if !fenced.Verify || len(fenced.Recoveries) != 1 || len(fenced.Transcript) != len(messages) || !reflect.DeepEqual(fenced, standard) {
		t.Fatal("parallel resume selected different durable evidence")
	}
	if _, err := db.Exec(`UPDATE agent_recoveries SET state=? WHERE incident_id=?`, string(recovery.Cancelled), checkpoint.Status.ID); err != nil {
		t.Fatalf("read left its SQLite fence held: %v", err)
	}
	settled, err := readResumeHistoryParallel(t.Context(), db, path, "session")
	if err != nil || settled.Verify || len(settled.Recoveries) != 0 || len(settled.Transcript) != len(messages) {
		t.Fatalf("settled resume returned stale evidence: %v", err)
	}
}
