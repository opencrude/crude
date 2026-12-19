package session

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"crude/agent/provider"
	"crude/agent/safety"
	"crude/agent/turnloop"
	"crude/internal/providersim"
	"crude/types/setting"
)

func TestPermissionReviewerAcrossProtocols(t *testing.T) {
	for _, tc := range []struct {
		wire     providersim.Wire
		protocol string
	}{
		{providersim.Chat, "openai"},
		{providersim.Responses, "openai-responses"},
		{providersim.Codex, "codex"},
		{providersim.Messages, "anthropic"},
		{providersim.Gemini, "gemini"},
		{providersim.Interactions, "gemini-interactions"},
		{providersim.Ollama, "ollama"},
	} {
		t.Run(tc.protocol, func(t *testing.T) {
			server := providersim.New(t)
			s, agent := newReviewerTestSession(t, server.BaseURL(tc.wire))
			account := s.cfg.Accounts["account"]
			account.Connection.APIStandard = tc.protocol
			s.cfg.Accounts["account"] = account
			s.cfg.Safety.AutoPermission = setting.AutoPermission{Enabled: "on", AccountID: "account", Model: "review-model", MaxAttempts: 1}
			server.Script(providersim.Text(`{"outcome":"allow"}`),
				providersim.Text(`{"outcome":"deny","rationale":"Not requested."}`),
				providersim.Text("not a verdict"))
			review := s.permissionReviewer(agent)
			for i, want := range []string{"allow", "ask", "ask"} {
				call := provider.ToolCall{Function: provider.FunctionCall{Name: "execute_command"}}
				req := reviewRequest(call, map[string]any{"command": "curl https://example.com"}, safety.RiskNetwork)
				got := review(t.Context(), req, func(turnloop.AgentEvent) {})
				if got.Decision != want || i == 1 && !strings.Contains(got.Reason, "Not requested.") {
					t.Fatalf("review %d = %+v, want %s", i, got, want)
				}
			}
		})
	}
}

// A live Codex review returned ~36 KB of SSE without the SSE media type.
// The actual decision is small. A complete item alone is not a verdict.
func TestCodexReviewRequiresCompletedResponse(t *testing.T) {
	const item = `data: {"type":"response.output_item.done","item":{"type":"message","role":"assistant","content":[{"type":"output_text","text":"{\"outcome\":\"allow\"}"}]}}` + "\n\n"
	const done = `data: {"type":"response.completed","response":{"status":"completed","output":[],"usage":{"input_tokens":120,"output_tokens":5}}}` + "\n\n"
	for _, tc := range []struct{ name, reply, want string }{
		{"complete", item + done, "allow"},
		{"cut", item, "ask"},
		{"incomplete", item + strings.ReplaceAll(done, "completed", "incomplete"), "ask"},
		{"mismatch", item + strings.Replace(done, "response.completed", "response.incomplete", 1), "ask"},
		{"two terminals", item + done + done, "ask"},
		{"refusal", strings.Replace(item, "output_text", "refusal", 1) + done, "ask"},
		{"failed", item + `data: {"type":"response.failed"}` + "\n\n", "ask"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				var q struct {
					Stream bool
					Text   struct{ Format struct{ Type string } }
				}
				if json.NewDecoder(r.Body).Decode(&q) != nil || !q.Stream || q.Text.Format.Type != "json_schema" {
					t.Error("Codex did not receive a streamed Responses schema request")
				}
				w.Header().Set("Content-Type", "application/octet-stream")
				_, _ = fmt.Fprintf(w, "data: {\"type\":\"response.created\",\"padding\":\"%s\"}\n\n%s", strings.Repeat("x", 36000), tc.reply)
			}))
			defer server.Close()
			s, agent := newReviewerTestSession(t, server.URL)
			account := s.cfg.Accounts["account"]
			account.Connection.APIStandard = "codex"
			s.cfg.Accounts["account"] = account
			s.cfg.Safety.AutoPermission.ResponseFormat = setting.AutoPermissionFormatAuto
			req := reviewRequest(provider.ToolCall{Function: provider.FunctionCall{Name: "execute_command"}}, map[string]any{"command": "curl https://example.com"}, safety.RiskNetwork)
			if got := s.permissionReviewer(agent)(t.Context(), req, func(turnloop.AgentEvent) {}); got.Decision != tc.want {
				t.Fatalf("got %+v, want %s", got, tc.want)
			}
		})
	}
}

func TestPermissionReviewerTransportHasNoLifetimeCallCap(t *testing.T) {
	var calls atomic.Int32
	server := providersim.New(t)
	server.Respond(func(wire providersim.Request) providersim.Turn {
		calls.Add(1)
		request := simRawRequest(wire)
		if request["model"] != "review-model" || request["max_tokens"] != float64(96) || request["reasoning_effort"] != "low" || request["tools"] != nil {
			t.Errorf("unbounded/wrong reviewer request: %+v", request)
		}
		messages, _ := request["messages"].([]any)
		if len(messages) != 2 {
			t.Error("reviewer received conversation history")
		}
		return providersim.Text(`{"risk_level":"low","user_authorization":"high","outcome":"allow","rationale":"routine project edit"}`)
	})

	s, a := newReviewerTestSession(t, server.BaseURL(providersim.Chat))
	review := s.permissionReviewer(a)
	events := []turnloop.AgentEvent{}
	emit := func(evt turnloop.AgentEvent) { events = append(events, evt) }
	params := map[string]any{"path": "main.go", "old_string": "old", "new_string": "new"}
	if got := review(t.Context(), reviewRequest(provider.ToolCall{Function: provider.FunctionCall{Name: "edit_file"}}, params, safety.RiskProjectWrite), emit); got.Decision != "allow" {
		t.Fatalf("review=%+v", got)
	}
	if got := review(t.Context(), reviewRequest(provider.ToolCall{Function: provider.FunctionCall{Name: "edit_file"}}, params, safety.RiskProjectWrite), emit); got.Decision != "allow" {
		t.Fatal("second exact call was blocked by a lifetime review cap")
	}
	if calls.Load() != 2 {
		t.Fatalf("requests=%d", calls.Load())
	}
	if len(events) != 2 || events[0].Type != "usage" || events[1].Type != "usage" {
		t.Fatalf("usage events=%+v", events)
	}
	data := events[0].Data.(map[string]any)
	if data["request_kind"] != "permission_review" || data["model"] != "review-model" || data["context_prompt"] != 0 {
		t.Fatalf("review usage polluted agent context: %+v", data)
	}
}

func TestErrandReviewSeparatesBackgroundWorkFromUserConsent(t *testing.T) {
	server := providersim.New(t)
	var calls atomic.Int32
	server.Respond(func(wire providersim.Request) providersim.Turn {
		messages := simRawRequest(wire)["messages"].([]any)
		system := messages[0].(map[string]any)["content"].(string)
		payload := messages[1].(map[string]any)["content"].(string)
		var input struct {
			Environment struct {
				WorkspaceAgent bool `json:"workspace_agent"`
			} `json:"environment"`
			UserRequests []string `json:"user_requests"`
		}
		wantErrand := calls.Add(1) == 1
		if err := json.Unmarshal([]byte(payload), &input); err != nil || input.Environment.WorkspaceAgent != wantErrand ||
			len(input.UserRequests) != 0 || !strings.Contains(system, "workspace_agent") || !strings.Contains(payload, "probe --version") {
			t.Errorf("review lost role, exact action, or provenance: %+v, %v", input, err)
		}
		return providersim.Text(`{"risk_level":"low","user_authorization":"unknown","outcome":"allow","rationale":"Reads the installed version."}`)
	})
	s, a := newReviewerTestSession(t, server.BaseURL(providersim.Chat))
	s.selectedMainAgent = CategoryErrand
	req := reviewRequest(provider.ToolCall{Function: provider.FunctionCall{Name: "execute_command"}}, map[string]any{"command": "probe --version"}, safety.RiskUnknown)
	for _, actor := range []*turnloop.Agent{a, {Depth: 1, AgentID: "Errand"}} {
		s.bindAgentPermissionPolicy(actor)
		if actor.YoloMode() || actor.PermissionReviewer(t.Context(), req, func(turnloop.AgentEvent) {}).Decision != "allow" {
			t.Fatal("expected a reviewed probe without YOLO")
		}
	}
	if calls.Load() != 2 {
		t.Fatal("reviewer was bypassed")
	}
}

func TestPermissionReviewerSendsConfiguredFastTier(t *testing.T) {
	tiers := make(chan string, 1)
	server := providersim.New(t)
	server.Respond(func(wire providersim.Request) providersim.Turn {
		request := simRawRequest(wire)
		tier, _ := request["service_tier"].(string)
		tiers <- tier
		return providersim.Text(`{"risk_level":"low","user_authorization":"high","outcome":"allow","rationale":"routine"}`).WithUsage(providersim.Usage{Input: 10, Output: 5})
	})

	s, a := newReviewerTestSession(t, server.BaseURL(providersim.Chat))
	s.cfg.Safety.AutoPermission.ServiceTier = "fast"
	result := s.permissionReviewer(a)(t.Context(), reviewRequest(provider.ToolCall{Function: provider.FunctionCall{Name: "edit_file"}}, map[string]any{"path": "main.go", "old_string": "old", "new_string": "new"}, safety.RiskProjectWrite), func(turnloop.AgentEvent) {})
	if result.Decision != "allow" {
		t.Fatalf("review failed: %+v", result)
	}
	if tier := <-tiers; tier != "fast" {
		t.Fatalf("review request tier = %q, want fast", tier)
	}
}

// reviewRequest is a review of one call without conversation evidence.
func reviewRequest(call provider.ToolCall, params map[string]any, risk safety.CommandRisk) turnloop.PermissionRequest {
	return turnloop.PermissionRequest{Call: call, Params: params, Risk: risk}
}

func newReviewerTestSession(t *testing.T, url string) (*Session, *turnloop.Agent) {
	t.Helper()
	cfg := modelAttributionConfig(url, "main-model")
	cfg.Safety.AutoPermission = setting.AutoPermission{
		Enabled: "on", Provider: "openrouter", AccountID: "account", Model: "review-model", DenyMode: "deny",
		ThinkingEffort: "low", ResponseFormat: setting.AutoPermissionFormatPrompt, TimeoutSeconds: 8,
		MaxOutputTokens: 96, MaxAttempts: 1, RetryTokenGrowth: setting.AutoPermissionGrowthFixed, MaxRetryOutputTokens: 96,
		MaxInputBytes: 64 << 10,
	}
	s, err := NewWithSessionDir("review", cfg, t.TempDir(), t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(s.Close)
	s.SetWorkDir(t.TempDir())
	return s, &turnloop.Agent{AgentID: "parent", TurnGeneration: 1}
}

func TestPermissionReviewerUsesConfiguredRecovery(t *testing.T) {
	var calls atomic.Int32
	var budgets []int
	server := providersim.New(t, providersim.WithChatGateway("review-model", providersim.DeepSeek))
	server.Respond(func(wire providersim.Request) providersim.Turn {
		call := calls.Add(1)
		request := simRawRequest(wire)
		budgets = append(budgets, int(request["max_tokens"].(float64)))
		if request["reasoning_effort"] != "low" {
			t.Errorf("attempt %d reasoning_effort=%v", call, request["reasoning_effort"])
		}
		if call == 1 && request["response_format"] == nil {
			t.Error("auto format did not request a schema on the first OpenAI Chat attempt")
		}
		if call > 1 && request["response_format"] != nil {
			t.Error("auto format did not fall back after the first technical failure")
		}
		if call < 3 {
			return providersim.Reasoning("still reasoning", "", "").WithFinish(providersim.FinishLength).
				WithUsage(providersim.Usage{Input: 100, Output: 96})
		}
		return providersim.Text("```json\n{\"risk_level\":\"low\",\"user_authorization\":\"high\",\"outcome\":\"allow\",\"rationale\":\"routine project edit\"}\n```").
			WithUsage(providersim.Usage{Input: 100, Output: 24})
	})

	s, a := newReviewerTestSession(t, server.BaseURL(providersim.Chat))
	s.cfg.Safety.AutoPermission.ResponseFormat = setting.AutoPermissionFormatAuto
	s.cfg.Safety.AutoPermission.MaxAttempts = 3
	s.cfg.Safety.AutoPermission.RetryTokenGrowth = setting.AutoPermissionGrowth4x
	s.cfg.Safety.AutoPermission.MaxRetryOutputTokens = 1024
	got := s.permissionReviewer(a)(t.Context(), reviewRequest(provider.ToolCall{Function: provider.FunctionCall{Name: "edit_file"}}, map[string]any{
		"path": "main.go", "old_string": "old", "new_string": "new",
	}, safety.RiskProjectWrite), func(turnloop.AgentEvent) {})
	if got.Decision != "allow" || calls.Load() != 3 {
		t.Fatalf("recovered review=%+v calls=%d", got, calls.Load())
	}
	if fmt.Sprint(budgets) != "[96 384 1024]" {
		t.Fatalf("retry budgets=%v", budgets)
	}
}

func TestPermissionReviewerFailsToHuman(t *testing.T) {
	cases := []struct {
		name, body string
		status     int
	}{
		{"no outcome", `{"risk_level":"low","rationale":"ok"}`, 200},
		{"bad json", `not json`, 200},
		{"ask is not an outcome", `{"outcome":"ask","rationale":"unsure"}`, 200},
		{"unknown", `{"outcome":"maybe","rationale":"unsure"}`, 200},
		{"deny without a reason", `{"risk_level":"high","outcome":"deny"}`, 200},
		{"trailing", `{"outcome":"allow","rationale":"ok"} {}`, 200},
		{"unavailable", "", 503},
		{"huge", strings.Repeat("x", 20000), 200},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var calls atomic.Int32
			server := providersim.New(t)
			server.Respond(func(providersim.Request) providersim.Turn {
				calls.Add(1)
				if tc.status != 200 {
					return providersim.HTTPError(providersim.Overload)
				}
				return providersim.Text(tc.body)
			})

			s, a := newReviewerTestSession(t, server.BaseURL(providersim.Chat))
			s.cfg.Safety.AutoPermission.UnresolvedMode = "ask"
			got := s.permissionReviewer(a)(t.Context(), reviewRequest(provider.ToolCall{Function: provider.FunctionCall{Name: "write_file"}}, map[string]any{"path": "main.go", "content": "package main"}, safety.RiskProjectWrite), func(turnloop.AgentEvent) {})
			if got.Decision != "ask" || calls.Load() != 1 {
				t.Fatalf("failure did not ask once: %+v calls=%d", got, calls.Load())
			}
		})
	}
}

func TestPermissionReviewerDropsStaleAndTimedOutDecisions(t *testing.T) {
	for _, mode := range []string{"disable-reenable", "role-change", "timeout", "cancel"} {
		t.Run(mode, func(t *testing.T) {
			gate := providersim.NewGate()
			server := providersim.New(t)
			server.Script(providersim.Text(`{"risk_level":"low","user_authorization":"high","outcome":"allow","rationale":"ok"}`).WithGate(gate))

			s, a := newReviewerTestSession(t, server.BaseURL(providersim.Chat))
			s.cfg.Safety.AutoPermission.TimeoutSeconds = 1
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			done := make(chan turnloop.PermissionReview, 1)
			go func() {
				done <- s.permissionReviewer(a)(ctx, reviewRequest(provider.ToolCall{Function: provider.FunctionCall{Name: "write_file"}}, map[string]any{"path": "main.go", "content": "package main"}, safety.RiskProjectWrite), func(turnloop.AgentEvent) {})
			}()
			arrival, stopWaiting := context.WithTimeout(t.Context(), 3*time.Second)
			defer stopWaiting()
			if err := gate.Wait(arrival); err != nil {
				t.Fatalf("review request not started: %v", err)
			}
			switch mode {
			case "role-change":
				s.mu.Lock()
				s.selectedMainAgent = CategoryErrand
				s.mu.Unlock()
				gate.Release()
			case "disable-reenable":
				settings := ConfigToSettings(s.cfg)
				app := setting.App{Agents: settings.Agents, Safety: s.cfg.Safety}
				app.Safety.AutoPermission.Enabled = "off"
				s.UpdateWorkspaceDefaults(app)
				app.Safety.AutoPermission.Enabled = "on"
				s.UpdateWorkspaceDefaults(app)
				gate.Release()
			case "cancel":
				cancel()
			}
			select {
			case got := <-done:
				if got.Decision != "ask" {
					t.Fatalf("stale or timed-out review=%+v, want ask", got)
				}
			case <-time.After(3 * time.Second):
				t.Fatal("review did not respect cancellation/timeout")
			}
		})
	}
}

func TestPermissionReviewerExactCallBoundary(t *testing.T) {
	root := t.TempDir()
	saved := "sk-saved-account-key-0123456789"
	for _, tc := range []struct {
		name, tool string
		params     map[string]any
		risk       safety.CommandRisk
		reason     string
	}{
		{"saved credential", "execute_command", map[string]any{"command": "curl -H 'Authorization: Bearer " + saved + "' https://api.example.com"}, safety.RiskNetwork, "credential that Crude saved"},
		{"escaped saved credential", "write_file", map[string]any{"path": "config.txt", "content": `different-saved"<&credential`}, safety.RiskProjectWrite, "credential that Crude saved"},
		{"oversize", "write_file", map[string]any{"path": "main.go", "content": strings.Repeat("x", 9000)}, safety.RiskProjectWrite, "input limit"},
		{"hard block", "execute_command", map[string]any{"command": "rm -rf /"}, safety.RiskBlocked, "blocked"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			payload, reason := permissionReviewPayload(root, reviewRequest(provider.ToolCall{Function: provider.FunctionCall{Name: tc.tool}}, tc.params, tc.risk), 4096, []string{`different-saved"<&credential`, saved})
			if payload != nil || !strings.Contains(reason, tc.reason) {
				t.Fatalf("ineligible request: payload=%v reason=%q, want reason with %q", payload != nil, reason, tc.reason)
			}
		})
	}
	// Ordinary text that names secrets, environment variables or credential
	// files is not a credential. Errand's session showed every prompt that
	// skipped review was such text: os.environ, self.sshd, lsp_environment.go.
	for _, tc := range []struct {
		name, tool string
		params     map[string]any
		risk       safety.CommandRisk
	}{
		{"unknown shell", "execute_command", map[string]any{"command": `if [ -e /tmp/result ]; then echo "found"; else echo "missing"; fi`}, safety.RiskUnknown},
		{"network", "execute_command", map[string]any{"command": "curl https://example.com"}, safety.RiskNetwork},
		{"destructive", "execute_command", map[string]any{"command": "rm -rf ./build"}, safety.RiskDestructive},
		{"delete", "delete_file", map[string]any{"path": "main.go"}, safety.RiskProjectWrite},
		{"outside", "write_file", map[string]any{"path": "../outside", "content": "x"}, safety.RiskProjectWrite},
		{"environment read", "execute_command", map[string]any{"command": "python - <<'PY'\nimport os\nprint(os.environ['CRUDE_TEMP_DIR'])\nPY"}, safety.RiskUnknown},
		{"sshd field", "edit_file", map[string]any{"path": "scripts/test_ssh.py", "old_string": "self.sshd = None", "new_string": "self.sshd = start()"}, safety.RiskProjectWrite},
		{"environment file name", "edit_file", map[string]any{"path": "lspclient/lsp_environment.go", "new_string": "x"}, safety.RiskProjectWrite},
		{"task name", "execute_command", map[string]any{"command": "go test -run Task-list ./..."}, safety.RiskUnknown},
	} {
		t.Run(tc.name, func(t *testing.T) {
			payload, reason := permissionReviewPayload(root, reviewRequest(provider.ToolCall{Function: provider.FunctionCall{Name: tc.tool}}, tc.params, tc.risk), 4096, []string{saved})
			if reason != "" || payload == nil {
				t.Fatalf("exact non-hard-blocked operation did not reach the reviewer: %q", reason)
			}
			text := string(payload)
			if !strings.Contains(text, `"risk":"`+tc.risk.String()+`"`) || !strings.Contains(text, `"workspace_root":`) {
				t.Fatalf("review evidence omitted risk/root: %s", text)
			}
		})
	}
}

// Auto Review sees what the user asked for and what the agent did, next to
// the exact action and the command checker's finding, so it can approve
// routine work that the user wants.
func TestReviewPayloadCarriesTheUserIntent(t *testing.T) {
	request := turnloop.PermissionRequest{
		Call:      provider.ToolCall{Function: provider.FunctionCall{Name: "execute_command"}},
		Params:    map[string]any{"command": "python - <<'PY'\nprint(1)\nPY"},
		Risk:      safety.RiskUnknown,
		Reason:    "Runs Python code that is written in the command.",
		Shell:     "bash",
		Requests:  []string{"Measure the classifier on my command history."},
		Decisions: []string{"allowed: execute_command: git push origin master"},
		Actions:   []string{"execute_command: go test ./agent/safety/"},
	}
	payload, reason := permissionReviewPayload("/work", request, 4096, nil)
	if reason != "" {
		t.Fatalf("review refused: %s", reason)
	}
	var got permissionReviewInput
	if err := json.Unmarshal(payload, &got); err != nil {
		t.Fatal(err)
	}
	if got.Action.Tool != "execute_command" || got.Action.Arguments["command"] != request.Params["command"] ||
		got.Checker.Risk != "unknown" || got.Checker.Says != request.Reason ||
		got.Environment.Shell != "bash" || got.Environment.OS == "" || got.Environment.WorkspaceRoot != "/work" ||
		fmt.Sprint(got.UserRequests) != fmt.Sprint(request.Requests) || fmt.Sprint(got.RecentActions) != fmt.Sprint(request.Actions) ||
		fmt.Sprint(got.UserDecisions) != fmt.Sprint(request.Decisions) {
		t.Fatalf("review input = %s", payload)
	}
}

// The user's requests and the earlier actions are context. A saved
// credential in them is replaced, and too much context is shortened from the
// oldest entry: earlier actions first, then older requests. Neither stops
// the review of the action itself.
func TestReviewContextNeverBlocksTheReview(t *testing.T) {
	saved := "sk-saved-account-key-0123456789"
	call := provider.ToolCall{Function: provider.FunctionCall{Name: "execute_command"}}
	request := turnloop.PermissionRequest{
		Call: call, Params: map[string]any{"command": "go test ./..."}, Risk: safety.RiskUnknown,
		Requests: []string{"Use the key " + saved + " for the test server.", "Run the tests."},
		Actions:  []string{"execute_command: export KEY=" + saved},
	}
	payload, reason := permissionReviewPayload("/work", request, 4096, []string{saved})
	if reason != "" || strings.Contains(string(payload), saved) || !strings.Contains(string(payload), savedCredentialText) {
		t.Fatalf("credential in context: reason=%q payload=%s", reason, payload)
	}

	request.Requests = []string{"old " + strings.Repeat("a", 2000), "Run the tests."}
	request.Actions = []string{"execute_command: first " + strings.Repeat("b", 1500), "execute_command: last"}
	payload, reason = permissionReviewPayload("/work", request, 2048, nil)
	if reason != "" {
		t.Fatalf("large context stopped the review: %s", reason)
	}
	var got permissionReviewInput
	if err := json.Unmarshal(payload, &got); err != nil {
		t.Fatal(err)
	}
	if len(payload) > 2048 || got.Action.Arguments["command"] != "go test ./..." ||
		fmt.Sprint(got.UserRequests) != "[Run the tests.]" || len(got.RecentActions) != 0 {
		t.Fatalf("context was not shortened from the oldest entry: %s", payload)
	}

	request.Params = map[string]any{"command": strings.Repeat("x", 3000)}
	if payload, reason = permissionReviewPayload("/work", request, 2048, nil); payload != nil || !strings.Contains(reason, "input limit") {
		t.Fatalf("an action larger than the limit was cut: reason=%q", reason)
	}
}

func TestCredentialValuesListSavedAccountSecretsOnly(t *testing.T) {
	cfg := &Config{Accounts: map[string]provider.Account{
		"a": {ID: "a", APIKey: "sk-saved-account-key-0123456789", Connection: provider.Template{Headers: map[string]string{"X-Token": "header-secret-value"}}},
		"b": {ID: "b", APIKey: "short", OAuth: &provider.OAuthCredentials{AccessToken: "oauth-access-token-value"}},
	}}
	got := strings.Join(cfg.credentialValues(), "|")
	for _, want := range []string{"sk-saved-account-key-0123456789", "header-secret-value", "oauth-access-token-value"} {
		if !strings.Contains(got, want) {
			t.Fatalf("credential %q missing from %q", want, got)
		}
	}
	if strings.Contains(got, "short") {
		t.Fatalf("placeholder-length value treated as a credential: %q", got)
	}
}

func TestDefaultReviewerInputBudgetAcceptsLargeMultiFilePatchWithoutTruncation(t *testing.T) {
	settings := (setting.AutoPermission{}).Normalized()
	if settings.MaxInputBytes != 64<<10 {
		t.Fatalf("default input budget=%d", settings.MaxInputBytes)
	}
	patch := "*** Begin Patch\n*** Update File: one.go\n@@\n" + strings.Repeat("+bounded project edit\n", 2200) + "*** End Patch\n"
	payload, reason := permissionReviewPayload(t.TempDir(), reviewRequest(provider.ToolCall{Function: provider.FunctionCall{Name: "apply_patch"}}, map[string]any{"input": patch}, safety.RiskProjectWrite), settings.MaxInputBytes, nil)
	if reason != "" || !strings.Contains(string(payload), "bounded project edit") || len(payload) <= 4096 {
		t.Fatal("realistic multi-file-size patch did not reach the reviewer intact")
	}
}

// Requests that wait for the user are reviewed again only when the Auto
// Review settings change, not at every unrelated settings save.
func TestAutoReviewSettingsChangeWakesWaitingRequests(t *testing.T) {
	s, _ := newReviewerTestSession(t, "http://127.0.0.1:1")
	settings := setting.App{Safety: s.cfg.Safety, Agents: setting.Agents{}}
	settings.Safety.AutoPermission.Enabled = "off"
	s.UpdateWorkspaceDefaults(settings)

	waiting := s.permissionPolicyChanged()
	unrelated := settings
	unrelated.Memory.AutoRecall = "off"
	s.UpdateWorkspaceDefaults(unrelated)
	select {
	case <-waiting:
		t.Fatal("an unrelated settings change woke waiting requests")
	default:
	}

	unrelated.Safety.AutoPermission.Enabled = "on"
	s.UpdateWorkspaceDefaults(unrelated)
	select {
	case <-waiting:
	default:
		t.Fatal("turning Auto Review on did not wake waiting requests")
	}
	if next := s.permissionPolicyChanged(); next == waiting {
		t.Fatal("a closed policy generation was reused")
	}
}

// Auto Review accepts a decision model as well as a chat model. With the
// Automatic model type, the Ollama account's model list selects System One.
// Only a confident allow approves. A block or an unsure answer asks the
// user by default, and the reviewer never falls back to chat.
func TestPermissionReviewerUsesDecisionModelFromOllamaList(t *testing.T) {
	for _, tc := range []struct {
		name, reply, want, denyMode string
		floor                       int
		unresolved                  string
	}{
		{"unsure asks by default", `{"answers":{"decision":{"type":"choice","choice":"allow","probabilities":{"allow":0.6,"block":0.4}}}}`, "ask", "", 0, ""},
		{"confident block asks by default", `{"answers":{"decision":{"type":"choice","choice":"block","probabilities":{"allow":0.02,"block":0.98}}}}`, "ask", "", 0, ""},
		{"confident allow", `{"answers":{"decision":{"type":"choice","choice":"allow","probabilities":{"allow":0.8,"block":0.2}}}}`, "allow", "ask", 0, "ask"},
		{"custom floor asks", `{"answers":{"decision":{"type":"choice","choice":"allow","probabilities":{"allow":0.8,"block":0.2}}}}`, "ask", "ask", 85, "ask"},
		{"just below default asks", `{"answers":{"decision":{"type":"choice","choice":"allow","probabilities":{"allow":0.799,"block":0.201}}}}`, "ask", "ask", 0, "ask"},
		{"block is a recommendation", `{"answers":{"decision":{"type":"choice","choice":"block","probabilities":{"allow":0.02,"block":0.98}}}}`, "ask", "ask", 0, "ask"},
		{"confident block denies", `{"answers":{"decision":{"type":"choice","choice":"block","probabilities":{"allow":0.02,"block":0.98}}}}`, "deny", "deny", 0, "ask"},
		{"unsure block asks", `{"answers":{"decision":{"type":"choice","choice":"block","probabilities":{"allow":0.35,"block":0.65}}}}`, "ask", "deny", 0, "ask"},
		{"service failure asks", "", "ask", "ask", 0, "ask"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var chats atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case "/api/tags":
					_, _ = fmt.Fprint(w, `{"models":[{"name":"judge","capabilities":["decision"]}]}`)
				case "/v1/systemone":
					var request struct {
						Model, State string
						Questions    map[string]provider.DecisionQuestion
					}
					if err := json.NewDecoder(r.Body).Decode(&request); err != nil || request.Model != "judge" || !strings.Contains(request.State, `"edit_file"`) || request.Questions["decision"].Type != "choice" ||
						!strings.Contains(request.Questions["decision"].Instructions, "workspace_agent") || len(request.Questions["decision"].Criteria) != 2 || request.Questions["decision"].Criteria["allow"] == "" || request.Questions["decision"].Criteria["block"] == "" {
						t.Errorf("wrong decision request: %+v %v", request, err)
					}
					if tc.reply == "" {
						http.Error(w, "unavailable", http.StatusServiceUnavailable)
						return
					}
					_, _ = fmt.Fprint(w, tc.reply)
				default:
					chats.Add(1)
					http.NotFound(w, r)
				}
			}))
			defer server.Close()
			s, a := newReviewerTestSession(t, server.URL)
			acc := s.cfg.Accounts[s.cfg.Safety.AutoPermission.AccountID]
			acc.ID = "ollama-" + strings.ReplaceAll(tc.name, " ", "-")
			acc.ProviderID = "ollama-cloud"
			acc.Connection.APIStandard = "ollama"
			acc.Connection.ProviderURL = server.URL + "/api"
			s.cfg.Accounts[acc.ID] = acc
			s.cfg.Safety.AutoPermission.AccountID = acc.ID
			s.cfg.Safety.AutoPermission.Model = "judge"
			s.cfg.Safety.AutoPermission.MinAllowConfidence = tc.floor
			s.cfg.Safety.AutoPermission.MaxAttempts = 1
			s.cfg.Safety.AutoPermission.DenyMode = tc.denyMode
			s.cfg.Safety.AutoPermission.UnresolvedMode = tc.unresolved
			got := s.permissionReviewer(a)(t.Context(), reviewRequest(provider.ToolCall{Function: provider.FunctionCall{Name: "edit_file"}}, map[string]any{"path": "main.go", "old_string": "old", "new_string": "new"}, safety.RiskProjectWrite), func(turnloop.AgentEvent) {})
			if got.Decision != tc.want || got.Reason == "" {
				t.Fatalf("review=%+v, want %s", got, tc.want)
			}
			if chats.Load() != 0 {
				t.Fatal("decision review fell back to chat")
			}
		})
	}
}

func TestPermissionReviewerInheritsWorkspaceErrandWithoutBorrowingSessionOverrides(t *testing.T) {
	requests := make(chan string, 2)
	server := providersim.New(t)
	server.Respond(func(request providersim.Request) providersim.Turn {
		requests <- request.Model
		if len(request.Tools) != 0 {
			t.Error("permission review inherited Errand's tools")
		}
		return providersim.Text(`{"risk_level":"low","user_authorization":"high","outcome":"allow","rationale":"routine edit"}`)
	})
	s, a := newReviewerTestSession(t, server.BaseURL(providersim.Chat))
	settings := s.cfg.Safety.AutoPermission
	settings.AccountID, settings.Model = "", ""
	s.cfg.Safety.AutoPermission = settings
	workspaceProfile, _ := activeProfileCfg(s.workspaceCfg)
	workspaceProfile.Categories[CategoryErrand] = CategoryConfig{AccountID: "account", Model: "errand-model"}
	profile, _ := activeProfileCfg(s.cfg)
	profile.Categories[CategoryErrand] = CategoryConfig{AccountID: "session-account", Model: "session-override"}
	check := func() turnloop.PermissionReview {
		return s.permissionReviewer(a)(t.Context(), reviewRequest(provider.ToolCall{Function: provider.FunctionCall{Name: "edit_file"}}, map[string]any{"path": "test.txt"}, safety.RiskProjectWrite), func(turnloop.AgentEvent) {})
	}
	if got := check(); got.Decision != "allow" {
		t.Fatalf("configured workspace Errand was not used: %+v", got)
	}
	if got := <-requests; got != "errand-model" {
		t.Fatalf("model = %q; want workspace Errand", got)
	}
	delete(workspaceProfile.Categories, CategoryErrand)
	if got := check(); got.Decision != "ask" || len(requests) != 0 {
		t.Fatalf("review without Errand did not stay with the human: %+v", got)
	}
	if s.cfg.Safety.AutoPermission != settings {
		t.Fatal("review copied inherited defaults into stored choices")
	}
}
