package turnloop

import (
	"strings"
	"sync/atomic"
	"testing"

	"crude/agent/provider"
	"crude/internal/providersim"
)

// A model that was busy with its task answered the request for the checkpoint
// with "Compaction request declined; I'm continuing with ticket 5 instead."
// Crude stored that sentence as the history, and the agent lost what it knew.
func TestARefusalIsNotACheckpoint(t *testing.T) {
	const refusal = "Compaction request declined; I'm continuing with ticket 5 instead."
	sections := map[string]string{"intent": "Close the desk", "work": "Ticket 4 passed", "state": "Receipt ash-6117", "continuation": "Repair ticket 5"}
	all := func() string {
		var b strings.Builder
		for _, name := range []string{"intent", "work", "state", "continuation"} {
			b.WriteString("<<<")
			b.WriteString(name)
			b.WriteString(">>>\n")
			b.WriteString(sections[name])
			b.WriteByte('\n')
		}
		return b.String()
	}
	for name, test := range map[string]struct {
		answer   func(request string, n int32) string
		requests int32
		fails    bool
	}{
		"writes it when asked again": {requests: 2, answer: func(request string, n int32) string {
			if n == 1 {
				return refusal
			}
			if !strings.Contains(request, "An earlier reply to this request had no checkpoint in it") {
				t.Error("the second request does not say what was wrong")
			}
			return all()
		}},
		"writes one section at a time": {requests: 6, answer: func(request string, n int32) string {
			for section, text := range sections {
				if strings.Contains(request, "alone on its line: <<<"+section+">>>") {
					return "<<<" + section + ">>>\n" + text
				}
			}
			return refusal
		}},
		"never writes it": {fails: true, answer: func(string, int32) string { return refusal }},
	} {
		t.Run(name, func(t *testing.T) {
			var requests atomic.Int32
			sim := providersim.New(t)
			sim.Respond(func(r providersim.Request) providersim.Turn {
				return providersim.Text(test.answer(conversationText(r.Conversation), requests.Add(1)))
			})
			p := provider.FromPreset("openai-chat", "key", sim.BaseURL(providersim.Chat))
			p.Model = "writer"
			p.SetContextWindow(100_000)
			a := NewAgent(p, p.Model, nil)
			a.WorkDir = t.TempDir()
			source := []provider.ChatMessage{
				provider.NewTextMessage("system", "system"),
				provider.NewTextMessage("user", "Repair ten modules."),
				provider.NewTextMessage("assistant", strings.Repeat("Ticket 4 passed. Receipt: ash-6117. ", 400)),
				provider.NewTextMessage("user", "Go on."),
			}
			result, err := a.Compact(t.Context(), source, "", func(AgentEvent) {})
			if test.fails {
				if err == nil || len(result.Messages) != 0 {
					t.Fatalf("a refusal became a checkpoint: %v %d messages", err, len(result.Messages))
				}
				if n := requests.Load(); n > 10 {
					t.Errorf("asked %d times", n)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			text := result.Messages[0].ContentString()
			for _, want := range sections {
				if !strings.Contains(text, want) {
					t.Errorf("the checkpoint has no %q", want)
				}
			}
			if strings.Contains(text, "declined") || strings.Contains(text, "&lt;&lt;&lt;") {
				t.Errorf("the checkpoint holds the refusal or a marker:\n%s", text)
			}
			if got := requests.Load(); got != test.requests {
				t.Errorf("%d requests, want %d", got, test.requests)
			}
		})
	}
}
