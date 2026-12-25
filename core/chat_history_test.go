package core

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"crude/agent/provider"
	"crude/agent/sessiondb"
	"crude/core/coreprotocol"
	"crude/internal/logger"
	"crude/types/conversation"
	"crude/types/setting"
	"crude/workspace"
	"crude/workspace/projectstore"
)

func TestColdIndexedChatPagesOnTheLiveWire(t *testing.T) {
	home, root := t.TempDir(), t.TempDir()
	setCoreTestHome(t, home)
	id := logger.NewSessionID()
	path, err := projectstore.SessionDBPath(root, id)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	db, err := sessiondb.OpenAndMigrate(path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if err := sessiondb.Create(db, sessiondb.SessionMeta{ID: id, ProjectPath: root, ProjectName: "history"}); err != nil {
		t.Fatal(err)
	}
	const total = 300
	archive := make([]provider.ChatMessage, 0, total)
	deltas := make([]sessiondb.ContextMessageDelta, 0, total)
	for i := range total {
		body, key := fmt.Sprintf("Archived row %03d", i), fmt.Sprintf("archive-%03d", i)
		message := provider.NewTextMessage("user", body)
		message.InternalID = key
		archive = append(archive, message)
		deltas = append(deltas, sessiondb.ContextMessageDelta{Message: message, CreatedAt: int64(i + 1), Turn: i + 1,
			Meta: sessiondb.DisplayMeta{SnapshotVersion: sessiondb.ConversationSnapshotVersion, Snapshots: []conversation.Message{
				{InternalID: key, Role: conversation.RoleUser, Content: body, Time: time.Unix(0, int64(i+1))},
			}},
		})
	}
	if _, err := sessiondb.PublishContext(db, sessiondb.ContextPublication{SessionID: id, AgentID: id,
		TranscriptAppend: deltas,
		Mutation: sessiondb.ContextMutation{Replace: &sessiondb.ContextReplacement{
			Generation: 1, Reason: "compacted", Messages: []provider.ChatMessage{},
		}},
		ArchiveAdvance: &sessiondb.ArchiveAdvance{Append: archive},
	}); err != nil {
		t.Fatal(err)
	}
	// Rows that another table owns stand between the messages of their time: one
	// on an older page, one on the page that opens.
	for key, at := range map[string]int{"old-status": 100, "new-status": 290} {
		if _, err := db.Exec(`INSERT INTO session_status_rows (id, phase, content, created_at) VALUES (?, 'yolo_enabled', 'status', ?)`, key, at); err != nil {
			t.Fatal(err)
		}
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	runtime, err := New(func(root string) (*workspace.Workspace, error) {
		ws := workspace.NewWorkspace(root, "", "tester", setting.Settings{}, coreTestLogger{})
		app, config := inputResetConfig("http://127.0.0.1:1")
		ws.SetAppDefaults(app)
		ws.SetBackendConfig(config, home)
		return ws, nil
	}, filepath.Join(t.TempDir(), "receipts.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = runtime.Close() })
	client := controlWireClient(t, runtime, "history-client")
	var attached coreprotocol.AttachResult
	if err := client.Call(t.Context(), "", coreprotocol.Attach, &coreprotocol.AttachRequest{Root: root}, &attached); err != nil {
		t.Fatal(err)
	}
	var opened workspace.NewSessionResult
	if err := client.Call(t.Context(), attached.WorkspaceID, coreprotocol.OpenSession, &coreprotocol.InvocationSessionRequest{SessionID: id}, &opened); err != nil {
		t.Fatal(err)
	}
	view := func() coreprotocol.WorkspaceSnapshot {
		t.Helper()
		var snapshot coreprotocol.WorkspaceSnapshot
		if err := client.Call(t.Context(), attached.WorkspaceID, coreprotocol.Snapshot, &coreprotocol.Empty{}, &snapshot); err != nil {
			t.Fatal(err)
		}
		return snapshot
	}
	snapshot := view()
	if len(snapshot.Agents) != 1 || len(snapshot.Agents[0].Messages) != 129 || snapshot.Agents[0].Messages[118].InternalID != "new-status" || len(snapshot.Sessions) != 1 || snapshot.Sessions[0].HistoryBefore == nil {
		t.Fatal("cold open did not publish a real bounded last page")
	}
	before, found := snapshot.Sessions[0].HistoryBefore, false
	for remaining := total - 128; remaining > 0; {
		var page coreprotocol.ChatHistoryPage
		if err := client.Call(t.Context(), attached.WorkspaceID, coreprotocol.ReadChatHistory,
			&coreprotocol.ChatHistoryRequest{AgentID: opened.OrchID, Before: before, Limit: 75}, &page); err != nil {
			t.Fatal(err)
		}
		size := min(remaining, 75)
		if at := slices.IndexFunc(page.Messages, func(m conversation.Message) bool { return m.InternalID == "old-status" }); at >= 0 {
			if found || at == 0 || page.Messages[at-1].InternalID != "archive-099" {
				t.Fatalf("the status row stands at %d of its page, seen before: %v", at, found)
			}
			found, page.Messages = true, slices.Delete(page.Messages, at, at+1)
		}
		if len(page.Messages) != size || page.Messages[0].InternalID != fmt.Sprintf("archive-%03d", remaining-size) ||
			page.Messages[size-1].Content != fmt.Sprintf("Archived row %03d", remaining-1) {
			t.Fatalf("older page at %v did not preserve the exact rows", before)
		}
		remaining -= size
		before = page.Before
		if (before == nil) != (remaining == 0) {
			t.Fatal("history cursor stopped before the first row or failed to stop")
		}
	}
	if !found {
		t.Fatal("an older status row is on no page")
	}
	if rows := view().Agents[0].Messages; len(rows) != 129 {
		t.Fatalf("a private page changed the live subscription: got %d rows", len(rows))
	}
}
