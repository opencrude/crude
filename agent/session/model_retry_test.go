package session

import (
	"path/filepath"
	"strings"
	"testing"
	"time"

	"crude/agent/provider"
	"crude/internal/providersim"
	"crude/types/conversation"
	"crude/types/setting"
)

func TestSavedSessionModelReplacesRateLimitedRequest(t *testing.T) {
	for _, scope := range []string{"session", "workspace", "application", "session reset", "workspace reset", "account only"} {
		t.Run(scope, func(t *testing.T) {
			checkRateLimitedModelChange(t, scope)
		})
	}
}

func checkRateLimitedModelChange(t *testing.T, scope string) {
	t.Helper()
	const question = "Which model answered this question?"
	const answer = "The replacement model answered."
	wantModel, wantAccount := "model-b", "account"
	if scope == "account only" {
		wantModel, wantAccount = "model-a", "other"
	}
	requests := make(chan providersim.Request, 8)
	server := providersim.New(t)
	server.Respond(func(r providersim.Request) providersim.Turn {
		requests <- r
		if r.Model == "model-a" && r.Header.Get("Authorization") != "Bearer replacement-key" {
			return providersim.HTTPError(providersim.RateLimit).WithRetryHint(providersim.RetryAfterSeconds(120))
		}
		return providersim.Text(answer).WithoutUsage()
	})
	cfg := modelAttributionConfig(server.BaseURL(providersim.Chat), "model-a")
	other := cfg.Accounts["account"]
	other.ID, other.APIKey = "other", "replacement-key"
	cfg.Accounts[other.ID] = other
	s, err := NewWithSessionDir("model-retry", cfg,
		t.TempDir(), filepath.Join(t.TempDir(), "sessions"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	app := setting.App{Accounts: cfg.Accounts, Agents: setting.Agents{ActiveProfile: "default",
		Categories: map[string]setting.Category{CategoryDefault: {AccountID: "account", Model: "model-a"}}}}
	withModel := func(model string) setting.App {
		out := setting.CloneApp(app)
		category := out.Agents.Categories[CategoryDefault]
		category.Model = model
		out.Agents.Categories[CategoryDefault] = category
		return out
	}
	savePin := func(category setting.Category) {
		t.Helper()
		// Send the same sparse edits the session Settings form sends.
		before := setting.SessionPreferencesOf(s.SettingsSnapshots().Effective)
		after := before
		after.Overrides = map[string]setting.Category{CategoryDefault: category}
		saved, err := s.SaveSettingsSnapshot(setting.Settings{SessionEdits: setting.Edits(before, after)})
		if err != nil || category.Model != "" && saved.Effective.Model != category.Model ||
			category.AccountID != "" && saved.Effective.AccountID != category.AccountID {
			t.Fatalf("save %+v: model=%q account=%q err=%v", category, saved.Effective.Model, saved.Effective.AccountID, err)
		}
	}
	if scope == "session reset" {
		savePin(setting.Category{Model: "model-a"})
	}
	var workspacePin setting.WorkspaceOverrides
	if scope == "workspace reset" {
		// Pin model-a explicitly before the application default changes.
		workspacePin = setting.WorkspaceOverridesFromDiff(withModel("parent-seed"), app)
	}
	sender := newMockEventSender()
	o, err := s.NewOrchestrator(sender)
	if err != nil {
		t.Fatal(err)
	}
	if !o.SubmitInput(provider.PlainInput(question)) {
		t.Fatal("turn was not admitted")
	}
	nextRequest := func() providersim.Request {
		t.Helper()
		select {
		case req := <-requests:
			return req
		case <-time.After(5 * time.Second):
			t.Fatal("provider request did not arrive")
			return providersim.Request{}
		}
	}
	if req := nextRequest(); req.Model != "model-a" {
		t.Fatalf("first request used %q, want model-a", req.Model)
	}

	waitEvent := func(kind string) any {
		t.Helper()
		deadline := time.After(5 * time.Second)
		for {
			select {
			case evt := <-sender.ch:
				if evt.agentID != o.ID {
					continue
				}
				if evt.typ == kind {
					return evt.data
				}
				if evt.typ == "error" {
					t.Fatalf("unexpected run error while waiting for %s: %v", kind, evt.data)
				}
			case <-deadline:
				t.Fatalf("agent did not emit %s", kind)
			}
		}
	}
	start := waitEvent("turn_started").(conversation.TurnIdentity)
	retrying := waitEvent("retry").(map[string]any)
	oldRequestID, _ := retrying["request_id"].(string)
	if oldRequestID == "" || retrying["reason"] != "Provider rate limit reached" || retrying["backoff"].(float64) < 120 {
		t.Fatalf("first request did not enter the advertised rate-limit wait: %+v", retrying)
	}

	switch scope {
	case "session":
		savePin(setting.Category{Model: "model-b"})
	case "account only":
		savePin(setting.Category{AccountID: "other"})
	case "workspace":
		workspaceEdit := setting.WorkspaceOverridesFromDiff(app, withModel("model-b"))
		s.UpdateWorkspaceDefaults(setting.MergeAppWorkspace(app, workspaceEdit))
	case "application":
		s.UpdateWorkspaceDefaults(setting.MergeAppWorkspace(withModel("model-b"), setting.WorkspaceOverrides{}))
	case "session reset", "workspace reset":
		s.UpdateWorkspaceDefaults(setting.MergeAppWorkspace(withModel("model-b"), workspacePin))
		if got := s.SettingsSnapshot().Model; got != "model-a" {
			t.Fatalf("parent edit displaced a pin: %q", got)
		}
		if !o.waitingToRetry() {
			t.Fatal("a masked parent edit interrupted the cooldown")
		}
		if scope == "session reset" {
			if _, err := s.ResetSettingsSnapshot(); err != nil {
				t.Fatal(err)
			}
		} else {
			s.UpdateWorkspaceDefaults(setting.MergeAppWorkspace(withModel("model-b"), setting.WorkspaceOverrides{}))
		}
	}

	req := nextRequest()
	if req.Model != wantModel || !strings.Contains(string(req.Raw), question) {
		t.Fatalf("first request after the save did not continue the original input on %s: %s", wantModel, req.Raw)
	}
	changed := waitEvent("connection_changed").(conversation.TurnIdentity)
	if changed.ModelID != wantModel || changed.AccountID != wantAccount || changed.Generation != start.Generation {
		t.Fatalf("connection change left the original turn: before=%+v after=%+v", start, changed)
	}
	phase := waitEvent("phase").(map[string]any)
	if id, _ := phase["request_id"].(string); id == "" || id == oldRequestID {
		t.Fatalf("replacement reused the old request identity: %+v", phase)
	}
	done := waitEvent("done").(map[string]any)
	if done["reason"] != "completed" {
		t.Fatalf("turn did not complete on the new model: %+v", done)
	}
	waitAssistantCount(t, s, 1)
	assertPersistedAssistantModels(t, s.MessagesWithMeta(), []string{wantModel})
	if got := server.Requests(); len(got) != 2 {
		t.Fatalf("provider saw %d requests, want the rejected request and a single replacement", len(got))
	}
}
