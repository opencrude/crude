package turnloop

import (
	"encoding/json"
	"testing"

	"crude/agent/provider"
)

func TestContextMeterPrefersProviderBaselineOverReplayWrappers(t *testing.T) {
	messages := []provider.ChatMessage{provider.NewTextMessage("system", "base")}
	requestMessages := len(messages)
	response := provider.NewTextMessage("assistant", "answer")
	response.ReasoningContent = "reasoning"
	for range 4000 {
		response.ProviderItems = append(response.ProviderItems, provider.Item{
			Standard: "openai", Type: "openai.reasoning_detail",
			Data: json.RawMessage(`{"type":"reasoning.text","text":"word","index":0}`),
		})
	}
	messages = append(messages, response, provider.NewTextMessage("tool", "small result"))

	var meter contextMeter
	meter.observe(117_532, 38_727, requestMessages)
	got := meter.projected(messages, nil, "deepseek")
	if got < 156_000 || got > 157_000 {
		t.Fatalf("projected context = %d, want provider baseline plus semantic delta", got)
	}
}

func TestContextMeterFallsBackToSemanticRequestEstimate(t *testing.T) {
	messages := []provider.ChatMessage{
		provider.NewTextMessage("system", "12345678"),
		provider.NewTextMessage("user", "12345678"),
	}
	tools := []provider.ToolDef{{Function: provider.FunctionDef{
		Name: "tool", Description: "1234", Parameters: json.RawMessage(`{"type":"object"}`),
	}}}
	var meter contextMeter
	if got, want := meter.projected(messages, tools, "model"), estimateCanonicalRequest(messages, tools, "model"); got != want {
		t.Fatalf("projected = %d, want %d", got, want)
	}
}

func TestContextMeterProjectsChangedToolSchemasWithoutDoubleCounting(t *testing.T) {
	messages := []provider.ChatMessage{provider.NewTextMessage("system", "instructions"), provider.NewTextMessage("user", "request")}
	oldTools := []provider.ToolDef{{Function: provider.FunctionDef{Name: "old", Description: "small schema"}}}
	newTools := append(append([]provider.ToolDef(nil), oldTools...), provider.ToolDef{Function: provider.FunctionDef{Name: "new", Description: "large new schema", Parameters: json.RawMessage(`{"type":"object","required":["path"]}`)}})
	var meter contextMeter
	meter.observe(10_000, 20, len(messages), estimateCanonicalRequest(messages[:1], oldTools, "model"))
	if got := meter.projected(messages, oldTools, "model"); got != 10_000 {
		t.Fatalf("unchanged overhead counted twice: %d", got)
	}
	want := 10_000 + estimateCanonicalRequest(nil, newTools[1:], "model")
	if got := meter.projected(messages, newTools, "model"); got != want {
		t.Fatalf("tool schema delta not projected: %d want %d", got, want)
	}
}

func TestContextRoomSharesAdmissionLimits(t *testing.T) {
	a := economicAgent(t, "room-model")
	a.MaxOutputTokens = 4096
	p := newCompactionPlanner(0)
	p.maxGrowth = 2300
	const window = 32768
	const hard = window - 4096 - 1638
	msgs := []provider.ChatMessage{provider.NewTextMessage("system", "system"), provider.NewTextMessage("user", "start")}
	for _, tc := range []struct {
		percent  int
		mode     string
		boundary int
	}{{60, "explicit", 19660}, {95, "explicit", hard - 2300}, {0, "adaptive", hard - 2300}, {CompactionOff, "off", 0}} {
		a.ContextCompactionPercent = tc.percent
		before := *p
		room := p.contextRoom(a, msgs, window, 18000, false)
		if room.Used != 18000 || room.Limit != window || room.InputLimit != hard || room.Policy != tc.mode || *p != before {
			t.Fatalf("room %+v", room)
		}
		if tc.boundary == 0 {
			if room.CompactAt != nil || room.Remaining != nil {
				t.Fatal("off gave a target")
			}
			continue
		}
		if room.CompactAt == nil || *room.CompactAt != tc.boundary || room.Remaining == nil || *room.Remaining != tc.boundary-18000 {
			t.Fatalf("boundary %+v", room)
		}
	}
	if r := p.contextRoom(a, msgs, 0, 18000, true); r.CompactAt != nil || r.Limit != 0 || !r.Estimated {
		t.Fatalf("invented capacity %+v", r)
	}
	a.ContextCompactionPercent = 60
	p.deferUntil(msgs, 21000)
	if r := p.contextRoom(a, msgs, window, 20400, false); r.CompactAt == nil || *r.CompactAt != 21000 || *r.Remaining != 600 {
		t.Fatal("missed deferral", r)
	}
}
