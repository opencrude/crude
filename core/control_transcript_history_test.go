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
	"crude/workspace"
)

// An agent reads its own exact earlier work after a checkpoint, and that of any
// other agent of the workspace, by ID or name. The user asked one agent what it
// had fixed for another, and it was refused the other's list of problems. Only
// an Incognito chat stays private.
func TestTranscriptHistoryReadsEveryAgentButIncognito(t *testing.T) {
	a := controlExecutionFixture(t)
	a.runtime = &Runtime{}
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
	if other := fn(ctx); other.State != control.Committed || !strings.Contains(string(other.Output), "tab order = [b a]") {
		t.Fatalf("another agent could not read the transcript: %+v", other)
	}
	call := func(caller string, input any) control.Result {
		t.Helper()
		run, _, _ := a.prepareControlDomain(request(caller, input), coreprotocol.Owner{ClientID: "fixture", Epoch: 1})
		return run(ctx)
	}
	if named := call("someone-else", map[string]any{"agent_id": "reader", "query": "TestHubTabs"}); named.State != control.Committed || !strings.Contains(string(named.Output), "tab order") {
		t.Fatalf("the name of the agent did not find it: %+v", named)
	}
	if unknown := call("someone-else", map[string]any{"agent_id": "nobody"}); unknown.Fault == nil || !strings.Contains(unknown.Fault.Message, "agent_list") {
		t.Fatalf("an unknown name = %+v", unknown)
	}
	a.ws.SessionsByID = map[string]*workspace.Session{owner.SessionID: {SessionID: owner.SessionID, Incognito: true}}
	for command, input := range map[string]map[string]any{"history.transcript": {"agent_id": owner.ID}, "history.prompts": {"agent_id": owner.ID, "mode": "recent"}} {
		secret := request("someone-else", input)
		secret.CommandID = command
		run, _, _ := a.prepareControlDomain(secret, coreprotocol.Owner{ClientID: "fixture", Epoch: 1})
		if refused := run(ctx); refused.Fault == nil || !strings.Contains(refused.Fault.Message, "Incognito") {
			t.Fatalf("%s read an Incognito chat: %+v", command, refused)
		}
	}
	if own := call(owner.ID, map[string]any{"query": "TestHubTabs"}); own.State != control.Committed {
		t.Fatalf("an Incognito agent lost its own transcript: %+v", own)
	}
	a.ws.SessionsByID = nil
	if _, ok := control.Lookup("history.transcript"); !ok {
		t.Fatal("history.transcript is not in the command catalog")
	}
	page, err := inspectTranscriptHistory(ctx, &inspect.Store{}, "fixture-owner", store, dir, transcriptHistoryQuery{AgentID: owner.ID, Query: "testhubtabs"}, incognitoChats{})
	if err != nil {
		t.Fatal(err)
	}
	if len(page.Records) != 1 || !strings.Contains(string(page.Records[0].Value), "tab order = [b a]") {
		t.Fatalf("own transcript read = %+v", page)
	}
	var pages inspect.Store
	filtered, err := inspectTranscriptHistory(ctx, &pages, "fixture-owner", store, dir, transcriptHistoryQuery{AgentID: owner.ID, Page: inspect.Request{Filter: "TestHubTabs", MaxBytes: 1024}}, incognitoChats{})
	if err != nil || len(filtered.Records) != 1 {
		t.Fatalf("page.filter did not search: %+v %v", filtered, err)
	}
	again, err := inspectTranscriptHistory(ctx, &pages, "fixture-owner", store, dir, transcriptHistoryQuery{AgentID: owner.ID, Query: "tab order", Page: inspect.Request{SnapshotID: filtered.SnapshotID, Filter: "absent"}}, incognitoChats{})
	if err != nil || len(again.Records) != 0 {
		t.Fatalf("a query with the page of an earlier one: %+v %v", again, err)
	}
	if _, err := inspectTranscriptHistory(ctx, &inspect.Store{}, "fixture-owner", store, dir, transcriptHistoryQuery{AgentID: owner.ID, Query: "x", MessageID: 1}, incognitoChats{}); err == nil {
		t.Fatal("a query and an exact message were accepted together")
	}
}

func TestTranscriptHistorySearchContinuesAcrossDenseArchive(t *testing.T) {
	a := controlExecutionFixture(t)
	a.runtime = &Runtime{}
	ctx := t.Context()
	owner, err := a.ws.Collaboration.RegisterAgent(ctx, collaboration.AgentRegistration{
		ID: "dense-reader", Name: "Reader", SessionID: "dense-session", OwnerInstance: "fixture",
	})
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
	defer db.Close()
	if err := sessiondb.CreateSessionRow(db, owner.SessionID); err != nil {
		t.Fatal(err)
	}
	// Sparse, nonconsecutive IDs model replaced or deleted rows and expose
	// scanners that derive a cursor from a result count instead of a row ID.
	miss := strings.Repeat("ok crude/tui/other\n", 240)
	want := miss + "\n--- FAIL: Rare Earlier Failure\n" + miss
	_, err = db.Exec(`WITH RECURSIVE n(i) AS (VALUES(1) UNION ALL SELECT i+1 FROM n WHERE i<2300)
		INSERT INTO messages(id, role, origin, visibility, tool_result, sequence_num, turn_number, agent_id, created_at)
		SELECT 3*i, 'tool', 'tool', 'conversation', CASE WHEN i=2 THEN ? ELSE ? END, i, 1, ?, 0 FROM n`,
		want, miss, owner.SessionID)
	if err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	call := func(q transcriptHistoryQuery) (inspect.Page, transcriptHistorySource) {
		t.Helper()
		run, _, ok := a.prepareControlDomain(control.Request{
			ID: "transcript", CommandID: "history.transcript",
			Caller: control.Caller{Kind: control.AgentCaller, AgentID: owner.ID, RunID: "dense-run"},
			Input:  controlJSON(q),
		}, coreprotocol.Owner{ClientID: "dense-shell", Epoch: 1})
		if !ok {
			t.Fatal("history.transcript has no route")
		}
		result := run(ctx)
		if result.State != control.Committed {
			t.Fatalf("read at before=%d failed: %+v", q.Before, result.Fault)
		}
		var page inspect.Page
		var source transcriptHistorySource
		if err := json.Unmarshal(result.Output, &page); err != nil {
			t.Fatal(err)
		}
		if err := json.Unmarshal(page.Source, &source); err != nil {
			t.Fatal(err)
		}
		return page, source
	}
	page, source := call(transcriptHistoryQuery{Query: "rare earlier failure"})
	if len(page.Records) != 0 || source.NextScan == nil {
		t.Fatalf("a sparse first page must return a continuation, not the result of a full scan: %+v", source)
	}
	var found []inspect.Record
	for range 8 {
		if source.NextScan == nil {
			break
		}
		q := *source.NextScan
		page, source = call(q)
		if source.NextScan != nil && source.NextScan.Before >= q.Before {
			t.Fatalf("the scan did not advance: %d → %d", q.Before, source.NextScan.Before)
		}
		found = append(found, page.Records...)
	}
	if source.NextScan != nil || len(found) != 1 || found[0].ID != "6" ||
		!strings.Contains(string(found[0].Value), "Rare Earlier Failure") {
		t.Fatalf("older search lost or repeated the match: records=%d source=%+v", len(found), source)
	}
	page, _ = call(transcriptHistoryQuery{MessageID: 6})
	if len(page.Records) != 1 {
		t.Fatalf("exact read returned %d records", len(page.Records))
	}
	var entry sessiondb.TranscriptEntry
	if err := json.Unmarshal(page.Records[0].Value, &entry); err != nil ||
		entry.TextBytes != int64(len(want)) || !strings.HasPrefix(want, entry.Text) {
		t.Fatalf("exact message changed: %+v (%v)", entry, err)
	}
}
