package app

import (
	"context"
	"errors"
	"os"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"crude/agent/provider"
	"crude/agent/tools"
	"crude/agent/turnloop"
	"crude/internal/logger"
)

func TestLivePersistentCatalog(t *testing.T) {
	if os.Getenv("CRUDE_LIVE_PERSISTENT") != "1" {
		t.Skip("requires an explicit live test")
	}
	p := liveMediaProvider(t)
	if p.ProtocolID() != "codex" || p.BaseURL != provider.DefaultTemplates()["chatgpt"].ProviderURL {
		t.Fatal("select the official Codex account")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 40*time.Second)
	defer cancel()
	c, err := p.Client()
	if err != nil {
		t.Fatal("cannot create client")
	}
	models, err := c.ListModels(ctx)
	if err != nil {
		t.Fatalf("cannot read account catalog: %T", err)
	}
	supported := false
	for _, m := range models {
		if m.Persistent {
			t.Log("Persistent:", m.ID)
			supported = supported || m.ID == p.Model
		}
	}
	if !supported {
		t.Fatalf("the selected model does not advertise persistent reasoning (%d models)", len(models))
	}
}

// TestLivePersistentTurn is opt-in. The model gets only a synthetic task and
// one timer, never workspace files, prompts, other tools or account details.
func TestLivePersistentTurn(t *testing.T) {
	if os.Getenv("CRUDE_LIVE_PERSISTENT") != "1" {
		t.Skip("requires an explicit live test")
	}
	p := liveMediaProvider(t)
	if p.ProtocolID() != "codex" || p.BaseURL != provider.DefaultTemplates()["chatgpt"].ProviderURL {
		t.Fatal("select the official Codex account")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 90*time.Second)
	defer cancel()
	c, err := p.Client()
	if err != nil {
		t.Fatal("cannot create client")
	}
	models, err := c.ListModels(ctx)
	if err != nil || !slices.ContainsFunc(models, func(m provider.ModelInfo) bool { return m.ID == p.Model && m.Persistent }) {
		t.Fatal("Persistent not listed for this model")
	}
	p.SetThinkingEffort(provider.PersistentEffort)
	lg, err := logger.New(logger.Options{HomeDir: t.TempDir(), SessionID: "persistent-test"})
	if err != nil {
		t.Fatal(err)
	}
	defer lg.Close()
	a := turnloop.NewAgent(p, p.Model, lg)
	a.MaxRetries = 1
	a.FilteredTools = turnloop.FilterToolsForModel(tools.AgentTools, []string{"wait"}, nil, "", false, p.Model)
	var calls atomic.Int32
	a.ToolFn = func(ctx context.Context, name string, params map[string]any) (tools.ToolResult, error) {
		if name != "wait" || calls.Add(1) != 1 || tools.FloatArgAny(params, "seconds", 0) != 1 {
			cancel()
			return tools.ToolResult{}, errors.New("only one one-second timer is allowed")
		}
		select {
		case <-ctx.Done():
			return tools.ToolResult{}, ctx.Err()
		case <-time.After(time.Second):
			return tools.ToolResult{Content: "The timer finished. Receipt: indigo-37"}, nil
		}
	}
	result := a.Run(ctx, []provider.ChatMessage{provider.NewTextMessage("user", "Run the wait tool once for exactly 1 second. Then respond with only the receipt in its result.")}, "Complete the timer check. Use only the provided timer.", func(turnloop.AgentEvent) {}, nil, "persistent-test", nil)
	var answer string
	for _, m := range result {
		if m.Role == "assistant" {
			answer = m.ContentString()
		}
	}
	if calls.Load() != 1 || !strings.Contains(answer, "indigo-37") {
		t.Fatalf("timer calls=%d, receipt missing, context=%v", calls.Load(), ctx.Err())
	}
}
