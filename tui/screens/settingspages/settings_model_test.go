package settingspages

import (
	"reflect"
	"slices"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"

	"crude/agent/provider"
	"crude/agent/voice"
	"crude/tui/cell"
	"crude/tui/surface"
	"crude/tui/theme"
	"crude/tui/ui"
	"crude/tui/wm"
	"crude/types/setting"
	"crude/types/voicelink"
)

func TestSettingsCategoriesKeepCapabilitiesInOneAIGroup(t *testing.T) {
	for _, scope := range []setting.Scope{setting.ScopeApplication, setting.ScopeWorkspace} {
		m := NewScoped(theme.DefaultDark(), setting.App{}, nil, scope, setting.App{}, setting.WorkspaceOverrides{})
		{
			group := ""
			headers := make(map[string]bool)
			var ai []string
			for _, item := range m.CategoryItems() {
				if item.Header {
					if headers[item.Label] {
						t.Fatalf("scope %s repeats category group %q", scope, item.Label)
					}
					headers[item.Label], group = true, item.Label
				} else if !item.Spacer && group == "AI" {
					ai = append(ai, item.Label)
				}
			}
			// Accounts belong to the application; the page is the same in
			// either scope.
			want := []string{"Accounts", "Agents", "Voice", "Errand", "Memory", "Compaction", "Command Safety", "Auto Review", "Skills", "MCP", "Sources", "Installs"}
			if !reflect.DeepEqual(ai, want) {
				t.Fatalf("scope %s AI category order = %v, want %v", scope, ai, want)
			}
		}
	}
}

func TestAppSettingsPreserveAccountConnectionsAndAgentDefaults(t *testing.T) {
	th := theme.DefaultDark()
	current := setting.App{

		Accounts: map[string]provider.Account{"router": {ID: "router", ProviderID: "openrouter", Label: "Personal", Connection: provider.DefaultTemplates()["openrouter"]}, "work": {ID: "work", ProviderID: "openai", Label: "Work", Connection: provider.DefaultTemplates()["openai"]}},
		Agents: setting.Agents{Categories: map[string]setting.Category{
			"default": {AccountID: "router", Model: "main-model", ThinkingEffort: "medium"},
			"crafter": {AccountID: "work", Model: "craft-model", ThinkingEffort: "high"},
		}},
	}
	m := New(th, current, []setting.ProviderPreset{
		{ID: "openrouter", Name: "OpenRouter"},
		{ID: "openai", Name: "OpenAI"},
	})

	got := m.AppSettings()
	if got.Accounts["router"].Connection.ProviderURL != current.Accounts["router"].Connection.ProviderURL || got.Accounts["work"].Connection.APIStandard != current.Accounts["work"].Connection.APIStandard {
		t.Fatalf("account connections were lost: %#v", got.Accounts)
	}
	if got.Agents.Categories["default"].Model != "main-model" || got.Agents.Categories["crafter"].Model != "craft-model" {
		t.Fatalf("agent defaults were lost: %#v", got.Agents.Categories)
	}
}

func TestSettingsSurfacePaintAndNavigation(t *testing.T) {
	th := theme.DefaultDark()
	m := New(th, setting.App{}, nil)
	surfaceRoot := NewSurface(th, m)
	cw := ui.NewComponentWidget(th, surfaceRoot, 90, 28)
	surfaceRoot.SetFocusHandler(cw.Focus)
	surfaceRoot.FocusStart()
	surf := surface.NewSurface("settings-test", 90, 28, cell.TransparentBlank())
	cw.Render(surf, &wm.RenderContext{Theme: th})

	if bufferContains(surf.Buffer(), "General") || !bufferContains(surf.Buffer(), "Restore defaults") {
		t.Fatal("settings page is missing its title or reset link")
	}
	// The scope switch belongs to the Settings sidebar, never a page.
	for _, text := range []string{"Application", "Save"} {
		if bufferContains(surf.Buffer(), text) {
			t.Fatalf("settings page paints %q", text)
		}
	}

	m.SelectPage(PageAgents)
	surfaceRoot.SetModel(m)
	cw.Render(surf, &wm.RenderContext{Theme: th})
	cw.Focus(surfaceRoot.agents.table.ID())
	result := cw.Host().Handle(tea.KeyPressMsg{Code: tea.KeyEnter})
	if !result.Handled || surfaceRoot.agents.draft == nil || surfaceRoot.agents.draft.Field(fieldConnection) == nil {
		t.Fatal("agent row should open its native model form")
	}
}

func TestSettingsSurfaceNativeFormPersistsTextAndCategoryChanges(t *testing.T) {
	th := theme.DefaultDark()
	m := New(th, setting.App{}, nil)
	surfaceRoot := NewSurface(th, m)
	cw := ui.NewComponentWidget(th, surfaceRoot, 90, 28)
	surfaceRoot.SetFocusHandler(cw.Focus)
	surf := surface.NewSurface("settings-native-form", 90, 28, cell.TransparentBlank())
	cw.Render(surf, &wm.RenderContext{Theme: th})

	m.SelectPage("editor")
	surfaceRoot.SetModel(m)
	cw.Render(surf, &wm.RenderContext{Theme: th})
	if got := surfaceRoot.form.Field("tab-size").FieldState().ID; got != "tab-size" {
		t.Fatalf("form was not rebuilt for Editor, first field=%q", got)
	}

	surfaceRoot.FocusForm()
	cw.Host().Handle(tea.KeyPressMsg{Code: 'a', Mod: tea.ModCtrl})
	cw.Host().Handle(tea.KeyPressMsg{Code: '8', Text: "8"})
	if got := m.AppSettings().Editor.TabSize; got != 8 {
		t.Fatalf("native text edit saved tab size %d, want 8", got)
	}

	msg, ok := m.PrepareSave()
	if !ok {
		t.Fatal("typed value did not apply")
	}
	settings := setting.CloneApp(m.layerBase)
	if err := setting.ApplyEdits(&settings, msg.Edits); err != nil {
		t.Fatal(err)
	}
	if settings.Editor.TabSize != 8 {
		t.Fatalf("save message=%#v, want tab size 8", msg)
	}
}

func TestSettingsSurfaceAccountBrowsingDoesNotSwitchMainAgentAccount(t *testing.T) {
	th := theme.DefaultDark()
	m := New(th, setting.App{Accounts: map[string]provider.Account{"personal": {ID: "personal", ProviderID: "openrouter", Label: "Personal", Connection: provider.DefaultTemplates()["openrouter"]}, "work": {ID: "work", ProviderID: "openai", Label: "Work", Connection: provider.DefaultTemplates()["openai"]}}, Agents: setting.Agents{Categories: map[string]setting.Category{"default": {AccountID: "personal", Model: "m"}}}}, []setting.ProviderPreset{{ID: "openrouter", Name: "OpenRouter"}, {ID: "openai", Name: "OpenAI"}})
	surf := NewSurface(th, m)
	host := ui.NewHost(th, surf)
	host.Resize(90, 28)
	host.Layout()
	openAccounts(surf)
	m.selectAccount("work")
	surf.accounts.syncRows()
	if saved := m.AppSettings(); saved.Agents.Categories["default"].AccountID != "personal" {
		t.Fatalf("browsing changed the Main Agent account: %+v", saved.Agents.Categories["default"])
	}
}

func TestSafetyAutoPermissionDefaultsAndRoundTrip(t *testing.T) {
	th := theme.DefaultDark()
	m := New(th, setting.App{Accounts: map[string]provider.Account{"review": {ID: "review", ProviderID: "openai", Label: "Review", Connection: provider.DefaultTemplates()["openai"]}}}, []setting.ProviderPreset{{ID: "openai", Name: "OpenAI"}})
	root := NewSurface(th, m)
	m.SelectCategory(catAgents)
	c := root.agents
	openAgent(root, "role/auto-review")
	if got := c.draft.Field("agent-enabled").Value.String(); got != "off" {
		t.Fatalf("default enabled = %q, want off", got)
	}
	if got := c.draft.Field(fieldConnection).Value.String(); got != "" {
		t.Fatalf("default provider = %q, want unconfigured", got)
	}
	if got := c.draft.Field(fieldModel).Value.String(); got != "" {
		t.Fatalf("default model = %q, want unconfigured", got)
	}

	c.draft.SetValue("agent-enabled", ui.StringValue("on"))
	c.draft.SetValue(fieldConnection, ui.StringValue("review"))
	c.draft.SetValue(fieldModel, ui.StringValue("gpt-review"))
	c.draft.SetValue("agent-instructions", ui.StringValue(" No deployments. "))
	for _, id := range []string{fieldAutoPermDenyMode, fieldAutoPermUnresolved} {
		if got := c.draft.Field(id).Value.String(); got != "ask" {
			t.Fatalf("%s = %s, want Ask me", id, got)
		}
	}
	if got := c.draft.Field(fieldAutoPermConfidence).Value.String(); got != "80" {
		t.Fatalf("default confidence = %s", got)
	}
	c.draft.SetValue(fieldAutoPermConfidence, ui.StringValue("86"))
	c.draft.SetValue(fieldAutoPermDenyMode, ui.StringValue("deny"))
	c.draft.SetValue(fieldAutoPermUnresolved, ui.StringValue("deny"))
	c.draft.SetValue(fieldAutoPermThinking, ui.StringValue("high"))
	c.draft.SetValue(fieldAutoPermFormat, ui.StringValue(setting.AutoPermissionFormatAuto))
	c.draft.SetValue(fieldAutoPermTimeout, ui.StringValue("13"))
	c.draft.SetValue(fieldAutoPermOutputTokens, ui.StringValue("72"))
	c.draft.SetValue(fieldAutoPermRetries, ui.StringValue("2"))
	c.draft.SetValue(fieldAutoPermGrowth, ui.StringValue(setting.AutoPermissionGrowth2x))
	c.draft.SetValue(fieldAutoPermRetryCeiling, ui.StringValue("288"))
	c.draft.SetValue(fieldAutoPermInputBytes, ui.StringValue("128"))
	if !c.apply() {
		t.Fatal("configured Auto Review Agent could not be applied")
	}
	auto := m.AppSettings().Safety.AutoPermission
	if auto.Enabled != "on" || auto.Provider != "openai" || auto.Model != "gpt-review" || auto.DenyMode != "deny" || auto.UnresolvedMode != "deny" ||
		auto.ThinkingEffort != "high" || auto.ResponseFormat != setting.AutoPermissionFormatAuto ||
		auto.TimeoutSeconds != 13 || auto.MaxOutputTokens != 72 || auto.MaxAttempts != 3 ||
		auto.RetryTokenGrowth != setting.AutoPermissionGrowth2x || auto.MaxRetryOutputTokens != 288 ||
		auto.MaxInputBytes != 131072 || auto.MinAllowConfidence != 86 || auto.Instructions != "No deployments." {
		t.Fatalf("auto permission settings = %+v", auto)
	}
}

func TestSafetyAutoPermissionProviderAndModelPickerAreExplicit(t *testing.T) {
	th := theme.DefaultDark()
	m := New(th, setting.App{

		Accounts: map[string]provider.Account{"review": {ID: "review", ProviderID: "openai", Label: "Review", APIKey: "secret", Connection: provider.Template{Name: "OpenAI", ProviderURL: "https://api.example/v1", APIStandard: "openai-responses", AuthType: provider.AuthProtocol}}},
		Safety:   setting.Safety{AutoPermission: setting.AutoPermission{Provider: "openrouter", Model: "reviewer-old"}},
	}, []setting.ProviderPreset{{ID: "openrouter", Name: "OpenRouter"}, {ID: "openai", Name: "OpenAI"}})

	root := NewSurface(th, m)
	m.SelectCategory(catAgents)
	openAgent(root, "role/auto-review")
	m.SetValueForTest(catAgents, fieldConnection, "review")
	if got := m.ValueForTest(catAgents, fieldModel); got != "" {
		t.Fatalf("provider switch selected model %q; reviewer must stay explicitly unconfigured", got)
	}
	cmd := m.OpenSelect(fieldModel)
	if cmd == nil {
		t.Fatal("opening auto-permission model did not use the standard fetch workflow")
	}
	request, ok := cmd().(FetchModelsMsg)
	if !ok || request.ProviderID != "openai" || request.BaseURL != "https://api.example/v1" || request.APIKey != "secret" {
		t.Fatalf("model fetch request = %#v", request)
	}
	field := m.currentForm().Field(fieldModel)
	if !field.Loading {
		t.Fatal("auto-permission model picker did not enter loading state")
	}
	_, _ = m.Update(ModelsMsg{ProviderID: "openai", AccountID: "review", Generation: request.Generation, Models: []setting.ModelEntry{{ID: "gpt-5-mini", Name: "GPT-5 mini"}}})
	field = m.currentForm().Field(fieldModel)
	if field.Loading || len(field.Options) != 1 || field.Options[0].ID != "gpt-5-mini" {
		t.Fatalf("auto-permission model picker after fetch = %+v", field)
	}
	m.SetValueForTest(catAgents, fieldModel, "gpt-5-mini")
	if !root.agents.apply() {
		t.Fatal("reviewer model could not be applied")
	}
	if got := m.AppSettings().Safety.AutoPermission.Model; got != "gpt-5-mini" {
		t.Fatalf("picked reviewer model = %q", got)
	}
}

func TestSettingsModelSelectFetchStaysOpenWhenModelsArrive(t *testing.T) {
	th := theme.DefaultDark()
	m := New(th, setting.App{

		Accounts: map[string]provider.Account{"review": {ID: "review", ProviderID: "openai", Label: "Review", APIKey: "secret", Connection: provider.Template{Name: "OpenAI", ProviderURL: "https://api.example/v1", APIStandard: "openai-responses", AuthType: provider.AuthProtocol}}},
		Agents:   setting.Agents{Categories: map[string]setting.Category{"default": {Provider: "openai", AccountID: "review"}}},
	}, []setting.ProviderPreset{{ID: "openai", Name: "OpenAI"}})
	surfaceRoot := NewSurface(th, m)
	frame := ui.NewWindowFrameWidget(th, "settings-frame", ui.FrameWindow, "Settings", surfaceRoot, nil, true, 90, 28)
	surfaceRoot.SetFocusHandler(frame.Focus)
	host := frame.Host()
	host.Resize(90, 28)
	host.Layout()
	surfaceRoot.FocusForm()
	m.SelectCategory(catMain)
	surfaceRoot.FocusForm()

	result := m.OpenSelect(fieldModel)
	if result == nil {
		t.Fatal("opening an empty model select did not request models")
	}
	request, ok := result().(FetchModelsMsg)
	if !ok {
		t.Fatalf("model request message=%T", result())
	}
	if request.ProviderID != "openai" || request.BaseURL != "https://api.example/v1" || request.APIKey != "secret" {
		t.Fatalf("model request=%#v", request)
	}
	if !m.currentForm().Field(fieldModel).Loading {
		t.Fatal("model select closed before asynchronous result")
	}

	updated, _ := m.Update(ModelsMsg{ProviderID: "openai", AccountID: "review", Generation: request.Generation, Models: []setting.ModelEntry{{ID: "gpt-5", Name: "GPT-5"}}})
	m = &updated
	surfaceRoot.SetModel(m)
	if m.currentForm().Field(fieldModel).Loading {
		t.Fatal("model field still loading after async models arrived")
	}
	if options := m.currentForm().Field(fieldModel).Options; len(options) != 1 || options[0].Label != "GPT-5" {
		t.Fatalf("model options=%#v", options)
	}
}

func bufferContains(buf *surface.CellBuffer, want string) bool {
	runes := []rune(want)
	for y := 0; y < buf.Height(); y++ {
		for x := 0; x <= buf.Width()-len(runes); x++ {
			matched := true
			for i, r := range runes {
				if buf.Get(x+i, y).Char != r {
					matched = false
					break
				}
			}
			if matched {
				return true
			}
		}
	}
	return false
}

// A ChatGPT sign-in alone must give all three voice jobs, and the page must
// say so. "Automatic" alone looked as if nothing was set up.
func TestVoiceSettingsNameTheAutomaticAccount(t *testing.T) {
	accounts := map[string]provider.Account{"yek": {ID: "yek", Label: "Yek", ProviderID: "chatgpt", OAuth: &provider.OAuthCredentials{AccessToken: "x"}}}
	labels := func(accounts map[string]provider.Account) (out []string) {
		m := New(theme.DefaultDark(), setting.App{Accounts: accounts}, nil)
		for _, r := range voiceRoutes {
			out = append(out, m.fieldAt(catVoice, voiceField(r.key, "account")).Placeholder)
		}
		return out
	}
	if got, want := labels(accounts), []string{"Automatic: Yek", "Automatic: Yek", "Automatic: Yek"}; !slices.Equal(got, want) {
		t.Errorf("one account: %q, want %q", got, want)
	}
	if got := labels(nil); got[1] != "No compatible account" {
		t.Errorf("no account: %q", got)
	}
	accounts["two"] = provider.Account{ID: "two", Label: "Two", ProviderID: "openai", APIKey: "x"}
	if got := labels(accounts); got[1] != "Automatic" {
		t.Errorf("several accounts: %q", got)
	}
}

func TestVoiceSettingsAllowTheWholeSpeedRange(t *testing.T) {
	m := New(theme.DefaultDark(), setting.App{Accounts: map[string]provider.Account{"speech": {ID: "speech", Label: "Speech", ProviderID: "openai"}}, Voice: setting.Voice{Speech: setting.VoiceRoute{AccountID: "speech", Model: "my-model", Voice: "my-voice", Speed: 0.42}}}, nil)
	f := m.fieldAt(catVoice, "voice-speech-speed")
	if f == nil || !f.AllowCustomValue || f.Validator == nil || len(f.Validator(ui.StringValue("0.42"))) != 0 || len(f.Validator(ui.StringValue("2.8"))) == 0 || len(f.Validator(ui.StringValue("NaN"))) == 0 {
		t.Fatal("valid custom speed unavailable or invalid speed accepted")
	}
	var saved setting.Voice
	m.collectVoice(&saved)
	if saved.Speech.Speed != 0.42 || saved.Speech.Model != "my-model" || saved.Speech.Voice != "my-voice" {
		t.Fatalf("dropped custom values: %+v", saved.Speech)
	}
}

// An Automatic voice job showed the model, voice, style and speed that nobody
// chose. They belong to a chosen account. A choice that is already saved must
// stay visible, or nobody could find and remove it.
func TestVoiceSettingsShowTheDetailsOfAChosenAccountOnly(t *testing.T) {
	router := map[string]provider.Account{"router": {ID: "router", Label: "Router", ProviderID: "openrouter", APIKey: "x"}}
	rows := func(m *Model, route string) (out []string) {
		for _, part := range []string{"account", "model", "voice", "style", "speed"} {
			if m.fieldAt(catVoice, voiceField(route, part)) != nil {
				out = append(out, part)
			}
		}
		return out
	}
	m := New(theme.DefaultDark(), setting.App{Accounts: router}, nil)
	for _, r := range voiceRoutes {
		if got := rows(m, r.key); !slices.Equal(got, []string{"account"}) {
			t.Errorf("Automatic %s shows %q", r.key, got)
		}
		account := voiceField(r.key, "account")
		if help := m.fieldAt(catVoice, account).Description; !strings.HasPrefix(help, "Automatic uses ") || !strings.Contains(help, "Choose an account") {
			t.Errorf("Automatic %s does not say what it uses and how to change it: %q", r.key, help)
		}
		choose := func(id string) {
			m.categories[catVoice].Form.SetValue(account, ui.StringValue(id))
			m.syncVoiceForm(account)
		}
		choose("router")
		if got := rows(m, r.key); !slices.Contains(got, "model") || r.kind != voice.Transcription && !slices.Contains(got, "voice") {
			t.Errorf("a chosen account for %s shows only %q", r.key, got)
		}
		m.categories[catVoice].Form.SetValue(voiceField(r.key, "model"), ui.StringValue("typed/model"))
		m.syncVoiceForm(voiceField(r.key, "model"))
		choose("")
		if got := rows(m, r.key); !slices.Equal(got, []string{"account"}) {
			t.Errorf("%s is Automatic again and shows %q", r.key, got)
		}
	}
	var saved setting.Voice
	if m.collectVoice(&saved); saved != (setting.Voice{}) {
		t.Errorf("Automatic keeps the old choices: %+v", saved)
	}
	m = New(theme.DefaultDark(), setting.App{Accounts: router, Voice: setting.Voice{Speech: setting.VoiceRoute{Style: "calm"}}}, nil)
	if got := rows(m, "speech"); !slices.Contains(got, "style") {
		t.Errorf("a saved style is not visible: %q", got)
	}
	if got := rows(m, "conversation"); !slices.Equal(got, []string{"account"}) {
		t.Errorf("the style of one job opens another: %q", got)
	}
}

// A person with one OpenRouter account had to type a model ID. The list of the
// account must open in place, and a model of the list keeps its account.
func TestVoiceSettingsOfferTheModelsOfTheAccount(t *testing.T) {
	router := map[string]provider.Account{"router": {ID: "router", Label: "Router", ProviderID: "openrouter", APIKey: "x"}}
	m := New(theme.DefaultDark(), setting.App{Accounts: router}, nil)
	m.SelectCategory(catVoice)
	const model, speaker = "voice-speech-model", "voice-speech-voice"
	choose := func(account string) {
		m.categories[catVoice].Form.SetValue(account, ui.StringValue("router"))
		m.syncVoiceForm(account)
	}
	choose("voice-speech-account")
	row := m.fieldAt(catVoice, model)
	if row == nil || row.Type != ui.FieldSelect || !row.AllowCustomValue || !strings.HasPrefix(row.Options[0].Label, "Automatic: ") {
		t.Fatalf("no model list for the account: %+v", row)
	}
	open := m.OpenSelect(model)
	if open == nil || !row.Loading {
		t.Fatal("opening the row loads nothing")
	}
	request := open().(FetchVoiceModelsMsg)
	if request.Target != m || request.AccountID != "router" || request.Kind != "speech" {
		t.Fatalf("request %+v", request)
	}
	if m.OpenSelect(model) != nil {
		t.Error("a second open asks again")
	}
	before := len(row.Options)
	answer := VoiceModelsMsg{Target: m, AccountID: "router", Kind: "speech", Generation: request.Generation, Models: []voicelink.Model{
		{ID: "google/gemini-3.8-flash-tts", Name: "known already"}, {ID: "new/speaker", Name: "New Speaker", Voices: []string{"Ann", "Bob"}},
	}}
	stale := answer
	stale.Generation++
	for _, msg := range []VoiceModelsMsg{stale, answer} {
		updated, _ := m.Update(msg)
		*m = updated
	}
	row = m.fieldAt(catVoice, model)
	if last := row.Options[len(row.Options)-1]; row.Loading || len(row.Options) != before+1 || last.ID != "new/speaker" || last.Label != "New Speaker" {
		t.Fatalf("options %+v", row.Options)
	}
	form := m.categories[catVoice].Form
	form.SetValue(model, ui.StringValue("new/speaker"))
	m.syncVoiceForm(model)
	if got := m.value(catVoice, "voice-speech-account"); got != "router" {
		t.Errorf("the model lost its account: %q", got)
	}
	if voices := m.fieldAt(catVoice, speaker); voices == nil || len(voices.Options) != 3 || voices.Options[2].ID != "Bob" {
		t.Errorf("voices of the listed model: %+v", voices)
	}
	var saved setting.Voice
	m.collectVoice(&saved)
	if saved.Speech.Model != "new/speaker" || saved.Speech.AccountID != "router" || saved.Conversation.AccountID != "" {
		t.Errorf("saved %+v", saved)
	}
	// A failed request says why, and the row still takes a typed ID.
	choose("voice-conversation-account")
	open = m.OpenSelect("voice-conversation-model")
	request = open().(FetchVoiceModelsMsg)
	updated, _ := m.Update(VoiceModelsMsg{Target: m, AccountID: "router", Kind: "realtime", Generation: request.Generation, Problem: "The account refused."})
	*m = updated
	if row = m.fieldAt(catVoice, "voice-conversation-model"); row.Loading || len(row.Errors) != 1 || len(row.Options) < 2 {
		t.Errorf("failed list: %+v", row)
	}
	if m.OpenSelect("voice-conversation-model") == nil {
		t.Error("a failed list never loads again")
	}
}
