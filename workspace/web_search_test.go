package workspace

import (
	"context"
	"reflect"
	"slices"
	"strings"
	"testing"

	"crude/agent/provider"
	"crude/agent/session"
	captypes "crude/types/capability"
	"crude/types/setting"
)

func TestOpenRouterWebSearchMethodsUseApplicationAccounts(t *testing.T) {
	ws := NewWorkspace(t.TempDir(), "", "tester", setting.Settings{}, nopLogger{})
	t.Cleanup(ws.Close)
	preset := provider.DefaultTemplates()["openrouter"]
	responses, generic := provider.CloneTemplate(preset), provider.CloneTemplate(preset)
	responses.APIStandard = "openai-responses"
	generic.ProviderURL = "https://gateway.example/v1"
	alternate := provider.CloneTemplate(generic)
	alternate.APIStandard = "gemini"
	accounts := map[string]provider.Account{
		"openrouter-chat":      {ID: "openrouter-chat", ProviderID: "custom", Connection: preset},
		"openrouter-responses": {ID: "openrouter-responses", ProviderID: "custom", Connection: responses},
		"openrouter-custom":    {ID: "openrouter-custom", ProviderID: "openrouter", Connection: alternate},
		"chat-only":            {ID: "chat-only", ProviderID: "custom", Connection: generic},
	}
	manager := provider.NewAccountManager(accounts, nil)
	ws.sessionCfg = &session.Config{AccountManager: manager}
	ws.SetAppDefaults(setting.App{Accounts: accounts})
	if err := ws.ensureCapabilities(t.Context()); err != nil {
		t.Fatal(err)
	}
	commits := 0
	commit := func(_ context.Context, before, after setting.App, scope captypes.Scope) (setting.App, error) {
		commits++
		edits := setting.Edits(before, after)
		if scope != captypes.ScopeApplication || len(edits) != 1 || !slices.Equal(edits[0].Path, []string{"capabilities", "web_search_routes"}) {
			t.Errorf("a route save wrote unrelated settings: %q, %+v", scope, edits)
		}
		return after, nil
	}
	run := func(operation string, scope captypes.Scope, route captypes.WebSearchRoute) (captypes.Snapshot, setting.App, error) {
		t.Helper()
		prepared, err := ws.PrepareCapabilities(commit)
		if err != nil {
			t.Fatal(err)
		}
		snapshot, _, _, published, err := prepared.PrepareAction(captypes.Action{
			Operation: operation, Kind: captypes.KindMCP, Scope: scope, ID: captypes.WebConnectionID, WebSearchRoute: &route,
		})(t.Context())
		return snapshot, published, err
	}
	const save = captypes.SaveWebSearchRoute
	const app = captypes.ScopeApplication
	for _, tt := range []struct {
		scope captypes.Scope
		route captypes.WebSearchRoute
		want  string
	}{
		{app, captypes.WebSearchRoute{ID: "r1", Account: "chat-only", Model: "owner/model"}, "cannot search the web"},
		{app, captypes.WebSearchRoute{ID: "r1", Account: "openrouter-chat"}, "choose a model"},
		{captypes.ScopeWorkspace, captypes.WebSearchRoute{ID: "r1", Account: "openrouter-chat", Model: "owner/model"}, "Application Settings"},
	} {
		if _, _, err := run(save, tt.scope, tt.route); err == nil || !strings.Contains(err.Error(), tt.want) || commits != 0 {
			t.Fatalf("invalid search method committed: route=%+v error=%v commits=%d", tt.route, err, commits)
		}
	}
	var routes []captypes.WebSearchRoute
	for _, account := range []string{"openrouter-chat", "openrouter-responses", "openrouter-custom"} {
		route := captypes.WebSearchRoute{ID: account, Account: account, Model: "owner/model"}
		routes = append(routes, route)
		snapshot, published, err := run(save, app, route)
		if err != nil || !slices.Equal(snapshot.Settings.WebSearchRoutes, routes) || len(snapshot.WebSearch) != 0 {
			t.Fatalf("save did not publish the exact untested routes: %+v, %v", snapshot.Settings.WebSearchRoutes, err)
		}
		ws.SetAppDefaults(published)
	}
	if commits != 3 || !reflect.DeepEqual(manager.Snapshot(), accounts) {
		t.Fatalf("route save changed the accounts or made extra commits: %d", commits)
	}
	manager.Replace(map[string]provider.Account{"chat-only": accounts["chat-only"]})
	snapshot, _, err := run(captypes.TestWebSearchRoute, app, routes[0])
	if err == nil || !strings.Contains(err.Error(), "account for this search method is unavailable") ||
		!slices.Equal(snapshot.Settings.WebSearchRoutes, routes) || len(snapshot.WebSearch) != 0 || commits != 3 {
		t.Fatalf("testing a removed account reused it or changed the routes: %+v, %v", snapshot.Settings.WebSearchRoutes, err)
	}
}
