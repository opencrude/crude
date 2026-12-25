package settingspages

import (
	"slices"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"

	"crude/agent/provider"
	"crude/tui/theme"
	"crude/tui/ui"
	"crude/types/setting"
)

func routingAccount(t *testing.T, providerID, endpoint, wire string, w, h int) (*Model, *WorkspaceSettingsSurface, *ui.Host) {
	t.Helper()
	th := theme.DefaultDark()
	connection := provider.CloneTemplate(provider.DefaultTemplates()[providerID])
	connection.ProviderURL, connection.APIStandard = endpoint, wire
	account := provider.Account{ID: "test-account", ProviderID: providerID, Label: "Routing test", Connection: connection, APIKey: "fixture"}
	model := New(th, setting.App{Accounts: map[string]provider.Account{account.ID: account}}, nil)
	body := NewSurface(th, model)
	openAccounts(body)
	host := ui.NewHost(th, body)
	body.SetFocusHandler(func(id ui.ComponentID) { host.Focus(id) })
	host.Resize(w, h)
	host.Layout()
	body.HandleAction(ui.EventContext{}, ui.Action{ID: "settings.account.edit"})
	host.MarkLayout()
	host.Layout()
	return model, body, host
}

func routingAction(s *WorkspaceSettingsSurface, id string) ui.EventResult {
	return s.HandleAction(ui.EventContext{}, ui.Action{ID: id})
}

func routingPaint(host *ui.Host, w, h int) string {
	host.MarkLayout()
	host.Layout()
	buf := newTestBuffer(w, h)
	host.Paint(buf)
	return bufferPlain(buf)
}

func routingFocus(t *testing.T, s *WorkspaceSettingsSurface, host *ui.Host, id string) {
	t.Helper()
	if !s.form.FocusField(id) {
		t.Fatalf("cannot focus %s", id)
	}
	s.FocusForm()
	host.MarkLayout()
	host.Layout()
}

func routingKey(host *ui.Host, code rune) ui.EventResult {
	return host.Handle(tea.KeyPressMsg{Code: code})
}

func routingPick(t *testing.T, s *WorkspaceSettingsSurface, host *ui.Host, field, query string) ui.EventResult {
	t.Helper()
	routingFocus(t, s, host, field)
	result := routingKey(host, tea.KeyEnter)
	if !s.form.Field(field).SelectOpen() {
		t.Fatalf("%s did not open its shared picker", field)
	}
	host.Handle(tea.PasteMsg{Content: query})
	routingKey(host, tea.KeyEnter)
	return result
}

func TestOpenRouterAccountFormGateUsesAccountNotWire(t *testing.T) {
	for _, tt := range []struct {
		id, endpoint, wire string
		shown              bool
	}{
		{"openrouter", "https://my-gateway.example/v1", "anthropic", true},
		{"custom", "https://eu.openrouter.ai/api/v1", "openai-responses", true},
		{"custom", "https://openrouter.ai.example/api/v1", "openai", false},
		{"custom", "https://my-gateway.example/v1", "openai", false},
	} {
		t.Run(tt.endpoint, func(t *testing.T) {
			_, s, h := routingAccount(t, tt.id, tt.endpoint, tt.wire, 100, 26)
			frame := routingPaint(h, 100, 26)
			if strings.Contains(frame, openRouterTitle) != tt.shown {
				t.Fatalf("routing presence does not match the account capability:\n%s", frame)
			}
			if tt.id == "custom" && !tt.shown {
				routingFocus(t, s, h, accountFieldEndpoint)
				h.Handle(tea.KeyPressMsg{Code: 'a', Mod: tea.ModCtrl})
				h.Handle(tea.PasteMsg{Content: "https://openrouter.ai/api/v1"})
				if got := routingPaint(h, 100, 26); !strings.Contains(got, openRouterTitle) {
					t.Fatalf("changing a Custom address to OpenRouter did not show routing:\n%s", got)
				}
			}
		})
	}
}

func TestOpenRouterRoutingDraftJourney(t *testing.T) {
	const w, h = 104, 35
	const custom = "my-private-provider/region"
	const modelID = "private/model:exact"
	m, s, host := routingAccount(t, "openrouter", "https://openrouter.ai/api/v1", "openai", w, h)
	routingFocus(t, s, host, openRouterNav)
	routingKey(host, tea.KeyEnter)
	if paint := routingPaint(host, w, h); !strings.Contains(paint, "A provider change can miss the cache") ||
		!strings.Contains(paint, "Account defaults") || strings.Contains(paint, "Extra JSON") {
		t.Fatalf("missing routing context or showing unrelated connection fields:\n%s", paint)
	}
	routingPick(t, s, host, "openrouter-only", custom)
	routingKey(host, tea.KeyEsc)
	if got := m.accountView().Field("openrouter-only").Value.Strings(); !slices.Equal(got, []string{custom}) {
		t.Fatalf("custom provider selection = %v", got)
	}
	if got := routingPaint(host, w, h); !strings.Contains(got, custom) {
		t.Fatalf("selected custom provider is not visible:\n%s", got)
	}
	routingPick(t, s, host, "openrouter-order", custom)
	routingKey(host, tea.KeyEsc)
	route := m.accountView()
	route.SetValue("openrouter-max-input", ui.StringValue("0.5"))
	route.SetValue("openrouter-fallbacks", ui.StringValue("deny"))

	models := routingPick(t, s, host, openRouterScope, modelID)
	if models.Cmd == nil {
		t.Fatal("routing model picker did not request the account catalog")
	}
	req, ok := models.Cmd().(FetchModelsMsg)
	if !ok || req.AccountID != "test-account" || req.StandardID != "openai" {
		t.Fatalf("routing model picker did not reuse the account fetch: %+v", req)
	}
	m.Update(ModelsMsg{Target: m, ProviderID: req.ProviderID, AccountID: req.AccountID, Generation: req.Generation,
		Models: []setting.ModelEntry{{ID: "catalog/model", Name: "Catalog model", InputPrice: 1e-6}}})
	s.refreshForm()
	for _, id := range []string{"catalog/model", modelID} {
		if !slices.ContainsFunc(m.accountView().Field(openRouterScope).Options, func(o ui.FormOption) bool { return o.ID == id }) {
			t.Fatalf("missing model choice %s", id)
		}
	}

	modelForm := m.accountView()
	modelForm.SetValue("openrouter-only", ui.StringsValue([]string{"outside"}))
	if result := routingAction(s, "settings.account.commit"); result.Cmd != nil || !strings.Contains(m.accountError, "outside the account") ||
		!m.accountView().Field(openRouterScope).HasErrors() {
		t.Fatalf("account allowlist did not block a broader model rule: %q", m.accountError)
	}
	modelForm.SetValue("openrouter-only", ui.StringsValue([]string{custom}))
	modelForm.SetValue("openrouter-max-input", ui.StringValue("0.6"))
	if result := routingAction(s, "settings.account.commit"); result.Cmd != nil || !strings.Contains(m.accountError, "exceeds the account") {
		t.Fatalf("account price limit did not block a broader model rule: %q", m.accountError)
	}

	// Invalid typed text remains in the selected model draft, even across a
	// model switch and after leaving and returning to the routing subpage.
	modelForm.SetValue("openrouter-max-input", ui.StringValue("1.2.3"))
	routingPick(t, s, host, openRouterScope, "Account defaults")
	if got := m.accountView().Field("openrouter-max-input").Value.String(); got != "0.5" {
		t.Fatalf("editing a model changed account defaults: %q", got)
	}
	routingAction(s, "settings.cancel")
	if s.form.Field("openrouter-max-input") != nil || !m.accountEditorDirty() {
		t.Fatal("leaving the routing subpage did not retain the account draft")
	}
	routingAction(s, openRouterOpen)
	if result := routingAction(s, "settings.account.commit"); result.Cmd != nil || m.accountView().Field("openrouter-max-input").Value.String() != "1.2.3" ||
		!m.accountView().Field("openrouter-max-input").HasErrors() || s.form.Field("openrouter-max-input") == nil {
		t.Fatalf("invalid model price was lost or not revealed: %q", m.accountError)
	}
	m.accountView().SetValue("openrouter-max-input", ui.StringValue("0"))
	m.accountView().SetValue("openrouter-min-throughput-p50", ui.StringValue("35"))
	m.accountView().SetValue("openrouter-max-latency-p99", ui.StringValue("2.5"))
	m.accountView().SetValue("openrouter-zdr", ui.StringValue("on"))

	change := routingCommit(t, s)
	routing := change.After.Connection.OpenRouter
	modelRule := routing.Models[modelID]
	effective, err := routing.Effective(modelID)
	if err != nil || !slices.Equal(routing.Default.Order, []string{custom}) || modelRule.MaxInputPrice == nil ||
		effective.MinThroughput["p50"] != 35 || effective.MaxLatency["p99"] != 2.5 ||
		*modelRule.MaxInputPrice != 0 || !modelRule.ZDR || effective.AllowFallbacks == nil || *effective.AllowFallbacks {
		t.Fatalf("routing did not survive the normal account commit: %+v / %+v, %v", routing, effective, err)
	}
	if m.accounts[change.ID].Connection.OpenRouter != nil {
		t.Fatal("draft edits bypassed the account commit")
	}
	m.Update(AccountChangeResultMsg{Target: m, Change: change, Settings: setting.App{Accounts: map[string]provider.Account{change.ID: *change.After}}})
	s.SetModel(m)
	routingAction(s, "settings.account.edit")
	routingAction(s, openRouterOpen)
	routingPick(t, s, host, openRouterScope, modelID)
	if got := m.accountView().Field("openrouter-max-input").Value.String(); got != "0" {
		t.Fatalf("saved model limit did not reopen: %q", got)
	}
	if got := m.accountView().Field("openrouter-max-latency-p99").Value.String(); got != "2.5" {
		t.Fatalf("saved performance target did not reopen: %q", got)
	}
	routingAction(s, openRouterRemove)
	change = routingCommit(t, s)
	if got := change.After.Connection.OpenRouter; len(got.Models) != 0 || got.Default.MaxInputPrice == nil || *got.Default.MaxInputPrice != 0.5 {
		t.Fatalf("removing a model rule altered the defaults: %+v", got)
	}
}

func routingCommit(t *testing.T, s *WorkspaceSettingsSurface) setting.AccountChange {
	t.Helper()
	result := routingAction(s, "settings.account.commit")
	if result.Cmd == nil {
		t.Fatalf("account did not submit: %s", s.model.accountError)
	}
	msg, ok := result.Cmd().(AccountChangeMsg)
	if !ok {
		t.Fatal("routing used a second save path")
	}
	return msg.Change
}

func TestOpenRouterRoutingFitsShortAndNarrowAccountPage(t *testing.T) {
	const w, h = 48, 18
	_, s, host := routingAccount(t, "openrouter", "https://openrouter.ai/api/v1", "openai", w, h)
	routingAction(s, openRouterOpen)
	paint := routingPaint(host, w, h)
	if !strings.Contains(paint, "Rules for") || !strings.Contains(paint, "Update account") ||
		!strings.Contains(paint, "OpenRouter routing") || !strings.Contains(paint, "miss the cache") {
		t.Fatalf("routing lost its controls or cache warning at phone width:\n%s", paint)
	}
	routingPick(t, s, host, openRouterScope, "owner/model")
	paint = routingPaint(host, w, h)
	if !strings.Contains(paint, "Remove model rule") || !strings.Contains(paint, "Update account") {
		t.Fatalf("model actions are not accessible at phone width:\n%s", paint)
	}
	routingKey(host, tea.KeyEsc)
	if s.form.Field(openRouterNav) == nil {
		t.Fatal("Esc did not return to the account editor")
	}
}

func TestOpenRouterDirectoryFollowsTheOpenDraft(t *testing.T) {
	const w, h = 118, 36
	m, s, host := routingAccount(t, "openrouter", "https://studio.example/v1", "anthropic", w, h)
	request := func(result ui.EventResult, model string) FetchOpenRouterMsg {
		t.Helper()
		if result.Cmd == nil {
			t.Fatalf("no provider request for %q", model)
		}
		req, ok := result.Cmd().(FetchOpenRouterMsg)
		if !ok || req.ModelID != model || req.Target != m || req.Account.Connection.ProviderURL != "https://studio.example/v1" {
			t.Fatalf("provider request did not capture the draft and scope %q", model)
		}
		return req
	}
	switchTo := func(id string) FetchOpenRouterMsg {
		t.Helper()
		routingFocus(t, s, host, openRouterScope)
		routingKey(host, tea.KeyEnter)
		host.Handle(tea.PasteMsg{Content: id})
		return request(routingKey(host, tea.KeyEnter), id)
	}
	deliver := func(req FetchOpenRouterMsg, directory provider.OpenRouterDirectory, failed bool) {
		m.Update(OpenRouterDirectoryMsg{Target: m, Generation: req.Generation, Directory: directory, Failed: failed})
		s.SetModel(m)
	}
	start := request(routingAction(s, openRouterOpen), "")
	deliver(start, provider.OpenRouterDirectory{Providers: []string{"new-host", "other-host"}}, false)
	for _, field := range providerFields {
		opts := m.accountView().Field(field).Options
		if len(opts) != 2 || opts[0].ID != "new-host" {
			t.Fatalf("%s did not use the fetched directory: %+v", field, opts)
		}
	}
	previous := switchTo("studio/first")
	current := switchTo("studio/second")
	if previous.Context.Err() == nil {
		t.Fatal("model change left the old request running")
	}
	deliver(previous, provider.OpenRouterDirectory{Providers: []string{"wrong-host"}}, false)
	only := m.accountView().Field("openrouter-only")
	if !only.Loading || len(only.Options) != 0 {
		t.Fatalf("wrong scope filled the list: %+v", only.Options)
	}
	routingFocus(t, s, host, only.ID)
	routingKey(host, tea.KeyEnter)
	host.Handle(tea.PasteMsg{Content: "host/eu"})
	directory := provider.OpenRouterDirectory{
		Providers: []string{"host", "host/eu", "host/us"},
		Endpoints: []provider.OpenRouterEndpoint{
			{Tag: "host/eu", Uptime: new(99.5), Input: new(1.2e-6), Output: new(3e-6), CacheRead: new(0.)},
			{Tag: "host/us", Input: new(2e-6), Output: new(6e-6)},
		},
	}
	deliver(current, directory, false)
	paint := routingPaint(host, w, h)
	for _, want := range []string{"host/eu", "99.5% uptime", "Provider", "$1.20", "$3", "$0", "Cache/1M", "[ ]"} {
		if !strings.Contains(paint, want) || strings.Contains(paint, "host/us") {
			t.Fatalf("refresh lost the filter or %q:\n%s", want, paint)
		}
	}
	routingKey(host, tea.KeyEnter)
	if !slices.Equal(only.Value.Strings(), []string{"host/eu"}) || !strings.Contains(routingPaint(host, w, h), "[x]") {
		t.Fatalf("did not select the priced endpoint: %v", only.Value.Strings())
	}
	routingKey(host, tea.KeyEsc)
	routingKey(host, tea.KeyEsc)
	retry := request(routingKey(host, tea.KeyEnter), "studio/second")
	directory.Stale = true
	deliver(retry, directory, false)
	if paint := routingPaint(host, w, h); !strings.Contains(paint, "saved provider IDs") || strings.Contains(paint, "$1.20") {
		t.Fatalf("stale rates visible or offline notice missing:\n%s", paint)
	}
	routingKey(host, tea.KeyEsc)
	retry = request(routingKey(host, tea.KeyEnter), "studio/second")
	deliver(retry, provider.OpenRouterDirectory{}, true)
	if paint := routingPaint(host, w, h); !strings.Contains(paint, "Could not list providers") || !strings.Contains(paint, "host/eu") {
		t.Fatalf("failure lost selection or recovery guidance:\n%s", paint)
	}
	host.Handle(tea.PasteMsg{Content: "private/site"})
	routingKey(host, tea.KeyEnter)
	routingKey(host, tea.KeyEsc)
	routingKey(host, tea.KeyEsc)
	pending := request(routingKey(host, tea.KeyEnter), "studio/second")
	routingKey(host, tea.KeyEsc)
	routingAction(s, "settings.cancel")
	if pending.Context.Err() == nil {
		t.Fatal("leaving the routing page did not cancel its request")
	}
	deliver(pending, provider.OpenRouterDirectory{Providers: []string{"unexpected"}}, false)
	saved := routingCommit(t, s).After.Connection.OpenRouter
	if saved == nil || !slices.Equal(saved.Models["studio/second"].Only, []string{"host/eu", "private/site"}) || len(saved.Models) != 1 {
		t.Fatalf("provider discovery changed the submitted routing rules: %+v", saved)
	}
}
