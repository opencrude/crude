package session

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
	"weak"

	"crude/workspace/localhistory"

	"crude/agent/collaboration"
	"crude/agent/provider"
	"crude/agent/turnloop"
	"crude/internal/providersim"
	"crude/types/conversation"
	recoverytypes "crude/types/recovery"
	"crude/types/setting"
)

// childWireHarness runs a real root that launches real children against a
// scripted provider, exposing every child request body as sent on the wire.
type childWireHarness struct {
	t         *testing.T
	session   *Session
	root      *Orchestrator
	sender    *mockEventSender
	rootCalls chan wireCall
	children  chan wireCall
	// handoffs counts Errand checkpoint extractions.
	handoffs atomic.Int32
}

type wireCall struct {
	body  map[string]any
	reply chan providersim.Turn
}

const wireRootModel, wireChildModel = "wire-root", "wire-child"

func newChildWireHarness(t *testing.T, role CategoryConfig) *childWireHarness {
	h := &childWireHarness{t: t, rootCalls: make(chan wireCall, 8), children: make(chan wireCall, 8)}
	var rootRequests atomic.Int32
	server := providersim.New(t)
	server.Respond(func(request providersim.Request) providersim.Turn {
		if strings.Contains(string(request.Raw), "Context checkpoint, requested by Crude") {
			h.handoffs.Add(1)
			return providersim.Text("<<<intent>>>\n- report a fact\n<<<work>>>\n- looked for missing.txt\n<<<state>>>\n- clean\n<<<continuation>>>\n- report the fact").WithoutUsage()
		}
		call := wireCall{body: simRawRequest(request), reply: make(chan providersim.Turn, 1)}
		target := h.children
		if request.Model == wireRootModel {
			if rootRequests.Add(1) > 2 {
				return providersim.Text("Noted.")
			}
			target = h.rootCalls
		}
		select {
		case target <- call:
		case <-t.Context().Done():
			return providersim.HTTPError(providersim.InvalidRequest)
		}
		return simReply(t, call.reply)
	})

	home, project := t.TempDir(), t.TempDir()
	cfg := modelAttributionConfig(server.BaseURL(providersim.Chat), wireRootModel)
	applySessionMultiAgent(cfg, true)
	profile := cfg.Agents.Profiles[cfg.Agents.ActiveProfile]
	profile.Categories[CategoryCrafter] = role
	cfg.Agents.Profiles[cfg.Agents.ActiveProfile] = profile
	s, err := NewWithSessionDir("", cfg, home, filepath.Join(home, "sessions"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(s.Close)
	s.SetWorkDir(project)
	s.SetYolo(true)
	attachDelegationTestCollaboration(t, s)
	s.SetHistoryHooks(func(context.Context, string, string) error { return nil }, nil)
	s.SetHistoryMutationHook(func(context.Context, localhistory.AgentMutation) error { return nil })
	h.sender = newMockEventSender()
	h.sender.ch = make(chan agentEvent, 512)
	root, err := s.NewOrchestrator(h.sender)
	if err != nil {
		t.Fatal(err)
	}
	h.session, h.root = s, root
	if !root.SubmitInput(provider.UserInput{InternalID: "wire-human", Text: "Delegate."}) {
		t.Fatal("root input rejected")
	}
	return h
}

func (h *childWireHarness) next(calls <-chan wireCall, phase string) wireCall {
	h.t.Helper()
	select {
	case call := <-calls:
		return call
	case <-time.After(5 * time.Second):
		if data, err := os.ReadFile(filepath.Join(h.session.SessionDir(), "session.log")); err == nil {
			h.t.Logf("runtime diagnostic:\n%s", data)
		}
		h.t.Fatalf("%s: request missing", phase)
		return wireCall{}
	}
}

// launch starts one child from the real root and returns its agent ID.
func (h *childWireHarness) launch(params map[string]any) string {
	h.t.Helper()
	params["description"], params["category"], params["isolation"] = "Report a fact.", CategoryCrafter, "shared"
	first := h.next(h.rootCalls, "root launch")
	first.reply <- providersim.CallTools(simToolArgs("launch", "agent_start", params))
	second := h.next(h.rootCalls, "root receives launch")
	var launched struct {
		AgentID string `json:"agent_id"`
	}
	for _, raw := range second.body["messages"].([]any) {
		message := raw.(map[string]any)
		if message["role"] == "tool" && message["tool_call_id"] == "launch" {
			content, _ := message["content"].(string)
			_ = json.Unmarshal([]byte(content), &launched)
		}
	}
	if launched.AgentID == "" {
		h.t.Fatal("launch returned no agent id")
	}
	second.reply <- providersim.Text("Launched.")
	return launched.AgentID
}

func (h *childWireHarness) finish(call wireCall, rootID string) {
	h.t.Helper()
	call.reply <- providersim.CallTools(simToolArgs("report", "publish_report", map[string]any{
		"recipient_ids": []string{rootID}, "kind": "final", "summary": "Done.", "body": "Done.",
	}))
	last := h.next(h.children, "child receives its report")
	last.reply <- providersim.Text("Done.")
	joined := make(chan struct{})
	go func() { h.session.SubAgentRunner().Wait(); close(joined) }()
	select {
	case <-joined:
	case <-time.After(5 * time.Second):
		h.t.Fatal("child did not settle")
	}
}

// requireSettings asserts the request settings a child request carried.
func requireSettings(t *testing.T, phase string, body map[string]any, model, effort string, temperature any) {
	t.Helper()
	if body["model"] != model || body["reasoning_effort"] != effort || body["temperature"] != temperature {
		t.Fatalf("%s: child request sent model=%v reasoning_effort=%v temperature=%v; want %s/%s/%v",
			phase, body["model"], body["reasoning_effort"], body["temperature"], model, effort, temperature)
	}
}

// The configured role thinking effort and sampling reach the wire on every
// path that builds a child provider: launch and the first supervised attempt,
// a parent's continue after a stop, and a parent's request-boundary model
// switch. Children once silently sent provider defaults on all of them.
func TestChildRequestsCarryConfiguredThinkingAndSamplingOnEveryPath(t *testing.T) {
	temperature := 0.25
	h := newChildWireHarness(t, CategoryConfig{AccountID: "account", Model: wireChildModel, ThinkingEffort: "high", ModelTemperature: &temperature})
	h.session.SetModelSwitchContext(setting.ModelSwitchCompact)
	child := h.launch(map[string]any{})

	first := h.next(h.children, "child first request")
	requireSettings(t, "first request", first.body, wireChildModel, "high", 0.25)
	first.reply <- providersim.HTTPError(providersim.Auth).WithFaultMessage("credentials rejected")
	deadline := time.Now().Add(5 * time.Second)
	for {
		h.session.recoveryMu.Lock()
		checkpoint, parked := h.session.pendingRecoveries[child]
		h.session.recoveryMu.Unlock()
		if parked {
			if err := h.session.RetryRecoveryFor(child, checkpoint.Status.ID, checkpoint.Status.Generation); err != nil {
				t.Fatalf("parent continue: %v", err)
			}
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("child did not stop on rejected credentials")
		}
		time.Sleep(10 * time.Millisecond)
	}

	continued := h.next(h.children, "child request after continue")
	requireSettings(t, "continued request", continued.body, wireChildModel, "high", 0.25)
	ctx := context.Background()
	if _, err := h.session.configureChild(ctx, h.root.ID, map[string]any{"agent_id": child, "model": "wire-child-2", "thinking_effort": "low"}); err != nil {
		t.Fatalf("parent configure: %v", err)
	}
	// The choice reaches the child's durable task record before its boundary,
	// so a restart during this tool round continues on the chosen model.
	runner := h.session.SubAgentRunner()
	runner.connMu.Lock()
	state := runner.childStates[turnloop.AgentID(child)]
	runner.connMu.Unlock()
	var owner childRecoveryOwner
	if state == nil || json.Unmarshal(state.checkpoint(recoverytypes.Status{}).OwnerData, &owner) != nil || owner.Spec.Model != "wire-child-2" || owner.Spec.ThinkingEffort != "low" {
		t.Fatalf("recovery record keeps %q/%q; want the pending choice", owner.Spec.Model, owner.Spec.ThinkingEffort)
	}
	continued.reply <- providersim.CallTools(simToolArgs("look", "read_file", map[string]any{"path": "missing.txt"}))
	switched := h.next(h.children, "child request after model switch")
	// A different model resolves its own sampling; the role's applied to the old one.
	requireSettings(t, "switched request", switched.body, "wire-child-2", "low", nil)
	// The new model starts from Errand's checkpoint, not the old model's tool round.
	if h.handoffs.Load() == 0 {
		t.Fatal("the child's model change had no Errand checkpoint")
	}
	for _, raw := range switched.body["messages"].([]any) {
		if message := raw.(map[string]any); message["tool_call_id"] == "look" || message["tool_calls"] != nil {
			t.Fatalf("the new model received the old model's tool round: %v", message)
		}
	}
	found, pending := false, false
	for len(h.sender.ch) > 0 {
		event := <-h.sender.ch
		if identity, ok := event.data.(conversation.TurnIdentity); ok && event.agentID == child && identity.ModelID == "wire-child-2" {
			pending = pending || event.typ == "connection_pending" && !found
			found = found || event.typ == "connection_changed"
		}
	}
	if !found || !pending {
		t.Fatalf("the UI was not told the pending (%t) and then the producing (%t) model of the child", pending, found)
	}
	h.finish(switched, h.root.ID)
	completed := h.session.CompletedSubAgentSnapshots()
	if len(completed) != 1 || completed[0].Result.Status != turnloop.SubAgentCompleted {
		t.Fatalf("child did not complete after the switch: %+v", completed)
	}
}

// A parent's explicit launch choice wins over the role's model and effort.
func TestAgentStartExplicitModelAndEffortReachTheWire(t *testing.T) {
	temperature := 0.25
	h := newChildWireHarness(t, CategoryConfig{AccountID: "account", Model: wireChildModel, ThinkingEffort: "high", ModelTemperature: &temperature})
	h.launch(map[string]any{"model": "chosen-model", "thinking_effort": "max"})
	first := h.next(h.children, "child first request")
	requireSettings(t, "explicit launch", first.body, "chosen-model", "max", nil)
	h.finish(first, h.root.ID)
}

func TestParkedChildIsActionableOnlyAfterAttemptTeardown(t *testing.T) {
	h := newChildWireHarness(t, CategoryConfig{AccountID: "account", Model: wireChildModel})
	child := h.launch(map[string]any{})
	first := h.next(h.children, "child first request")
	runner := h.session.SubAgentRunner()
	attempt := func() (weak.Pointer[turnloop.SubAgentHandle], <-chan struct{}) {
		handle, active := runner.mgr.Active(turnloop.AgentID(child))
		if !active || handle.Agent == nil {
			t.Fatal("wire request does not have a live attempt")
		}
		return weak.Make(handle), handle.Agent.Ctx.Done()
	}
	checkRetired := func(phase string, handle weak.Pointer[turnloop.SubAgentHandle], done <-chan struct{}) {
		t.Helper()
		runner.Wait()
		select {
		case <-done:
		default:
			t.Errorf("%s child still has a live attempt context", phase)
		}
		runtime.GC()
		if handle.Value() != nil {
			t.Errorf("%s child retains its runtime and replay context", phase)
		}
	}
	original, originalDone := attempt()
	// Retain an ordinary write lease to stop deferred claim release. This
	// exposes the real teardown window deterministically, without a sleep in
	// production or a test-only runtime callback.
	release, err := runner.FileOwnership().BeginWrite(turnloop.AgentID(child), nil)
	if err != nil {
		t.Fatal(err)
	}
	var once sync.Once
	unblock := func() { once.Do(release) }
	defer unblock()
	first.reply <- providersim.HTTPError(providersim.Auth).WithFaultMessage("credentials rejected")
	deadline := time.Now().Add(5 * time.Second)
	for {
		if _, active := runner.mgr.Active(turnloop.AgentID(child)); !active {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("child did not enter attempt teardown")
		}
		time.Sleep(time.Millisecond)
	}
	h.session.recoveryMu.Lock()
	_, prematurelyParked := h.session.pendingRecoveries[child]
	h.session.recoveryMu.Unlock()
	if prematurelyParked || h.session.agentRecovery(child) != nil {
		t.Fatal("Continue was exposed while the old attempt still owned cleanup")
	}
	unblock()
	for h.session.agentRecovery(child) == nil {
		if time.Now().After(deadline) {
			t.Fatal("finished teardown did not expose recovery")
		}
		time.Sleep(time.Millisecond)
	}
	incident := h.session.agentRecovery(child)
	checkRetired("parked", original, originalDone)
	old, err := h.session.CollaborationStore().Agent(t.Context(), child)
	if err != nil || old.CurrentRunID != "" || old.Presence != collaboration.RuntimeOffline {
		t.Fatalf("actionable recovery retained the old attachment/run: %+v %v", old, err)
	}
	if err := h.session.RetryRecoveryFor(child, incident.ID, incident.Generation); err != nil {
		t.Fatalf("immediate Continue failed: %v", err)
	}
	continued := h.next(h.children, "replacement child request")
	replacement, replacementDone := attempt()
	current, err := h.session.CollaborationStore().Agent(t.Context(), child)
	if err != nil || current.Presence != collaboration.RuntimeAttached || current.CurrentRunID == "" || current.RuntimeEpoch <= old.RuntimeEpoch {
		t.Fatalf("replacement lost its attachment: %+v %v", current, err)
	}
	h.finish(continued, h.root.ID)
	checkRetired("completed", replacement, replacementDone)
	status := runner.Manager().ListStatus(true)
	if len(status) != 1 || string(status[0].AgentID) != child || status[0].Status != string(turnloop.SubAgentCompleted) ||
		status[0].Model != wireChildModel || status[0].ReportID == "" {
		t.Fatalf("completed child status lost review evidence: %+v", status)
	}
}

func TestRefusedChildLaunchLeavesOnlyLiveConnection(t *testing.T) {
	h := newChildWireHarness(t, CategoryConfig{AccountID: "account", Model: wireChildModel})
	child := h.launch(map[string]any{})
	first := h.next(h.children, "child first request")
	runner := h.session.SubAgentRunner()
	runner.Manager().SetMaxConcurrent(1)
	_, err := runner.StartAgent(t.Context(), map[string]any{
		"category": CategoryCrafter, "description": "Exceed capacity.", "isolation": "shared",
	})
	if err == nil || !strings.Contains(err.Error(), "maximum concurrent") {
		t.Fatalf("unexpected admission result: %v", err)
	}
	runner.connMu.Lock()
	if len(runner.childStates) != 1 || runner.childStates[turnloop.AgentID(child)] == nil || len(runner.activeConnections) != 1 {
		t.Errorf("refused child retained a context: %d states, %d connections", len(runner.childStates), len(runner.activeConnections))
	}
	runner.connMu.Unlock()
	sharing := &h.session.capabilitySharing
	sharing.mu.Lock()
	if len(sharing.agents) != 2 {
		t.Errorf("refused child still subscribes to capability notices: %d agents", len(sharing.agents))
	}
	sharing.mu.Unlock()
	h.session.childPlans.Range(func(id, _ any) bool {
		if id != child {
			t.Errorf("refused child retained a plan database: %s", id)
		}
		return true
	})
	h.finish(first, h.root.ID)
}

func TestRefusedChildContinueReleasesAttempt(t *testing.T) {
	h := newChildWireHarness(t, CategoryConfig{AccountID: "account", Model: wireChildModel})
	child := h.launch(map[string]any{})
	first := h.next(h.children, "child first request")
	first.reply <- providersim.HTTPError(providersim.Auth).WithFaultMessage("credentials rejected")
	runner := h.session.SubAgentRunner()
	runner.Wait()
	incident := h.session.agentRecovery(child)
	if incident == nil {
		t.Fatal("child did not park")
	}
	runner.Manager().SetMaxConcurrent(1)
	if _, err := runner.StartAgent(t.Context(), map[string]any{
		"category": CategoryCrafter, "description": "Use the available slot.", "isolation": "shared",
	}); err != nil {
		t.Fatal(err)
	}
	second := h.next(h.children, "other child")
	err := h.session.RetryRecoveryFor(child, incident.ID, incident.Generation)
	if err == nil || !strings.Contains(err.Error(), "maximum concurrent") {
		t.Fatalf("unexpected continuation result: %v", err)
	}
	runner.connMu.Lock()
	if len(runner.childStates) != 1 || runner.childStates[turnloop.AgentID(child)] != nil || len(runner.activeConnections) != 1 {
		t.Errorf("refused continuation retained a context: %d states, %d connections", len(runner.childStates), len(runner.activeConnections))
	}
	runner.connMu.Unlock()
	h.finish(second, h.root.ID)
	if h.session.agentRecovery(child) == nil {
		t.Fatal("refusal lost the original recovery")
	}
}
