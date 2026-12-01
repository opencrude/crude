package provider

import (
	"encoding/json"
	"testing"
)

// The tier a provider reports having served must reach accounting: Fast mode
// bills above the standard rate and can be silently downgraded to "default".
func TestChatStreamReportsServedServiceTier(t *testing.T) {
	decoder := &openAIChatStreamDecoder{}
	update, err := decoder.Decode(StreamEvent{Data: []byte(`{"id":"x","service_tier":"default","choices":[],"usage":{"prompt_tokens":10,"completion_tokens":2}}`)})
	if err != nil {
		t.Fatal(err)
	}
	if update.Usage == nil || update.Usage.ServiceTier != "default" {
		t.Fatalf("served tier lost: %+v", update.Usage)
	}
}

func TestResponsesReportsServedServiceTier(t *testing.T) {
	response := openAIResponse{ID: "resp", Status: "completed", ServiceTier: "priority", Usage: &openAIResponsesUsage{InputTokens: 10, OutputTokens: 2}}
	chat, err := response.toChatResponse()
	if err != nil {
		t.Fatal(err)
	}
	if chat.ServiceTier != "priority" {
		t.Fatalf("served tier lost: %q", chat.ServiceTier)
	}
}

func TestDispatchRateNeverUnderstatesPremiumTiers(t *testing.T) {
	SetModelPrice("tier-test-model", ModelPrice{InputPricePerToken: 1e-6, OutputPricePerToken: 2e-6})
	fast := &Provider{}
	fast.SetProtocolSettings(&ProtocolSettings{ServiceTier: "fast"})
	if _, known, source := fast.DispatchRate("tier-test-model").Cost(1, 1, 0, 0, ""); known || source == "catalog" {
		t.Fatalf("fast request priced at the standard rate: known=%t source=%q", known, source)
	}
	if _, known, _ := fast.DispatchRate("tier-test-model").Cost(1, 1, 0, 0, "default"); !known {
		t.Fatal("a fast request served at the default tier is billed at the standard rate")
	}
	standard := &Provider{}
	if _, known, _ := standard.DispatchRate("tier-test-model").Cost(1, 1, 0, 0, ""); !known {
		t.Fatal("standard request lost its catalog price")
	}
	if _, known, _ := standard.DispatchRate("tier-test-model").Cost(1, 1, 0, 0, "priority"); known {
		t.Fatal("a request the provider reports as priority must not use the standard price")
	}
}

func TestRoleServiceTierMapsToOfferedProtocolTiers(t *testing.T) {
	openai := FromPreset("openai-chat", "key", "")
	openai.SetServiceTier("fast")
	if settings := openai.ProtocolSettings(); settings == nil || settings.ServiceTier != "fast" {
		t.Fatalf("openai fast tier=%+v", settings)
	}
	openai.SetServiceTier("standard")
	if openai.ProtocolSettings().ServiceTier != "default" {
		t.Fatalf("openai standard tier=%q", openai.ProtocolSettings().ServiceTier)
	}
	anthropic := FromPreset("anthropic", "key", "")
	before := anthropic.ProtocolSettings()
	anthropic.SetServiceTier("flex")
	if after := anthropic.ProtocolSettings(); (before == nil) != (after == nil) || after != nil && after.ServiceTier != before.ServiceTier {
		t.Fatalf("unsupported tier changed the account setting: %+v -> %+v", before, after)
	}
	anthropic.SetServiceTier("standard")
	if anthropic.ProtocolSettings() == nil || anthropic.ProtocolSettings().ServiceTier != "standard_only" {
		t.Fatalf("anthropic standard tier=%+v", anthropic.ProtocolSettings())
	}
	anthropic.SetServiceTier("bogus")
	if anthropic.ProtocolSettings().ServiceTier != "standard_only" {
		t.Fatal("unknown tier changed the setting")
	}
}

// Anthropic reports fast mode as usage.speed; it must reach pricing so a fast
// request is never billed at the standard rate.
func TestAnthropicReportsServedSpeed(t *testing.T) {
	decoder := &anthropicStreamDecoder{blocks: map[int]*anthropicStreamBlock{}}
	update, err := decoder.Decode(StreamEvent{Data: []byte(`{"type":"message_start","message":{"id":"m","type":"message","role":"assistant","model":"claude-opus-5-5","content":[],"usage":{"input_tokens":5,"output_tokens":1,"service_tier":"standard","speed":"fast"}}}`)})
	if err != nil || update.Usage == nil || update.Usage.ServiceTier != "fast" {
		t.Fatalf("served speed lost: %+v %v", update.Usage, err)
	}
	var response anthropicResponse
	if err := json.Unmarshal([]byte(`{"id":"m","type":"message","role":"assistant","model":"claude-opus-5-5","content":[{"type":"text","text":"ok"}],"stop_reason":"end_turn","usage":{"input_tokens":5,"output_tokens":1,"service_tier":"standard","speed":"standard"}}`), &response); err != nil {
		t.Fatal(err)
	}
	if chat, err := response.toChatResponse(); err != nil || chat.ServiceTier != "standard" {
		t.Fatalf("served tier = %+v %v", chat, err)
	}
}
