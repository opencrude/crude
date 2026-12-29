package voice

import (
	"errors"
	"slices"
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
	// ChatGPT's live model answers at every pause. Push to talk then relays,
	// unless the person chose live speech.
	chatgpt := map[string]provider.Account{"yek": {ID: "yek", ProviderID: "chatgpt", Label: "Yek"}}
	for _, c := range []struct {
		voice setting.Voice
		live  bool
	}{
		{setting.Voice{}, true},
		{setting.Voice{Turns: setting.VoiceTurnsPushToTalk}, false},
		{setting.Voice{Turns: setting.VoiceTurnsPushToTalk, Engine: setting.VoiceEngineRealtime}, true},
	} {
		plan, err = ChooseConversation(c.voice, chatgpt, "", now)
		if err != nil || (plan.Realtime != nil) != c.live || !c.live && (plan.Transcription == nil || plan.Speech == nil) {
			t.Errorf("ChatGPT with %+v: %+v, %v", c.voice, plan, err)
		}
	}
	// Nothing that transcribes: the error names what is missing.
	_, err = ChooseConversation(setting.Voice{}, map[string]provider.Account{}, "", now)
	if _, ok := errors.AsType[*MissingError](err); !ok {
		t.Fatalf("no accounts: %v", err)
	}
}

func TestVoiceExplicitCompatibleRoutes(t *testing.T) {
	a := provider.Account{ID: "custom", Connection: provider.Template{APIStandard: "openai", ProviderURL: "https://local.invalid/v1"}}
	accounts := map[string]provider.Account{a.ID: a}
	for _, kind := range Kinds {
		if len(Candidates(kind, accounts, time.Now())) != 0 {
			t.Fatal("unconfirmed endpoint chosen automatically")
		}
		choice, err := Choose(kind, setting.VoiceRoute{AccountID: a.ID, Model: "private-model"}, accounts, "", time.Now())
		if err != nil || choice.Model != "private-model" {
			t.Errorf("custom %s: %v", kind, err)
		}
	}
	for _, id := range []string{"google", "openrouter"} {
		c := client(t, id, "https://local.invalid/v1", Realtime)
		u, err := c.endpoint(c.service.Path, true)
		if err != nil || u.Host != "local.invalid" {
			t.Errorf("%s ignored the configured endpoint: %v %v", id, u, err)
		}
	}
}

func TestDuplexRouteUsesAutomaticRelayOnlyForPushToTalk(t *testing.T) {
	accounts := map[string]provider.Account{"router": {ID: "router", ProviderID: "openrouter"}}
	v := setting.Voice{Conversation: setting.VoiceRoute{AccountID: "router", Model: "google/gemini-live-duplex-1"}}
	live, err := ChooseConversation(v, accounts, "", time.Now())
	if err != nil || live.Realtime == nil || live.Realtime.Voice != "Kore" {
		t.Fatalf("hands-free: %+v, %v", live, err)
	}
	v.Turns = setting.VoiceTurnsPushToTalk
	relay, err := ChooseConversation(v, accounts, "", time.Now())
	if err != nil || relay.Realtime != nil || relay.Speech == nil || relay.Transcription == nil {
		t.Fatalf("push to talk: %+v, %v", relay, err)
	}
	c := client(t, "openrouter", "https://local.invalid/api/v1", Realtime)
	_, err = c.Converse(t.Context(), ConversationConfig{Model: v.Conversation.Model, Manual: true})
	if _, ok := errors.AsType[PlainError](err); !ok {
		t.Fatalf("manual call: %v", err)
	}
}

func TestConversationPlansGoFromLiveAudioToSeparateServices(t *testing.T) {
	accounts := map[string]provider.Account{
		"router": {ID: "router", ProviderID: "openrouter"},
		"xai":    {ID: "xai", ProviderID: "xai"},
	}
	ways := func(v setting.Voice) (out []string) {
		plans, err := ConversationPlans(v, accounts, "router", time.Now())
		if err != nil {
			t.Fatal(err)
		}
		for _, p := range plans {
			if p.Realtime != nil {
				out = append(out, "live "+p.Realtime.AccountID)
			} else {
				out = append(out, "separate "+p.Transcription.AccountID)
			}
		}
		return out
	}
	route := setting.VoiceRoute{AccountID: "router"}
	for _, c := range []struct {
		v    setting.Voice
		want []string
	}{
		{setting.Voice{}, []string{"live router", "live xai", "separate router"}},
		{setting.Voice{Conversation: route}, []string{"live router", "separate router"}},
		{setting.Voice{Engine: setting.VoiceEngineRealtime}, []string{"live router"}},
		{setting.Voice{Engine: setting.VoiceEngineRelay}, []string{"separate router"}},
	} {
		if got := ways(c.v); !slices.Equal(got, c.want) {
			t.Errorf("%+v: %q, want %q", c.v, got, c.want)
		}
	}
}

// A person heard a male voice from Maryam. Automatic follows the name, and a
// voice that the person chose stays.
func TestChoiceFitsTheSpeaker(t *testing.T) {
	now := time.Date(2026, 12, 26, 0, 0, 0, 0, time.UTC)
	accounts := map[string]provider.Account{
		"yek":    {ID: "yek", ProviderID: "chatgpt", Label: "Yek"},
		"openai": {ID: "openai", ProviderID: "openai", Label: "OpenAI"},
	}
	for _, c := range []struct{ account, chosen, sounds, want string }{
		{"yek", "", "", "cove"},
		{"yek", "", "male", "cove"},
		{"yek", "", "female", "juniper"},
		{"yek", "ember", "female", "ember"},
		{"yek", "my-own-voice", "male", "my-own-voice"},
		{"openai", "", "", "marin"},
		{"openai", "", "male", "cedar"},
	} {
		choice, err := Choose(Realtime, setting.VoiceRoute{AccountID: c.account, Voice: c.chosen}, accounts, "", now)
		if err != nil {
			t.Fatal(err)
		}
		if choice.Fit(c.sounds); choice.Voice != c.want {
			t.Errorf("%s with %q for a %q speaker: %s, want %s", c.account, c.chosen, c.sounds, choice.Voice, c.want)
		}
	}
	(*Choice)(nil).Fit("female") // a relay without speech has no voice
}

// Each service with voices for people of both kinds must offer them, or
// Automatic gives an agent a voice that does not fit.
func TestCatalogNamesHowVoicesSound(t *testing.T) {
	for _, offer := range catalog {
		for _, kind := range Kinds {
			service := offer.Service(kind)
			if service == nil {
				continue
			}
			for _, v := range service.Voices {
				if v.Sounds != "" && v.Sounds != "female" && v.Sounds != "male" {
					t.Errorf("%s %s sounds %q", offer.ID, v.ID, v.Sounds)
				}
			}
		}
	}
}
