package settingspages

import (
	"strconv"
	"strings"
	"time"

	"crude/agent/voice"
	"crude/tui/ui"
	"crude/types/setting"
)

// The Voice page edits setting.Voice: the accounts, models, voices and
// styles of conversation, speech and transcription, and how turns work.
// Voice belongs to the person, so a workspace shows it but cannot change it.
// Every choice starts at Automatic, which follows the connected accounts.
const (
	fieldVoiceEngine   = "voice-engine"
	fieldVoiceTurns    = "voice-turns"
	fieldVoiceRead     = "voice-read-replies"
	fieldVoiceLanguage = "voice-language"
)

// voiceRoutes are the three voice jobs, in page order.
var voiceRoutes = []struct {
	key   string // field prefix and settings key
	kind  voice.Kind
	title string
}{
	{"conversation", voice.Realtime, "Live conversation"},
	{"speech", voice.Speech, "Speech"},
	{"transcription", voice.Transcription, "Listening"},
}

const voiceAutomatic = "Automatic"

func voiceField(route, part string) string { return "voice-" + route + "-" + part }

func (m *Model) buildVoiceForm(current setting.Voice) *ui.FormModel {
	m.voiceShown = setting.CloneVoice(current)
	if m.Scope() != setting.ScopeApplication {
		return formModel(ui.ReadOnlyFieldState("voice-scope", "Voice", "Application only",
			"Your voice choices follow you into every project. Change them in Application settings."))
	}
	fields := []*ui.FieldState{
		ui.SegmentedFieldState(fieldVoiceEngine, "Conversation", []ui.FormOption{
			{ID: "", Label: voiceAutomatic},
			{ID: setting.VoiceEngineRealtime, Label: "Live speech model"},
			{ID: setting.VoiceEngineRelay, Label: "Agent's own model"},
		}, current.Engine, "A live speech model talks with you and hands work to the agent. The agent's own model answers, and Crude reads its reply aloud."),
		ui.SegmentedFieldState(fieldVoiceTurns, "Turns", []ui.FormOption{
			{ID: "", Label: "Hands-free"},
			{ID: setting.VoiceTurnsPushToTalk, Label: "Push to talk"},
		}, current.Turns, "Hands-free hears when you start and stop, and you can talk over a reply. With push to talk, press Ctrl+Alt+V when you finish."),
		ui.BoolFieldState(fieldVoiceRead, "Read replies aloud", current.ReadsReplies(), "Read each finished reply of the agent you look at, also when no conversation runs."),
		voiceLanguageField(current.Language),
	}
	routes := map[string]setting.VoiceRoute{"conversation": current.Conversation, "speech": current.Speech, "transcription": current.Transcription}
	for _, r := range voiceRoutes {
		fields = append(fields, ui.SeparatorFieldState("voice-"+r.key, r.title))
		fields = append(fields, m.voiceRouteFields(r.key, r.kind, routes[r.key])...)
	}
	return formModel(fields...)
}

func voiceLanguageField(value string) *ui.FieldState {
	field := ui.TextFieldState(fieldVoiceLanguage, "Language you speak", value, "A two-letter code, such as en or de, helps transcription. Empty detects the language.")
	field.Validator = func(v ui.FieldValue) []string {
		code := strings.TrimSpace(v.String())
		if code == "" || len(code) == 2 && strings.ToLower(code) == code && code[0] >= 'a' && code[0] <= 'z' && code[1] >= 'a' && code[1] <= 'z' {
			return nil
		}
		return []string{"Enter a two-letter language code, such as en"}
	}
	return field
}

// voiceRouteFields are the account, model, voice, style and speed of one
// voice job. The model, voice and style rows follow the chosen account.
func (m *Model) voiceRouteFields(key string, kind voice.Kind, route setting.VoiceRoute) []*ui.FieldState {
	now := time.Now()
	offers := voice.Offering(kind, m.accounts, now)
	accounts := []ui.FormOption{{ID: "", Label: voiceAutomatic}}
	var chosen *voice.Choice
	for i := range offers {
		accounts = append(accounts, ui.FormOption{ID: offers[i].AccountID, Label: offers[i].Account})
		if offers[i].AccountID == route.AccountID {
			chosen = &offers[i]
		}
	}
	if route.AccountID != "" && chosen == nil {
		accounts = append(accounts, ui.FormOption{ID: route.AccountID, Label: "Removed account"})
	}
	description := "Automatic uses the agent's account when it can, then the first connected account that can."
	if len(offers) == 0 {
		description = "No connected account offers this yet. Add an account in Accounts."
	}
	fields := []*ui.FieldState{ui.SelectFieldState(voiceField(key, "account"), "Account", route.AccountID, accounts, description)}
	if chosen == nil {
		return fields
	}
	service := chosen.Service
	models := []ui.FormOption{{ID: "", Label: voiceAutomatic}}
	for _, model := range service.Models {
		if model.Retired(now) && model.ID != route.Model {
			continue
		}
		models = append(models, ui.FormOption{ID: model.ID, Label: defaultString(model.Name, model.ID)})
	}
	if len(service.Models) > 0 {
		fields = append(fields, ui.ModelFieldState(voiceField(key, "model"), "Model", route.Model, models, "Automatic uses "+service.AutomaticModel(now)+"."))
	} else {
		fields = append(fields, ui.TextFieldState(voiceField(key, "model"), "Model", route.Model, "The model ID that this account serves."))
	}
	if kind == voice.Transcription {
		return fields
	}
	model := defaultString(route.Model, service.AutomaticModel(now))
	if voices := service.VoicesFor(model); len(voices) > 0 {
		options := []ui.FormOption{{ID: "", Label: voiceAutomatic}}
		for _, v := range voices {
			options = append(options, ui.FormOption{ID: v.ID, Label: v.Label()})
		}
		field := ui.SelectFieldState(voiceField(key, "voice"), "Voice", route.Voice, options, "Automatic uses "+service.DefaultVoiceFor(model)+". You can also enter the ID of a voice you made with the provider.")
		field.AllowCustomValue, field.Placeholder = true, "Choose or enter a voice ID"
		fields = append(fields, field)
	} else {
		fields = append(fields, ui.TextFieldState(voiceField(key, "voice"), "Voice", route.Voice, "The voice ID from the provider's voice list."))
	}
	if styles := service.Styles; service.StyleFor(model) == "choice" && len(styles) > 0 {
		options := []ui.FormOption{{ID: "", Label: voiceAutomatic}}
		for _, style := range styles {
			options = append(options, ui.FormOption{ID: style, Label: style})
		}
		fields = append(fields, ui.SelectFieldState(voiceField(key, "style"), "Style", route.Style, options, "How the voice sounds."))
	} else if service.StyleFor(model) != "" || kind == voice.Realtime {
		fields = append(fields, ui.TextFieldState(voiceField(key, "style"), "Style", route.Style, "How to speak, in your words: calm and slow, cheerful, a news reader."))
	}
	if speeds := service.SpeedFor(model); len(speeds) == 2 {
		options := []ui.FormOption{{ID: "", Label: voiceAutomatic}}
		for _, speed := range []float64{0.75, 1, 1.25, 1.5, 2} {
			if speed >= speeds[0] && speed <= speeds[1] {
				options = append(options, ui.FormOption{ID: strconv.FormatFloat(speed, 'g', -1, 64), Label: strconv.FormatFloat(speed, 'g', -1, 64) + "×"})
			}
		}
		fields = append(fields, ui.SelectFieldState(voiceField(key, "speed"), "Speed", speedValue(route.Speed), options, "How fast the voice speaks."))
	}
	return fields
}

func speedValue(speed float64) string {
	if speed == 0 {
		return ""
	}
	return strconv.FormatFloat(speed, 'g', -1, 64)
}

// syncVoiceForm rebuilds the rows that follow an account or model after it
// changes, so the voices on offer are the chosen service's.
func (m *Model) syncVoiceForm(fieldID string) {
	for _, r := range voiceRoutes {
		if fieldID == voiceField(r.key, "account") || fieldID == voiceField(r.key, "model") {
			m.rebuildVoiceForm()
			return
		}
	}
}

// rebuildVoiceForm refreshes the page after the scope or the accounts
// change, keeping what the person chose.
func (m *Model) rebuildVoiceForm() {
	if len(m.categories) <= catVoice {
		return
	}
	settings := m.layerBase.Voice
	if m.fieldAt(catVoice, fieldVoiceEngine) != nil {
		m.collectVoice(&settings)
	}
	m.categories[catVoice].Form = m.buildVoiceForm(settings)
	m.bindForm(catVoice)
}

// collectVoice stores only explicit choices. A workspace never edits voice.
func (m *Model) collectVoice(cfg *setting.Voice) {
	if m.Scope() != setting.ScopeApplication || m.fieldAt(catVoice, fieldVoiceEngine) == nil {
		*cfg = setting.CloneVoice(m.layerBase.Voice)
		return
	}
	cfg.Engine = m.value(catVoice, fieldVoiceEngine)
	cfg.Turns = m.value(catVoice, fieldVoiceTurns)
	cfg.Language = strings.TrimSpace(m.value(catVoice, fieldVoiceLanguage))
	cfg.ReadReplies = nil
	if m.value(catVoice, fieldVoiceRead) == "on" {
		read := true
		cfg.ReadReplies = &read
	}
	route := func(key string, previous setting.VoiceRoute) setting.VoiceRoute {
		out := setting.VoiceRoute{AccountID: m.value(catVoice, voiceField(key, "account"))}
		if out.AccountID != previous.AccountID {
			return out // the rows of the old account no longer apply
		}
		out.Model = strings.TrimSpace(m.value(catVoice, voiceField(key, "model")))
		out.Voice = strings.TrimSpace(m.value(catVoice, voiceField(key, "voice")))
		out.Style = strings.TrimSpace(m.value(catVoice, voiceField(key, "style")))
		out.Speed, _ = strconv.ParseFloat(m.value(catVoice, voiceField(key, "speed")), 64)
		return out
	}
	base := m.voiceShown
	cfg.Conversation = route("conversation", base.Conversation)
	cfg.Speech = route("speech", base.Speech)
	cfg.Transcription = route("transcription", base.Transcription)
}
