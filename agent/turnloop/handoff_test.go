package turnloop

import (
	"context"
	"fmt"
	"strings"
	"sync/atomic"
	"testing"

	"crude/agent/provider"
	"crude/agent/tools"
	"crude/internal/providersim"
	"crude/types/conversation"
	"crude/types/setting"
)

// handoffRoutes is one agent with two serving routes and a separate Errand.
type handoffRoutes struct {
	agent        *Agent
	from, to     *provider.Provider
	fromRequests atomic.Int32
	toRequests   atomic.Int32
	toSawHistory atomic.Bool
	errand       *precompactionServer
	commits      []CompactionCommit
}

const handoffEvidence = "old route evidence "

func newHandoffRoutes(t *testing.T, fromTurn func(index int) providersim.Turn) *handoffRoutes {
	t.Helper()
	routes := &handoffRoutes{errand: &precompactionServer{}}
	from := providersim.New(t)
	from.Respond(func(r providersim.Request) providersim.Turn {
		return fromTurn(int(routes.fromRequests.Add(1)))
	})
	to := providersim.New(t)
	to.Respond(func(r providersim.Request) providersim.Turn {
		routes.toRequests.Add(1)
		if strings.Contains(conversationText(r.Conversation), handoffEvidence) {
			routes.toSawHistory.Store(true)
		}
		return providersim.Text("done on the new route")
	})
	routes.from = provider.FromPreset("openai-chat", "key", from.BaseURL(providersim.Chat))
	routes.from.Model, routes.from.AccountID = "route-a-model", "account-a"
	routes.from.SetContextWindow(200_000)
	routes.to = provider.FromPreset("openai-chat", "key", to.BaseURL(providersim.Chat))
	routes.to.Model, routes.to.AccountID = "route-b-model", "account-b"
	routes.to.SetContextWindow(120_000)
	summary := routes.errand.start(t)
	routes.agent = newTestAgent(t, routes.from, routes.from.Model)
	routes.agent.CompactionProvider = provider.FromPreset("openai-chat", "key", summary.BaseURL(providersim.Chat))
	routes.agent.CompactionProvider.Model = "errand-handoff"
	routes.agent.CompactionProvider.SetContextWindow(200_000)
	routes.agent.ContextCompactionPercent = CompactionOff
	routes.agent.CommitCompaction = func(c CompactionCommit) error {
		routes.commits = append(routes.commits, c)
		return nil
	}
	routes.agent.FilteredTools = []tools.ToolDef{{Type: "function", Function: *findToolDef("read_file", tools.AgentTools)}}
	routes.agent.ToolFn = func(context.Context, string, map[string]any) (tools.ToolResult, error) {
		return tools.ToolResult{Content: handoffEvidence + strings.Repeat("file ", 300)}, nil
	}
	return routes
}

// install switches the agent to the destination at its next request boundary,
// the way the session and child owners do.
func (routes *handoffRoutes) installAtBoundary(after *atomic.Int32, requests int32) {
	installed := false
	routes.agent.RequestBoundary = func() bool {
		if installed || after.Load() < requests {
			return false
		}
		installed = true
		routes.agent.Provider, routes.agent.Model = routes.to, routes.to.Model
		return true
	}
}

// A model change saved while a request runs applies at the next request
// boundary. The tool round finishes on the old route, Errand writes a
// checkpoint for the new route, and the new route never reads the history the
// old route wrote. Automatic compaction is off: the switch is not suppressed.
func TestModelChangeMidRunHandsOffThroughErrand(t *testing.T) {
	routes := newHandoffRoutes(t, func(index int) providersim.Turn {
		return providersim.CallTools(providersim.ToolCall{ID: fmt.Sprintf("call-%d", index), Name: "read_file", Arguments: `{"path":"a.go"}`})
	})
	routes.installAtBoundary(&routes.fromRequests, 1)
	var events []string
	routes.agent.Run(t.Context(), []provider.ChatMessage{provider.NewTextMessage("user", "Read a.go, then explain it.")}, "system", func(event AgentEvent) {
		if data, ok := event.Data.(map[string]any); ok && strings.HasPrefix(event.Type, "context_compact") {
			events = append(events, event.Type+":"+fmt.Sprint(data["trigger"]))
		}
	}, nil, "", nil)
	if failure := routes.agent.RunFailure(); failure != nil {
		t.Fatalf("run failed: %v", failure)
	}
	if routes.fromRequests.Load() != 1 || routes.toRequests.Load() != 1 {
		t.Fatalf("old route requests=%d new route requests=%d; want one each", routes.fromRequests.Load(), routes.toRequests.Load())
	}
	if routes.toSawHistory.Load() {
		t.Fatal("the new route received the old route's history instead of the checkpoint")
	}
	if routes.errand.compactions.Load() == 0 || len(routes.commits) != 1 {
		t.Fatalf("errand extractions=%d commits=%d; want one Errand handoff", routes.errand.compactions.Load(), len(routes.commits))
	}
	commit := routes.commits[0]
	if commit.Trigger != CompactionTriggerHandoff || commit.ModelID != "errand-handoff" || commit.ContextWindow != 120_000 {
		t.Fatalf("commit = %+v; want an Errand checkpoint sized for the new route", commit)
	}
	if !strings.Contains(strings.Join(events, " "), "context_compacted:"+CompactionTriggerHandoff) {
		t.Fatalf("events %v do not report the model-change checkpoint", events)
	}
}

// A context the old route wrote is never sent to the new route, even when the
// new route is the only possible writer: without Errand the switch pauses
// with the original context and an actionable reason.
func TestModelChangeWithoutErrandPausesWithOriginalContext(t *testing.T) {
	routes := newHandoffRoutes(t, func(int) providersim.Turn { return providersim.Text("unused") })
	routes.agent.Provider, routes.agent.Model = routes.to, routes.to.Model
	routes.agent.CompactionProvider = nil
	routes.agent.CompactionConfigError = fmt.Errorf("errand account is missing")
	history := servedBy(routes.from, []provider.ChatMessage{
		provider.NewTextMessage("user", "Start."),
		provider.NewTextMessage("assistant", handoffEvidence+"first answer"),
	})
	for i := range history {
		history[i].ReplayAccount = routes.from.AccountID
	}
	history = append(history, provider.NewTextMessage("user", "Continue."))
	routes.agent.Run(t.Context(), history, "system", func(AgentEvent) {}, nil, "", nil)
	failure := routes.agent.RunFailure()
	if failure == nil || routes.agent.RunFailureKind() != RecoveryFailureCompaction || !strings.Contains(failure.Error(), "Errand settings") {
		t.Fatalf("failure = %v (%s); want a compaction pause that names Errand settings", failure, routes.agent.RunFailureKind())
	}
	if routes.toRequests.Load() != 0 || len(routes.commits) != 0 {
		t.Fatalf("new route requests=%d commits=%d; the old history must stay unsent and unchanged", routes.toRequests.Load(), len(routes.commits))
	}
}

// Only a context another route wrote needs a handoff: the same route, a
// context with no model output yet, and a context that already starts with a
// checkpoint continue without an extra Errand call.
func TestNeedsHandoffOnlyForAnotherRoutesOutput(t *testing.T) {
	a := &provider.Provider{ID: "custom", BaseURL: "https://a.example", StandardName: "openai-chat", Model: "model-a", AccountID: "account-a"}
	b := &provider.Provider{ID: "custom", BaseURL: "https://a.example", StandardName: "openai-chat", Model: "model-b", AccountID: "account-a"}
	other := &provider.Provider{ID: "custom", BaseURL: "https://a.example", StandardName: "openai-chat", Model: "model-a", AccountID: "account-b"}
	written := servedBy(a, []provider.ChatMessage{provider.NewTextMessage("user", "q"), provider.NewTextMessage("assistant", "answer")})
	written[1].ReplayAccount = a.AccountID
	checkpoint := provider.NewTextMessage("user", "<context_checkpoint/>")
	checkpoint.Origin = provider.OriginCheckpoint
	for _, test := range []struct {
		name  string
		msgs  []provider.ChatMessage
		route *provider.Provider
		want  bool
	}{
		{"same route", written, a, false},
		{"another model", written, b, true},
		{"another account", written, other, true},
		{"no model output yet", []provider.ChatMessage{provider.NewTextMessage("user", "q")}, b, false},
		{"after a checkpoint", append(append([]provider.ChatMessage(nil), written...), checkpoint, provider.NewTextMessage("user", "next")), b, false},
	} {
		if got := NeedsHandoff(test.msgs, test.route, test.route.Model); got != test.want {
			t.Errorf("%s: NeedsHandoff = %t, want %t", test.name, got, test.want)
		}
	}
	if ProviderCompactionWorthwhile(&provider.Provider{ID: b.ID, BaseURL: b.BaseURL, StandardName: b.StandardName, Model: b.Model, AccountID: b.AccountID}, b.Model, written) {
		t.Error("a new route must never compact another route's history natively")
	}
}

func TestModelSwitchContextDecision(t *testing.T) {
	for _, tc := range []struct {
		name, answer                string
		mode                        setting.ModelSwitchMode
		small                       bool
		wantRequest, wantCheckpoint bool
	}{
		{name: "ask then keep", answer: conversation.ModelSwitchKeep, mode: setting.ModelSwitchAsk, wantRequest: true},
		{name: "ask then compact", answer: conversation.ModelSwitchCompact, mode: setting.ModelSwitchAsk, wantRequest: true, wantCheckpoint: true},
		{name: "cancel", answer: conversation.ModelSwitchCancel, mode: setting.ModelSwitchAsk},
		{name: "remembered keep", mode: setting.ModelSwitchKeep, wantRequest: true},
		{name: "keep does not fit", answer: conversation.ModelSwitchKeep, mode: setting.ModelSwitchAsk, small: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			routes := newHandoffRoutes(t, func(int) providersim.Turn {
				return providersim.CallTools(providersim.ToolCall{ID: "a", Name: "read_file", Arguments: `{"path":"a.go"}`})
			})
			routes.installAtBoundary(&routes.fromRequests, 1)
			routes.agent.ModelSwitchContext = func() setting.ModelSwitchMode { return tc.mode }
			if tc.small {
				routes.to.SetContextWindow(128)
			}
			responses := make(chan conversation.BlockResponse, 1)
			asks := 0
			routes.agent.Run(t.Context(), []provider.ChatMessage{provider.NewTextMessage("user", "Read a.go.")}, "system", func(event AgentEvent) {
				if event.Type != "blocking" {
					return
				}
				data := event.Data.(map[string]string)
				if data["operation"] != conversation.ModelSwitchOperation {
					t.Fatalf("unexpected decision: %v", data)
				}
				asks++
				if routes.toRequests.Load() != 0 || routes.errand.compactions.Load() != 0 {
					t.Fatal("compaction or destination request started before consent")
				}
				responses <- conversation.BlockResponse{RequestID: data["block_id"], Outcome: conversation.BlockAnswered, Value: tc.answer}
			}, responses, "", nil)
			if (asks == 1) != (tc.mode == setting.ModelSwitchAsk) || asks > 1 {
				t.Fatalf("asked %d times", asks)
			}
			if (routes.toRequests.Load() == 1) != tc.wantRequest || (len(routes.commits) == 1) != tc.wantCheckpoint {
				t.Fatalf("destination requests=%d checkpoints=%d", routes.toRequests.Load(), len(routes.commits))
			}
			if tc.wantRequest && routes.toSawHistory.Load() == tc.wantCheckpoint {
				t.Fatal("destination received the wrong context")
			}
			if !tc.wantRequest && routes.agent.RunFailure() == nil {
				t.Fatal("the run did not pause")
			}
			if tc.small && !strings.Contains(routes.agent.RunFailure().Error(), "does not fit") {
				t.Fatal(routes.agent.RunFailure())
			}
		})
	}
}

func TestModelSwitchOneTimeAnswerDoesNotAuthorizeReplacement(t *testing.T) {
	routes := newHandoffRoutes(t, func(int) providersim.Turn {
		return providersim.CallTools(providersim.ToolCall{ID: "a", Name: "read_file", Arguments: `{"path":"a.go"}`})
	})
	replacement := provider.FromPreset("openai-chat", "key", routes.to.BaseURL)
	replacement.Model, replacement.AccountID = "route-c-model", "account-c"
	replacement.SetContextWindow(120_000)
	routes.agent.ModelSwitchContext = func() setting.ModelSwitchMode { return setting.ModelSwitchAsk }
	var next *provider.Provider
	routes.agent.RequestBoundary = func() bool {
		if routes.fromRequests.Load() == 1 && routes.agent.Provider == routes.from {
			next = routes.to
		}
		if next == nil {
			return false
		}
		routes.agent.Provider, routes.agent.Model = next, next.Model
		next = nil
		return true
	}
	var asked []string
	responses := make(chan conversation.BlockResponse, 1)
	routes.agent.Run(t.Context(), []provider.ChatMessage{provider.NewTextMessage("user", "Read a.go.")}, "system", func(e AgentEvent) {
		if e.Type != "blocking" {
			return
		}
		d := e.Data.(map[string]string)
		asked = append(asked, d["target"])
		if routes.toRequests.Load() != 0 || routes.errand.compactions.Load() != 0 {
			t.Fatal("a replacement or checkpoint ran using the previous answer")
		}
		answer := conversation.ModelSwitchCancel
		if len(asked) == 1 {
			next = replacement
			answer = conversation.ModelSwitchKeep
		}
		responses <- conversation.BlockResponse{RequestID: d["block_id"], Outcome: conversation.BlockAnswered, Value: answer}
	}, responses, "", nil)
	if strings.Join(asked, ",") != "route-b-model,route-c-model" || routes.toRequests.Load() != 0 {
		t.Fatalf("unexpected handoff sequence: %v", asked)
	}
}
