package settingspages

import (
	"fmt"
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
						r := s.findLink.Bounds()
						if r.Empty() {
							t.Fatalf("missing Find: %s", bufferPlain(buf))
						}
						h.Handle(tea.MouseClickMsg{X: r.X + 1, Y: r.Y, Button: tea.MouseLeft})
						h.Layout()
						if s.finder == nil || h.Focused() != s.finder.query.ID() {
							t.Fatalf("%dx%d Find did not take focus: %s", w, height, h.Focused())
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

func TestAccountChoicesAndBrowserJourney(t *testing.T) {
	m := newTestModel(t, accountSettingsFixture())
	m.SelectPage(PageAccounts)
	s := NewSurface(theme.DefaultDark(), m)
	s.ShowAccountSetup()
	draft := m.accountEditor
	if draft == nil || draft.seedID != "chatgpt" || draft.draft.Label == "" || m.accountEditorDirty() {
		t.Fatal("new draft needs a clean suggested name and browser setup")
	}
	opts := m.accountView().Field(accountFieldSeed).Options
	want := []string{"chatgpt", "openrouter", "openai", "anthropic", "google", "deepseek", "mistral", "alibaba", "custom"}
	if len(opts) != len(want) || opts[0].Detail != "Browser sign-in" || opts[len(opts)-1].Label != "Custom" {
		t.Fatalf("connection methods: %+v", opts)
	}
	for i, opt := range opts {
		if opt.ID != want[i] || i > 0 && i < len(want)-1 && !strings.HasSuffix(opt.Label, " API key") {
			t.Fatalf("connection method %d: %+v", i, opt)
		}
	}
	if s.form.Field(accountFieldHeaders) != nil || s.accountEditorBar.ActionEnabled("settings.account.commit") {
		t.Fatal("advanced options or commit active before sign-in")
	}
	click := func(id string) ui.EventResult { return s.HandleAction(ui.EventContext{}, ui.Action{ID: id}) }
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
	m.SetValueForTest(catAccounts, fieldAccountLabel, "My account")
	m.SetValueForTest(catAccounts, accountFieldSeed, "custom")
	if m.accountView().Field(accountFieldEndpoint) == nil || m.accountView().Field(accountFieldProtocol) == nil || m.accountView().Field(accountFieldAuthType) == nil {
		t.Fatal("Custom needs direct access to the connection")
	}
	if draft.draft.ProviderID != "custom" || draft.draft.Label != "My account" || m.accountView().Field(fieldAPIKey) == nil {
		t.Fatal("provider or label lost")
	}
	m.SetValueForTest(catAccounts, fieldAPIKey, "fixture-only")
	m.SetValueForTest(catAccounts, accountFieldSeed, "chatgpt")
	s.refreshForm()
	if draft.draft.APIKey != "" {
		t.Fatal("API key transferred between providers")
	}
	id, gen = m.SignInRequest()
	m.Update(ChatGPTSignInResultMsg{AccountID: id, Generation: gen, Creds: &provider.OAuthCredentials{AccessToken: "fixture-only"}})
	s.refreshForm()
	if !s.accountEditorBar.ActionEnabled("settings.account.commit") || m.accounts[id].ID != "" {
		t.Fatal("sign-in did not wait for explicit add")
	}
	click("settings.account.advanced")
	click("settings.breadcrumb.back")
	if m.accountEditor != draft || draft.advanced || draft.draft.OAuth == nil {
		t.Fatal("advanced Back discarded the signed-in draft")
	}
	if click("settings.account.commit").Cmd == nil {
		t.Fatalf("cannot add: %s", m.accountError)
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
	if saved["other"].Enabled != nil || table.Marks().Count() != 0 {
		t.Fatal("unrelated profile changed or group not released")
	}
}
