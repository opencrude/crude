package workspace

import (
	"database/sql"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"testing"
	"time"

	"crude/workspace/agentstate"
	"crude/workspace/subpane"
	"crude/workspace/workstatus"

	"crude/workspace/transcript"

	"crude/agent/provider"
	"crude/agent/session"
	"crude/agent/sessiondb"
	"crude/agent/turnloop"
	"crude/types/conversation"
	"crude/types/recovery"
	"crude/types/statuscenter"
)

func TestHydrateSubAgentsRestoresCompletedAndPendingReviewTree(t *testing.T) {
	setTestHome(t)
	root := t.TempDir()
	sessionsRoot := filepath.Join(t.TempDir(), "sessions")
	parentDBPath := filepath.Join(t.TempDir(), "parent.db")
	parentDB, err := sessiondb.OpenAndMigrate(parentDBPath)
	if err != nil {
		t.Fatal(err)
	}
	if err := sessiondb.Create(parentDB, sessiondb.SessionMeta{
		ID: "parent", ProjectPath: root, ProjectName: "project", Model: "main-model", Provider: "openai", AccountID: "test-account", CreatedAt: time.Now().UnixNano(),
	}); err != nil {
		t.Fatal(err)
	}
	if err := sessiondb.InsertSubAgentResult(parentDB, sessiondb.SubAgentResultRow{
		ParentSessionID: "parent", ChildSessionID: "child", AgentID: "child",
		AgentName: "full-child-review-name", AgentCategory: "researcher", Status: "completed",
		PromptTokens: 100, CompletionTokens: 25, DurationMs: 1500, CreatedAt: time.Now().UnixNano(),
	}); err != nil {
		t.Fatal(err)
	}
	for _, status := range []string{"cancelled", "failed_timeout"} {
		if err := sessiondb.InsertSubAgentResult(parentDB, sessiondb.SubAgentResultRow{
			ParentSessionID: "parent", ChildSessionID: status, AgentID: status,
			AgentName: status, AgentCategory: "crafter", Status: status, SummaryGist: "retained terminal report", CreatedAt: time.Now().UnixNano(),
		}); err != nil {
			t.Fatal(err)
		}
	}
	for _, record := range []sessiondb.UsageRecord{
		{RequestID: "root/1/1", SessionID: "parent", AgentID: "root", PromptTokens: 10, CompletionTokens: 4, CachedTokens: 2, CacheReadKnown: true, CostUSD: 0.01, CostKnown: true, CreatedAt: 1, UpdatedAt: 1},
		{RequestID: "child/1/1", SessionID: "parent", AgentID: "child", ParentAgentID: "root", PromptTokens: 100, CompletionTokens: 25, CostUSD: 0.05, CostKnown: true, CreatedAt: 2, UpdatedAt: 2},
	} {
		if err := sessiondb.UpsertUsageRecord(parentDB, record); err != nil {
			t.Fatal(err)
		}
	}
	owner, err := json.Marshal(map[string]any{"spec": turnloop.SubAgentSpec{
		ID: "pending-child", Name: "Kept Child", Category: "crafter", ParentID: "root",
		ParentTurn: 1, Depth: 1, Model: "child-model", AccountID: "test-account",
	}})
	if err != nil {
		t.Fatal(err)
	}
	pending := sessiondb.RecoveryCheckpoint{
		Status: recovery.Status{ID: "pending-incident", AgentID: "pending-child", Generation: 1,
			State: recovery.Recovering, StartedAt: time.Now(), UpdatedAt: time.Now()},
		InputAdmitted: true, ContextGeneration: 1, OwnerData: owner,
		Archive: []provider.ChatMessage{provider.NewTextMessage("user", "original child assignment"),
			provider.NewTextMessage("assistant", "accepted child work")},
	}
	pending.ActiveContext = pending.Archive
	if err := sessiondb.SaveRecoveryCheckpoint(parentDB, "parent", pending); err != nil {
		t.Fatal(err)
	}
	if err := parentDB.Close(); err != nil {
		t.Fatal(err)
	}

	childDir := filepath.Join(sessionsRoot, "parent", "subagents")
	if err := os.MkdirAll(childDir, 0o700); err != nil {
		t.Fatal(err)
	}
	childDB, err := sessiondb.OpenAndMigrate(filepath.Join(childDir, "child.db"))
	if err != nil {
		t.Fatal(err)
	}
	if err := sessiondb.Create(childDB, sessiondb.SessionMeta{
		ID: "child", ProjectPath: root, ProjectName: "project", Model: "child-model",
		ParentSessionID: sql.NullString{String: "parent", Valid: true}, CreatedAt: time.Now().UnixNano(),
	}); err != nil {
		t.Fatal(err)
	}
	messages := []provider.ChatMessage{
		provider.NewTextMessage("user", "# Assignment\n- Description: preserve me"),
		provider.NewTextMessage("assistant", "Completed report."),
	}
	if _, err := sessiondb.ReplaceMessagesWithMeta(childDB, "child", messages, []int{1, 1}, []sessiondb.DisplayMeta{
		{SnapshotVersion: sessiondb.ConversationSnapshotVersion, DisplayRole: "assignment", Snapshots: []conversation.Message{{Role: "assignment", Content: messages[0].Content.String()}}},
		{SnapshotVersion: sessiondb.ConversationSnapshotVersion, DisplayRole: "assistant", Snapshots: []conversation.Message{{Role: "assistant", Content: messages[1].Content.String()}}},
	}); err != nil {
		t.Fatal(err)
	}
	if err := childDB.Close(); err != nil {
		t.Fatal(err)
	}

	agents := session.DefaultAgentsConfig()
	cfg := &session.Config{Accounts: map[string]provider.Account{"test-account": {ID: "test-account", ProviderID: "openai", Label: "Test", APIKey: "test", Connection: provider.DefaultTemplates()["openai"]}}, Agents: agents}
	account := cfg.Accounts["test-account"]
	account.Connection = provider.Template{Name: "OpenAI", ProviderURL: "http://127.0.0.1", APIStandard: "openai-chat", AuthType: provider.AuthProtocol}
	cfg.Accounts[account.ID] = account
	profile := cfg.Agents.Profiles[cfg.Agents.ActiveProfile]
	main := profile.Categories[session.CategoryDefault]
	main.AccountID = "test-account"
	main.Model = "main-model"
	profile.Categories[session.CategoryDefault] = main
	cfg.Agents.Profiles[cfg.Agents.ActiveProfile] = profile

	backend, err := session.ResumeSessionWithDir(parentDBPath, cfg, root, sessionsRoot)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(backend.Close)
	frontend := NewSession("parent", backend.SessionDir(), backend.DB(), nopLogger{})
	frontend.AgentID = "root"
	frontend.attachBackend(backend)
	manager := agentstate.NewManager()
	panes := subpane.NewPaneManager()
	ws := &Workspace{
		RootPath: root, AgentMgr: manager, PaneMgr: panes, Status: workstatus.New(nil, nil),
		SessionsByID:    map[string]*Session{frontend.SessionID: frontend},
		SessionsByAgent: map[string]*Session{"root": frontend}, Logger: nopLogger{},
	}
	t.Cleanup(ws.Status.Close)
	manager.AddOrchestrator("root", agentstate.New("root", transcript.New(), nopLogger{}))
	ws.HydrateSession(frontend.SessionID)
	if usage, ok := ws.UsageSummary("root", statuscenter.UsageSession); !ok || usage.InputTotal.Value != 110 || usage.Output.Value != 29 || usage.CacheRead.Value != 2 {
		t.Fatalf("hydrated request usage = %#v ok=%v", usage, ok)
	}

	ids := ws.HydrateSubAgents("root")
	if len(ids) != 4 {
		t.Fatalf("hydrated IDs = %v", ids)
	}
	ws.SyncAgentStatusInventory()
	for id, phase := range map[string]statuscenter.AgentPhase{"cancelled": statuscenter.AgentCancelled, "failed_timeout": statuscenter.AgentFailed} {
		status, ok := ws.Status.Agent(id)
		if !ok || status.Phase != phase || status.Ref.SessionID != "parent" || !status.ReadOnly {
			t.Fatalf("cold terminal outcome changed: id=%s status=%+v", id, status)
		}
	}
	child := manager.Node("child")
	pane := panes.Get("child")
	if child == nil || pane == nil || !child.IsCompleted() || child.Label != "full-child-review-name" || child.Model != "child-model" {
		t.Fatalf("hydrated child = %#v pane=%#v", child, pane)
	}
	views := pane.Messages.Messages()
	if len(views) != 2 || views[0].Role != conversation.RoleAssignment || views[0].Content != "# Assignment\n- Description: preserve me" {
		t.Fatalf("hydrated child transcript = %+v", views)
	}
	pendingNode := manager.Node("pending-child")
	if pendingNode == nil || pendingNode.State.Completed || pendingNode.State.RecoveryStatus().ID != pending.Status.ID {
		t.Fatalf("pending child disappeared or became completed: %+v", pendingNode)
	}
	if ws.PrepareAgentRecovery("pending-child", pending.Status.ID, 1) == nil {
		t.Fatal("restored child has no exact-owner retry route")
	}
	pendingViews := pendingNode.State.Messages.Messages()
	if len(pendingViews) != 3 || pendingViews[1].Content != "accepted child work" || pendingViews[2].Recovery == nil {
		t.Fatalf("pending child lost accepted transcript or recovery row: %+v", pendingViews)
	}
	for _, view := range manager.Node("root").State.Messages.Messages() {
		if view.Recovery != nil && view.Recovery.AgentID == "pending-child" {
			t.Fatal("child incident was incorrectly attributed to root chat")
		}
	}
	before := ws.SnapshotAgents()
	ws.HydrateSession(frontend.SessionID)
	if after := ws.SnapshotAgents(); !reflect.DeepEqual(before, after) {
		t.Fatal("a second observer replayed cold hydration")
	}
}
