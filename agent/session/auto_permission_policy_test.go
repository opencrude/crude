package session

import (
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"crude/agent/provider"
	"crude/agent/safety"
	"crude/agent/turnloop"
	"crude/internal/providersim"
	"crude/types/setting"
)

func TestReviewerOptInScopeAndExistingGrantSpendNothing(t *testing.T) {
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		t.Error("ineligible review reached provider")
	}))
	defer server.Close()
	for _, mode := range []string{"off", "unconfigured", "granted"} {
		t.Run(mode, func(t *testing.T) {
			s, a := newReviewerTestSession(t, server.URL)
			switch mode {
			case "off":
				s.cfg.Safety.AutoPermission.Enabled = "off"
			case "unconfigured":
				s.cfg.Safety.AutoPermission.Model = ""
			case "granted":
				s.permStore.GrantAlways(safety.OpUpdate, "edit_file", "main.go")
			}
			got := s.permissionReviewer(a)(t.Context(), reviewRequest(provider.ToolCall{Function: provider.FunctionCall{Name: "edit_file"}}, map[string]any{"path": "main.go", "old_string": "old", "new_string": "new"}, safety.RiskProjectWrite), func(turnloop.AgentEvent) {})
			if got.Decision != "ask" {
				t.Fatalf("ineligible decision=%+v", got)
			}
		})
	}
	if calls.Load() != 0 {
		t.Fatalf("unexpected review calls=%d", calls.Load())
	}
}

// An explicit Tell the agent rejects unresolved requests without a prompt.
func TestReviewerUnresolvedDenyModeNeverRequiresHumanInput(t *testing.T) {
	var calls atomic.Int32
	server := providersim.New(t)
	s, a := newReviewerTestSession(t, server.BaseURL(providersim.Chat))
	s.cfg.Safety.AutoPermission.UnresolvedMode = "deny"
	call := provider.ToolCall{Function: provider.FunctionCall{Name: "edit_file"}}
	params := map[string]any{"path": "main.go", "old_string": "old", "new_string": "new"}
	server.Respond(func(providersim.Request) providersim.Turn {
		calls.Add(1)
		return providersim.Text("not json").WithoutUsage()
	})
	if got := s.permissionReviewer(a)(t.Context(), reviewRequest(call, params, safety.RiskProjectWrite), func(turnloop.AgentEvent) {}); got.Decision != "deny" || !strings.Contains(got.Reason, "valid answer") {
		t.Fatalf("exhausted review did not fail closed without a human: %+v", got)
	}

	before := calls.Load()
	command := provider.ToolCall{Function: provider.FunctionCall{Name: "execute_command"}}
	if got := s.permissionReviewer(a)(t.Context(), reviewRequest(command, map[string]any{"command": "curl https://example.com"}, safety.RiskNetwork), func(turnloop.AgentEvent) {}); got.Decision != "deny" || !strings.Contains(got.Reason, "valid answer") {
		t.Fatalf("failed unknown/network review did not fail closed: %+v", got)
	}
	if calls.Load() != before+1 {
		t.Fatal("unknown/network operation did not reach the remote reviewer")
	}
}

func TestReviewerDenialModeHasNoConcurrentLifetimeCap(t *testing.T) {
	var calls atomic.Int32
	server := providersim.New(t)
	server.Respond(func(providersim.Request) providersim.Turn {
		calls.Add(1)
		return providersim.Text(`{"risk_level":"high","user_authorization":"unknown","outcome":"deny","rationale":"suspicious edit"}`).WithoutUsage()
	})
	s, a := newReviewerTestSession(t, server.BaseURL(providersim.Chat))
	call := provider.ToolCall{Function: provider.FunctionCall{Name: "edit_file"}}
	params := map[string]any{"path": "main.go", "old_string": "old", "new_string": "new"}
	s.cfg.Safety.AutoPermission.DenyMode = ""
	if got := s.permissionReviewer(a)(t.Context(), reviewRequest(call, params, safety.RiskProjectWrite), func(turnloop.AgentEvent) {}); got.Decision != "ask" {
		t.Fatal("Ask me did not ask the human about a block")
	}
	s.cfg.Safety.AutoPermission.DenyMode = "deny"
	if got := s.permissionReviewer(a)(t.Context(), reviewRequest(call, params, safety.RiskProjectWrite), func(turnloop.AgentEvent) {}); got.Decision != "deny" || got.Reason != "suspicious edit" {
		t.Fatalf("a block did not go to the agent as configured: %+v", got)
	}
	calls.Store(0)
	review := s.permissionReviewer(a)
	var denials atomic.Int32
	var wg sync.WaitGroup
	for range 16 {
		wg.Go(func() {
			if got := review(t.Context(), reviewRequest(call, params, safety.RiskProjectWrite), func(turnloop.AgentEvent) {}); got.Decision == "deny" {
				denials.Add(1)
			}
		})
	}
	wg.Wait()
	if calls.Load() != 16 || denials.Load() != 16 {
		t.Fatalf("concurrent reviews were dropped: calls=%d denials=%d", calls.Load(), denials.Load())
	}
}

func TestRootAndChildReviewersRemainIndependentWithoutLifetimeCaps(t *testing.T) {
	var calls atomic.Int32
	server := providersim.New(t)
	server.Respond(func(providersim.Request) providersim.Turn {
		calls.Add(1)
		return providersim.Text(`{"risk_level":"low","user_authorization":"high","outcome":"allow","rationale":"routine edit"}`).WithoutUsage()
	})

	s, root := newReviewerTestSession(t, server.BaseURL(providersim.Chat))
	child := &turnloop.Agent{AgentID: "child", Depth: 1, TurnGeneration: 1}
	rootReview := s.permissionReviewer(root)
	childReview := s.permissionReviewer(child)
	call := provider.ToolCall{Function: provider.FunctionCall{Name: "edit_file"}}
	params := map[string]any{"path": "main.go", "old_string": "old", "new_string": "new"}
	if got := rootReview(t.Context(), reviewRequest(call, params, safety.RiskProjectWrite), func(turnloop.AgentEvent) {}); got.Decision != "allow" {
		t.Fatalf("root review=%+v", got)
	}
	if got := childReview(t.Context(), reviewRequest(call, params, safety.RiskProjectWrite), func(turnloop.AgentEvent) {}); got.Decision != "allow" {
		t.Fatalf("child review=%+v", got)
	}
	if got := rootReview(t.Context(), reviewRequest(call, params, safety.RiskProjectWrite), func(turnloop.AgentEvent) {}); got.Decision != "allow" {
		t.Fatalf("second root review=%+v", got)
	}
	if got := childReview(t.Context(), reviewRequest(call, params, safety.RiskProjectWrite), func(turnloop.AgentEvent) {}); got.Decision != "allow" {
		t.Fatalf("second child review=%+v", got)
	}
	child.TurnGeneration++
	if got := childReview(t.Context(), reviewRequest(call, params, safety.RiskProjectWrite), func(turnloop.AgentEvent) {}); got.Decision != "allow" {
		t.Fatalf("new child turn did not receive a fresh budget: %+v", got)
	}
	if calls.Load() != 5 {
		t.Fatalf("remote review calls=%d, want 5", calls.Load())
	}
}

func TestSessionReviewChoiceRechecksAndIsolatesLiveAgents(t *testing.T) {
	server := providersim.New(t)
	server.Respond(func(providersim.Request) providersim.Turn {
		return providersim.Text(`{"risk_level":"low","user_authorization":"high","outcome":"allow","rationale":"requested edit"}`).WithoutUsage()
	})
	s, a := newReviewerTestSession(t, server.BaseURL(providersim.Chat))
	s.cfg.Safety.AutoPermission.Enabled = "off"
	s.bindAgentPermissionPolicy(a)
	request := reviewRequest(provider.ToolCall{Function: provider.FunctionCall{Name: "edit_file"}}, map[string]any{"path": "main.go", "old_string": "old", "new_string": "new"}, safety.RiskProjectWrite)
	check := func(want string) {
		t.Helper()
		got := a.PermissionReviewer(t.Context(), request, func(turnloop.AgentEvent) {})
		if got.Decision != want {
			t.Fatalf("review: %+v, want %s", got, want)
		}
	}
	check("ask")
	waiting := a.PermissionPolicyChanged()
	if err := s.SetReviewOverride("on"); err != nil {
		t.Fatal(err)
	}
	select {
	case <-waiting:
	default:
		t.Fatal("session choice did not wake waiting requests")
	}
	check("allow")
	if s.cfg.Safety.AutoPermission.Enabled != "off" || s.YoloEnabled() {
		t.Fatal("session opt-in changed shared settings or enabled YOLO")
	}
	s.SetYolo(true)
	s.SetYolo(false)
	check("allow")
	s.SetYolo(true)
	if err := s.SetReviewOverride("off"); err != nil || s.YoloEnabled() {
		t.Fatalf("could not restore manual review: %v", err)
	}
	s.cfg.Safety.AutoPermission.Enabled = "on"
	check("ask")
	if err := s.SetReviewOverride(""); err != nil {
		t.Fatal(err)
	}
	check("allow")
	if err := s.SetReviewOverride("full"); err == nil || s.YoloEnabled() {
		t.Fatal("review setting accepted a bypass")
	}
}

func TestYoloPolicyIsInheritedByOneSessionTreeOnly(t *testing.T) {
	first := &Session{}
	second := &Session{}
	first.SetYolo(true)
	second.SetYolo(false)
	firstRoot, firstChild := &turnloop.Agent{}, &turnloop.Agent{Depth: 1}
	secondRoot, secondChild := &turnloop.Agent{}, &turnloop.Agent{Depth: 1}
	first.bindAgentPermissionPolicy(firstRoot)
	first.bindAgentPermissionPolicy(firstChild)
	second.bindAgentPermissionPolicy(secondRoot)
	second.bindAgentPermissionPolicy(secondChild)
	for name, live := range map[string]*turnloop.Agent{"first root": firstRoot, "first child": firstChild} {
		if live.YoloMode == nil || !live.YoloMode() || live.PermissionReviewer == nil {
			t.Fatalf("%s did not inherit first session policy", name)
		}
	}
	for name, live := range map[string]*turnloop.Agent{"second root": secondRoot, "second child": secondChild} {
		if live.YoloMode == nil || live.YoloMode() || live.PermissionReviewer == nil {
			t.Fatalf("%s did not inherit second session policy", name)
		}
	}
	waiting := secondChild.PermissionPolicyChanged()
	first.SetYolo(false)
	second.SetYolo(true)
	select {
	case <-waiting:
	default:
		t.Fatal("enabling YOLO did not wake the child's pending permission request")
	}
	if firstRoot.YoloMode() || firstChild.YoloMode() || !secondRoot.YoloMode() || !secondChild.YoloMode() {
		t.Fatal("live session-scoped YOLO toggle leaked across independent trees")
	}
}

// The Manual or Auto Review choice of a session belongs to its conversation.
// An update restart stops the core and resumes every session; the choice the
// user made must still apply, not fall back to the workspace setting. Full
// Access is never saved and needs a fresh confirmation.
func TestSessionReviewChoiceSurvivesResume(t *testing.T) {
	server := providersim.New(t)
	cfg := modelAttributionConfig(server.BaseURL(providersim.Chat), "main-model")
	cfg.Safety.AutoPermission = setting.AutoPermission{Enabled: "off", Provider: "openrouter", AccountID: "account", Model: "review-model"}
	home, dir := t.TempDir(), filepath.Join(t.TempDir(), "sessions")
	s, err := NewWithSessionDir("", cfg, home, dir)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.AppendWorkspaceHistoryEvent("keep the session", "Prior work"); err != nil {
		t.Fatal(err)
	}
	if err := s.SetReviewOverride("on"); err != nil {
		t.Fatal(err)
	}
	s.SetYolo(true)
	path := filepath.Join(dir, s.SessionID()+".db")
	s.Close()
	resumed, err := ResumeSessionWithDir(path, cfg, home, dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(resumed.Close)
	if resumed.ReviewOverride() != "on" || resumed.YoloEnabled() {
		t.Fatalf("after resume: review %q, full access %v; want Auto Review without Full Access", resumed.ReviewOverride(), resumed.YoloEnabled())
	}
	if err := resumed.SetReviewOverride(""); err != nil {
		t.Fatal(err)
	}
	resumed.Close()
	again, err := ResumeSessionWithDir(path, cfg, home, dir)
	if err != nil {
		t.Fatal(err)
	}
	defer again.Close()
	if again.ReviewOverride() != "" {
		t.Fatalf("Use workspace setting did not stick: %q", again.ReviewOverride())
	}
}
