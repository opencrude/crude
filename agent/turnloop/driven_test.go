package turnloop

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"crude/agent/provider"
	"crude/agent/tools"
)

// scriptedDriver answers each step with the next reply and keeps what the
// turn loop gave it.
type scriptedDriver struct {
	mu      sync.Mutex
	replies []DrivenReply
	steps   []DrivenStep
}

func (d *scriptedDriver) Step(_ context.Context, step *DrivenStep) (DrivenReply, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.steps = append(d.steps, *step)
	if len(d.replies) == 0 {
		return DrivenReply{Text: "done"}, nil
	}
	reply := d.replies[0]
	d.replies = d.replies[1:]
	return reply, nil
}

func installDriver(t *testing.T, driver Driver) {
	t.Helper()
	SetDriver(driver)
	t.Cleanup(func() { SetDriver(nil) })
}

func drivenTestAgent(t *testing.T) *Agent {
	t.Helper()
	p := provider.FromPreset(provider.DrivenTemplateID, "access-key-access-key", "")
	if !p.IsDriven() || p.HasModelAPI() {
		t.Fatalf("the MCP client template is not driven: %+v", p)
	}
	p.AccountID, p.Model = "mcp-account", "gemini"
	a := newTestAgent(t, p, p.Model)
	for _, def := range tools.AgentTools {
		if def.Function.Name == "read_file" {
			a.FilteredTools = []tools.ToolDef{def}
		}
	}
	if len(a.FilteredTools) != 1 {
		t.Fatal("read_file is not an agent tool")
	}
	return a
}

func TestDrivenAgentRunsClientToolCallsInItsOwnTurn(t *testing.T) {
	driver := &scriptedDriver{replies: []DrivenReply{
		{ToolCalls: []provider.ToolCall{{ID: "mcp_1", Type: "function", Function: provider.FunctionCall{Name: "read_file", Arguments: `{"path":"notes.txt"}`}}}},
		{Text: "Gemini disconnected."},
	}}
	installDriver(t, driver)
	a := drivenTestAgent(t)
	var ran []string
	a.ToolFn = func(_ context.Context, tool string, params map[string]any) (tools.ToolResult, error) {
		ran = append(ran, tool+":"+params["path"].(string))
		return tools.ToolResult{Content: "hello from notes"}, nil
	}
	var toolEvents, tokens []string
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	messages := a.Run(ctx, []provider.ChatMessage{provider.NewTextMessage("user", "Gemini connected over MCP.")}, "system", func(event AgentEvent) {
		switch event.Type {
		case "tool_call":
			toolEvents = append(toolEvents, event.Type)
		case "stream_token":
			if text, ok := event.Data.(string); ok {
				tokens = append(tokens, text)
			}
		}
	}, nil, "session-1", nil)

	if len(ran) != 1 || ran[0] != "read_file:notes.txt" {
		t.Fatalf("the client's call did not run through the agent's tools: %v", ran)
	}
	driver.mu.Lock()
	steps := append([]DrivenStep(nil), driver.steps...)
	driver.mu.Unlock()
	if len(steps) != 2 {
		t.Fatalf("steps = %d, want 2", len(steps))
	}
	first := steps[0]
	if first.SessionID != "session-1" || first.Model != "gemini" || first.Provider.AccountID != "mcp-account" {
		t.Fatalf("first step = %+v", first)
	}
	if len(first.Tools) != 1 || first.Tools[0].Function.Name != "read_file" {
		t.Fatalf("the client did not get the agent's own tools: %+v", first.Tools)
	}
	var result string
	for _, message := range steps[1].Messages {
		if message.Role == "tool" && message.ToolCallID == "mcp_1" {
			result = message.ContentString()
		}
	}
	if !strings.Contains(result, "hello from notes") {
		t.Fatalf("the second step has no result of the call: %q", result)
	}
	last := messages[len(messages)-1]
	if last.Role != "assistant" || last.ContentString() != "Gemini disconnected." {
		t.Fatalf("the turn did not end with the client's text: %+v", last)
	}
	if !strings.Contains(strings.Join(tokens, ""), "Gemini disconnected.") {
		t.Fatalf("the person did not see the final text: %q", tokens)
	}
}

func TestDrivenProviderIsNotAModelAPIForBackgroundJobs(t *testing.T) {
	driver := &scriptedDriver{}
	installDriver(t, driver)
	p := provider.FromPreset(provider.DrivenTemplateID, "access-key-access-key", "")
	p.Model = "gemini"
	if _, err := CompleteText(context.Background(), p, p.Model, "system", "title this"); err == nil {
		t.Fatal("a background job reached the MCP client")
	}
	if _, err := p.Client(); err == nil {
		t.Fatal("an MCP client account built an HTTP client")
	}
	driver.mu.Lock()
	defer driver.mu.Unlock()
	if len(driver.steps) != 0 {
		t.Fatalf("background job gave %d steps to the client", len(driver.steps))
	}
}

func TestDrivenSubagentStopsForThePerson(t *testing.T) {
	driver := &scriptedDriver{}
	installDriver(t, driver)
	a := drivenTestAgent(t)
	a.Depth = 1
	_, err := a.completeDriven(t.Context(), nil, nil, nil, nil, nil, nil, completionRequestOptions{})
	if !errors.Is(err, provider.ErrExternalAgent) {
		t.Fatalf("outside a run: %v", err)
	}
	a.runSessionID = "session-1"
	_, err = a.completeDriven(t.Context(), nil, nil, nil, nil, nil, nil, completionRequestOptions{})
	if err == nil || !provider.Permanent(err) || !strings.Contains(err.Error(), "main agent") {
		t.Fatalf("subagent step error = %v", err)
	}
	if len(driver.steps) != 0 {
		t.Fatal("a subagent gave a step to the client")
	}
}

func TestDrivenSummaryNamesRequestsAndCalls(t *testing.T) {
	summary := drivenSummary([]provider.ChatMessage{
		{Role: "user", Origin: provider.OriginHuman, Content: provider.TextContent("fix the build")},
		{Role: "assistant", ToolCalls: []provider.ToolCall{{ID: "1", Function: provider.FunctionCall{Name: "execute_command", Arguments: `{"command":"go build ./..."}`}}}},
	})
	if !strings.Contains(summary, "fix the build") || !strings.Contains(summary, "go build ./...") {
		t.Fatalf("summary = %q", summary)
	}
}
