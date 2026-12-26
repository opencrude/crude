package voice

import (
	"errors"
	"testing"
	"time"

	"crude/agent/provider"
	"crude/types/setting"
)

func TestChooseConversationFollowsThePersonsChoices(t *testing.T) {
	now := time.Date(2026, 12, 26, 0, 0, 0, 0, time.UTC)
	groq := provider.Account{ID: "groq", ProviderID: "custom", Label: "Groq", Connection: provider.Template{ProviderURL: "https://api.groq.com/openai/v1"}}
	openai := provider.Account{ID: "openai", ProviderID: "openai", Label: "OpenAI"}
	// Groq transcribes and speaks but has no live model: Automatic relays.
	plan, err := ChooseConversation(setting.Voice{}, map[string]provider.Account{"groq": groq}, "", now)
	if err != nil || plan.Realtime != nil || plan.Transcription == nil || plan.Speech == nil {
		t.Fatalf("Groq alone: %+v, %v", plan, err)
	}
	// The agent's account comes first when it has a live model.
	plan, err = ChooseConversation(setting.Voice{}, map[string]provider.Account{"groq": groq, "openai": openai}, "openai", now)
	if err != nil || plan.Realtime == nil || plan.Realtime.AccountID != "openai" {
		t.Fatalf("with OpenAI: %+v, %v", plan, err)
	}
	// A chosen account that is gone is an error, not a silent relay.
	_, err = ChooseConversation(setting.Voice{Conversation: setting.VoiceRoute{AccountID: "gone"}}, map[string]provider.Account{"groq": groq}, "", now)
	if err == nil {
		t.Fatal("a removed conversation account did not fail")
	}
	// Relay never uses the live model.
	plan, err = ChooseConversation(setting.Voice{Engine: setting.VoiceEngineRelay}, map[string]provider.Account{"openai": openai}, "", now)
	if err != nil || plan.Realtime != nil || plan.Transcription == nil {
		t.Fatalf("relay: %+v, %v", plan, err)
	}
	// Nothing that transcribes: the error names what is missing.
	_, err = ChooseConversation(setting.Voice{}, map[string]provider.Account{}, "", now)
	var missing *MissingError
	if !errors.As(err, &missing) {
		t.Fatalf("no accounts: %v", err)
	}
}
