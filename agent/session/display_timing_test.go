package session

import (
	"reflect"
	"testing"

	"crude/agent/provider"
	"crude/agent/sessiondb"
	"crude/agent/turnloop"
	"crude/types/recovery"
)

func TestDisplayTimingRetainsFirstAppearanceAcrossRecovery(t *testing.T) {
	run := newRecoveryRunState(provider.PlainInput("Restore the conversation."), nil)
	run.observeDisplay(turnloop.AgentEvent{Type: "thinking", ResponseMessageID: "response"})
	run.observeDisplay(turnloop.AgentEvent{Type: "stream_token", ResponseMessageID: "response"})
	search := map[string]any{"tool_id": "reused-id", "internal_id": "search-call", "name": "grep_files"}
	run.observeDisplay(turnloop.AgentEvent{Type: "tool_call", Data: search})
	run.observeDisplay(turnloop.AgentEvent{Type: "tool_result", Data: search})
	run.observeDisplay(turnloop.AgentEvent{Type: "tool_call", Data: map[string]any{
		"tool_id": "reused-id", "internal_id": "different-call", "name": "read_file",
	}})
	first := run.copyDisplayTimes()
	if first["response"].Text == 0 || first["response"].Thinking == 0 ||
		first["search-call"].Tool == 0 || first["different-call"].Tool == 0 {
		t.Fatalf("missing first appearances: %+v", first)
	}
	run.observeDisplay(turnloop.AgentEvent{Type: "stream_token", ResponseMessageID: "response"})
	run.observeDisplay(turnloop.AgentEvent{Type: "tool_result", Data: search})
	if !reflect.DeepEqual(first, run.copyDisplayTimes()) {
		t.Fatal("another token or tool completion moved a visible row")
	}

	db := sessiondb.OpenAndMigrateAt(t.TempDir())
	defer db.Close()
	if err := sessiondb.CreateSessionRow(db, "session"); err != nil {
		t.Fatal(err)
	}
	checkpoint := run.checkpoint(recovery.Status{ID: "incident", AgentID: "root", Generation: 1, State: recovery.Interrupted})
	if err := sessiondb.SaveRecoveryCheckpoint(db, "session", checkpoint); err != nil {
		t.Fatal(err)
	}
	restored, found, err := sessiondb.LoadRecoveryCheckpoint(db, "session", "root")
	if err != nil || !found {
		t.Fatalf("recovery checkpoint: found=%t error=%v", found, err)
	}
	if got := newRecoveryRunState(restored.PendingInput, &restored).copyDisplayTimes(); !reflect.DeepEqual(got, first) {
		t.Fatalf("restored a different order: got %+v, want %+v", got, first)
	}
}
