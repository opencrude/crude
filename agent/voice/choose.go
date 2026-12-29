package voice

import (
	"cmp"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"crude/agent/provider"
	"crude/types/setting"
)

// Choice is one voice job resolved against the connected accounts: the
// account that runs it, its service and the model, voice and style to use.
type Choice struct {
	Kind      Kind
	AccountID string
	Account   string // the account's display name
	Offer     Offer
	Service   Service
	Model     string
	Voice     string
	// OwnVoice is true when the person or the request named the voice.
	OwnVoice bool
	Style    string
	Speed    float64
	// Automatic is true when Crude chose the account rather than the person.
	Automatic bool
}

// Choose resolves a route for kind. An explicit account must offer the kind
// (a probe service counts); an empty account is Automatic: the account of
// the agent the person talks to when it offers the kind, then the other
// accounts in catalog order. Automatic never picks a probe service or a
// service without a usable default model.
func Choose(kind Kind, route setting.VoiceRoute, accounts map[string]provider.Account, preferred string, now time.Time) (Choice, error) {
	if route.AccountID != "" {
		account, ok := accounts[route.AccountID]
		if !ok {
			return Choice{}, fmt.Errorf("the %s account in Settings > Voice was removed. Choose another account", kind.Noun())
		}
		offer, ok := For(account)
		service := offer.Service(kind)
		if !ok || service == nil {
			return Choice{}, fmt.Errorf("%s has no %s. Choose another account in Settings > Voice", setting.SavedAccountName(account.Label, true), kind.Noun())
		}
		choice := resolved(kind, route, account, offer, *service, now)
		if choice.Model == "" {
			return Choice{}, fmt.Errorf("choose a %s model for %s in Settings > Voice", kind.Noun(), choice.Account)
		}
		return choice, nil
	}
	candidates := Candidates(kind, accounts, now)
	if i := slices.IndexFunc(candidates, func(c Choice) bool { return c.AccountID == preferred }); i > 0 {
		candidates[0], candidates[i] = candidates[i], candidates[0]
	}
	if len(candidates) == 0 {
		return Choice{}, &MissingError{Kind: kind}
	}
	choice := candidates[0]
	if route.Model != "" {
		choice.Model = route.Model
		choice.Voice = choice.Service.DefaultVoiceFor(route.Model)
	}
	if route.Voice != "" {
		choice.Voice, choice.OwnVoice = route.Voice, true
	}
	choice.Style, choice.Speed = route.Style, route.Speed
	return choice, nil
}

// Fit gives a speaker who sounds "female" or "male" a voice like that. A voice
// that somebody chose stays.
func (c *Choice) Fit(sounds string) {
	if c != nil && !c.OwnVoice {
		c.Voice = c.Service.VoiceFor(c.Model, sounds)
	}
}

// Candidates lists the accounts that Automatic could use for kind, in the
// order it tries them.
func Candidates(kind Kind, accounts map[string]provider.Account, now time.Time) []Choice {
	return offering(kind, accounts, now, true)
}

// Offering lists every account that offers kind, in catalog order: the
// choices a person can make in Settings > Voice. It includes services that
// Automatic skips (an OpenAI-compatible endpoint that may or may not speak).
func Offering(kind Kind, accounts map[string]provider.Account, now time.Time) []Choice {
	return offering(kind, accounts, now, false)
}

func offering(kind Kind, accounts map[string]provider.Account, now time.Time, automatic bool) []Choice {
	order := map[string]int{}
	for i, offer := range catalog {
		order[offer.ID] = i
	}
	var out []Choice
	for _, account := range accounts {
		offer, ok := For(account)
		if !ok {
			continue
		}
		service := offer.Service(kind)
		if service == nil || automatic && (service.Probe || service.AutomaticModel(now) == "") {
			continue
		}
		choice := resolved(kind, setting.VoiceRoute{}, account, offer, *service, now)
		choice.Automatic = automatic
		out = append(out, choice)
	}
	slices.SortFunc(out, func(a, b Choice) int {
		return cmp.Or(cmp.Compare(order[a.Offer.ID], order[b.Offer.ID]), strings.Compare(a.Account, b.Account), strings.Compare(a.AccountID, b.AccountID))
	})
	return out
}

func resolved(kind Kind, route setting.VoiceRoute, account provider.Account, offer Offer, service Service, now time.Time) Choice {
	model := route.Model
	if model == "" {
		model = service.AutomaticModel(now)
	}
	voice := route.Voice
	if voice == "" {
		voice = service.DefaultVoiceFor(model)
	}
	return Choice{
		Kind: kind, AccountID: account.ID, Account: setting.SavedAccountName(account.Label, true),
		Offer: offer, Service: service, Model: model, Voice: voice, OwnVoice: route.Voice != "", Style: route.Style, Speed: route.Speed,
	}
}

// MissingError means no connected account offers a voice job.
type MissingError struct{ Kind Kind }

func (e *MissingError) Error() string {
	switch e.Kind {
	case Realtime:
		return "No account offers automatic live speech. Choose an account and model in Settings > Voice."
	case Speech:
		return "No account offers automatic speech. Choose an account and model in Settings > Voice."
	default:
		return "No account offers automatic transcription. Choose an account and model in Settings > Voice."
	}
}

// Noun is the kind as a word in a sentence.
func (k Kind) Noun() string {
	switch k {
	case Realtime:
		return "live voice conversation"
	case Speech:
		return "speech"
	default:
		return "transcription"
	}
}

// Plan is the resolved way to hold a spoken conversation.
type Plan struct {
	// Realtime is set when a live speech model runs the conversation.
	Realtime *Choice
	// Transcription and Speech run a relay conversation around the agent's
	// own model. Speech is nil when no account can speak; replies are then
	// shown, not spoken.
	Transcription *Choice
	Speech        *Choice
}

// ChooseConversation resolves Settings > Voice for a conversation with the
// agent whose account is preferred. With push to talk, Automatic relays when
// the live model would take its turn at every pause.
func ChooseConversation(v setting.Voice, accounts map[string]provider.Account, preferred string, now time.Time) (Plan, error) {
	plan := Plan{}
	if v.Engine != setting.VoiceEngineRelay {
		realtime, err := Choose(Realtime, v.Conversation, accounts, preferred, now)
		if err == nil && v.Engine == "" && v.PushToTalk() && realtime.ownsTurns() {
			relay := v
			relay.Engine = setting.VoiceEngineRelay
			if turns, relayErr := ChooseConversation(relay, accounts, preferred, now); relayErr == nil && turns.Speech != nil {
				return turns, nil
			}
		}
		if err == nil {
			plan.Realtime = &realtime
			return plan, nil
		}
		// Automatic relays only when no account offers a live model. A
		// choice the person made that no longer works is an error, not a
		// reason to run another way.
		if _, missing := errors.AsType[*MissingError](err); v.Engine == setting.VoiceEngineRealtime || v.Conversation.AccountID != "" || !missing {
			return plan, err
		}
	}
	transcription, err := Choose(Transcription, v.Transcription, accounts, preferred, now)
	if err != nil {
		return plan, err
	}
	plan.Transcription = &transcription
	speech, err := Choose(Speech, v.Speech, accounts, preferred, now)
	_, missing := errors.AsType[*MissingError](err)
	switch {
	case err == nil:
		plan.Speech = &speech
	case v.Speech.AccountID != "" || !missing:
		return plan, err
	}
	return plan, nil
}

// ConversationPlans lists the ways to hold the conversation, the first choice
// first. A service can refuse live speech that the catalog offers: OpenRouter
// allows it only for some keys. Automatic then goes on with the next plan. A
// person who chose Live audio or Separate services gets that way only.
func ConversationPlans(v setting.Voice, accounts map[string]provider.Account, preferred string, now time.Time) ([]Plan, error) {
	first, err := ChooseConversation(v, accounts, preferred, now)
	if err != nil {
		return nil, err
	}
	plans := []Plan{first}
	if v.Engine != "" || first.Realtime == nil {
		return plans, nil
	}
	if v.Conversation.AccountID == "" {
		for _, c := range Candidates(Realtime, accounts, now) {
			if c.AccountID == first.Realtime.AccountID || v.PushToTalk() && c.ownsTurns() {
				continue
			}
			c.Style, c.Speed = v.Conversation.Style, v.Conversation.Speed
			plans = append(plans, Plan{Realtime: &c})
		}
	}
	v.Engine = setting.VoiceEngineRelay
	if relay, err := ChooseConversation(v, accounts, preferred, now); err == nil {
		plans = append(plans, relay)
	}
	return plans, nil
}

// ownsTurns reports a live model that decides by itself when the person ended.
func (c Choice) ownsTurns() bool {
	return c.Service.OwnTurns || c.Service.dialectFor(c.Model) == dialectDuplex
}

// Overlay applies a request's explicit route fields over a saved route.
// Naming a different account drops the saved model and voice, which belong
// to the saved account.
func Overlay(saved, request setting.VoiceRoute) setting.VoiceRoute {
	if request.AccountID != "" && request.AccountID != saved.AccountID {
		saved = setting.VoiceRoute{AccountID: request.AccountID, Style: saved.Style, Speed: saved.Speed}
	}
	if request.Model != "" {
		saved.Model = request.Model
	}
	if request.Voice != "" {
		saved.Voice = request.Voice
	}
	if request.Style != "" {
		saved.Style = request.Style
	}
	if request.Speed != 0 {
		saved.Speed = request.Speed
	}
	return saved
}
