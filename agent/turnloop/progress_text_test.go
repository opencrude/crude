package turnloop

import (
	"context"
	"strings"
	"sync"
	"testing"
	"time"

	"crude/agent/provider"
	"crude/agent/tools"
	"crude/internal/providersim"
)

// Progress is ordinary text beside the tool calls of a step, as in Codex
// preambles: the user sees it while the slow tool still runs, and it costs no
// model request of its own. No tool exists only to talk to the user.
func TestProgressTextBesideToolCallsCostsNoExtraRequest(t *testing.T) {
	server := providersim.New(t)
	server.Script(
		providersim.Text("Checking tests.").WithTools(providersim.ToolCall{ID: "slow-1", Name: "read_file", Arguments: `{"path":"one.go"}`}),
		providersim.Text("Final result."),
	)
	p := provider.FromPreset("openai-chat", "key", server.BaseURL(providersim.Chat))
	p.Model = "test-model"
	a := newTestAgent(t, p, p.Model)
	started, release := make(chan struct{}), make(chan struct{})
	a.ToolFn = func(_ context.Context, name string, _ map[string]any) (tools.ToolResult, error) {
		close(started)
		<-release
		return tools.ToolResult{Content: "package one"}, nil
	}
	var mu sync.Mutex
	var streamed strings.Builder
	finished := make(chan []provider.ChatMessage, 1)
	go func() {
		finished <- a.Run(context.Background(), nil, "system", func(evt AgentEvent) {
			if token, ok := evt.Data.(string); ok && evt.Type == "stream_token" {
				mu.Lock()
				streamed.WriteString(token)
				mu.Unlock()
			}
		}, nil, "", nil)
	}()
	select {
	case <-started:
	case <-time.After(5 * time.Second):
		t.Fatal("the tool did not start")
	}
	mu.Lock()
	shown := streamed.String()
	mu.Unlock()
	if !strings.Contains(shown, "Checking tests.") {
		t.Fatalf("progress text was not shown while the tool ran: %q", shown)
	}
	close(release)
	<-finished
	requests := server.Requests()
	if len(requests) != 2 {
		t.Fatalf("progress cost an extra model request: %d requests, want 2", len(requests))
	}
	for _, tool := range requests[0].Tools {
		if tool.Name == "reply" {
			t.Fatal("the model is still offered a tool only for talking to the user")
		}
	}
}

// A final answer with nothing left to do ends the run at once. No runtime
// notice may ask the model to answer a second time.
func TestFinalAnswerEndsTheRunWithOneRequest(t *testing.T) {
	server := providersim.New(t)
	server.Script(providersim.Text("All done."), providersim.Text("All done, again."))
	p := provider.FromPreset("openai-chat", "key", server.BaseURL(providersim.Chat))
	p.Model = "test-model"
	a := newTestAgent(t, p, p.Model)
	a.Run(context.Background(), nil, "system", func(AgentEvent) {}, nil, "", nil)
	if got := len(server.Requests()); got != 1 {
		t.Fatalf("a final answer took %d model requests, want 1", got)
	}
}
