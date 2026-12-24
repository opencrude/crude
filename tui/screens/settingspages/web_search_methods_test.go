package settingspages

import (
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"

	"crude/agent/provider"
	"crude/tui/ui"
	captypes "crude/types/capability"
	"crude/types/setting"
)

func TestWebSearchAccountReplacementKeepsOpenDraft(t *testing.T) {
	model, root, host, _ := webSearchFixture(t)
	completeCapability(model, root.capCatalog, capabilityRequest(t, root.OpenWebSearchMethods()), "")
	paint := func() string { return bufferPlain(paintCapabilityStore(host, 130, 36)) }
	click := func(label string) ui.EventResult {
		t.Helper()
		x, y := storeTextPoint(t, paintCapabilityStore(host, 130, 36), label)
		return host.Handle(tea.MouseClickMsg{X: x + 1, Y: y, Button: tea.MouseLeft})
	}
	key := func(code rune) { host.Handle(tea.KeyPressMsg{Code: code}) }
	click("[ Add method ]")
	form := model.capabilityDraft
	root.capCatalog.form.FocusField(webRouteOn)
	key(tea.KeySpace)
	key(tea.KeyTab)
	key(tea.KeyEnter)
	click("Ollama Fixture")
	key(tea.KeyEnter)
	if !strings.Contains(paint(), "Gateway Responses") {
		t.Fatal("account picker is not open")
	}
	router := provider.Account{ID: "router", ProviderID: "openrouter", Label: "OpenRouter", Connection: provider.DefaultTemplates()["openrouter"]}
	model.AdoptAccounts(map[string]provider.Account{router.ID: router})
	if got := paint(); !strings.Contains(got, "OpenRouter") || strings.Contains(got, "Gateway Responses") || !strings.Contains(got, "unavailable") {
		t.Fatalf("the open picker did not replace the account choices:\n%s", got)
	}
	if _, err := root.capCatalog.webRouteDraft(); err == nil {
		t.Fatal("removed account still accepted")
	}
	chosen := click("OpenRouter")
	if chosen.Cmd == nil || model.capabilityDraft != form || ui.BoolFieldValue(form.Field(webRouteOn)) {
		t.Fatal("choosing the new account lost the draft or failed to list models")
	}
	load := chosen.Cmd().(FetchModelsMsg)
	key(tea.KeyTab)
	key(tea.KeyEnter)
	if got := paint(); strings.Contains(got, "Choose an account first") {
		t.Fatalf("model filter still asks for the account:\n%s", got)
	}
	router.Connection.ProviderURL = "https://proxy.example/api/v1"
	model.AdoptAccounts(map[string]provider.Account{router.ID: router})
	model.Update(ModelsMsg{ProviderID: load.ProviderID, AccountID: load.AccountID, Generation: load.Generation, Models: []setting.ModelEntry{{ID: "stale-model"}}})
	field := form.Field(webRouteModel)
	if got := paint(); field.Loading || field.Disabled || len(field.Options) != 0 || strings.Contains(got, "stale-model") || model.capabilityPending != nil {
		t.Fatalf("the old connection still owns the model picker:\n%s", got)
	}
}

func TestOpenRouterWebSearchMethodsAccountPicker(t *testing.T) {
	model, root, host, snapshot := webSearchFixture(t)
	defaultConnection := provider.DefaultTemplates()["openrouter"]
	responses := provider.CloneTemplate(defaultConnection)
	responses.APIStandard = "openai-responses"
	model.accounts = map[string]provider.Account{
		"chat-default": {ID: "chat-default", ProviderID: "custom", Label: "OpenRouter Default", Connection: defaultConnection},
		"responses":    {ID: "responses", ProviderID: "custom", Label: "OpenRouter Responses", Connection: responses},
		"other-chat":   {ID: "other-chat", ProviderID: "custom", Label: "Generic Chat", Connection: provider.Template{APIStandard: "openai", ProviderURL: "https://example.net/v1"}},
		"oauth":        {ID: "oauth", ProviderID: "openrouter", Label: "OpenRouter OAuth", Connection: defaultConnection, OAuth: &provider.OAuthCredentials{}},
	}
	completeCapability(model, root.capCatalog, capabilityRequest(t, root.OpenWebSearchMethods()), "")
	paint := func() string { return bufferPlain(paintCapabilityStore(host, 130, 36)) }
	click := func(label string) ui.EventResult {
		t.Helper()
		buffer := paintCapabilityStore(host, 130, 36)
		x, y := storeTextPoint(t, buffer, label)
		return host.Handle(tea.MouseClickMsg{X: x + 1, Y: y, Button: tea.MouseLeft})
	}
	if cmd := click("[ Add method ]").Cmd; cmd != nil {
		t.Fatal("opening an empty method started a request")
	}
	host.Handle(tea.KeyPressMsg{Code: tea.KeyEnter})
	if got := paint(); !strings.Contains(got, "OpenRouter Default") || !strings.Contains(got, "OpenRouter Responses") ||
		strings.Contains(got, "Generic Chat") || strings.Contains(got, "OpenRouter OAuth") {
		t.Fatalf("picker did not follow the saved connection's search capability:\n%s", got)
	}
	const accountID, modelID = "chat-default", "owner/search-model"
	selected := click("OpenRouter Default")
	if selected.Cmd == nil {
		t.Fatal("selecting the account did not request its model catalog")
	}
	load, ok := selected.Cmd().(FetchModelsMsg)
	if !ok || load.AccountID != accountID || model.capabilityPending != nil || model.capabilityDraft.Field(webRouteModel).Disabled {
		t.Fatalf("choosing OpenRouter did not enable the model without starting a search: %+v", load)
	}
	host.Handle(tea.KeyPressMsg{Code: tea.KeyTab})
	host.Handle(tea.KeyPressMsg{Code: tea.KeyEnter})
	// The same listing also updates service tiers on the Settings topic.
	// That publication can arrive before the list response itself.
	roster := provider.CloneAccounts(model.accounts)
	account := roster[accountID]
	account.ModelTiers = provider.TierRoster{modelID: {Offered: []string{"standard"}}}
	roster[accountID] = account
	model.AdoptAccounts(roster)
	model.Update(ModelsMsg{ProviderID: load.ProviderID, AccountID: load.AccountID, Generation: load.Generation, Models: []setting.ModelEntry{{ID: modelID}}})
	if got := paint(); !strings.Contains(got, modelID) {
		t.Fatalf("service tier refresh discarded the pending model list:\n%s", got)
	}
	host.Handle(tea.KeyPressMsg{Code: tea.KeyEnter})
	request := capabilityRequest(t, click("[ Update method ]"))
	route := request.Action.WebSearchRoute
	if request.Action.Operation != captypes.SaveWebSearchRoute || request.Action.Scope != captypes.ScopeApplication ||
		route == nil || route.Account != accountID || route.Model != modelID || route.Disabled {
		t.Fatalf("Save requested the wrong search method: %+v", request.Action)
	}
	snapshot.Generation++
	snapshot.Settings.WebSearchRoutes = []captypes.WebSearchRoute{*route}
	snapshot.WebSearch = map[string]captypes.WebSearchObservation{route.ID: {Working: true, Results: 1, At: 1}}
	model.applyCapabilityResult(CapabilityResultMsg{Target: model, Sequence: request.Sequence, Snapshot: snapshot})
	root.capCatalog.consumeResult()
	if got := paint(); !strings.Contains(got, "On · Working") || !strings.Contains(got, modelID) {
		t.Fatalf("saved method or observation did not appear:\n%s", got)
	}
	// A deleted account does not keep a working badge, even if a stale
	// observation is still on the Settings projection.
	delete(model.accounts, accountID)
	snapshot.Generation++
	model.SetCapabilitySnapshot(snapshot)
	if got := paint(); strings.Contains(got, "On · Working") || !strings.Contains(got, "Removed account") ||
		!strings.Contains(got, modelID) || !strings.Contains(got, "choose another account") {
		t.Fatalf("removed account hid the saved model or exposed stale success:\n%s", got)
	}
}
