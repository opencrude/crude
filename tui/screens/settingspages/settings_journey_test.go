package settingspages

import (
	"fmt"
	"slices"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"

	"crude/agent/provider"
	"crude/tui/theme"
	"crude/tui/ui"
	"crude/types/setting"
)

func TestEverySettingsPageHasNarrowNavigation(t *testing.T) {
	th := theme.DefaultDark()
	for _, scope := range []setting.Scope{setting.ScopeApplication, setting.ScopeWorkspace} {
		settings := accountSettingsFixture()
		m := NewScoped(th, settings, nil, scope, settings, setting.WorkspaceOverrides{})
		for _, item := range m.NavigationItems() {
			page := Page(item.ID)
			if !page.Valid() {
				continue
			}
			t.Run(fmt.Sprintf("%v/%s", scope, page), func(t *testing.T) {
				m.SelectPage(page)
				s := NewSurface(th, m)
				h := ui.NewHost(th, s)
				s.SetFocusHandler(func(id ui.ComponentID) { h.Focus(id) })
				for _, size := range [][2]int{{120, 36}, {56, 20}, {34, 16}, {42, 20}, {92, 24}} {
					w, height := size[0], size[1]
					h.Resize(w, height)
					h.Layout()
					buf := newTestBuffer(w, height)
					h.Paint(buf)
					if w <= 60 && !strings.Contains(bufferPlain(buf), "Categories") {
						t.Fatalf("%dx%d no categories on %s:\n%s", w, height, page, bufferPlain(buf))
					}
					if form := s.activeForm(); form != nil && len(form.FieldStates()) > 0 {
						// A phone taps Find and Back. A desktop uses Ctrl+F and Esc,
						// so neither link takes room from the page.
						r := s.findLink.Bounds()
						if phone := w <= 60; phone == r.Empty() {
							t.Fatalf("%dx%d Find link shown=%v:\n%s", w, height, !r.Empty(), bufferPlain(buf))
						}
						if r.Empty() {
							h.Focus(form.ID())
							h.Handle(tea.KeyPressMsg{Code: 'f', Mod: tea.ModCtrl})
						} else {
							h.Handle(tea.MouseClickMsg{X: r.X + 1, Y: r.Y, Button: tea.MouseLeft})
						}
						h.Layout()
						if s.finder == nil || h.Focused() != s.finder.query.ID() {
							t.Fatalf("%dx%d Find did not take focus: %s", w, height, h.Focused())
						}
						if back := s.finder.back.Bounds(); (w <= 60) == back.Empty() {
							t.Fatalf("%dx%d Find Back shown=%v", w, height, !back.Empty())
						}
						before := s.ControlEditGeneration()
						h.Handle(tea.KeyPressMsg{Code: tea.KeyEsc})
						h.Layout()
						if s.finder != nil || h.Focused() != form.ID() || s.ControlEditGeneration() != before {
							t.Fatalf("%s: Back did not restore the form", page)
						}
					}
				}
			})
		}
	}
}

// Check the connection request without submitting a credential to a live lab.
func TestAccountWizardLabConnections(t *testing.T) {
	for _, tc := range []struct{ id, url, wire string }{
		{"xiaomi", "https://api.xiaomimimo.com/v1", "openai"},
		{"zai", "https://api.z.ai/api/paas/v4", "openai"},
		{"xai", "https://api.x.ai/v1", "openai-responses"},
		{"minimax", "https://api.minimax.io/v1", "openai"},
		{"groq", "https://api.groq.com/openai/v1", "openai"},
		{"ollama-cloud", "https://ollama.com/api", "ollama"},
	} {
		t.Run(tc.id, func(t *testing.T) {
			m := newTestModel(t, accountSettingsFixture())
			m.SelectPage(PageAccounts)
			s := NewSurface(theme.DefaultDark(), m)
			s.ShowAccountSetup()
			choice := s.form.Field(accountConnectPrefix + tc.id)
			if choice == nil {
				t.Fatal("missing connection")
			}
			s.HandleAction(ui.EventContext{}, ui.Action{ID: choice.FieldState().Target, Payload: choice.FieldState().ID})
			key := s.form.Field(fieldAPIKey)
			if key == nil || key.FieldState().Type != ui.FieldPassword || key.FieldState().Value.String() != "" || !key.FieldState().DescriptionImportant || s.form.Field(accountFieldEndpoint) != nil {
				t.Fatal("expected an empty masked key, portal and folded endpoint")
			}
			m.SetValueForTest(catAccounts, fieldAPIKey, "fixture-only")
			check := s.HandleAction(ui.EventContext{}, ui.Action{ID: "settings.account.check"})
			if check.Cmd == nil {
				t.Fatal("check missing")
			}
			request := check.Cmd().(FetchModelsMsg)
			c := request.Account.Connection
			if request.ProviderID != tc.id || c.ProviderURL != tc.url || c.APIStandard != tc.wire || c.AuthType != provider.AuthProtocol {
				t.Fatal("check did not use the chosen endpoint and protocol")
			}
		})
	}
}

// Add account is a wizard. It asks how to connect first, then shows only
// the fields that this connection needs. Back returns to the choice and
// keeps the draft. Custom asks for an address and needs no key.
func TestAccountWizardJourney(t *testing.T) {
	m := newTestModel(t, accountSettingsFixture())
	m.SelectPage(PageAccounts)
	s := NewSurface(theme.DefaultDark(), m)
	h := ui.NewHost(theme.DefaultDark(), s)
	s.SetFocusHandler(func(id ui.ComponentID) { h.Focus(id) })
	h.Resize(120, 40)
	paint := func() string {
		h.MarkLayout()
		h.Layout()
		buf := newTestBuffer(120, 40)
		h.Paint(buf)
		return bufferPlain(buf)
	}
	click := func(id string) ui.EventResult { return s.HandleAction(ui.EventContext{}, ui.Action{ID: id}) }
	connect := func(id string) {
		s.HandleAction(ui.EventContext{}, ui.Action{ID: "settings.account.connect", Payload: accountConnectPrefix + id})
		if m.accountEditor.connecting || m.accountEditor.seedID != id {
			t.Fatalf("choosing %s did not open its fields", id)
		}
	}
	sep := " " + theme.DefaultDark().Glyphs.BreadcrumbSep + " "

	s.ShowAccountSetup()
	draft := m.accountEditor
	if draft == nil || !draft.connecting || draft.draft.Label == "" || m.accountEditorDirty() {
		t.Fatal("Add account must open on the connection choice with a clean draft")
	}
	screen := paint()
	for _, want := range []string{"Accounts" + sep + "Add account", "Sign in with your browser", "Use an API key", "platform.openai.com", "Enter your server address", "Custom"} {
		if !strings.Contains(screen, want) {
			t.Fatalf("choice step missing %q:\n%s", want, screen)
		}
	}
	var choices []string
	for _, field := range m.accountView().Fields() {
		if id, ok := strings.CutPrefix(field.ID, accountConnectPrefix); ok {
			choices = append(choices, id)
		}
	}
	if got := strings.Join(choices, ","); got != "chatgpt,custom,openrouter,openai,anthropic,google,deepseek,mistral,alibaba,xiaomi,zai,xai,minimax,groq,ollama-cloud,"+
		"acp-claude-acp,acp-codex-acp,acp-gemini,acp-github-copilot-cli,acp-cursor,acp-opencode,acp-goose,acp-amp-acp,acp-qwen-code,acp-kimi-code,"+
		"acp-cline,acp-factory-droid,acp-auggie,acp-kiro,acp-mistral-vibe,acp-junie,acp-kilo,acp-devin,acp-agent,mcp-client" {
		t.Fatalf("connection choices: %s", got)
	}
	if strings.Contains(screen, "Sign in with ChatGPT") || click("settings.chatgpt.signin").Cmd != nil {
		t.Fatal("browser sign-in was available before choosing ChatGPT")
	}
	if labels := s.accountEditorBar.ButtonLabels(); len(labels) != 1 || !strings.Contains(labels[0], "Cancel") {
		t.Fatalf("choice step buttons: %q", labels)
	}
	if s.form.Field(fieldAccountLabel) != nil || s.form.Field(fieldAPIKey) != nil || click("settings.account.commit").Cmd != nil {
		t.Fatal("fields or Add appeared before a connection was chosen")
	}

	// ChatGPT signs in with the browser; Add waits for the sign-in.
	connect("chatgpt")
	screen = paint()
	if !strings.Contains(screen, "Accounts"+sep+"Add account"+sep+"ChatGPT") || strings.Contains(screen, "Step 2 of 2") || !strings.Contains(s.FieldHint(h.Focused()), "Step 2 of 2. Sign in") || s.form.Field(fieldAPIKey) != nil {
		t.Fatalf("ChatGPT step:\n%s", screen)
	}
	if s.accountEditorBar.ActionEnabled("settings.account.commit") || h.Focused() != s.controlID(WorkspaceSettingsAuthBarID) {
		t.Fatalf("ChatGPT step: Add active before sign-in or focus %q is not on Sign in", h.Focused())
	}
	pending := click("settings.chatgpt.signin")
	id := draft.draft.ID
	gen := m.authGeneration[id]
	if pending.Cmd == nil || !s.accountAuthBar.ActionEnabled("settings.chatgpt.stop") {
		t.Fatal("sign-in cannot be stopped")
	}
	click("settings.chatgpt.stop")
	m.Update(ChatGPTSignInResultMsg{Target: m, AccountID: id, Generation: gen, Creds: &provider.OAuthCredentials{AccessToken: "late"}})
	if draft.draft.OAuth != nil || m.authWaitingID != "" {
		t.Fatal("stopped sign-in applied")
	}

	// Back returns to the choice. Custom keeps the typed name.
	m.SetValueForTest(catAccounts, fieldAccountLabel, "My account")
	s.cancelSettings()
	if m.accountEditor != draft || !draft.connecting || strings.Contains(paint(), "Step 1 of 2") || !strings.Contains(s.FieldHint(s.accountEditorBar.ID()), "Step 1 of 2") {
		t.Fatal("Back on step 2 did not return to the choice")
	}
	connect("custom")
	view := s.form
	if view.Field(accountFieldEndpoint) == nil || view.Field(accountFieldProtocol) == nil || view.Field(fieldAPIKey) == nil || view.Field(accountFieldAuthType) != nil {
		t.Fatal("Custom must ask for the address, API format and an optional key, and keep authentication folded")
	}
	if draft.draft.ProviderID != "custom" || draft.draft.Label != "My account" || h.Focused() != s.form.ID() || s.form.HelpField().ID != accountFieldEndpoint {
		t.Fatal("Custom lost the name or did not focus the address")
	}
	m.SetValueForTest(catAccounts, accountFieldEndpoint, "http://localhost:11434/v1")
	if change, err := m.accountEditChange(); err != nil || change.After.Connection.AuthType != provider.AuthNone {
		t.Fatalf("Custom without a key must save a keyless connection: %v", err)
	}
	if check := click("settings.account.check").Cmd().(FetchModelsMsg); check.Account.Connection.AuthType != provider.AuthNone {
		t.Fatal("Check used a different authentication method from Add")
	}
	m.SetValueForTest(catAccounts, fieldAPIKey, "custom-test")
	if change, err := m.accountEditChange(); err != nil || change.After.Connection.AuthType != provider.AuthProtocol || change.After.APIKey != "custom-test" {
		t.Fatalf("Custom lost the key added after Check: %v", err)
	}

	// A lab keeps its address folded and needs a key.
	s.cancelSettings()
	connect("openai")
	view = s.form
	if view.Field(accountFieldEndpoint) != nil || !strings.Contains(view.Field(fieldAPIKey).FieldState().Description, "platform.openai.com") || s.form.HelpField().ID != fieldAPIKey {
		t.Fatal("a lab must show the key first and keep its address folded")
	}
	if _, err := m.accountEditChange(); err == nil {
		t.Fatal("a lab account was added without a key")
	}
	m.SetValueForTest(catAccounts, fieldAPIKey, "fixture-only")
	s.cancelSettings()
	connect("chatgpt")
	if draft.draft.APIKey != "" {
		t.Fatal("API key transferred between providers")
	}
	id, gen = m.SignInRequest()
	m.Update(ChatGPTSignInResultMsg{AccountID: id, Generation: gen, Creds: &provider.OAuthCredentials{AccessToken: "fixture-only"}})
	s.refreshForm()
	if !s.accountEditorBar.ActionEnabled("settings.account.commit") || m.accounts[id].ID != "" {
		t.Fatal("sign-in did not wait for explicit add")
	}
	if !s.form.FocusField("advanced") {
		t.Fatal("missing connection section")
	}
	h.Focus(s.form.ID())
	h.Handle(tea.KeyPressMsg{Code: tea.KeyEnter})
	if got := s.paneTitleParts(); strings.Join(got, "/") != "Accounts/Add account/ChatGPT" || s.form.Field(accountFieldAuthType) == nil || s.form.Field(fieldDialTimeout) == nil {
		t.Fatalf("Advanced must show all options without leaving the wizard: %q\n%s", got, paint())
	}
	h.Handle(tea.KeyPressMsg{Code: tea.KeyLeft})
	if m.accountEditor != draft || s.form.Field(accountFieldAuthType) != nil || draft.connecting || draft.draft.OAuth == nil {
		t.Fatal("folding the connection section discarded the signed-in draft")
	}
	if click("settings.account.commit").Cmd == nil {
		t.Fatalf("cannot add: %s", m.accountError)
	}
}

func TestSettingsFindOpensAdvancedAndFocusesMatch(t *testing.T) {
	for _, tc := range []struct {
		page                      Page
		record, search, id, other string
	}{
		{PageAccounts, "work", "request timeout", fieldDialTimeout, accountFieldHeaders},
		{PageLanguageTools, "go", "initialization options", lspFieldInitOptions, lspFieldSettings},
	} {
		m := newTestModel(t, accountSettingsFixture())
		m.SelectPage(tc.page)
		s := NewSurface(theme.DefaultDark(), m)
		s.RestoreRecord(tc.record)
		form := s.activeForm()
		if form == nil || form.Field(tc.id) != nil {
			t.Fatalf("%s: expected folded settings", tc.page)
		}
		s.beginFind()
		s.finder.search(tc.search)
		s.endFind(true)
		if s.finder != nil || form.Field(tc.id) == nil || form.HelpField().ID != tc.id || form.Field(tc.other) == nil {
			t.Fatalf("%s: Find did not open Advanced and focus %q", tc.page, tc.id)
		}
	}
}

func TestAccountWizardCustomFitsPhone(t *testing.T) {
	m := newTestModel(t, accountSettingsFixture())
	m.SelectPage(PageAccounts)
	th := theme.DefaultDark()
	s := NewSurface(th, m)
	h := ui.NewHost(th, s)
	s.SetFocusHandler(func(id ui.ComponentID) { h.Focus(id) })
	h.Resize(38, 15)
	s.ShowAccountSetup()
	paint := func() string {
		h.MarkLayout()
		h.Layout()
		buf := newTestBuffer(38, 15)
		h.Paint(buf)
		return bufferPlain(buf)
	}
	if text := paint(); !strings.Contains(text, "Custom") || strings.Contains(text, "Sign in with ChatGPT") {
		t.Fatal(text)
	}
	s.FocusForm()
	h.Handle(tea.KeyPressMsg{Code: tea.KeyDown})
	h.Handle(tea.KeyPressMsg{Code: tea.KeyEnter})
	text := paint()
	if !strings.Contains(text, "Add account "+th.Glyphs.BreadcrumbSep+" Custom") || !strings.Contains(text, "http://localhost:11434/v1") || !strings.Contains(text, "Optional") {
		t.Fatal(text)
	}
	if m.value(catAccounts, accountFieldEndpoint) != "" {
		t.Fatal("address example became an actual endpoint")
	}
}

// Check connection lists the draft's models through the agents' request
// path. A result for an older key is dropped, and a failure never blocks Add.
func TestAccountWizardChecksTheDraftConnection(t *testing.T) {
	m := newTestModel(t, accountSettingsFixture())
	m.SelectPage(PageAccounts)
	s := NewSurface(theme.DefaultDark(), m)
	s.ShowAccountSetup()
	s.HandleAction(ui.EventContext{}, ui.Action{ID: "settings.account.connect", Payload: accountConnectPrefix + "openai"})
	m.SetValueForTest(catAccounts, fieldAPIKey, "fixture-only")
	check := func() FetchModelsMsg {
		t.Helper()
		result := s.HandleAction(ui.EventContext{}, ui.Action{ID: "settings.account.check"})
		if result.Cmd == nil {
			t.Fatal("Check did not request the model list")
		}
		request, ok := result.Cmd().(FetchModelsMsg)
		if !ok || request.AccountID != m.accountEditor.draft.ID || request.Account.APIKey != m.accountEditor.draft.APIKey {
			t.Fatalf("check request: %+v", request)
		}
		return request
	}
	row := func() string { return s.form.Field(accountFieldCheck).FieldState().Label }
	if row() != "Check connection" {
		t.Fatalf("new draft check row: %q", row())
	}
	first := check()
	if first.Account.APIKey != "fixture-only" || row() != "Checking…" {
		t.Fatalf("check did not start: %q", row())
	}
	m.SetValueForTest(catAccounts, fieldAPIKey, "other-key")
	m.Update(ModelsMsg{Target: m, ProviderID: "openai", AccountID: first.AccountID, Generation: first.Generation, Models: []setting.ModelEntry{{ID: "a"}, {ID: "b"}}})
	if row() != "Check connection" {
		t.Fatalf("a result for the old key was applied: %q", row())
	}
	second := check()
	m.Update(ModelsErrorMsg{Target: m, ProviderID: "openai", AccountID: second.AccountID, Generation: second.Generation, Error: "The server rejected the key."})
	if field := s.form.Field(accountFieldCheck).FieldState(); row() != "Check again" || len(field.Errors) != 1 || field.Errors[0] != "The server rejected the key." {
		t.Fatalf("failed check: %q %q", row(), field.Errors)
	}
	if _, err := m.accountEditChange(); err != nil {
		t.Fatalf("a failed check blocked Add: %v", err)
	}
	third := check()
	m.Update(ModelsMsg{Target: m, ProviderID: "openai", AccountID: third.AccountID, Generation: third.Generation, Models: []setting.ModelEntry{{ID: "a"}, {ID: "b"}}})
	if field := s.form.Field(accountFieldCheck).FieldState(); row() != "Check again" || !field.DescriptionImportant || field.Description != "Connected · 2 models" {
		t.Fatalf("successful check: %q", row())
	}
}

func TestContextLimitWarningFollowsModelWithoutChangingOverride(t *testing.T) {
	m := newTestModel(t, accountSettingsFixture())
	m.setModelsForAccount("openrouter", "home", setting.ModelEntriesFromInfos([]provider.ModelInfo{{ID: "astra", ContextWindow: 272000, MaxContextWindow: 872000}, {ID: "second", ContextWindow: 128000}}))
	m.SetValueForTest(catMain, fieldModel, "astra")
	m.SetValueForTest(catMain, fieldCtxWindow, "1000000")
	f := m.categories[catMain].Form.Field(fieldCtxWindow)
	for _, want := range []string{"272000", "872000", "exceeds"} {
		if !strings.Contains(f.Description, want) {
			t.Fatalf("context: %q", f.Description)
		}
	}
	m.SetValueForTest(catMain, fieldModel, "second")
	if f.DescriptionImportant || f.Value.String() != "1000000" || f.Inherited {
		t.Fatal("stale limit or lost override")
	}
}

func TestSettingsMarkedAgentsUseExactGroup(t *testing.T) {
	cfg := accountSettingsFixture()
	cfg.Agents.AgentProfiles = map[string]setting.AgentProfile{"first": {Category: "crafter"}, "second": {Category: "researcher"}, "other": {Category: "errand"}}
	m := newTestModel(t, cfg)
	m.SelectPage(PageAgents)
	s := NewSurface(theme.DefaultDark(), m)
	table := s.agents.table
	table.Marks().Toggle("profile/first")
	table.Marks().Toggle("profile/second")
	action := func(label string) func() {
		t.Helper()
		menu := s.RowMenu(s.rowTarget("profile/first"), func(ui.EventResult) {}, nil)
		if menu == nil || menu.Title != "2 selected" {
			t.Fatal("missing group menu")
		}
		for _, section := range menu.Sections {
			for _, item := range section.Items {
				if item.Label == label {
					return item.Action
				}
			}
		}
		t.Fatalf("missing group operation %q", label)
		return nil
	}
	stale := action("Disable agents")
	table.Marks().Toggle("profile/second")
	stale()
	if m.agents.AgentProfiles["first"].Enabled != nil {
		t.Fatal("menu acted on a changed selection")
	}
	table.Marks().Toggle("profile/second")
	action("Disable agents")()
	saved := m.AppSettings().Agents.AgentProfiles
	for _, id := range []string{"first", "second"} {
		if p := saved[id]; p.Enabled == nil || *p.Enabled {
			t.Fatalf("%s was not disabled", id)
		}
	}
	// The agents stay in the list, so they stay checked for the next action.
	if saved["other"].Enabled != nil || table.Marks().Count() != 2 {
		t.Fatalf("unrelated profile changed or the group was released: %d checked", table.Marks().Count())
	}
}

// An agent program account asks only for a name and the agent: the agent
// signs in and calls its models by itself.
func TestAgentAccountWizardJourney(t *testing.T) {
	m := newTestModel(t, accountSettingsFixture())
	m.SelectPage(PageAccounts)
	s := NewSurface(theme.DefaultDark(), m)
	h := ui.NewHost(theme.DefaultDark(), s)
	s.SetFocusHandler(func(id ui.ComponentID) { h.Focus(id) })
	// The choice step lists every key site before the agent programs, so
	// give it the height of a tall window.
	h.Resize(120, 70)
	paint := func() string {
		h.MarkLayout()
		h.Layout()
		buf := newTestBuffer(120, 70)
		h.Paint(buf)
		return bufferPlain(buf)
	}
	s.ShowAccountSetup()
	if screen := paint(); !strings.Contains(screen, "Use an agent program") {
		t.Fatalf("choice step has no agent programs:\n%s", screen)
	}
	s.HandleAction(ui.EventContext{}, ui.Action{ID: "settings.account.connect", Payload: accountConnectPrefix + "acp-claude-acp"})
	draft := m.accountEditor
	if draft.connecting || draft.seedID != "acp-claude-acp" {
		t.Fatal("choosing an agent program did not open its fields")
	}
	view := s.form
	if field := m.fieldAt(catAccounts, accountFieldEndpoint); field == nil || field.Value.String() != "acp:claude-acp" {
		t.Fatalf("agent field: %+v", field)
	}
	if view.Field(fieldAPIKey) != nil || view.Field(accountFieldAuthType) != nil || view.Field(accountFieldProtocol) != nil || view.Field(accountFieldHeaders) != nil {
		t.Fatal("an agent account asks for API settings")
	}
	m.SetValueForTest(catAccounts, accountFieldEndpoint, "acp:command?path=/opt/agent")
	m.storeAccountEditorForm()
	connection := draft.draft.Connection
	if connection.ProviderURL != "acp:command?path=/opt/agent" || connection.APIStandard != provider.AgentProtocolID || connection.AuthType != provider.AuthNone {
		t.Fatalf("stored agent connection %+v", connection)
	}
	if problems := m.fieldAt(catAccounts, accountFieldEndpoint).Validator(ui.StringValue("https://example.com")); len(problems) == 0 {
		t.Fatal("a web address was accepted as an agent")
	}
}

// An agent account can use the models of another account. The form shows the
// two choices as two fields and saves one address.
func TestAgentAccountUsesTheModelsOfAnotherAccount(t *testing.T) {
	app := accountSettingsFixture()
	signedIn := app.Accounts["home"]
	signedIn.ID, signedIn.Label, signedIn.APIKey, signedIn.OAuth = "plan", "My plan", "", &provider.OAuthCredentials{AccessToken: "token"}
	app.Accounts["plan"] = signedIn
	m := newTestModel(t, app)
	m.SelectPage(PageAccounts)
	s := NewSurface(theme.DefaultDark(), m)
	s.ShowAccountSetup()
	s.HandleAction(ui.EventContext{}, ui.Action{ID: "settings.account.connect", Payload: accountConnectPrefix + "acp-gemini"})
	field := m.fieldAt(catAccounts, accountFieldAgentModels)
	if field == nil || field.Label != "Models from" {
		t.Fatalf("models field: %+v", field)
	}
	var offered []string
	for _, option := range field.Options {
		offered = append(offered, option.ID)
	}
	if offered[0] != "" || !slices.Contains(offered, "work") || !slices.Contains(offered, "home") || slices.Contains(offered, "plan") {
		t.Fatalf("offered accounts = %v", offered)
	}
	m.SetValueForTest(catAccounts, accountFieldAgentModels, "work")
	m.storeAccountEditorForm()
	if got := m.accountEditor.draft.Connection.ProviderURL; got != "acp:gemini?account=work" {
		t.Fatalf("stored address = %q", got)
	}
	m.rebuildAccountsForm()
	if address, models := m.value(catAccounts, accountFieldEndpoint), m.value(catAccounts, accountFieldAgentModels); address != "acp:gemini" || models != "work" {
		t.Fatalf("form shows %q and %q", address, models)
	}
	m.SetValueForTest(catAccounts, accountFieldAgentModels, "")
	m.storeAccountEditorForm()
	if got := m.accountEditor.draft.Connection.ProviderURL; got != "acp:gemini" {
		t.Fatalf("stored address = %q", got)
	}
	// Crude knows no way to give this agent another account's models.
	m.SetValueForTest(catAccounts, accountFieldEndpoint, "acp:cursor")
	if !m.agentModelsChanged(true) {
		t.Fatal("the form keeps the choice for an agent that has none")
	}
	m.storeAccountEditorForm()
	m.rebuildAccountsForm()
	if m.fieldAt(catAccounts, accountFieldAgentModels) != nil {
		t.Fatal("the form offers accounts that the agent cannot use")
	}
}

// An MCP client account is set up like any other account: choose it, set
// where its server listens, and copy its MCP address. A saved key stays
// hidden until the person asks for a new one.
func TestMCPClientAccountJourney(t *testing.T) {
	m := newTestModel(t, accountSettingsFixture())
	m.SelectPage(PageAccounts)
	s := NewSurface(theme.DefaultDark(), m)
	h := ui.NewHost(theme.DefaultDark(), s)
	s.SetFocusHandler(func(id ui.ComponentID) { h.Focus(id) })
	h.Resize(120, 70)
	paint := func() string {
		h.MarkLayout()
		h.Layout()
		buf := newTestBuffer(120, 70)
		h.Paint(buf)
		return bufferPlain(buf)
	}
	s.ShowAccountSetup()
	paint()
	var section, choice bool
	for _, field := range m.accountView().Fields() {
		section = section || field.Label == "Let an app drive Crude"
		choice = choice || field.ID == accountConnectPrefix+provider.DrivenTemplateID && field.Label == "MCP client"
	}
	if !section || !choice {
		t.Fatal("the choice step has no MCP client")
	}
	s.HandleAction(ui.EventContext{}, ui.Action{ID: "settings.account.connect", Payload: accountConnectPrefix + provider.DrivenTemplateID})
	if screen := paint(); !strings.Contains(screen, "MCP address") || !strings.Contains(screen, "Listen address") {
		t.Fatalf("the MCP client form is not shown:\n%s", screen)
	}
	draft := m.accountEditor
	if draft.connecting || draft.seedID != provider.DrivenTemplateID || len(draft.draft.APIKey) < 16 || draft.drivenKey != draft.draft.APIKey {
		t.Fatalf("choosing MCP client did not open its fields with a key: %+v", draft)
	}
	view := s.form
	if view.Field(fieldAPIKey) != nil || view.Field(accountFieldProtocol) != nil || view.Field(accountFieldHeaders) != nil {
		t.Fatal("an MCP client account asks for model API settings")
	}
	shown := m.fieldAt(catAccounts, fieldDrivenAddress)
	if shown == nil || shown.Value.String() != "http://127.0.0.1:7341/mcp/"+draft.draft.APIKey {
		t.Fatalf("MCP address field: %+v", shown)
	}
	m.SetValueForTest(catAccounts, fieldDrivenListen, "100.64.0.7:7400")
	m.SetValueForTest(catAccounts, fieldDrivenURL, "https://box.tailnet.ts.net/")
	m.storeAccountEditorForm()
	connection := draft.draft.Connection
	address, err := provider.ParseDrivenAddress(connection.ProviderURL)
	if err != nil || address.Listen != "100.64.0.7:7400" || address.PublicURL != "https://box.tailnet.ts.net" || connection.APIStandard != provider.DrivenProtocolID || connection.AuthType != provider.AuthNone {
		t.Fatalf("stored connection %+v (%v)", connection, err)
	}
	if got := m.fieldAt(catAccounts, fieldDrivenAddress).Value.String(); got != "https://box.tailnet.ts.net/mcp/"+draft.draft.APIKey {
		t.Fatalf("MCP address after edit = %q", got)
	}
	if problems := m.fieldAt(catAccounts, fieldDrivenListen).Validator(ui.StringValue("nowhere")); len(problems) == 0 {
		t.Fatal("a listen address without a port was accepted")
	}
	if err := draft.draft.Connection.Validate(); err != nil {
		t.Fatalf("the draft does not validate: %v", err)
	}

	// A saved account keeps its key hidden.
	saved := draft.draft
	saved.APIKey = setting.StoredSecret
	settings := accountSettingsFixture()
	settings.Accounts[saved.ID] = saved
	m = newTestModel(t, settings)
	m.SelectPage(PageAccounts)
	m.accountID = saved.ID
	if err := m.beginAccountEdit(false, ""); err != nil {
		t.Fatal(err)
	}
	if got := m.fieldAt(catAccounts, fieldDrivenAddress).Value.String(); strings.Contains(got, "/mcp/") {
		t.Fatalf("a saved key is shown: %q", got)
	}
	m.storeAccountEditorForm()
	if m.accountEditor.draft.APIKey != setting.StoredSecret {
		t.Fatal("editing a saved account changed its key")
	}
	m.SetValueForTest(catAccounts, fieldDrivenNewKey, "on")
	m.storeAccountEditorForm()
	fresh := m.accountEditor.draft.APIKey
	if fresh == setting.StoredSecret || len(fresh) < 16 || !strings.HasSuffix(m.fieldAt(catAccounts, fieldDrivenAddress).Value.String(), "/mcp/"+fresh) {
		t.Fatalf("a new key was not made and shown: %q", fresh)
	}
	m.SetValueForTest(catAccounts, fieldDrivenNewKey, "off")
	m.storeAccountEditorForm()
	if m.accountEditor.draft.APIKey != setting.StoredSecret {
		t.Fatal("turning New access key off did not keep the saved key")
	}
}
