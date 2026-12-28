package turnloop

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"testing"

	"crude/agent/provider"
	"crude/agent/tools"
	"crude/internal/providersim"
)

// A gateway in front of DeepSeek took previous_response_id, answered with
// success and passed on only the newest tool result. The model then read that
// result as the person's message, told them that they had asked nothing and
// went off on its own. No reply made without the conversation can be used.
func TestGatewayThatDropsTheConversation(t *testing.T) {
	const request = "Find the stealth session and continue it."
	for _, keeps := range []bool{false, true} {
		for _, reports := range []bool{true, false} {
			t.Run(fmt.Sprintf("keeps=%v/reports=%v", keeps, reports), func(t *testing.T) {
				server := providersim.New(t)
				const rounds = 6
				server.Respond(func(r providersim.Request) providersim.Turn {
					lost := r.PreviousResponseID != "" && !keeps
					var turn providersim.Turn
					switch {
					case lost:
						turn = simChainCall("confused", "You did not ask a question.")
					case r.Index < rounds:
						turn = simChainCall(fmt.Sprintf("file-%d", r.Index), "Next file.")
					default:
						turn = providersim.Text("Finished.")
					}
					if !reports {
						return turn.WithoutUsage()
					}
					read := len(conversationText(r.Effective))
					if lost {
						read = len(r.Raw)
					}
					return turn.WithUsage(providersim.Usage{Input: 200 + read/4, Output: 20})
				})
				p := provider.FromPreset("openai", "key", server.BaseURL(providersim.Responses))
				p.Model, p.AccountID = "deepseek-behind-a-gateway", t.TempDir()
				a := newTestAgent(t, p, p.Model)
				a.FilteredTools = FilterTools(tools.AgentTools, []string{"read_file"}, nil, "", false)
				var ran []string
				a.ToolFn = func(_ context.Context, _ string, input map[string]any) (tools.ToolResult, error) {
					ran = append(ran, fmt.Sprint(input["path"]))
					return tools.ToolResult{Content: "file body"}, nil
				}
				shown := ""
				archive := a.Run(t.Context(), []provider.ChatMessage{provider.NewTextMessage("user", request+strings.Repeat(" Background.", 4000))}, "system",
					func(e AgentEvent) { shown += fmt.Sprint(e.Data) }, nil, "", nil)

				if strings.Contains(shown, "did not ask") || strings.Contains(strings.Join(ran, ","), "confused") {
					t.Fatalf("a reply without the conversation reached the person or a tool: tools=%v", ran)
				}
				if got := archive[len(archive)-1].ContentString(); got != "Finished." || len(ran) < rounds-2 {
					t.Fatalf("the task did not finish: %q after %v", got, ran)
				}
				deltas := 0
				for _, r := range server.Requests() {
					if r.PreviousResponseID != "" {
						deltas++
					} else if !strings.Contains(string(r.Raw), request) {
						t.Fatal("a request without a stored prefix has no conversation")
					}
				}
				switch {
				case !reports && deltas != 0:
					t.Errorf("sent %d deltas to a service that reports nothing to check", deltas)
				case reports && !keeps && deltas != 1:
					t.Errorf("sent %d deltas; one is enough to learn", deltas)
				case reports && keeps && deltas < rounds-2:
					t.Errorf("a service that keeps the conversation got only %d deltas", deltas)
				}
			})
		}
	}
}

// The gateway kept conversations before and stops. One reply can be wrong; the
// request after it must be whole again.
func TestGatewayThatStartsToDropTheConversation(t *testing.T) {
	const request = "Find the stealth session."
	server := providersim.New(t)
	server.Respond(func(r providersim.Request) providersim.Turn {
		read := len(conversationText(r.Effective))
		if r.PreviousResponseID != "" && r.Index >= 4 {
			read = len(r.Raw)
		}
		turn := simChainCall(fmt.Sprintf("file-%d", r.Index), "Next file.")
		if r.Index == 6 {
			turn = providersim.Text("Finished.")
		}
		return turn.WithUsage(providersim.Usage{Input: 200 + read/4, Output: 20})
	})
	p := provider.FromPreset("openai", "key", server.BaseURL(providersim.Responses))
	p.Model, p.AccountID = "gateway-that-changes", t.TempDir()
	a := newTestAgent(t, p, p.Model)
	a.FilteredTools = FilterTools(tools.AgentTools, []string{"read_file"}, nil, "", false)
	a.ToolFn = func(context.Context, string, map[string]any) (tools.ToolResult, error) {
		return tools.ToolResult{Content: "file body"}, nil
	}
	a.Run(t.Context(), []provider.ChatMessage{provider.NewTextMessage("user", request+strings.Repeat(" Background.", 4000))}, "system", func(AgentEvent) {}, nil, "", nil)
	var deltas []bool
	for _, r := range server.Requests() {
		deltas = append(deltas, r.PreviousResponseID != "")
	}
	if want := []bool{false, true, true, true, false, false}; !slices.Equal(deltas, want) {
		t.Fatalf("deltas %v, want %v", deltas, want)
	}
}

func simChainCall(path, text string) providersim.Turn {
	turn := providersim.CallTools(providersim.ToolCall{ID: "call-" + path, Name: "read_file", Arguments: fmt.Sprintf(`{"path":%q}`, path)})
	turn.Text = text
	return turn
}
