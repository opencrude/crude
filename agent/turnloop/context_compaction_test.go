package turnloop

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	rootprompt "crude/agent/prompt"
	"crude/agent/provider"
	"crude/internal/providersim"
)

var compactionStagesForTest = rootprompt.CompactionStages()

func TestCompactionThresholdReservesSummaryHeadroom(t *testing.T) {
	if got := compactionThreshold(1_050_000, 40); got != 420_000 {
		t.Fatalf("threshold = %d, want 420000", got)
	}
	if got := compactionThreshold(20_000, 100); got != 19_000 {
		t.Fatalf("small-window threshold = %d, want 19000", got)
	}
}

func TestValidateContextCheckpointRequiresRoleContract(t *testing.T) {
	root := testContextCheckpoint(t, "root")
	child := testContextCheckpoint(t, "child")
	if _, err := validateContextCheckpoint(root, "root", 16_000); err != nil {
		t.Fatal(err)
	}
	if _, err := validateContextCheckpoint(child, "child", 16_000); err != nil {
		t.Fatal(err)
	}
	if _, err := validateContextCheckpoint("not a checkpoint", "root", 16_000); err == nil {
		t.Fatal("invalid checkpoint was accepted")
	}
	malformed := strings.Replace(root, "&lt;fact&gt;", "<injected>fact</injected>", 1)
	if _, err := validateContextCheckpoint(malformed, "root", 16_000); err == nil {
		t.Fatal("model-authored nested XML was accepted")
	}
	large := make(map[string]string, len(compactionStagesForTest))
	for _, stage := range compactionStagesForTest {
		large[stage.Name] = strings.Repeat(stage.Name+" evidence ", 2000)
	}
	checkpoint, err := rootprompt.BuildContextCheckpoint("root", large)
	if err != nil {
		t.Fatal(err)
	}
	if provider.EstimateTokens(checkpoint, "model") <= 16_000 {
		t.Fatal("large checkpoint fixture did not exceed the old arbitrary limit")
	}
	if _, err := validateContextCheckpoint(checkpoint, "root", 60_000); err != nil {
		t.Fatalf("checkpoint fitting the actual continuation context was rejected: %v", err)
	}
	if _, err := validateContextCheckpoint(checkpoint, "root", 1_000); err == nil {
		t.Fatal("checkpoint exceeding the continuation context was accepted")
	}
}

func testContextCheckpoint(t *testing.T, role string) string {
	t.Helper()
	sections := make(map[string]string, len(compactionStagesForTest))
	for _, stage := range compactionStagesForTest {
		sections[stage.Name] = "- " + stage.Name + ": exact <fact> & evidence"
	}
	checkpoint, err := rootprompt.BuildContextCheckpoint(role, sections)
	if err != nil {
		t.Fatal(err)
	}
	return checkpoint
}

func TestRetainRecentUserContextExcludesRuntimeData(t *testing.T) {
	human := provider.NewTextMessage("user", "current request")
	runtime := provider.NewTextMessage("user", "<turn_context>memory</turn_context>")
	runtime.Origin = provider.OriginRuntimeContext
	runtime.Visibility = provider.VisibilityContextOnly
	steering := provider.NewTextMessage("user", "correction")
	steering.Origin = provider.OriginHumanSteering
	retained := retainRecentUserContext([]provider.ChatMessage{human, runtime, steering}, "root", 20_000, "model")
	if len(retained) != 2 || retained[0].ContentString() != "current request" || retained[1].ContentString() != "correction" {
		t.Fatalf("retained context = %#v", retained)
	}
}

func TestPendingAttachmentsKeepTheirOwnerAndFitAfterHumanText(t *testing.T) {
	root := provider.NewTextMessage("user", "check [main.txt]")
	root.InternalID = "human"
	steer := provider.NewTextMessage("user", "compare [update.txt]")
	steer.InternalID, steer.Origin = "note", provider.OriginHumanSteering
	capture := func(id string) provider.ChatMessage {
		m := provider.NewMultiPartMessage("user", []provider.ContentPart{{Type: "text", Text: strings.Repeat("exact content ", 30)}})
		m.InternalID, m.Origin, m.Visibility = id, provider.OriginRuntimeContext, provider.VisibilityContextOnly
		return m
	}
	a, b := capture("human-references"), capture("note-references")
	src := []provider.ChatMessage{root, a, capture("human-context"), steer, b, capture("other-references")}
	text := provider.EstimateMessageTokens(root, "m") + provider.EstimateMessageTokens(steer, "m")
	file := provider.EstimateMessageTokens(b, "m")
	for _, tt := range []struct {
		budget int
		want   []provider.ChatMessage
	}{
		{text + 2*file, []provider.ChatMessage{root, a, steer, b}},
		{text + file, []provider.ChatMessage{root, steer, b}},
		{text, []provider.ChatMessage{root, steer}},
	} {
		got := boundedRecentUserContext(src, "root", tt.budget, tt.budget, "m")
		if !slices.EqualFunc(got, tt.want, func(x, y provider.ChatMessage) bool {
			return x.InternalID == y.InternalID && x.Content == y.Content && x.Origin == y.Origin && x.Visibility == y.Visibility
		}) {
			t.Fatalf("pending input lost its evidence or retained unrelated runtime data at budget %d: %+v", tt.budget, got)
		}
	}
}

func TestChildRetentionAlwaysKeepsAssignment(t *testing.T) {
	assignment := provider.NewTextMessage("user", strings.Repeat("assignment", 100))
	assignment.Origin = provider.OriginAssignment
	retained := retainRecentUserContext([]provider.ChatMessage{assignment}, "child", 1, "model")
	if len(retained) != 1 || retained[0].EffectiveOrigin() != provider.OriginAssignment {
		t.Fatalf("child assignment was lost: %#v", retained)
	}
}

func TestCompactionSettingsMapUnsetToAdaptiveAndZeroToOff(t *testing.T) {
	zero, explicit, oversized := 0, 70, 150
	if CompactionPercentSetting(nil) != 0 || CompactionPercentSetting(&zero) != CompactionOff ||
		CompactionPercentSetting(&explicit) != 70 || CompactionPercentSetting(&oversized) != 100 {
		t.Fatal("compaction percent setting mapping changed")
	}
	cap := 4_000
	if RetentionSetting(nil) != 0 || RetentionSetting(&cap) != 4_000 {
		t.Fatal("retention setting mapping changed")
	}
}

// boundedRecentUserContext keeps the newest input within its budget. A root
// checkpoint gives it the whole continuation space for the turn in progress
// and the configured budget for older input only.
func TestConfiguredRetentionBudgetKeepsNewestInputFirst(t *testing.T) {
	newHuman := func(label string) provider.ChatMessage {
		return provider.NewTextMessage("user", label+strings.Repeat(" detail", 600))
	}
	old, recent := newHuman("old"), newHuman("recent")
	recentCost := provider.EstimateMessageTokens(recent, "model")
	if recentCost <= 1 {
		t.Fatalf("invalid recent fixture cost %d", recentCost)
	}
	budget := recentCost
	for _, tc := range []struct {
		name     string
		answered bool
	}{
		{name: "pending"},
		{name: "answered history", answered: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			retained := boundedRecentUserContext([]provider.ChatMessage{old, recent}, "root", budget, budget*2, "model")
			if len(retained) != 1 || retained[0].ContentString() != recent.ContentString() {
				t.Fatalf("configured budget retained %#v", retained)
			}
			if tc.answered {
				requests := []string{retained[0].ContentString()}
				history := rootprompt.AnsweredHumanRequests(requests)
				if !strings.Contains(history, recent.ContentString()) || strings.Contains(history, old.ContentString()) {
					t.Fatalf("answered-history budget diverged: %q", history)
				}
			}
		})
	}
}

func TestCompactUsesSameConversationAndDisablesTools(t *testing.T) {
	server := providersim.New(t)
	server.Respond(func(r providersim.Request) providersim.Turn {
		return providersim.Text(fmt.Sprintf("- stage: %d\n- fact: exact", r.Index))
	})
	p := provider.FromPreset("openai-chat", "key", server.BaseURL(providersim.Chat))
	p.Model = "compact-model"
	provider.SetModelContext(p.Model, 200_000)
	a := newTestAgent(t, p, p.Model)
	human := provider.NewTextMessage("user", "inspect the parser")
	human.InternalID = "original-human-identity"
	history := compactionTestHistory(human)
	result, err := a.Compact(context.Background(), history, "<system>stable</system>", nil)
	if err != nil {
		t.Fatal(err)
	}
	requests := server.Requests()
	if len(requests) != len(compactionStagesForTest) {
		t.Fatalf("extraction requests = %d", len(requests))
	}
	for _, request := range requests {
		if string(request.ToolChoice) != `"none"` {
			t.Fatalf("tool choice = %#v, want none", request.ToolChoice)
		}
		if len(request.Messages) != len(history)+2 || len(request.System) != 1 || request.System[0].Text != "<system>stable</system>" ||
			!strings.Contains(simulatedText(request.Messages[len(request.Messages)-2].Parts), "plain text only") {
			t.Fatalf("compaction request did not preserve the common prefix: messages=%d", len(request.Messages))
		}
	}
	if len(result.Messages) != 3 || result.Messages[0].EffectiveOrigin() != provider.OriginCheckpoint ||
		result.Messages[1].ContentString() != human.ContentString() || result.Messages[2].EffectiveOrigin() != provider.OriginRuntimeContext {
		t.Fatalf("compacted messages = %#v", result.Messages)
	}
	if result.Messages[0].InternalID == "" || result.Messages[2].InternalID == "" || result.Messages[1].InternalID != human.InternalID {
		t.Fatal("compaction minted anonymous messages or changed retained human identity")
	}
	if !strings.Contains(result.Messages[0].ContentString(), `version="3"`) ||
		!strings.Contains(result.Messages[0].ContentString(), "<intent>") {
		t.Fatalf("checkpoint was not deterministically wrapped: %q", result.Messages[0].ContentString())
	}
}

func compactionTestHistory(last provider.ChatMessage) []provider.ChatMessage {
	return []provider.ChatMessage{
		provider.NewTextMessage("assistant", strings.Repeat("old evidence ", 12_000)),
		last,
	}
}

// servedBy marks the model output in history as written by p's model, as a
// conversation on that connection records it. Only such a context can be in
// that provider's cache, so only then may Auto ask it for the checkpoint.
func servedBy(p *provider.Provider, history []provider.ChatMessage) []provider.ChatMessage {
	history = slices.Clone(history)
	for i := range history {
		if history[i].Role == "assistant" {
			history[i].ReplayScope, history[i].ReplaySourceModel = p.ReplayScope(), p.Model
		}
	}
	return history
}

func TestCompactEndsWithFreshContinuationNotHistoricalUserInput(t *testing.T) {
	var calls atomic.Int32

	server := providersim.New(t)
	server.Respond(func(r providersim.Request) providersim.Turn {
		call := calls.Add(1)
		if call > int32(len(compactionStagesForTest)) {
			return providersim.Text("Continued only the unfinished work.")
		}
		// Deliberately omit runtime facts: they cannot depend on model recall.
		return providersim.Text("- previous user request: already answered\n- next: inspect the running build")
	})
	p := provider.FromPreset("openai-chat", "key", server.BaseURL(providersim.Chat))
	p.Model = "continuation-handoff-model"
	provider.SetModelContext(p.Model, 200_000)
	a := newTestAgent(t, p, p.Model)
	a.ContinuationContext = func(context.Context) (rootprompt.SessionContinuityData, error) {
		status := "running"
		if calls.Load() >= int32(len(compactionStagesForTest)) {
			status = "completed"
		}
		return rootprompt.SessionContinuityData{Additional: "latest_human_turn: completed\nasync handle=build-owned status=" + status}, nil
	}
	history := append(compactionTestHistory(provider.NewTextMessage("user", "What did we do?")),
		provider.NewTextMessage("assistant", "The requested answer has already been delivered."))
	result, err := a.Compact(context.Background(), history, "system", nil)
	if err != nil {
		t.Fatal(err)
	}
	last := result.Messages[len(result.Messages)-1]
	if last.IsGenuineUserInput() || last.EffectiveVisibility() != provider.VisibilityContextOnly ||
		!strings.Contains(last.ContentString(), "not a new user request") {
		t.Fatalf("compaction replays old input instead of handing off: %+v", last)
	}
	if !strings.Contains(last.ContentString(), "latest_human_turn: completed") ||
		!strings.Contains(last.ContentString(), "handle=build-owned status=completed") ||
		strings.Contains(last.ContentString(), "handle=build-owned status=running") {
		t.Fatalf("handoff omitted or guessed current runtime state: %q", last.ContentString())
	}
	for _, message := range result.Messages[1:] {
		if message.IsGenuineUserInput() {
			t.Fatalf("answered human request was replayed after compaction: %+v", message)
		}
	}
	if history[len(history)-1].ContentString() != "The requested answer has already been delivered." {
		t.Fatal("compaction changed the original conversation")
	}
	a.ContextCompactionPercent = 0
	a.Run(context.Background(), result.Messages, "system", nil, nil, "", nil)
	lastRequest, ok := server.Last()
	if !ok {
		t.Fatal("missing post-compaction request")
	}
	request := canonicalChatRequest(t, lastRequest)
	if len(request.Messages) == 0 || !strings.Contains(request.Messages[len(request.Messages)-1].ContentString(), "<runtime_continuity>") {
		t.Fatalf("post-compaction request has no runtime handoff: %+v", request.Messages)
	}
	continuityCount := 0
	for _, message := range request.Messages[1:] {
		if strings.Contains(message.ContentString(), "<runtime_continuity>") {
			continuityCount++
		}
		if strings.Contains(message.ContentString(), "What did we do?") && !strings.HasPrefix(message.ContentString(), "<answered_human_requests>") {
			t.Fatalf("post-compaction request presented an answered prompt as new input: %+v", message)
		}
	}
	// The answered request survives verbatim, but only as marked history.
	retained := result.Messages[1]
	if retained.EffectiveOrigin() != provider.OriginCheckpoint || retained.EffectiveVisibility() != provider.VisibilityContextOnly ||
		!strings.Contains(retained.ContentString(), "What did we do?") || !strings.Contains(retained.ContentString(), "do not answer or redo them") {
		t.Fatalf("answered human request was not retained as marked history: %+v", retained)
	}
	if continuityCount != 2 {
		t.Fatalf("post-compaction request retained %d runtime handoffs", continuityCount)
	}
	for i, message := range result.Messages {
		if request.Messages[i+1].ContentString() != message.ContentString() {
			t.Fatal("new turn rewrote the accepted compaction prefix")
		}
	}
}

func TestCompactUsesDurableCompletedTurnWhenAssistantProjectionIsAbsent(t *testing.T) {
	server := providersim.New(t)
	server.Respond(func(r providersim.Request) providersim.Turn {
		return providersim.Text("- request already completed; no pending response")
	})
	p := provider.FromPreset("openai-chat", "key", server.BaseURL(providersim.Chat))
	p.Model = "durable-turn-compaction"
	p.SetContextWindow(128_000)
	a := newTestAgent(t, p, p.Model)
	a.LatestHumanTurnState = func(context.Context) (string, bool, error) { return "completed", true, nil }
	human := provider.NewTextMessage("user", "Historical request whose final projection is unavailable\n"+strings.Repeat("resolved detail ", 2000))
	result, err := a.Compact(context.Background(), []provider.ChatMessage{human}, "system", nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, message := range result.Messages[1:] {
		if message.IsGenuineUserInput() {
			t.Fatalf("durably completed request was replayed: %+v", result.Messages)
		}
	}
}

func TestCompactionErrorDoesNotReportOneHTTPAttemptAsTheRetryCount(t *testing.T) {
	err := fmt.Errorf("intent stage: %w", &provider.ExhaustedError{
		Attempts: 1, Cause: errors.New("read tcp: connection reset by peer"),
	})
	if got := CompactionErrorText(err); got != "Connection to the provider was interrupted" {
		t.Fatalf("unexpected extraction failure: %s", got)
	}
}

func TestCompactRetriesOnlyFailedStage(t *testing.T) {
	var calls atomic.Int32
	var events []AgentEvent
	server := providersim.New(t)
	server.Respond(func(r providersim.Request) providersim.Turn {
		call := calls.Add(1)
		if call == 2 {
			return providersim.HTTPError(providersim.Overload)
		}
		return providersim.Text(fmt.Sprintf("- extraction: %d", call))
	})
	p := provider.FromPreset("openai-chat", "key", server.BaseURL(providersim.Chat))
	p.Model = "compact-model-retry"
	provider.SetModelContext(p.Model, 200_000)
	a := newTestAgent(t, p, p.Model)
	a.compactionRetryDelay = func(int) time.Duration { return 0 }
	human := provider.NewTextMessage("user", "preserve this request")
	if _, err := a.Compact(context.Background(), compactionTestHistory(human), "system", func(event AgentEvent) {
		events = append(events, event)
	}); err != nil {
		t.Fatal(err)
	}
	if calls.Load() != int32(len(compactionStagesForTest)+1) {
		t.Fatalf("requests = %d, want one failed-stage replay", calls.Load())
	}
	if !hasEvent(events, "context_compaction_retrying") {
		t.Fatal("overload did not report its retry")
	}
}

func TestCompactRejectsEmptyStageWithoutResult(t *testing.T) {
	var calls atomic.Int32
	server := providersim.New(t)
	server.Respond(func(r providersim.Request) providersim.Turn {
		calls.Add(1)
		return providersim.Text("")
	})
	p := provider.FromPreset("openai-chat", "key", server.BaseURL(providersim.Chat))
	p.Model = "compact-model-invalid"
	provider.SetModelContext(p.Model, 200_000)
	a := newTestAgent(t, p, p.Model)
	a.compactionRetryDelay = func(int) time.Duration { return 0 }
	if _, err := a.Compact(context.Background(), compactionTestHistory(provider.NewTextMessage("user", "request")), "system", nil); err == nil {
		t.Fatal("empty extraction was accepted")
	}
	if calls.Load() != compactionStageRecoveries+1 {
		t.Fatalf("empty stage attempts=%d want initial + %d recoveries", calls.Load(), compactionStageRecoveries)
	}
}

func TestCompactCancellationDoesNotRetry(t *testing.T) {
	gate := providersim.NewGate()
	server := providersim.New(t)
	server.Script(providersim.Text("cancelled").WithGate(gate))
	defer gate.Release()
	p := provider.FromPreset("openai-chat", "key", server.BaseURL(providersim.Chat))
	p.Model = "compact-model-cancel"
	provider.SetModelContext(p.Model, 200_000)
	a := newTestAgent(t, p, p.Model)
	a.compactionRetryDelay = func(int) time.Duration { return 0 }
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() {
		_, err := a.Compact(ctx, compactionTestHistory(provider.NewTextMessage("user", "request")), "system", nil)
		done <- err
	}()
	wait, stop := context.WithTimeout(t.Context(), time.Second)
	defer stop()
	if err := gate.Wait(wait); err != nil {
		t.Fatalf("compaction request did not start: %v", err)
	}
	cancel()

	select {
	case err := <-done:
		if err == nil || !errors.Is(err, context.Canceled) {
			t.Fatalf("cancel error=%v", err)
		}
	case <-time.After(time.Second):
		t.Fatal("cancelled compaction did not stop")
	}
	if len(server.Requests()) != 1 {
		t.Fatalf("cancelled compaction retried %d requests", len(server.Requests()))
	}
}

func TestProviderBaselineAboveTwoPercentTriggersAutomaticCompaction(t *testing.T) {
	var calls atomic.Int32
	server := providersim.New(t)
	server.Respond(func(r providersim.Request) providersim.Turn {
		call := calls.Add(1)
		if call <= int32(len(compactionStagesForTest)) {
			return providersim.Text(fmt.Sprintf("- stage: %d\n- state: retained", call))
		}
		return providersim.Text("continued")
	})
	p := provider.FromPreset("openai-chat", "key", server.BaseURL(providersim.Chat))
	p.Model = "two-percent-model"
	provider.SetModelContext(p.Model, 1_000_000)
	a := newTestAgent(t, p, p.Model)
	a.ContextCompactionPercent = 2
	// Previous request: system + user; assistant starts at message index 2 in
	// Agent.Run's canonical request. The new user message is a local delta.
	a.SeedContextUsage(43_000, 200, 2)
	messages := []provider.ChatMessage{
		provider.NewTextMessage("user", "previous request"),
		provider.NewTextMessage("assistant", "previous answer"),
		provider.NewTextMessage("user", "next request"),
	}
	var events []AgentEvent
	result := a.Run(context.Background(), messages, "system", func(event AgentEvent) {
		events = append(events, event)
	}, nil, "", nil)
	if calls.Load() != int32(len(compactionStagesForTest)+1) {
		t.Fatalf("provider calls=%d want four compaction stages plus one normal request", calls.Load())
	}
	if len(result) == 0 || !strings.Contains(result[len(result)-1].ContentString(), "continued") {
		t.Fatalf("post-compaction result=%+v", result)
	}
	startedAt, compactedAt, preparingAt := -1, -1, -1
	for index, event := range events {
		switch event.Type {
		case "context_compaction_started":
			if startedAt < 0 {
				startedAt = index
			}
		case "context_compacted":
			if compactedAt < 0 {
				compactedAt = index
			}
		case "phase":
			if preparingAt < 0 {
				preparingAt = index
			}
		}
	}
	if startedAt < 0 || compactedAt <= startedAt || preparingAt <= compactedAt {
		t.Fatalf("ordinary request preparation was not blocked behind compaction: started=%d compacted=%d preparing=%d events=%+v", startedAt, compactedAt, preparingAt, events)
	}
}

func TestChildCompactPreservesAssignmentAndReportContract(t *testing.T) {
	server := providersim.New(t)
	server.Respond(func(r providersim.Request) providersim.Turn {
		return providersim.Text("- child assignment: preserved\n- report: required")
	})
	p := provider.FromPreset("openai-chat", "key", server.BaseURL(providersim.Chat))
	p.Model = "child-compact-model"
	provider.SetModelContext(p.Model, 200_000)
	a := newTestAgent(t, p, p.Model)
	a.Depth = 1
	assignment := provider.NewTextMessage("user", "inspect parser and call publish_report")
	assignment.Origin = provider.OriginAssignment
	result, err := a.Compact(context.Background(), compactionTestHistory(assignment), "<child_system>stable</child_system>", nil)
	if err != nil {
		t.Fatal(err)
	}
	requests := server.Requests()
	if len(requests) == 0 {
		t.Fatal("missing child extraction")
	}
	request := requests[0]
	if !strings.Contains(simulatedText(request.Messages[len(request.Messages)-2].Parts), "child agent") {
		t.Fatalf("child compaction prompt = %q", simulatedText(request.Messages[len(request.Messages)-2].Parts))
	}
	if len(result.Messages) != 3 || result.Messages[1].EffectiveOrigin() != provider.OriginAssignment || result.Messages[2].EffectiveOrigin() != provider.OriginRuntimeContext ||
		!strings.Contains(result.Messages[0].ContentString(), "<continuation>") {
		t.Fatalf("child compacted messages = %#v", result.Messages)
	}
}

// A cheap or unstable compaction model must not stop a run that can still
// make requests: below the hard limit a failed automatic compaction keeps the
// full context, continues, and retries later.
func TestFailedAutomaticCompactionWithHeadroomContinuesRun(t *testing.T) {
	var compactorCalls, mainCalls atomic.Int32
	compactorServer := providersim.New(t)
	compactorServer.Respond(func(r providersim.Request) providersim.Turn {
		compactorCalls.Add(1)
		return providersim.HTTPError(providersim.InvalidRequest).WithFaultMessage("model is overloaded with this request shape")
	})
	mainServer := providersim.New(t)
	mainServer.Respond(func(r providersim.Request) providersim.Turn {
		mainCalls.Add(1)
		return providersim.Text("continued")
	})
	p := provider.FromPreset("openai-chat", "key", mainServer.BaseURL(providersim.Chat))
	p.Model = "headroom-main-model"
	provider.SetModelContext(p.Model, 1_000_000)
	a := newTestAgent(t, p, p.Model)
	a.ContextCompactionPercent = 2
	compactor := provider.FromPreset("openai-chat", "key", compactorServer.BaseURL(providersim.Chat))
	compactor.Model = "unstable-cheap-compactor"
	provider.SetModelContext(compactor.Model, 1_000_000)
	a.CompactionProvider = compactor
	a.SeedContextUsage(43_000, 200, 2)
	messages := []provider.ChatMessage{
		provider.NewTextMessage("user", "previous request"),
		provider.NewTextMessage("assistant", "previous answer"),
		provider.NewTextMessage("user", "next request"),
	}
	var deferred bool
	result := a.Run(context.Background(), messages, "system", func(event AgentEvent) {
		if event.Type == "context_compaction_failed" {
			data, _ := event.Data.(map[string]any)
			deferred, _ = data["deferred"].(bool)
		}
	}, nil, "", nil)
	if compactorCalls.Load() == 0 {
		t.Fatal("automatic compaction was never attempted")
	}
	if a.RunFailure() != nil || !deferred {
		t.Fatalf("failed compaction stopped the run: failure=%v deferred=%t", a.RunFailure(), deferred)
	}
	if mainCalls.Load() != 1 || len(result) == 0 || !strings.Contains(result[len(result)-1].ContentString(), "continued") {
		t.Fatalf("run did not continue on the full context: main calls=%d result=%+v", mainCalls.Load(), result)
	}
}

// A checkpoint written while a turn is still running must not present the
// earlier, answered prompts as if they were the current request. They become
// marked history; the running turn's prompt and steering stay verbatim, in
// order, so the agent continues the same work instead of restarting it.
func TestMidRunCheckpointSeparatesAnsweredPromptsFromTheRunningTurn(t *testing.T) {
	server := providersim.New(t)
	server.Respond(func(r providersim.Request) providersim.Turn {
		return providersim.Text("- running: step 3 of the migration; next: rerun the gate")
	})
	p := provider.FromPreset("openai-chat", "key", server.BaseURL(providersim.Chat))
	p.Model = "mid-run-checkpoint"
	p.SetContextWindow(128_000)
	steering := provider.NewTextMessage("user", "[USER INTERRUPTION] also update the docs")
	steering.Origin = provider.OriginHumanSteering
	call := provider.ChatMessage{Role: "assistant", ToolCalls: []provider.ToolCall{{ID: "call-1", Type: "function", Function: provider.FunctionCall{Name: "execute_command", Arguments: `{"command":"make test"}`}}}}
	result := provider.ChatMessage{Role: "tool", ToolCallID: "call-1", Content: provider.TextContent(strings.Repeat("test output ", 3000))}
	history := []provider.ChatMessage{
		provider.NewTextMessage("user", "First request: fix the crash"),
		provider.NewTextMessage("assistant", "Fixed the crash."),
		provider.NewTextMessage("user", "Second request: migrate the schema"),
		call, result, steering,
	}
	for _, state := range []string{"unknown", "running"} {
		t.Run(state, func(t *testing.T) {
			a := newTestAgent(t, p, p.Model)
			if state == "running" {
				a.LatestHumanTurnState = func(context.Context) (string, bool, error) { return "running", true, nil }
			}
			input := history
			if state == "running" {
				more := provider.NewTextMessage("user", "Also keep all audit records.")
				more.Origin = provider.OriginHumanSteering
				input = append(append([]provider.ChatMessage(nil), history...), provider.NewTextMessage("assistant", "The migration is ready for review."), more)
			}
			compacted, err := a.Compact(context.Background(), input, "system", nil)
			if err != nil {
				t.Fatal(err)
			}
			var answered, pending []string
			for _, message := range compacted.Messages {
				text := message.ContentString()
				switch {
				case strings.HasPrefix(text, "<answered_human_requests>"):
					answered = append(answered, text)
				case message.IsGenuineUserInput():
					pending = append(pending, text)
				case message.Role == "tool" || len(message.ToolCalls) > 0:
					t.Fatal("raw tool history survived the checkpoint")
				}
			}
			if len(answered) != 1 || !strings.Contains(answered[0], "First request: fix the crash") || strings.Contains(answered[0], "Second request") {
				t.Fatalf("answered history = %q", answered)
			}
			want := []string{"Second request: migrate the schema", steering.ContentString()}
			if state == "running" {
				want = append(want, "Also keep all audit records.")
			}
			if !slices.Equal(pending, want) {
				t.Fatalf("running turn input = %q", pending)
			}
		})
	}
	// The durable state wins over an interim answer of the running turn.
	interim := append(append([]provider.ChatMessage(nil), history...), provider.NewTextMessage("assistant", "Schema migrated; checking the plan."))
	if got := pendingHumanStart(interim, true, true); got != 2 {
		t.Fatalf("running turn lost its latest input: start=%d", got)
	}
	if got := pendingHumanStart(interim, false, true); got != len(interim) {
		t.Fatalf("completed turn kept pending input: start=%d", got)
	}
}

// A human compaction supersedes background work: discarding it cancels the
// job, settles its announced lifecycle and leaves nothing to adopt later.
func TestDiscardCancelsBackgroundPreparation(t *testing.T) {
	var events []string
	slot := NewPrecompactionSlot(t.Context(), func(e AgentEvent) {
		if data, ok := e.Data.(map[string]any); ok {
			events = append(events, fmt.Sprint(data["phase"]))
		}
	})
	defer slot.Close()
	ctx, cancel := context.WithCancel(t.Context())
	slot.job = &precompactionJob{requestID: "stale", cancel: cancel, done: make(chan struct{})}
	slot.Discard()
	if slot.current() != nil || ctx.Err() == nil || len(events) != 1 || events[0] != "discarded" {
		t.Fatalf("job=%v cancelled=%v events=%v", slot.current(), ctx.Err(), events)
	}
	slot.Discard()
	var nilSlot *PrecompactionSlot
	nilSlot.Discard()
}

// A rate-limited checkpoint request waits at least as long as the server
// advised, like every other automatic retry; without advice the stage backoff
// applies.
func TestCompactionRecoveryWaitsForServerAdvisedDelay(t *testing.T) {
	a := &Agent{}
	limited := &provider.StatusError{StatusCode: http.StatusTooManyRequests, RetryAfter: 90 * time.Second}
	if got := a.compactionRecoveryDelay(1, fmt.Errorf("intent stage: %w", limited)); got != 90*time.Second {
		t.Fatalf("advised 90s, waited %s", got)
	}
	if got := a.compactionRecoveryDelay(1, &provider.StatusError{StatusCode: http.StatusTooManyRequests}); got != time.Second {
		t.Fatalf("no advice: want the 1s stage backoff, got %s", got)
	}
	if got := a.compactionRecoveryDelay(3, &provider.APIError{Type: "rate_limit_error", Message: "slow down"}); got != 4*time.Second {
		t.Fatalf("in-stream rate limit without advice: want 4s, got %s", got)
	}
}
