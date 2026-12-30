package session

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"crude/agent/provider"
	"crude/agent/sessiondb"
	"crude/internal/providersim"
	"crude/types/conversation"
	"crude/types/setting"
)

// A model change saved while a request runs never relabels that request. The
// next request uses the new model, and Errand first writes a checkpoint of the
// history the old model wrote: the new model never reads that history.
func TestModelSwitchAppliesToNextRequestWithoutRelabelingActiveTurn(t *testing.T) {
	requestedModels := make(chan string, 2)
	firstGate, secondGate := providersim.NewGate(), providersim.NewGate()
	var handoffs atomic.Int32
	var sawOldHistory atomic.Bool
	server := providersim.New(t)
	server.Respond(func(request providersim.Request) providersim.Turn {
		if strings.Contains(string(request.Raw), "Context checkpoint, requested by Crude") {
			handoffs.Add(1)
			return providersim.Text("<<<intent>>>\n- answer the user\n<<<work>>>\n- first reply sent\n<<<state>>>\n- clean\n<<<continuation>>>\n- answer the second message").WithoutUsage()
		}
		requestedModels <- request.Model
		gate := firstGate
		if request.Model == "model-b" {
			gate = secondGate
			if strings.Contains(string(request.Raw), "reply from model-a") {
				sawOldHistory.Store(true)
			}
		}
		return providersim.Text("reply from " + request.Model).WithoutUsage().WithGate(gate)
	})

	cfg := modelAttributionConfig(server.BaseURL(providersim.Chat), "model-a")
	home := t.TempDir()
	sessionDir := filepath.Join(t.TempDir(), "sessions")
	sess, err := NewWithSessionDir("model-attribution", cfg, home, sessionDir)
	if err != nil {
		t.Fatal(err)
	}
	defer sess.Close()
	sess.SetModelSwitchContext(setting.ModelSwitchCompact)
	sender := newMockEventSender()
	orchestrator, err := sess.NewOrchestrator(sender)
	if err != nil {
		sess.Close()
		t.Fatal(err)
	}

	if !orchestrator.SubmitInput(provider.PlainInput("first")) {
		t.Fatal("first turn was not admitted")
	}
	if got := waitRequestedModel(t, requestedModels); got != "model-a" {
		t.Fatalf("first request model = %q, want model-a", got)
	}

	settings := sess.SettingsSnapshot()
	settings.Model = "model-b"
	settings.ProviderID = "openrouter"
	settings.SessionOverrides = map[string]setting.Category{
		CategoryDefault: {Provider: "openrouter", Model: "model-b", APIStandard: "openai"},
	}
	if err := sess.HandleSettingsSave(settings); err != nil {
		t.Fatalf("switch model while first request active: %v", err)
	}
	firstGate.Release()
	firstIdentity := waitTurnDone(t, sender, orchestrator.ID)
	if firstIdentity.ProviderID != "openrouter" || firstIdentity.ModelID != "model-a" || firstIdentity.Generation != 1 {
		t.Fatalf("first turn identity = %#v", firstIdentity)
	}
	waitAssistantCount(t, sess, 1)

	if !orchestrator.SubmitInput(provider.PlainInput("second")) {
		t.Fatal("second turn was not admitted")
	}
	if got := waitRequestedModel(t, requestedModels); got != "model-b" {
		t.Fatalf("second request model = %q, want model-b", got)
	}
	secondGate.Release()
	secondIdentity := waitTurnDone(t, sender, orchestrator.ID)
	if handoffs.Load() == 0 || sawOldHistory.Load() {
		t.Fatalf("errand handoff requests=%d, new model saw old history=%t", handoffs.Load(), sawOldHistory.Load())
	}
	if secondIdentity.ProviderID != "openrouter" || secondIdentity.ModelID != "model-b" || secondIdentity.Generation != 2 {
		t.Fatalf("second turn identity = %#v", secondIdentity)
	}
	waitAssistantCount(t, sess, 2)
	assertPersistedAssistantModels(t, sess.MessagesWithMeta(), []string{"model-a", "model-b"})
	dbPath := filepath.Join(sessionDir, sess.SessionID()+".db")
	sess.Close()

	resumed, err := ResumeSessionWithDir(dbPath, cfg, home, sessionDir)
	if err != nil {
		t.Fatalf("resume attributed session: %v", err)
	}
	defer resumed.Close()
	assertPersistedAssistantModels(t, resumed.MessagesWithMeta(), []string{"model-a", "model-b"})
}

func modelAttributionConfig(baseURL, model string) *Config {
	off := false
	return &Config{

		Accounts: map[string]provider.Account{"account": {ID: "account", ProviderID: "openrouter", APIKey: "test-key",
			Connection: provider.Template{
				Name: "OpenRouter", ProviderURL: baseURL, APIStandard: "openai", AuthType: provider.AuthProtocol,
			},
		}},
		Agents: AgentsConfig{
			Enabled: false, ActiveProfile: "default",
			Profiles: map[string]ProfileConfig{
				"default": {
					MultiAgent: &off,
					Categories: map[string]CategoryConfig{
						CategoryDefault: {AccountID: "account", Model: model},
					},
				},
			},
		},
	}
}

func waitRequestedModel(t *testing.T, models <-chan string) string {
	t.Helper()
	select {
	case model := <-models:
		return model
	case <-time.After(5 * time.Second):
		t.Fatal("provider request did not arrive")
		return ""
	}
}

func waitTurnDone(t *testing.T, sender *mockEventSender, agentID string, timeout ...time.Duration) conversation.TurnIdentity {
	t.Helper()
	budget := 30 * time.Second // a hang, not a slow machine
	if len(timeout) > 0 {
		budget = timeout[0]
	}
	deadline := time.After(budget)
	var identity conversation.TurnIdentity
	var lastRecovery any
	for {
		select {
		case event := <-sender.ch:
			if event.agentID != agentID {
				continue
			}
			if event.typ == "turn_started" {
				identity, _ = event.data.(conversation.TurnIdentity)
			}
			if event.typ == "recovery" {
				lastRecovery = event.data
			}
			if event.typ == "done" {
				return identity
			}
		case <-deadline:
			t.Fatalf("turn did not complete; last recovery: %+v", lastRecovery)
			return conversation.TurnIdentity{}
		}
	}
}

func waitAssistantCount(t *testing.T, sess *Session, want int) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		count := 0
		for _, message := range sess.MessagesWithMeta() {
			for _, snapshot := range message.Meta.Snapshots {
				if snapshot.Role == "assistant" {
					count++
				}
			}
		}
		if count >= want {
			return
		}
		time.Sleep(time.Millisecond)
	}
	t.Fatalf("assistant count did not reach %d", want)
}

func assertPersistedAssistantModels(t *testing.T, messages []sessiondb.MessageWithMeta, want []string) {
	t.Helper()
	var got []string
	for _, message := range messages {
		for _, snapshot := range message.Meta.Snapshots {
			if snapshot.Role != "assistant" {
				continue
			}
			if snapshot.ProviderID != "openrouter" || snapshot.TurnGeneration == 0 {
				t.Fatalf("assistant attribution is incomplete: %#v", snapshot)
			}
			got = append(got, snapshot.ModelID)
		}
	}
	if len(got) != len(want) {
		t.Fatalf("persisted assistant models = %v, want %v", got, want)
	}
	for index := range want {
		if got[index] != want[index] {
			t.Fatalf("persisted assistant models = %v, want %v", got, want)
		}
	}
}

// Save through the session Settings owner while the first request is still in
// flight. Inspect the next real wire request, not only the saved form.
func TestRunningTurnReadsSessionCompactionWithoutRewritingPrefix(t *testing.T) {
	for _, tt := range []struct {
		name                string
		saved, effectiveRun int
	}{
		{"explicit percent", 90, 90},
		{"explicit Auto over an inherited percentage", setting.AutomaticCompaction, 0},
	} {
		t.Run(tt.name, func(t *testing.T) {
			testRunningTurnReadsCompaction(t, tt.saved, tt.effectiveRun)
		})
	}
}

func testRunningTurnReadsCompaction(t *testing.T, saved, effectiveRun int) {
	type payload struct {
		Messages []json.RawMessage `json:"messages"`
		Tools    json.RawMessage   `json:"tools"`
	}
	requests := make(chan providersim.Request, 4)
	gate := providersim.NewGate()
	server := providersim.New(t)
	server.Respond(func(request providersim.Request) providersim.Turn {
		requests <- request
		if request.Index == 1 {
			return providersim.CallTools(providersim.ToolCall{ID: "plan-1", Name: "get_plan", Arguments: "{}"}).WithoutUsage().WithGate(gate)
		}
		return providersim.Text("done").WithoutUsage()
	})
	cfg := modelAttributionConfig(server.BaseURL(providersim.Chat), "live-percent-model")
	main := cfg.ActiveDefaultCategory()
	threshold := 80
	main.ContextCompactionPercent = &threshold
	cfg.Agents.Profiles["default"].Categories[CategoryDefault] = main
	home, dir := t.TempDir(), filepath.Join(t.TempDir(), "sessions")
	sess, err := NewWithSessionDir("live-percent", cfg, home, dir)
	if err != nil {
		t.Fatal(err)
	}
	defer sess.Close()
	sender := newMockEventSender()
	o, err := sess.NewOrchestrator(sender)
	if err != nil {
		t.Fatal(err)
	}
	if !o.SubmitInput(provider.PlainInput("Read the plan")) {
		t.Fatal("input not admitted")
	}
	next := func() payload {
		select {
		case request := <-requests:
			// The prefix comparison below checks exact wire fields, not equivalent text.
			var p payload
			_ = json.Unmarshal(request.Raw, &p)
			return p
		case <-time.After(8 * time.Second):
			t.Fatal("no provider request")
			return payload{}
		}
	}
	first := next()
	if _, err := sess.SaveSettingsSnapshot(setting.Settings{SessionEdits: []setting.Edit{
		{Path: []string{"overrides", CategoryDefault, "context_compaction_percent"}, After: fmt.Append(nil, saved)},
		{Path: []string{"overrides", CategoryDefault, "context_retention_tokens"}, After: []byte("4096")},
	}}); err != nil {
		t.Fatal(err)
	}
	gate.Release()
	second := next()
	waitTurnDone(t, sender, o.ID)
	if len(second.Messages) <= len(first.Messages) || !reflect.DeepEqual(first.Messages, second.Messages[:len(first.Messages)]) || !bytes.Equal(first.Tools, second.Tools) {
		t.Fatal("passive Settings save changed the provider prefix")
	}
	// The session logger batches writes. Join the completed session before
	// reading its file instead of assuming a turn event flushed the buffer.
	path := sess.dbPath
	logPath := filepath.Join(sess.logger.SessionDir(), "session.log")
	sess.Close()
	data, err := os.ReadFile(logPath)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Contains(data, fmt.Appendf(nil, "live_settings_changed step=1 compaction_percent=%d retention_tokens=4096", effectiveRun)) {
		t.Fatalf("the running turn did not apply compaction=%d and retention=4096 together on its next step", effectiveRun)
	}
	reopened, err := ResumeSessionWithDir(path, cfg, home, dir)
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()
	category := reopened.SettingsSnapshot().Agents.Categories[CategoryDefault]
	if category.ContextCompactionPercent == nil || *category.ContextCompactionPercent != saved ||
		category.ContextRetentionTokens == nil || *category.ContextRetentionTokens != 4096 {
		t.Fatal("the runtime adopted a choice that did not survive reopening the session")
	}
	if _, err := reopened.ResetSettingsSnapshot(); err != nil {
		t.Fatal(err)
	}
	if got := reopened.SettingsSnapshot().Agents.Categories[CategoryDefault].ContextCompactionPercent; got == nil || *got != threshold {
		t.Fatal("reset did not return to the inherited compaction policy")
	}
}

// A model change saved during a tool round applies inside the same turn: the
// tool round finishes on the old model, Errand writes the checkpoint, and the
// next request of that turn uses the new model with the checkpoint only.
func TestModelSwitchInsideOneTurnHandsOffAtTheNextRequest(t *testing.T) {
	firstGate := providersim.NewGate()
	requestedModels := make(chan string, 4)
	var handoffs atomic.Int32
	var sawOldHistory atomic.Bool
	server := providersim.New(t)
	server.Respond(func(request providersim.Request) providersim.Turn {
		if strings.Contains(string(request.Raw), "Context checkpoint, requested by Crude") {
			handoffs.Add(1)
			return providersim.Text("<<<intent>>>\n- read the notes\n<<<work>>>\n- notes listed\n<<<state>>>\n- clean\n<<<continuation>>>\n- summarize the notes").WithoutUsage()
		}
		requestedModels <- request.Model
		if request.Model == "model-a" {
			return providersim.CallTools(providersim.ToolCall{ID: "call-1", Name: "list_directory", Arguments: `{"path":"."}`}).WithoutUsage().WithGate(firstGate)
		}
		if strings.Contains(string(request.Raw), "call-1") {
			sawOldHistory.Store(true)
		}
		return providersim.Text("summary from " + request.Model).WithoutUsage()
	})
	cfg := modelAttributionConfig(server.BaseURL(providersim.Chat), "model-a")
	sess, err := NewWithSessionDir("model-switch-in-turn", cfg, t.TempDir(), filepath.Join(t.TempDir(), "sessions"))
	if err != nil {
		t.Fatal(err)
	}
	defer sess.Close()
	sess.SetModelSwitchContext(setting.ModelSwitchCompact)
	sender := newMockEventSender()
	orchestrator, err := sess.NewOrchestrator(sender)
	if err != nil {
		t.Fatal(err)
	}
	if !orchestrator.SubmitInput(provider.PlainInput("List the notes, then summarize them.")) {
		t.Fatal("turn was not admitted")
	}
	if got := waitRequestedModel(t, requestedModels); got != "model-a" {
		t.Fatalf("first request model = %q", got)
	}
	settings := sess.SettingsSnapshot()
	settings.Model, settings.ProviderID = "model-b", "openrouter"
	settings.SessionOverrides = map[string]setting.Category{CategoryDefault: {Provider: "openrouter", Model: "model-b", APIStandard: "openai"}}
	if err := sess.HandleSettingsSave(settings); err != nil {
		t.Fatal(err)
	}
	firstGate.Release()
	if got := waitRequestedModel(t, requestedModels); got != "model-b" {
		t.Fatalf("next request in the same turn used %q, want model-b", got)
	}
	identity := waitTurnDone(t, sender, orchestrator.ID)
	if identity.Generation != 1 {
		t.Fatalf("turn identity = %#v; want the same turn", identity)
	}
	if handoffs.Load() == 0 || sawOldHistory.Load() {
		t.Fatalf("errand handoff requests=%d, new model saw the old tool round=%t", handoffs.Load(), sawOldHistory.Load())
	}
	// Each request keeps the model that produced it: the tool round on the
	// old model, the checkpoint on Errand's, the answer on the new model.
	records, err := sessiondb.ListUsageRecords(sess.db)
	if err != nil {
		t.Fatal(err)
	}
	var normal []string
	for _, record := range records {
		if record.RequestKind == "normal" {
			normal = append(normal, record.ModelID)
		}
	}
	if !reflect.DeepEqual(normal, []string{"model-a", "model-b"}) {
		t.Fatalf("normal requests were attributed to %v, want [model-a model-b]", normal)
	}
	var oldTool, newAnswer bool
	for _, row := range sess.MessagesWithMeta() {
		for _, snapshot := range row.Meta.Snapshots {
			oldTool = oldTool || snapshot.ToolName == "list_directory" && snapshot.ModelID == "model-a"
			newAnswer = newAnswer || snapshot.Content == "summary from model-b" && snapshot.ModelID == "model-b"
		}
	}
	if !oldTool || !newAnswer {
		t.Fatalf("settled transcript lost request attribution: old tool=%t new answer=%t", oldTool, newAnswer)
	}
}
