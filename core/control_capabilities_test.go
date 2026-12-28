package core

import (
	"context"
	"encoding/json"
	"github.com/modelcontextprotocol/go-sdk/mcp"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"crude/agent/capability"
	"crude/agent/provider"
	"crude/core/coreprotocol"
	captypes "crude/types/capability"
	"crude/types/control"
	"crude/types/setting"
	"crude/workspace"
)

func runCapabilityControl(t *testing.T, a *actor, id, command string, input any) control.Result {
	t.Helper()
	raw, _ := json.Marshal(input)
	run, apply, handled := a.prepareControlDomain(control.Request{ID: id, CommandID: command, Input: raw}, coreprotocol.Owner{ClientID: "trusted", Epoch: 1})
	if !handled {
		t.Fatalf("%s was not handled", command)
	}
	result := run(context.Background())
	if apply != nil {
		result = apply(result)
	}
	return result
}

func TestControlCapabilitiesManageSecretsAndConnectionsWithoutRevealingValues(t *testing.T) {
	ws := workspace.NewWorkspace(t.TempDir(), "", "tester", setting.Settings{}, coreTestLogger{})
	defer ws.Close()
	app := setting.App{}
	app.Capabilities = captypes.WithDefaults(app.Capabilities)
	webConfig := app.Capabilities.Connections[captypes.WebConnectionID]
	webConfig.Grants = map[string]captypes.ToolGrant{"arxiv_search": {Disabled: true}}
	app.Capabilities.Connections[captypes.WebConnectionID] = webConfig
	ws.SetAppDefaults(app)
	service, err := capability.New(ws.RootPath, filepath.Join(t.TempDir(), "artifacts"), nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	ws.Capabilities = service
	if err := service.Configure(context.Background(), ws.LoadAppSettings().Capabilities); err != nil {
		t.Fatal(err)
	}
	ws.OnAppPreferencesCommit = func(edits []setting.Edit) (setting.App, error) {
		next := ws.AppDefaults()
		err := setting.ApplyEdits(&next, edits)
		return next, err
	}
	a := &actor{ws: ws}

	stored := runCapabilityControl(t, a, "secret", "capabilities.set_secret", map[string]any{"name": "EXA_API_KEY", "secret": "exa-live-value"})
	if stored.State != control.Committed {
		t.Fatalf("set_secret=%+v", stored)
	}
	if strings.Contains(string(stored.Output), "exa-live-value") {
		t.Fatalf("secret value leaked into the result: %s", stored.Output)
	}
	var view CapabilityControlView
	inspect := runCapabilityControl(t, a, "inspect", "capabilities.inspect", map[string]any{})
	if err := json.Unmarshal(inspect.Output, &view); err != nil || inspect.State != control.Committed {
		t.Fatalf("inspect=%+v err=%v", inspect, err)
	}
	if !slices.Contains(view.StoredSecrets, "EXA_API_KEY") {
		t.Fatalf("stored secrets=%v", view.StoredSecrets)
	}
	var web *CapabilityConnectionView
	for i := range view.Connections {
		if view.Connections[i].ID == captypes.WebConnectionID {
			web = &view.Connections[i]
		}
	}
	if web == nil || !web.Builtin || !slices.ContainsFunc(web.Secrets, func(s string) bool { return strings.HasPrefix(s, "EXA_API_KEY") && strings.HasSuffix(s, "stored") }) {
		t.Fatalf("web connection view=%+v", web)
	}

	exact := runCapabilityControl(t, a, "inspect-web", "capabilities.inspect", map[string]any{"id": "web"})
	if exact.State != control.Committed || strings.Contains(string(exact.Output), "arxiv_search") {
		t.Fatalf("retired tool shown by capability inspection: %+v", exact)
	}
	retired := runCapabilityControl(t, a, "retired-tool", "capabilities.set_tool_enabled", map[string]any{"id": "web", "tool": "arxiv_search", "enabled": true})
	if retired.Fault == nil || !strings.Contains(retired.Fault.Message, "does not offer that tool") {
		t.Fatalf("retired tool can still be enabled: %+v", retired)
	}
	off := runCapabilityControl(t, a, "tool-off", "capabilities.set_tool_enabled", map[string]any{"id": "web", "tool": "web_fetch", "enabled": false})
	if off.State != control.Committed || !ws.AppDefaults().Capabilities.Connections["web"].Grants["web_fetch"].Disabled {
		t.Fatalf("tool switch=%+v grants=%+v", off, ws.AppDefaults().Capabilities.Connections["web"].Grants)
	}
	disabled := runCapabilityControl(t, a, "disable", "capabilities.set_enabled", map[string]any{"id": "web", "enabled": false})
	if disabled.State != control.Committed || !ws.AppDefaults().Capabilities.Connections["web"].Disabled {
		t.Fatalf("disable=%+v", disabled)
	}
	removed := runCapabilityControl(t, a, "remove", "capabilities.remove_connection", map[string]any{"id": "web"})
	if removed.Fault == nil || !strings.Contains(removed.Fault.Message, "disabled but not removed") {
		t.Fatalf("built-in removal=%+v", removed)
	}

	saved := runCapabilityControl(t, a, "save", "capabilities.save_connection", map[string]any{"connection": map[string]any{
		"id": "docs", "name": "Docs", "transport": "http", "url": "https://mcp.example.com/mcp",
		"secret_refs": map[string]string{"Authorization": "secret:DOCS_TOKEN"},
	}})
	got := ws.AppDefaults().Capabilities.Connections["docs"]
	if saved.State != control.Committed || got.URL != "https://mcp.example.com/mcp" || got.SecretRefs["Authorization"] != "secret:DOCS_TOKEN" {
		t.Fatalf("save=%+v connection=%+v", saved, got)
	}
	server := mcp.NewServer(&mcp.Implementation{Name: "draft", Version: "1"}, nil)
	endpoint := httptest.NewServer(mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server { return server }, nil))
	defer endpoint.Close()
	tested := runCapabilityControl(t, a, "dry-run", "capabilities.test_connection", map[string]any{"connection": map[string]any{"id": "new-draft", "url": endpoint.URL}})
	if tested.State != control.Committed || !strings.Contains(string(tested.Output), "Connection tested") {
		t.Fatal(tested)
	}
	if _, exists := ws.AppDefaults().Capabilities.Connections["new-draft"]; exists {
		t.Fatal("testing saved a draft")
	}
	renamed := runCapabilityControl(t, a, "rename", "capabilities.save_connection", map[string]any{"connection": map[string]any{"id": "docs", "name": "Team docs"}})
	got = ws.AppDefaults().Capabilities.Connections["docs"]
	if renamed.State != control.Committed || got.Name != "Team docs" || got.URL != "https://mcp.example.com/mcp" || got.SecretRefs["Authorization"] != "secret:DOCS_TOKEN" {
		t.Fatalf("partial edit lost stored fields: %+v %+v", renamed, got)
	}
	signIn := runCapabilityControl(t, a, "service", "capabilities.save_connection", map[string]any{"connection": map[string]any{
		"id": "docs", "auth": "client_credentials", "oauth_client_id": "crude", "oauth_issuer": "https://id.example.com", "client_secret": "secret:DOCS_CLIENT",
	}})
	got = ws.AppDefaults().Capabilities.Connections["docs"]
	if signIn.State != control.Committed || got.Auth != "client_credentials" || got.OAuthClientID != "crude" || got.OAuthIssuer != "https://id.example.com" || got.CredentialRef != "secret:DOCS_CLIENT" {
		t.Fatalf("sign-in settings: %+v %+v", signIn, got)
	}
	if strings.Contains(string(signIn.Output), "DOCS_CLIENT") {
		t.Fatalf("the result shows the secret reference: %s", signIn.Output)
	}
}

func TestControlCapabilitiesManageSearchMethods(t *testing.T) {
	ws := workspace.NewWorkspace(t.TempDir(), "", "tester", setting.Settings{}, coreTestLogger{})
	defer ws.Close()
	app := setting.App{Accounts: map[string]provider.Account{
		"example-account": {ID: "example-account", Label: "Example account", APIKey: "fixture-key", ProviderID: "ollama-cloud", Connection: provider.Template{APIStandard: "ollama", ProviderURL: "https://ollama.example/api"}},
		"chat":            {ID: "chat", Label: "Chat", APIKey: "fixture-key", ProviderID: "custom", Connection: provider.Template{APIStandard: "openai", ProviderURL: "https://chat.example/v1"}},
	}}
	app.Capabilities = captypes.WithDefaults(app.Capabilities)
	ws.SetAppDefaults(app)
	service, err := capability.New(ws.RootPath, filepath.Join(t.TempDir(), "artifacts"), nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	ws.Capabilities = service
	if err := service.Configure(context.Background(), ws.LoadAppSettings().Capabilities); err != nil {
		t.Fatal(err)
	}
	ws.OnAppPreferencesCommit = func(edits []setting.Edit) (setting.App, error) {
		next := ws.AppDefaults()
		err := setting.ApplyEdits(&next, edits)
		return next, err
	}
	a := &actor{ws: ws}
	if refused := runCapabilityControl(t, a, "chat", "capabilities.save_search_method", map[string]any{"account": "chat", "model": "m"}); refused.Fault == nil ||
		!strings.Contains(refused.Fault.Message, "cannot search the web") {
		t.Fatalf("a protocol without native search became a method: %+v", refused)
	}
	added := runCapabilityControl(t, a, "add", "capabilities.save_search_method", map[string]any{"account": "example-account", "model": "ignored"})
	routes := ws.AppDefaults().Capabilities.WebSearchRoutes
	if added.State != control.Committed || len(routes) != 1 || routes[0].Account != "example-account" || routes[0].Model != "" || routes[0].Disabled || routes[0].ID == "" {
		t.Fatalf("add=%+v routes=%+v", added, routes)
	}
	off := runCapabilityControl(t, a, "off", "capabilities.save_search_method", map[string]any{"id": routes[0].ID, "enabled": false})
	if off.State != control.Committed || !ws.AppDefaults().Capabilities.WebSearchRoutes[0].Disabled || ws.AppDefaults().Capabilities.WebSearchRoutes[0].Account != "example-account" {
		t.Fatalf("partial edit lost the account or did not turn the method off: %+v %+v", off, ws.AppDefaults().Capabilities.WebSearchRoutes)
	}
	var view CapabilityControlView
	inspect := runCapabilityControl(t, a, "inspect", "capabilities.inspect", map[string]any{})
	if err := json.Unmarshal(inspect.Output, &view); err != nil || len(view.SearchMethods) != 1 || view.SearchMethods[0].Enabled ||
		view.SearchMethods[0].LastResult != "not checked yet" {
		t.Fatalf("inspect does not list the method: %+v %v", view.SearchMethods, err)
	}
	if missing := runCapabilityControl(t, a, "missing", "capabilities.remove_search_method", map[string]any{"id": "nope"}); missing.Fault == nil {
		t.Fatal("removing an unknown method succeeded")
	}
	removed := runCapabilityControl(t, a, "remove", "capabilities.remove_search_method", map[string]any{"id": routes[0].ID})
	if removed.State != control.Committed || len(ws.AppDefaults().Capabilities.WebSearchRoutes) != 0 {
		t.Fatalf("remove=%+v routes=%+v", removed, ws.AppDefaults().Capabilities.WebSearchRoutes)
	}
}
