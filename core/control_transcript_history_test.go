package core

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"crude/agent/collaboration"
	"crude/agent/provider"
	"crude/agent/sessiondb"
	"crude/core/coreprotocol"
	"crude/types/control"
	"crude/types/conversation"
	"crude/types/inspect"
)

// The command an agent uses to read its own exact earlier work after a
// checkpoint. A transcript holds that agent's provider context, so another
// agent gets a clear refusal and is sent to agent_inspect instead.
func TestTranscriptHistoryReadsOnlyTheCallersOwnTranscript(t *testing.T) {
	a := controlExecutionFixture(t)
	ctx := t.Context()
	store := a.ws.Collaboration
	owner, err := store.RegisterAgent(ctx, collaboration.AgentRegistration{ID: "reader", Name: "Reader", SessionID: "reader-session", OwnerInstance: "fixture"})
	if err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(a.ws.WorkspaceDir, "sessions")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	db, err := sessiondb.OpenAndMigrate(filepath.Join(dir, owner.SessionID+".db"))
	if err != nil {
		t.Fatal(err)
	}
	if err := sessiondb.CreateSessionRow(db, owner.SessionID); err != nil {
		t.Fatal(err)
	}
	result := provider.ChatMessage{Role: "tool", ToolCallID: "c1", Content: provider.TextContent("--- FAIL: TestHubTabs\n    tab order = [b a]")}
	result.InternalID = "tool-1"
	if _, err := sessiondb.PublishContext(db, sessiondb.ContextPublication{SessionID: owner.SessionID, AgentID: owner.SessionID, RuntimeAgentID: owner.ID,
		Mutation: sessiondb.ContextMutation{Append: []sessiondb.ContextMessageDelta{{Message: result,
			Meta: sessiondb.DisplayMeta{TurnGeneration: 1, Snapshots: []conversation.Message{{Role: "tool", Content: "public"}}}, AgentID: owner.ID, Turn: 1, CreatedAt: time.Now().UnixNano()}}}}); err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}

	request := func(caller string, input any) control.Request {
		raw, _ := json.Marshal(input)
		return control.Request{ID: "transcript", CommandID: "history.transcript", Caller: control.Caller{Kind: control.AgentCaller, AgentID: caller, RunID: "run"}, Input: raw}
	}
	fn, _, ok := a.prepareControlDomain(request("someone-else", map[string]any{"agent_id": owner.ID, "query": "TestHubTabs"}), coreprotocol.Owner{ClientID: "fixture", Epoch: 1})
	if !ok {
		t.Fatal("history.transcript has no route")
	}
	if refused := fn(ctx); refused.Fault == nil || refused.Fault.Code != control.Denied || !strings.Contains(refused.Fault.Message, "agent_inspect") {
		t.Fatalf("another agent read the transcript: %+v", refused)
	}
	if _, ok := control.Lookup("history.transcript"); !ok {
		t.Fatal("history.transcript is not in the command catalog")
	}
	page, err := inspectTranscriptHistory(ctx, &inspect.Store{}, "fixture-owner", store, dir, transcriptHistoryQuery{AgentID: owner.ID, Query: "testhubtabs"})
	if err != nil {
		t.Fatal(err)
	}
	if len(page.Records) != 1 || !strings.Contains(string(page.Records[0].Value), "tab order = [b a]") {
		t.Fatalf("own transcript read = %+v", page)
	}
	if _, err := inspectTranscriptHistory(ctx, &inspect.Store{}, "fixture-owner", store, dir, transcriptHistoryQuery{AgentID: owner.ID, Query: "x", MessageID: 1}); err == nil {
		t.Fatal("a query and an exact message were accepted together")
	}
}
