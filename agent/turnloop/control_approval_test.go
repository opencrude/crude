package turnloop

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"crude/agent/provider"
	"crude/agent/safety"
	"crude/agent/tools"
	"crude/types/control"
	"crude/types/conversation"
)

// A mutating Crude control in manual mode must reach the human through the
// batch executor's shared response channel instead of resolving as a denial.
func TestCrudeControlApprovalPromptsHumanThroughBatchExecutor(t *testing.T) {
	a := newPermissionLifecycleAgent(t)
	request := control.Request{ID: "control-1", CommandID: "settings.set", Input: json.RawMessage(`{"path":"editor.tab_size","scope":"workspace","value":4}`)}
	approval := control.NewApproval(request, control.Descriptor{ID: "settings.set", Scope: control.Domain, Effect: control.Write})
	calls := 0
	a.ToolFn = func(ctx context.Context, _ string, _ map[string]any) (tools.ToolResult, error) {
		calls++
		if origin, ok := approval.Authorized(ctx); !ok || origin != "human" {
			return tools.ToolResult{}, approval
		}
		return tools.ToolResult{Content: `{"request_id":"control-1","operation_id":"control-1","state":"applied"}`}, nil
	}
	responses := make(chan conversation.BlockResponse, 1)
	var block map[string]string
	call := provider.ToolCall{ID: "call", InternalID: "internal", Function: provider.FunctionCall{Name: "crude_control", Arguments: `{"command":"settings.set","arguments":{"scope":"workspace","path":"editor.tab_size","value":4}}`}}
	results := a.executeToolCalls(t.Context(), []provider.ToolCall{call}, func(event AgentEvent) {
		if event.Type == "blocking" {
			block = event.Data.(map[string]string)
			responses <- conversation.BlockResponse{RequestID: "internal", Value: "allow", Outcome: conversation.BlockAnswered}
		}
	}, responses, 1)
	result := <-results
	if result.toolError || calls != 2 || block == nil {
		t.Fatalf("control was not approved by a human prompt: calls=%d block=%v result=%+v", calls, block, result)
	}
	if block["operation"] != "Write" || block["risk"] != "project-write" || block["target"] != "settings.set" || block["question"] != "Allow this change in Crude?" {
		t.Fatalf("control prompt misclassified: %v", block)
	}
	if strings.Contains(block["reason"], "{") || !strings.Contains(block["reason"], "path: editor.tab_size") {
		t.Fatalf("control prompt shows raw JSON arguments: %q", block["reason"])
	}
}

// "Ask me" on the Git page: a push through Crude asks the person in YOLO and in
// Auto Review, in the words of the owner, and nothing else answers it.
func TestControlPushAsksThePersonInEveryMode(t *testing.T) {
	for _, yolo := range []bool{false, true} {
		for _, answer := range []string{"allow", "deny"} {
			a := newPermissionLifecycleAgent(t)
			a.Yolo = yolo
			a.PermissionReviewer = func(context.Context, PermissionRequest, func(AgentEvent)) PermissionReview {
				t.Error("Auto Review answered for the person")
				return PermissionReview{Decision: "allow"}
			}
			request := control.Request{ID: "push", CommandID: "git.push", Input: json.RawMessage(`{}`)}
			approval := control.NewApproval(request, control.Descriptor{ID: "git.push", Scope: control.Domain, Effect: control.Execute, PersonDecides: true})
			approval.Prompt = control.ApprovalPrompt{Operation: "Push", Question: "Push 1 commit to origin/main?", Subject: "Fix the date"}
			ran := false
			a.ToolFn = func(ctx context.Context, _ string, _ map[string]any) (tools.ToolResult, error) {
				if _, ok := approval.Authorized(ctx); !ok {
					return tools.ToolResult{}, approval
				}
				ran = true
				return tools.ToolResult{Content: `{"state":"committed"}`}, nil
			}
			responses := make(chan conversation.BlockResponse, 1)
			var block map[string]string
			call := provider.ToolCall{ID: "call", InternalID: "internal", Function: provider.FunctionCall{Name: "crude_control", Arguments: `{"command":"git.push","arguments":{}}`}}
			<-a.executeToolCalls(t.Context(), []provider.ToolCall{call}, func(event AgentEvent) {
				if event.Type == "blocking" {
					block = event.Data.(map[string]string)
					responses <- conversation.BlockResponse{RequestID: "internal", Value: answer, Outcome: conversation.BlockAnswered}
				}
			}, responses, 1)
			if block == nil || ran != (answer == "allow") {
				t.Fatalf("yolo %v, %s: block=%v ran=%v", yolo, answer, block, ran)
			}
			if block["question"] != "Push 1 commit to origin/main?" || block["target"] != "Fix the date" || block["risk"] != "network" || block["person_decides"] != "true" {
				t.Fatalf("the person reads %v", block)
			}
		}
	}
}

func TestCrudeControlResolvedApprovalMatrix(t *testing.T) {
	for _, effect := range []control.Effect{control.Write, control.Delete, control.Execute} {
		for _, mode := range []string{"manual", "deny", "cancel", "reviewer", "yolo", "child-toggle"} {
			t.Run(string(effect)+"/"+mode, func(t *testing.T) {
				a := newPermissionLifecycleAgent(t)
				a.Yolo = mode == "yolo"
				if mode == "child-toggle" {
					a.Depth = 1
					a.YoloMode = func() bool { return a.Yolo }
				}
				request := control.Request{ID: "exact", CommandID: "terminal.operation", Input: json.RawMessage(`{"id":"terminal-1"}`)}
				approval := control.NewApproval(request, control.Descriptor{ID: request.CommandID, Scope: control.Domain, Effect: effect})
				calls, effects, blocks := 0, 0, 0
				wantRisk := safety.RiskUnknown
				if effect == control.Write {
					wantRisk = safety.RiskProjectWrite
				}
				if effect == control.Delete {
					wantRisk = safety.RiskDestructive
				}
				if mode == "reviewer" {
					a.PermissionReviewer = func(_ context.Context, request PermissionRequest, _ func(AgentEvent)) PermissionReview {
						evidence, risk := request.Params, request.Risk
						if risk != wantRisk || evidence["effect"] != effect {
							t.Errorf("wrong reviewer evidence: %v %v", evidence, risk)
						}
						return PermissionReview{Decision: "allow"}
					}
				}
				a.ToolFn = func(ctx context.Context, _ string, _ map[string]any) (tools.ToolResult, error) {
					calls++
					origin, ok := approval.Authorized(ctx)
					if !ok {
						return tools.ToolResult{}, approval
					}
					want := mode
					switch mode {
					case "manual":
						want = "human"
					case "child-toggle":
						want = "yolo"
					}
					if origin != want {
						t.Errorf("authorization origin %q want %q", origin, want)
					}
					effects++
					return tools.ToolResult{Content: `{"request_id":"exact","state":"committed"}`}, nil
				}
				ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
				defer cancel()
				responses := make(chan conversation.BlockResponse, 1)
				call := provider.ToolCall{ID: "call", InternalID: "internal", Function: provider.FunctionCall{Name: "crude_control", Arguments: `{"command":"terminal.operation","arguments":{"id":"terminal-1"}}`}}
				results := a.executeToolCalls(ctx, []provider.ToolCall{call}, func(event AgentEvent) {
					if event.Type != "blocking" {
						return
					}
					blocks++
					if mode == "child-toggle" {
						a.Yolo = true
						return
					}
					data := event.Data.(map[string]string)
					if data["operation"] == "Read" || data["risk"] != wantRisk.String() {
						t.Errorf("wrong prompt: %v", data)
					}
					if mode == "cancel" {
						cancel()
						return
					}
					value := "allow"
					if mode == "deny" {
						value = "deny"
					}
					responses <- conversation.BlockResponse{RequestID: "internal", Value: value, Outcome: conversation.BlockAnswered}
				}, responses, 1)
				result := <-results
				denied := mode == "deny" || mode == "cancel"
				if denied && (effects != 0 || calls != 1 || !result.toolError) || !denied && (effects != 1 || calls != 2 || result.toolError) {
					t.Fatalf("calls=%d effects=%d result=%+v", calls, effects, result)
				}
				if (mode == "yolo" || mode == "reviewer") && blocks != 0 {
					t.Fatal("unnecessary human prompt")
				}
				if mode == "child-toggle" && blocks != 1 {
					t.Fatal("expected one pending request before the mode changed")
				}
			})
		}
	}
}
