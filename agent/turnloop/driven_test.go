package turnloop

import (
	"context"
	"errors"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"crude/agent/provider"
	"crude/agent/tools"
)

// scriptedDriver runs a script as the client of a driven agent.
type scriptedDriver struct {
	turns  atomic.Int32
	script func(ctx context.Context, turn *ExternalTurn)
}

func (d *scriptedDriver) RunTurn(ctx context.Context, turn *ExternalTurn) (ExternalStop, error) {
	d.turns.Add(1)
	if d.script != nil {
		d.script(ctx, turn)
	}
	return ExternalEndTurn, nil
}

func installDriver(t *testing.T, driver ExternalRunner) {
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
	var offered []provider.ToolDef
	var reply ExternalReply
	installDriver(t, &scriptedDriver{script: func(ctx context.Context, turn *ExternalTurn) {
		if turn.SessionID != "session-1" || turn.Agent.Model != "gemini" || turn.Agent.Provider.AccountID != "mcp-account" {
			t.Errorf("turn = %+v", turn)
		}
		offered = turn.Tools()
		reply = turn.CallTool(ctx, nil, "read_file", `{"path":"notes.txt"}`)
		turn.Text("", "Gemini disconnected.")
	}})
	a := drivenTestAgent(t)
	var ran []string
	a.ToolFn = func(_ context.Context, tool string, params map[string]any) (tools.ToolResult, error) {
		ran = append(ran, tool+":"+params["path"].(string))
		return tools.ToolResult{Content: "hello from notes"}, nil
	}
	var tokens []string
	calls := 0
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	messages := a.Run(ctx, []provider.ChatMessage{provider.NewTextMessage("user", "Gemini connected over MCP.")}, "system", func(event AgentEvent) {
		switch event.Type {
		case "tool_call":
			calls++
		case "stream_token":
			if text, ok := event.Data.(string); ok {
				tokens = append(tokens, text)
			}
		}
	}, nil, "session-1", nil)

	if len(ran) != 1 || ran[0] != "read_file:notes.txt" || calls == 0 {
		t.Fatalf("the client's call did not run through the agent's tools: %v, %d rows", ran, calls)
	}
	if len(offered) != 1 || offered[0].Function.Name != "read_file" {
		t.Fatalf("the client did not get the agent's own tools: %+v", offered)
	}
	if len(reply.Parts) != 1 || !strings.Contains(reply.Parts[0].Text, "hello from notes") || reply.Failed {
		t.Fatalf("the client got %+v", reply)
	}
	last := messages[len(messages)-1]
	if last.Role != "assistant" || last.ContentString() != "Gemini disconnected." {
		t.Fatalf("the turn did not end with the client's text: %+v", last)
	}
	if !strings.Contains(strings.Join(tokens, ""), "Gemini disconnected.") {
		t.Fatalf("the person did not see the final text: %q", tokens)
	}
}

// When the person chooses another model, the turn that waits for the app ends,
// and what the person wrote goes to the new model.
func TestDrivenTurnEndsWhenThePersonChoosesAnotherModel(t *testing.T) {
	waiting := make(chan struct{})
	installDriver(t, &scriptedDriver{script: func(ctx context.Context, turn *ExternalTurn) {
		changed := turn.RouteChanged()
		close(waiting)
		select {
		case <-changed:
		case <-ctx.Done():
			t.Error("the turn did not hear of the new model")
		}
	}})
	a := drivenTestAgent(t)
	route := make(chan struct{})
	moved := false
	a.RequestBoundary = func() bool {
		a.RetryRouteChanged = route
		select {
		case <-route:
			if moved {
				return false
			}
			moved = true
			a.Provider = &provider.Provider{Name: "Other", BaseURL: "https://example.com/v1"}
			return true
		default:
			return false
		}
	}
	go func() {
		<-waiting
		close(route)
	}()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	reason := ""
	a.Run(ctx, []provider.ChatMessage{provider.NewTextMessage("user", "hello")}, "system", func(event AgentEvent) {
		if data, ok := event.Data.(map[string]any); ok && event.Type == "done" {
			reason, _ = data["reason"].(string)
		}
	}, nil, "session-1", nil)
	if reason != "completed" || !moved {
		t.Fatalf("the turn ended with %q, moved %v", reason, moved)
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
	if turns := driver.turns.Load(); turns != 0 {
		t.Fatalf("a background job gave %d turns to the client", turns)
	}
}

func TestDrivenSubagentStopsForThePerson(t *testing.T) {
	driver := &scriptedDriver{}
	installDriver(t, driver)
	a := drivenTestAgent(t)
	a.Depth = 1
	_, err := a.completeDriven(nil, nil, nil, completionRequestOptions{})
	if !errors.Is(err, provider.ErrExternalAgent) {
		t.Fatalf("outside a run: %v", err)
	}
	a.runSessionID = "session-1"
	_, err = a.completeDriven(nil, nil, nil, completionRequestOptions{})
	if err == nil || !provider.Permanent(err) || !strings.Contains(err.Error(), "main agent") {
		t.Fatalf("subagent step error = %v", err)
	}
	if a.externalRunner() != nil {
		t.Fatal("a subagent gives its turn to the client")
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
