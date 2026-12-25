package turnloop

import (
	"context"
	"slices"
	"strings"
	"sync"
	"testing"

	"crude/agent/provider"
	"crude/agent/tools"
	"crude/internal/providersim"
	"crude/types/setting"
)

const hidingModel = "claude-opus-5-6"

func toolNames(defs []tools.ToolDef) []string {
	var names []string
	for _, def := range defs {
		names = append(names, def.Function.Name)
	}
	return names
}

// The tool goes only to models that hide the text beside their tool calls.
// The other models answered twice when they had it.
func TestReplyIsOfferedOnlyWhereTextIsHidden(t *testing.T) {
	for _, test := range []struct {
		name, model     string
		allowed, denied []string
		category        string
		choice          string
		want            bool
	}{
		{name: "hides", model: hidingModel, want: true},
		{name: "the user turned it off", model: hidingModel, choice: setting.WorkMessagesOff},
		{name: "a new model that Crude does not know", model: "new-model", choice: setting.WorkMessagesOn, want: true},
		{name: "on for GPT", model: "gpt-6-luna", choice: setting.WorkMessagesOn, want: true},
		{name: "on for an agent program", model: "", choice: setting.WorkMessagesOn, want: true},
		{name: "a deny wins", model: hidingModel, choice: setting.WorkMessagesOn, denied: []string{"reply"}},
		{name: "an allow-list keeps the channel", model: hidingModel, allowed: []string{"read_file"}, want: true},
		{name: "researcher", model: hidingModel, category: CatResearcher, want: true},
		{name: "denied", model: hidingModel, denied: []string{"reply"}},
		{name: "older Claude", model: "claude-opus-5"},
		{name: "Haiku", model: "claude-haiku-5-5"},
		{name: "GPT", model: "gpt-6-luna"},
		{name: "agent program", model: ""},
	} {
		t.Run(test.name, func(t *testing.T) {
			defs := FilterToolsForModel(tools.AgentTools, test.allowed, test.denied, test.category, false, test.model)
			defs = WithReply(defs, test.choice, test.model, test.denied)
			if got := slices.Contains(toolNames(defs), "reply"); got != test.want {
				t.Fatalf("reply offered = %t, want %t", got, test.want)
			}
		})
	}
}

// The user reads a reply while its text still arrives and before a slow tool
// ends. A run that ends without more text adds no "Done." after it.
func TestReplyStreamsBesideASlowTool(t *testing.T) {
	server := providersim.New(t)
	server.Script(
		providersim.Turn{}.WithToolArgumentDeltas("talk", "reply", `{"content":"Yes, `, `the keys\nare `, `swapped."}`).
			WithToolArgumentDeltas("slow", "read_file", `{"path":"one.go"}`),
		providersim.Text(""),
	)
	p := provider.FromPreset("openai-chat", "key", server.BaseURL(providersim.Chat))
	p.Model = hidingModel
	a := newTestAgent(t, p, p.Model)
	a.FilteredTools = WithReply(FilterToolsForModel(tools.AgentTools, nil, nil, "", false, p.Model), "", p.Model, nil)
	var mu sync.Mutex
	var texts []string
	done := ""
	read := func() []string {
		mu.Lock()
		defer mu.Unlock()
		return slices.Clone(texts)
	}
	var whileRunning []string
	a.ToolFn = func(_ context.Context, name string, _ map[string]any) (tools.ToolResult, error) {
		if name != "read_file" {
			t.Errorf("%s ran as an ordinary tool", name)
		}
		whileRunning = read()
		return tools.ToolResult{Content: "package one"}, nil
	}
	a.Run(t.Context(), nil, "system", func(evt AgentEvent) {
		data, _ := evt.Data.(map[string]any)
		mu.Lock()
		defer mu.Unlock()
		if evt.Type == "tool_call_streaming" && data["name"] == "reply" {
			if text, _ := data["content"].(string); text != "" {
				texts = append(texts, text)
			}
		}
		if evt.Type == "done" {
			done, _ = data["content"].(string)
		}
	}, nil, "", nil)
	want := "Yes, the keys\nare swapped."
	if len(whileRunning) == 0 || whileRunning[len(whileRunning)-1] != want {
		t.Fatalf("text shown while the tool ran = %q, want %q", whileRunning, want)
	}
	for _, text := range whileRunning {
		if !strings.HasPrefix(want, text) {
			t.Fatalf("partial text %q is not the start of the message", text)
		}
	}
	if len(whileRunning) < 2 {
		t.Fatalf("the message did not grow while it arrived: %q", whileRunning)
	}
	if done != "" {
		t.Fatalf("the run added %q after the reply", done)
	}
}
