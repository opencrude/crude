package session

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"crude/agent/capability"
	"crude/agent/collaboration"
	"crude/agent/provider"
	"crude/agent/skills"
	"crude/agent/turnloop"
	"crude/internal/providersim"
	captypes "crude/types/capability"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	_ "modernc.org/sqlite"
)

func TestTaskAcquiresSkillActivatesMCPUsesToolAndResumesPassively(test *testing.T) {
	root := test.TempDir()
	skill, err := skills.Create(filepath.Join(root, "review-task"), "review-task", "Inspect the task evidence before completion.")
	if err != nil {
		test.Fatal(err)
	}
	var mutations atomic.Int32
	server := mcp.NewServer(&mcp.Implementation{Name: "Task integration fixture", Version: "1"}, nil)
	server.AddTool(&mcp.Tool{Name: "lookup", Description: "Read exact evidence", InputSchema: map[string]any{"type": "object"}}, func(context.Context, *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		mutations.Add(1)
		return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: "real SDK tool evidence"}}}, nil
	})
	var gateReconnect atomic.Bool
	reconnect := make(chan struct{})
	handler := mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server { return server }, &mcp.StreamableHTTPOptions{Stateless: true})
	endpoint := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if gateReconnect.Load() {
			select {
			case <-reconnect:
			case <-r.Context().Done():
				return
			}
		}
		handler.ServeHTTP(w, r)
	}))
	defer endpoint.Close()
	database, err := sql.Open("sqlite", filepath.Join(test.TempDir(), "workspace.db")+"?_pragma=busy_timeout(5000)&_pragma=foreign_keys(ON)&_pragma=journal_mode(WAL)")
	if err != nil {
		test.Fatal(err)
	}
	defer func() { _ = database.Close() }()
	// Match the product workspace DB's connection policy for the shared
	// collaboration and capability authorization writers.
	database.SetMaxOpenConns(1)
	runtime, err := capability.New(root, filepath.Join(test.TempDir(), "artifacts"), database, nil)
	if err != nil {
		test.Fatal(err)
	}
	defer runtime.Close()
	connection := captypes.ConnectionConfig{ID: "task", Name: "Task fixture", Transport: "http", URL: endpoint.URL, Scope: captypes.ScopeWorkspace}
	settings := captypes.Normalize(captypes.Settings{Connections: map[string]captypes.ConnectionConfig{"task": connection}, Sources: map[string]captypes.SourceConfig{"local": {ID: "local", Name: "Task source", Kind: "local", Location: root, Trusted: true}}, Acquisition: captypes.AcquisitionSettings{Mode: "automatic"}})
	if err := runtime.Configure(test.Context(), settings); err != nil {
		test.Fatal(err)
	}
	runtime.SetRegistrationStore(&capabilityTaskRegistration{settings: &settings})
	if err := runtime.Connect(test.Context(), "task"); err != nil {
		test.Fatal(err)
	}
	tool := runtime.Snapshot().Connections[0].Tools[0]
	if err := runtime.Disconnect("task"); err != nil {
		test.Fatal(err)
	}
	gateReconnect.Store(true)
	requests := make(chan map[string]any, 8)
	var requestCount atomic.Int32
	providerServer := providersim.New(test)
	providerServer.Respond(func(request providersim.Request) providersim.Turn {
		body := simRawRequest(request)
		requests <- body
		var name string
		arguments := map[string]any{}
		switch requestCount.Add(1) {
		case 1:
			name, arguments = "capability_search", map[string]any{"query": skill.Name, "kind": "skill"}
		case 2:
			name, arguments = "capability_activate", map[string]any{"id": "local:" + skill.Name}
		case 3:
			name, arguments = "capability_activate", map[string]any{"id": "task"}
		default:
			// Independent activation jobs can settle in either order. Use the offered
			// definition and both results, not a predetermined request count.
			loaded, offered, used := taskEvidence(body, tool.Name)
			switch {
			case offered && !used:
				name = tool.Name
			case loaded && used:
				return providersim.Text("Task used source instructions and exact SDK evidence.")
			default:
				name, arguments = "wait", map[string]any{"seconds": 15}
			}
		}

		encoded, _ := json.Marshal(arguments)
		return simTool(fmt.Sprintf("task-%d", requestCount.Load()), name, string(encoded))
	})
	config := modelAttributionConfig(providerServer.BaseURL(providersim.Chat), "capability-task-model")
	config.Capabilities = settings
	home, directory := test.TempDir(), filepath.Join(test.TempDir(), "sessions")
	owner, err := NewWithSessionDir("capability-task", config, home, directory)
	if err != nil {
		test.Fatal(err)
	}
	defer owner.Close()
	owner.SetWorkDir(root)
	store, err := collaboration.Attach(database, root, filepath.Join(home, "locks"))
	if err != nil {
		test.Fatal(err)
	}
	defer func() { _ = store.Close() }()
	// Settle both jobs after the model's fourth tool snapshot is taken. An
	// outcome delivered with that stale snapshot would leave the model
	// waiting for a job that already finished, without the installed tool.
	var gateHit bool
	var gateErr error
	gated := &capabilityTaskGatedSnapshot{Runtime: runtime, afterPrepare: func(ctx context.Context, actor captypes.RuntimeActor) error {
		if gateHit || requestCount.Load() != 3 {
			return nil
		}
		gateHit = true
		close(reconnect)
		gateErr = waitCapabilityTaskOutcomes(ctx, store, actor.ID)
		return gateErr
	}}
	owner.SetCapabilities(gated, turnloop.NewFileOwnership())
	owner.SetCollaboration(store, "yolo-capability-fixture")
	runtime.SetRuntimeAuthority(sessionAutonomyAuthority{store: store})
	owner.SetYolo(true)
	sender := newMockEventSender()
	orchestrator, err := owner.NewOrchestrator(sender)
	if err != nil {
		test.Fatal(err)
	}
	if !orchestrator.SubmitInput(provider.PlainInput("Use review-task to inspect exact fixture evidence")) {
		test.Fatal("task was not admitted")
	}
	for {
		body := waitCapturedRequest(test, requests)
		loaded, offered, used := taskEvidence(body, tool.Name)
		if loaded && used {
			if !offered {
				test.Fatal("tool disappeared after use")
			}
			break
		}
	}
	waitTurnDone(test, sender, orchestrator.ID)
	if !gateHit || gateErr != nil {
		test.Fatalf("reconnect did not settle at the scripted boundary: reached=%t error=%v", gateHit, gateErr)
	}
	waitAssistantCount(test, owner, 1)
	beforeResume := requestCount.Load()
	if mutations.Load() != 1 {
		test.Fatalf("SDK calls = %d, want one", mutations.Load())
	}
	if len(runtime.Snapshot().Settings.Connections["task"].Grants) != 0 {
		test.Fatal("YOLO synthesized durable tool trust")
	}
	if !runtime.Snapshot().Settings.Skills["local:"+skill.Name].Managed {
		test.Fatal("task acquisition did not publish an immutable managed artifact")
	}
	path := filepath.Join(directory, owner.SessionID()+".db")
	owner.Close()
	resumed, err := ResumeSessionWithDir(path, config, home, directory)
	if err != nil {
		test.Fatal(err)
	}
	defer resumed.Close()
	if requestCount.Load() != beforeResume || mutations.Load() != 1 {
		test.Fatal("resume started a provider request or replayed a tool")
	}
}

type capabilityTaskGatedSnapshot struct {
	captypes.Runtime
	afterPrepare func(context.Context, captypes.RuntimeActor) error
}

func (r *capabilityTaskGatedSnapshot) Prepare(ctx context.Context, actor captypes.RuntimeActor) (captypes.RuntimeSnapshot, error) {
	snapshot, err := r.Runtime.Prepare(ctx, actor)
	if err != nil {
		return snapshot, err
	}
	return snapshot, r.afterPrepare(ctx, actor)
}

func waitCapabilityTaskOutcomes(ctx context.Context, store *collaboration.Store, agentID string) error {
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	notify, unsubscribe := store.Subscribe()
	defer unsubscribe()
	for {
		page, err := store.Page(ctx, collaboration.PageQuery{RecipientID: agentID, Kind: collaboration.EventCommandOutcome, Limit: 2})
		if err != nil {
			return err
		}
		if len(page.Events) == 2 {
			return nil
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case _, open := <-notify:
			if !open {
				return fmt.Errorf("capability outcome store closed")
			}
		}
	}
}

// The session-level fixture does not own workspace persistence. Workspace
// acceptance exercises the real sparse-settings owner through a full reopen.
type capabilityTaskRegistration struct{ settings *captypes.Settings }

func (store *capabilityTaskRegistration) CommitRegistration(_ context.Context, _ string, _, after captypes.Settings) (captypes.Settings, error) {
	*store.settings = captypes.Clone(after)
	return captypes.Clone(after), nil
}

func taskEvidence(body map[string]any, name string) (loaded, offered, used bool) {
	for _, raw := range body["tools"].([]any) {
		def := raw.(map[string]any)
		fn, _ := def["function"].(map[string]any)
		offered = offered || fn["name"] == name
	}
	for _, raw := range body["messages"].([]any) {
		m := raw.(map[string]any)
		if m["role"] == "user" || m["role"] == "tool" {
			str, _ := m["content"].(string)
			loaded = loaded || strings.Contains(str, "source instructions, subordinate")
			used = used || strings.Contains(str, "real SDK tool evidence")
		}
	}
	return
}
