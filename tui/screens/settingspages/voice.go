package settingspages

import (
	"cmp"
	"fmt"
	"math"
	"slices"
	"strconv"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"

	"crude/agent/voice"
	"crude/tui/ui"
	"crude/types/setting"
	"crude/types/usertext"
	"crude/types/voicelink"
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
	fieldVoiceAgents   = "voice-agents"
	fieldVoiceHear     = "voice-hear"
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
		ui.SelectFieldState(fieldVoiceEngine, "Conversation", current.Engine, []ui.FormOption{
			{ID: "", Label: voiceAutomatic},
			{ID: setting.VoiceEngineRealtime, Label: "Live audio"},
			{ID: setting.VoiceEngineRelay, Label: "Separate services"},
		}, "Live audio answers at once, in both directions. Separate services listen first, then read the reply of the agent."),
		ui.SegmentedFieldState(fieldVoiceTurns, "Turns", []ui.FormOption{
			{ID: "", Label: "Hands-free"},
			{ID: setting.VoiceTurnsPushToTalk, Label: "Push to talk"},
		}, current.Turns, "Hands-free lets you interrupt a reply. With push to talk, select End turn or press Ctrl+Alt+V to send."),
		ui.BoolFieldState(fieldVoiceRead, "Read replies aloud", current.ReadsReplies(), "Read new replies in the active chat when you are not talking."),
		ui.BoolFieldState(fieldVoiceHear, "Send your voice", current.SendsVoice(), "If the agent can hear audio, Crude saves your spoken request with the text. Turn this off to send text only."),
		voiceLanguageField(current.Language),
		ui.SegmentedFieldState(fieldVoiceAgents, "Agents can", []ui.FormOption{
			{ID: "", Label: "Speak and listen"},
			{ID: setting.VoiceAgentsSpeak, Label: "Speak"},
			{ID: setting.VoiceAgentsOff, Label: "Neither"},
		}, current.Agents, "Agents can talk to you, ask aloud, listen and record. Your permission mode applies. You always see an open microphone and can stop it."),
	}
	routes := map[string]setting.VoiceRoute{"conversation": current.Conversation, "speech": current.Speech, "transcription": current.Transcription}
	for _, r := range voiceRoutes {
		fields = append(fields, ui.SeparatorFieldState("voice-"+r.key, r.title))
		fields = append(fields, m.voiceRouteFields(r.key, r.kind, routes[r.key])...)
	}
	for _, field := range fields {
		if field.Type == ui.FieldSelect && len(field.Options) > 0 && field.Options[0].ID == "" {
			field.Placeholder = field.Options[0].Label
		}
	}
	return formModel(fields...)
}

func voiceLanguageField(value string) *ui.FieldState {
	field := ui.TextFieldState(fieldVoiceLanguage, "Language you speak", value, "A two-letter code, such as en or de, helps transcription. Leave this empty to detect it.")
	field.Placeholder = "Detect automatically"
	field.Validator = func(v ui.FieldValue) []string {
		code := strings.ToLower(strings.TrimSpace(v.String()))
		if code == "" || len(code) == 2 && code[0] >= 'a' && code[0] <= 'z' && code[1] >= 'a' && code[1] <= 'z' {
			return nil
		}
		return []string{"Enter a two-letter language code, such as en"}
	}
	return field
}

// voiceModelList is what an account said about its models of one voice job.
type voiceModelList struct {
	generation uint64 // of the open request, zero when none runs
	loaded     bool
	models     []voicelink.Model
}

func voiceListKey(kind voice.Kind, accountID string) string { return string(kind) + "/" + accountID }

// FetchVoiceModelsMsg asks the workspace layer for the voice models of an
// account.
type FetchVoiceModelsMsg struct {
	Target          *Model
	AccountID, Kind string
	Generation      uint64
}

// VoiceModelsMsg brings the models of an account, or the problem.
type VoiceModelsMsg struct {
	Target          *Model
	AccountID, Kind string
	Generation      uint64
	Models          []voicelink.Model
	Problem         string
}

// openVoiceModels loads the models of the account when their list opens.
func (m *Model) openVoiceModels(fieldID string) tea.Cmd {
	for _, r := range voiceRoutes {
		if fieldID != voiceField(r.key, "model") {
			continue
		}
		choice := m.voiceRouteChoice(r.kind, m.value(catVoice, voiceField(r.key, "account")))
		if choice == nil || choice.Service.List == nil {
			return nil
		}
		key := voiceListKey(r.kind, choice.AccountID)
		if list := m.voiceModels[key]; list.loaded || list.generation != 0 {
			return nil
		}
		generation := nextAccountRequest.Add(1)
		m.voiceModels[key] = voiceModelList{generation: generation}
		field := m.fieldAt(catVoice, fieldID)
		field.Loading, field.LoadMessage, field.Errors = true, "Fetching models…", nil
		request := FetchVoiceModelsMsg{Target: m, AccountID: choice.AccountID, Kind: string(r.kind), Generation: generation}
		return func() tea.Msg { return request }
	}
	return nil
}

func (m *Model) applyVoiceModels(msg VoiceModelsMsg) {
	key := voiceListKey(voice.Kind(msg.Kind), msg.AccountID)
	if m.voiceModels[key].generation != msg.Generation {
		return
	}
	m.voiceModels[key] = voiceModelList{loaded: msg.Problem == "", models: msg.Models}
	for _, r := range voiceRoutes {
		field := m.fieldAt(catVoice, voiceField(r.key, "model"))
		choice := m.voiceRouteChoice(r.kind, m.value(catVoice, voiceField(r.key, "account")))
		if field == nil || string(r.kind) != msg.Kind || choice == nil || choice.AccountID != msg.AccountID {
			continue
		}
		field.Loading, field.LoadMessage, field.Errors = false, "", nil
		if msg.Problem != "" {
			field.Errors = []string{usertext.Sentence(msg.Problem)}
			continue
		}
		field.Options = m.voiceModelOptions(*choice, m.value(catVoice, field.ID))
		if row := m.fieldAt(catVoice, voiceField(r.key, "voice")); row != nil && row.Type == ui.FieldSelect {
			row.Options = m.voiceOptions(*choice, cmp.Or(m.value(catVoice, field.ID), choice.Model))
		}
	}
}

// voiceRouteChoice is the account that the rows of a voice job belong to: the
// chosen one, or the one that Automatic uses first.
func (m *Model) voiceRouteChoice(kind voice.Kind, accountID string) *voice.Choice {
	now := time.Now()
	choices := voice.Offering(kind, m.accounts, now)
	if accountID == "" {
		choices = voice.Candidates(kind, m.accounts, now)
	}
	for i := range choices {
		if accountID == "" || choices[i].AccountID == accountID {
			return &choices[i]
		}
	}
	return nil
}

// voiceModelOptions are the models that Crude knows and then the others that
// the account serves.
func (m *Model) voiceModelOptions(choice voice.Choice, chosen string) []ui.FormOption {
	service, now := choice.Service, time.Now()
	models := []ui.FormOption{{ID: "", Label: voiceAutomatic}}
	if best := service.AutomaticModel(now); best != "" {
		models[0].Label += ": " + service.ModelName(best)
	}
	for _, model := range service.Models {
		if !model.Retired(now) || model.ID == chosen {
			models = append(models, ui.FormOption{ID: model.ID, Label: cmp.Or(model.Name, model.ID)})
		}
	}
	for _, model := range m.voiceModels[voiceListKey(choice.Kind, choice.AccountID)].models {
		if !slices.ContainsFunc(models, func(o ui.FormOption) bool { return o.ID == model.ID }) {
			models = append(models, ui.FormOption{ID: model.ID, Label: cmp.Or(model.Name, model.ID)})
		}
	}
	return models
}

// voiceOptions are the voices of a model, or empty when nobody says which ones
// it has.
func (m *Model) voiceOptions(choice voice.Choice, model string) []ui.FormOption {
	var voices []voice.Voice
	known := slices.ContainsFunc(choice.Service.Models, func(known voice.Model) bool { return known.ID == model })
	if known || choice.Service.DefaultVoiceFor(model) != "" {
		voices = choice.Service.VoicesFor(model)
	} else {
		for _, listed := range m.voiceModels[voiceListKey(choice.Kind, choice.AccountID)].models {
			if listed.ID == model {
				for _, id := range listed.Voices {
					voices = append(voices, voice.Voice{ID: id})
				}
			}
		}
	}
	if len(voices) == 0 {
		return nil
	}
	options := []ui.FormOption{{ID: "", Label: voiceAutomatic}}
	for _, v := range voices {
		options = append(options, ui.FormOption{ID: v.ID, Label: v.Label()})
	}
	return options
}

// voiceRouteFields are the account, model, voice, style and speed of one
// voice job. An Automatic job is one row: the others appear when the person
// chooses an account, or when the settings already hold a choice.
func (m *Model) voiceRouteFields(key string, kind voice.Kind, route setting.VoiceRoute) []*ui.FieldState {
	now := time.Now()
	offers := voice.Offering(kind, m.accounts, now)
	candidates := voice.Candidates(kind, m.accounts, now)
	accounts := []ui.FormOption{{ID: "", Label: automaticAccount(offers, candidates)}}
	for i := range offers {
		accounts = append(accounts, ui.FormOption{ID: offers[i].AccountID, Label: offers[i].Account})
	}
	chosen := m.voiceRouteChoice(kind, route.AccountID)
	if route.AccountID != "" && chosen == nil {
		accounts = append(accounts, ui.FormOption{ID: route.AccountID, Label: "Removed account"})
	}
	description := "Choose the account that does this."
	if route.AccountID == "" && len(candidates) > 0 {
		description = "Choose an account to set the model, voice and style yourself."
		if kind == voice.Transcription {
			description = "Choose an account to set the model yourself."
		}
		if len(candidates) > 1 {
			description = "Automatic uses the account of the agent if it can do this. " + description
		} else if model := candidates[0].Model; model != "" {
			description = "Automatic uses " + candidates[0].Service.ModelName(model) + ", the best model for this now. " + description
		}
	}
	if chosen != nil && chosen.Service.Probe {
		description = "Check that this server supports the selected voice model."
	}
	if len(offers) == 0 {
		description = "No connected account offers this yet. Add an account in Accounts."
	}
	fields := []*ui.FieldState{ui.SelectFieldState(voiceField(key, "account"), "Account", route.AccountID, accounts, description)}
	if chosen == nil || route == (setting.VoiceRoute{}) {
		return fields
	}
	service := chosen.Service
	if len(service.Models) > 0 || service.List != nil {
		models := m.voiceModelOptions(*chosen, route.Model)
		hint := "Automatic uses the best current model for this job, and changes when a better one replaces it. Your own choice stays."
		if service.AutomaticModel(now) == "" {
			hint = "Open this to load the models of the account, or enter a model ID."
		}
		fields = append(fields, ui.ModelFieldState(voiceField(key, "model"), "Model", route.Model, models, hint))
	} else {
		fields = append(fields, ui.TextFieldState(voiceField(key, "model"), "Model", route.Model, "The model ID that this account serves."))
	}
	if kind == voice.Transcription {
		return fields
	}
	model := defaultString(route.Model, service.AutomaticModel(now))
	if options := m.voiceOptions(*chosen, model); len(options) > 0 {
		field := ui.SelectFieldState(voiceField(key, "voice"), "Voice", route.Voice, options, "Automatic uses a voice that fits the name of the agent. You can also enter the ID of a voice you made with the provider.")
		field.AllowCustomValue, field.Placeholder = true, "Choose or enter a voice ID"
		fields = append(fields, field)
	} else {
		field := ui.TextFieldState(voiceField(key, "voice"), "Voice", route.Voice, "Leave this empty for the standard voice, or enter an ID from the voice list of the provider.")
		field.Placeholder = voiceAutomatic
		fields = append(fields, field)
	}
	if styles := service.Styles; service.StyleFor(model) == "choice" && len(styles) > 0 {
		options := []ui.FormOption{{ID: "", Label: voiceAutomatic}}
		for _, style := range styles {
			options = append(options, ui.FormOption{ID: style, Label: style})
		}
		fields = append(fields, ui.SelectFieldState(voiceField(key, "style"), "Style", route.Style, options, "How the voice sounds."))
	} else if service.StyleFor(model) != "" || kind == voice.Realtime {
		field := ui.TextFieldState(voiceField(key, "style"), "Style", route.Style, "How to speak, in your words: calm and slow, cheerful, a news reader.")
		field.Placeholder = voiceAutomatic
		fields = append(fields, field)
	}
	if speeds := service.SpeedFor(model); len(speeds) == 2 || service.Probe && service.Wire == voice.WireREST {
		options := []ui.FormOption{{ID: "", Label: voiceAutomatic}}
		for _, speed := range []float64{0.75, 1, 1.25, 1.5, 2} {
			if len(speeds) == 0 || speed >= speeds[0] && speed <= speeds[1] {
				options = append(options, ui.FormOption{ID: strconv.FormatFloat(speed, 'g', -1, 64), Label: strconv.FormatFloat(speed, 'g', -1, 64) + "×"})
			}
		}
		hint := "Enter a positive speed. 1 is normal speed."
		if len(speeds) == 2 {
			hint = fmt.Sprintf("Enter a speed from %g to %g. 1 is normal speed.", speeds[0], speeds[1])
		}
		field := ui.SelectFieldState(voiceField(key, "speed"), "Speed", speedValue(route.Speed), options, hint)
		field.AllowCustomValue, field.Placeholder = true, "Choose or enter a speed"
		field.Validator = func(value ui.FieldValue) []string {
			if value.String() == "" {
				return nil
			}
			speed, err := strconv.ParseFloat(value.String(), 64)
			if err != nil || math.IsNaN(speed) || math.IsInf(speed, 0) || speed <= 0 || len(speeds) == 2 && (speed < speeds[0] || speed > speeds[1]) {
				return []string{hint}
			}
			return nil
		}
		fields = append(fields, field)
	}
	return fields
}

// automaticAccount says what Automatic does now, so a person sees that a new
// account works without a choice. With several accounts the agent decides.
func automaticAccount(offers, candidates []voice.Choice) string {
	switch {
	case len(candidates) == 1:
		return voiceAutomatic + ": " + candidates[0].Account
	case len(candidates) > 1:
		return voiceAutomatic
	case len(offers) > 0:
		return "Choose an account"
	default:
		return "No account offers this yet"
	}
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
		if fieldID == voiceField(r.key, "account") || fieldID == voiceField(r.key, "model") || fieldID == voiceField(r.key, "voice") {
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
	cfg.Language = strings.ToLower(strings.TrimSpace(m.value(catVoice, fieldVoiceLanguage)))
	cfg.HearVoice = nil
	if m.value(catVoice, fieldVoiceHear) == "off" {
		hear := false
		cfg.HearVoice = &hear
	}
	cfg.Agents = m.value(catVoice, fieldVoiceAgents)
	cfg.ReadReplies = nil
	if m.value(catVoice, fieldVoiceRead) == "on" {
		read := true
		cfg.ReadReplies = &read
	}
	route := func(key string, kind voice.Kind, previous setting.VoiceRoute) setting.VoiceRoute {
		out := setting.VoiceRoute{AccountID: m.value(catVoice, voiceField(key, "account"))}
		if out.AccountID != previous.AccountID {
			return out // the rows of the old account no longer apply
		}
		if m.fieldAt(catVoice, voiceField(key, "model")) == nil {
			return previous
		}
		out.Model = strings.TrimSpace(m.value(catVoice, voiceField(key, "model")))
		out.Voice = strings.TrimSpace(m.value(catVoice, voiceField(key, "voice")))
		out.Style = strings.TrimSpace(m.value(catVoice, voiceField(key, "style")))
		out.Speed, _ = strconv.ParseFloat(m.value(catVoice, voiceField(key, "speed")), 64)
		if out.AccountID == "" && (out.Model != "" || out.Voice != "") {
			// They belong to one account. Automatic could give them to another.
			if choice := m.voiceRouteChoice(kind, ""); choice != nil {
				out.AccountID = choice.AccountID
			}
		}
		return out
	}
	base := m.voiceShown
	cfg.Conversation = route("conversation", voice.Realtime, base.Conversation)
	cfg.Speech = route("speech", voice.Speech, base.Speech)
	cfg.Transcription = route("transcription", voice.Transcription, base.Transcription)
}
