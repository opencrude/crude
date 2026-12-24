package session

import (
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"testing"
	"time"
	"weak"

	"crude/agent/provider"
	"crude/agent/sessiondb"
	"crude/agent/tools"
	"crude/agent/turnloop"
	"crude/types/setting"
)

func TestChildResultProjectionPreservesPersistedLists(t *testing.T) {
	for _, tc := range []struct {
		name  string
		items []string
	}{
		{name: "nil"},
		{name: "empty", items: []string{}},
		{name: "populated", items: []string{"first", "second"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			result := turnloop.SubAgentResult{
				AgentID: "child-result", Name: "Child", Category: "crafter", SessionID: "child-result",
				Status: turnloop.SubAgentCompleted, SummaryGist: "Exact retained result", ReportID: "final-artifact", ReportRevision: 3,
				LogPath: "child.log", FilesRead: tc.items, FilesWritten: tc.items, Errors: tc.items,
				PromptTokens: 123, CompTokens: 45, CostUSD: 0.75, DurationMs: 678,
			}
			row := subAgentResultRow("parent-result", result)
			projected := subAgentResultFromRow(row)
			if !reflect.DeepEqual(result, projected) {
				t.Fatalf("child result projection changed persisted values or list shape: before=%#v after=%#v", result, projected)
			}
			if len(tc.items) > 0 {
				row.FilesRead[0] = "changed source"
				if projected.FilesRead[0] != "first" || projected.FilesWritten[0] != "first" || projected.Errors[0] != "first" {
					t.Fatal("child result projection borrowed mutable persisted lists")
				}
			}
		})
	}
}

func TestSubAgentTranscriptIsReplayable(t *testing.T) {
	db, err := sessiondb.OpenAndMigrate(filepath.Join(t.TempDir(), "child.db"))
	if err != nil {
		t.Fatalf("OpenAndMigrate: %v", err)
	}
	defer db.Close()
	if err := sessiondb.Create(db, sessiondb.SessionMeta{
		ID: "child", ProjectPath: "/project", ProjectName: "project",
		CreatedAt: time.Now().UnixNano(),
	}); err != nil {
		t.Fatalf("Create: %v", err)
	}
	handle := &turnloop.SubAgentHandle{
		DB: db, SessionID: "child",
		Spec: turnloop.SubAgentSpec{ID: "child", Provider: "ollama-cloud", Model: "glm-5.3-flash:cloud"},
	}
	assistantTool := provider.ChatMessage{Role: "assistant", ToolCalls: []provider.ToolCall{{
		ID: "call-1", Function: provider.FunctionCall{Name: "execute_command", Arguments: `{"command":"go test ./..."}`},
	}}}
	toolResult := provider.NewTextMessage("tool", "tests passed")
	toolResult.ToolCallID = "call-1"
	archive, active, deltas, err := childTerminalPublication(handle, []provider.ChatMessage{
		provider.NewTextMessage("system", "system"),
		provider.NewTextMessage("user", "inspect lifecycle"),
		assistantTool,
		toolResult,
		provider.NewTextMessage("assistant", "found the bug"),
	}, nil, time.Now(), nil)
	if err != nil {
		t.Fatal(err)
	}
	active = append(active, recoveryArchiveMessages(archive)...)
	if _, err := sessiondb.PublishContext(db, sessiondb.ContextPublication{
		SessionID: "child", AgentID: "child",
		Mutation: sessiondb.ContextMutation{Replace: &sessiondb.ContextReplacement{
			Generation: 1, Reason: "child_terminal", Messages: active,
		}}, TranscriptAppend: deltas,
	}); err != nil {
		t.Fatalf("publish child transcript: %v", err)
	}
	messages, _, err := sessiondb.LoadMessages(db)
	if err != nil {
		t.Fatalf("LoadMessages: %v", err)
	}
	if len(messages) != 4 || messages[0].ContentString() != "inspect lifecycle" ||
		messages[3].ContentString() != "found the bug" {
		t.Fatalf("messages = %+v", messages)
	}
	withMeta, err := sessiondb.LoadMessagesWithMeta(db)
	if err != nil {
		t.Fatal(err)
	}
	if withMeta[0].Meta.Snapshots[0].Role != "assignment" || len(withMeta[2].Meta.Snapshots) != 1 ||
		withMeta[2].Meta.Snapshots[0].ToolName != "execute_command" ||
		withMeta[2].Meta.Snapshots[0].ToolCommand != "go test ./..." ||
		withMeta[2].Meta.Snapshots[0].ProviderID != "ollama-cloud" ||
		withMeta[2].Meta.Snapshots[0].ModelID != "glm-5.3-flash:cloud" ||
		withMeta[3].Meta.Snapshots[0].ModelID != "glm-5.3-flash:cloud" {
		t.Fatalf("canonical child transcript metadata = %+v", withMeta)
	}
}

func TestEverySubAgentTerminalPathPublishesOneEventAndResult(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	parentDB := sessiondb.OpenAndMigrateAt(t.TempDir())
	t.Cleanup(func() { _ = parentDB.Close() })
	if err := sessiondb.CreateSessionRow(parentDB, "parent"); err != nil {
		t.Fatal(err)
	}
	childDB := sessiondb.OpenAndMigrateAt(t.TempDir())
	t.Cleanup(func() { _ = childDB.Close() })
	if err := sessiondb.CreateSessionRow(childDB, "crashed-child"); err != nil {
		t.Fatal(err)
	}
	if err := sessiondb.BeginAgentTurn(childDB, "crashed-child", "crashed-child", 1, "assignment"); err != nil {
		t.Fatal(err)
	}
	// A terminal child leaves its context on disk, not in the live cache
	// under a database handle that no future attempt will use.
	payload := func() weak.Pointer[byte] {
		message := provider.NewTextMessage("assistant", "child reply")
		message.InternalID = "reply"
		message.ProviderItems = []provider.Item{{Type: "reasoning", Data: []byte(`"` + strings.Repeat("x", 64<<10) + `"`)}}
		state, err := sessiondb.PublishContext(childDB, sessiondb.ContextPublication{
			SessionID: "crashed-child", AgentID: "crashed-child",
			Mutation: sessiondb.ContextMutation{Replace: &sessiondb.ContextReplacement{
				Generation: 1, Reason: "child_terminal", Messages: []provider.ChatMessage{message},
			}},
		})
		if err != nil {
			t.Fatal(err)
		}
		return weak.Make(&state.Messages[0].ProviderItems[0].Data[0])
	}()
	s := &Session{db: parentDB, sessionID: "parent"}
	runner := NewSubAgentRunner(s, 1)
	t.Cleanup(runner.SessionCancel)
	sender := newMockEventSender()
	runner.SetSender(sender)
	handle := &turnloop.SubAgentHandle{
		DB: childDB, SessionID: "crashed-child",
		Spec: turnloop.SubAgentSpec{
			ID: "crashed-child", Name: "crashed child", Category: turnloop.CatResearcher,
		},
		ResultCh: make(chan turnloop.SubAgentResult, 1),
		Cancel:   func() {},
	}
	if err := runner.Manager().Register(handle); err != nil {
		t.Fatal(err)
	}
	result := turnloop.SubAgentResult{
		AgentID: handle.Spec.ID, Name: handle.Spec.Name, Category: handle.Spec.Category,
		SessionID: handle.SessionID,
		Status:    turnloop.SubAgentCrashed, Errors: []string{"panic"},
	}

	if err := runner.finalizeSubAgent(handle, result, nil, 0); err != nil {
		t.Fatal(err)
	}

	if got := <-handle.ResultCh; got.Status != turnloop.SubAgentCrashed {
		t.Fatalf("result channel status = %q", got.Status)
	}
	event := <-sender.ch
	if event.typ != "sub_agent_completed" || event.agentID != string(handle.Spec.ID) {
		t.Fatalf("terminal event = %#v", event)
	}
	if _, ok := runner.Manager().Active(handle.Spec.ID); ok {
		t.Fatal("terminal child remained active")
	}
	runtime.GC()
	if payload.Value() != nil {
		t.Error("closed child still retains its provider replay payload")
	}
}

func TestSubAgentToolHasNoRuntimeDeadline(t *testing.T) {
	for _, tool := range tools.CollaborationTools {
		if tool.Function.Name == "agent_start" {
			if strings.Contains(string(tool.Function.Parameters), "timeout_seconds") {
				t.Fatal("sub-agent launch still exposes a runtime deadline")
			}
			return
		}
	}
	t.Fatal("agent_start missing")
}

func TestSubAgentDatabaseIsScopedUnderParentSession(t *testing.T) {
	home := t.TempDir()
	sessionsRoot := filepath.Join(home, "workspace-sessions")
	s, err := NewWithSessionDir("parent", testConfig(), home, sessionsRoot)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(s.Close)
	runner := NewSubAgentRunner(s, 1)
	t.Cleanup(runner.SessionCancel)

	path, err := runner.subAgentDBPath("child")
	if err != nil {
		t.Fatal(err)
	}
	want := filepath.Join(s.SessionDir(), "subagents", "child.db")
	if path != want {
		t.Fatalf("child DB path=%q want %q", path, want)
	}
	legacyRoot, _ := SessionsRoot()
	if strings.HasPrefix(path, legacyRoot+string(filepath.Separator)) {
		t.Fatalf("child DB leaked into root-session directory: %q", path)
	}
}

func TestDeriveSubAgentNameWhenModelOmitsName(t *testing.T) {
	if got := deriveSubAgentName(turnloop.CatResearcher, "Survey git state and identify logical commit groups"); got != "survey-git-state" {
		t.Fatalf("derived name = %q", got)
	}
	if got := deriveSubAgentName(turnloop.CatCrafter, "***"); got != "crafter-agent" {
		t.Fatalf("fallback name = %q", got)
	}
}

func TestNamedSubAgentProfileCanDisableAutomaticCompaction(t *testing.T) {
	cfg := testConfig()
	base, disabled := 85, 0
	profile := cfg.Agents.Profiles[cfg.Agents.ActiveProfile]
	researcher := profile.Categories[CategoryResearcher]
	researcher.ContextCompactionPercent = &base
	profile.Categories[CategoryResearcher] = researcher
	cfg.Agents.Profiles[cfg.Agents.ActiveProfile] = profile
	if cfg.Agents.AgentProfiles == nil {
		cfg.Agents.AgentProfiles = make(map[string]setting.AgentProfile)
	}
	cfg.Agents.AgentProfiles["no-compact"] = setting.AgentProfile{ContextCompactionPercent: &disabled}
	runner := NewSubAgentRunner(&Session{cfg: cfg}, 1)
	t.Cleanup(runner.SessionCancel)
	spec := turnloop.SubAgentSpec{Name: "no-compact", Category: turnloop.CatResearcher}
	runner.resolveProfile(spec.Name, spec.Category, &spec)
	runner.applyCategoryDefaults(&spec)
	if spec.ContextCompactionPercent == nil || *spec.ContextCompactionPercent != 0 {
		t.Fatalf("named profile disable was overwritten: %#v", spec.ContextCompactionPercent)
	}
}
