package core

import (
	"context"
	"crude/agent/capability"
	"crude/agent/provider"
	"crude/core/coreprotocol"
	captypes "crude/types/capability"
	"crude/types/setting"
	"crude/workspace"
	"reflect"
	"strings"
	"testing"
)

func TestPreparedAccountCommitKeepsSecretsAndPublishesOnlyOnApply(t *testing.T) {
	ws := workspace.NewWorkspace(t.TempDir(), "", "tester", setting.Settings{}, coreTestLogger{})
	defer ws.Close()
	before := provider.Account{ID: "one", ProviderID: "provider", Label: "Before", APIKey: "private-key"}
	ws.SetAppDefaults(setting.App{Accounts: map[string]provider.Account{"one": before}})
	calls := 0
	ws.OnAppAccountCommit = func(change setting.AccountChange) (setting.App, error) {
		calls++
		if change.Before.APIKey != "private-key" || change.After.APIKey != "private-key" {
			t.Fatal("private preimage or explicit keep lost")
		}
		return setting.App{Accounts: map[string]provider.Account{"one": *change.After}}, nil
	}
	a := &actor{ws: ws}
	input := coreprotocol.AccountChangeRequest{ID: "one", After: &coreprotocol.AccountDraft{ID: "one", ProviderID: "provider", Label: "After", APIKey: coreprotocol.SecretString{Keep: true}}}
	raw, _ := testPayload(input)
	run, apply, known := a.prepareApplicationSettings(coreprotocol.Request{Method: coreprotocol.AccountChange, Payload: raw})
	if !known {
		t.Fatal("not dispatched")
	}
	out := run(context.Background())
	if out.Error != nil {
		t.Fatal(out.Error)
	}
	if strings.Contains(string(out.Payload), "private-key") {
		t.Fatal("credential escaped")
	}
	if ws.AllAccounts()["one"].Label != "Before" {
		t.Fatal("worker published policy")
	}
	_ = run(context.Background())
	if calls != 1 {
		t.Fatal("duplicate durable commit")
	}
	apply(out)
	if ws.AllAccounts()["one"].Label != "After" {
		t.Fatal("actor did not publish")
	}
}

func TestPreparedAccountRemovalNeedsNoConfigRevision(t *testing.T) {
	ws := workspace.NewWorkspace(t.TempDir(), "", "tester", setting.Settings{}, coreTestLogger{})
	defer ws.Close()
	ws.SetAppDefaults(setting.App{Accounts: map[string]provider.Account{"one": {ID: "one"}}})
	called := false
	ws.OnAppAccountCommit = func(change setting.AccountChange) (setting.App, error) {
		called = true
		if change.ID != "one" || change.After != nil {
			t.Fatal("wrong account action")
		}
		return setting.App{}, nil
	}
	a := &actor{ws: ws}
	run, _, _ := a.prepareApplicationSettings(coreprotocol.Request{Method: coreprotocol.AccountChange, Payload: mustTestPayload(coreprotocol.AccountChangeRequest{ID: "one"})})
	if out := run(context.Background()); out.Error != nil || !called {
		t.Fatalf("explicit remove rejected: %+v", out)
	}
}

func TestPreparedPreferencesPublishesPrivateSnapshotAndKeepsProxy(t *testing.T) {
	ws := workspace.NewWorkspace(t.TempDir(), "", "tester", setting.Settings{}, coreTestLogger{})
	defer ws.Close()
	before := ws.AppDefaults()
	before.Network.ProxyURL = "http://user:private-proxy@localhost:8000"
	ws.SetAppDefaults(before)
	before = ws.AppDefaults()
	a := &actor{ws: ws}
	fetched := fetchSettingsForTest(t, a)
	next := setting.CloneApp(fetched.Application)
	next.Theme.Preset = "changed"
	input := coreprotocol.ApplicationPreferencesRequest{Edits: setting.Edits(fetched.Application, next), ProxyURL: coreprotocol.SecretString{Keep: true}}
	ws.OnAppPreferencesCommit = func(edits []setting.Edit) (setting.App, error) {
		next := ws.AppDefaults()
		if err := setting.ApplyEdits(&next, edits); err != nil {
			return next, err
		}
		if next.Network.ProxyURL != before.Network.ProxyURL {
			t.Fatal("explicit proxy keep lost")
		}
		return next, nil
	}
	raw, _ := testPayload(input)
	run, apply, _ := a.prepareApplicationSettings(coreprotocol.Request{Method: coreprotocol.ApplicationPreferencesSave, Payload: raw})
	out := run(context.Background())
	if out.Error != nil {
		t.Fatal(out.Error)
	}
	if strings.Contains(string(out.Payload), "private-proxy") {
		t.Fatal("proxy credential leaked")
	}
	if ws.AppDefaults().Theme.Preset == "changed" {
		t.Fatal("worker published")
	}
	apply(out)
	if ws.AppDefaults().Theme.Preset != "changed" {
		t.Fatal("actor did not publish")
	}
}

func fetchSettingsForTest(t *testing.T, a *actor) coreprotocol.SettingsFetchResult {
	t.Helper()
	run, _, _ := a.prepareSettings(coreprotocol.Request{Method: coreprotocol.SettingsFetch, Payload: emptyPayload})
	response := run(context.Background())
	if response.Error != nil {
		t.Fatal(response.Error)
	}
	var value coreprotocol.SettingsFetchResult
	if err := coreprotocol.Decode(response.Payload, &value); err != nil {
		t.Fatal(err)
	}
	return value
}

func TestFetchedAccountLabelOnlyKeepsEndpointBytes(t *testing.T) {
	ws := workspace.NewWorkspace(t.TempDir(), "", "tester", setting.Settings{}, coreTestLogger{})
	defer ws.Close()
	before := provider.Account{ID: "one", ProviderID: "custom", Label: "before", APIKey: "sentinel", Connection: provider.Template{ProviderURL: "https://example.com/api?token=sentinel", Headers: map[string]string{"Authorization": "sentinel"}, ExtraBody: map[string]any{"key": "sentinel"}}}
	ws.SetAppDefaults(setting.App{Accounts: map[string]provider.Account{"one": before}})
	a := &actor{ws: ws}
	fetched := fetchSettingsForTest(t, a)
	view := fetched.Accounts["one"]
	ws.OnAppAccountCommit = func(change setting.AccountChange) (setting.App, error) {
		after := *change.After
		after.Label = before.Label
		if !reflect.DeepEqual(after, before) {
			t.Fatalf("label-only edit changed private bytes: %+v", after)
		}
		return setting.App{Accounts: map[string]provider.Account{"one": *change.After}}, nil
	}
	in := coreprotocol.AccountChangeRequest{ID: "one", After: &coreprotocol.AccountDraft{ID: view.ID, ProviderID: view.ProviderID, Label: "after", Connection: view.Connection, Endpoint: coreprotocol.SecretString{Keep: true}, APIKey: coreprotocol.SecretString{Keep: true}, Headers: coreprotocol.SecretMap{Keep: true}, ExtraBody: coreprotocol.SecretObject{Keep: true}}}
	raw, _ := testPayload(in)
	run, apply, _ := a.prepareSettings(coreprotocol.Request{Method: coreprotocol.AccountChange, Payload: raw})
	out := run(context.Background())
	if out.Error != nil {
		t.Fatal(out.Error)
	}
	if strings.Contains(string(out.Payload), "sentinel") {
		t.Fatal("secret leaked")
	}
	apply(out)
}

func TestCapabilityFetchedSecretKeepRoundtrip(t *testing.T) {
	ws := workspace.NewWorkspace(t.TempDir(), "", "tester", setting.Settings{}, coreTestLogger{})
	defer ws.Close()
	before := ws.AppDefaults()
	conn := captypes.ConnectionConfig{
		ID: "one", Name: "before", Transport: "http", URL: "https://example.com/mcp?token=sentinel",
		Auth: "oauth", OAuthClientID: "fixture-client", OAuthIssuer: "https://issuer.example.com", CredentialRef: "secret:sentinel",
		Environment: map[string]string{"KEY": "sentinel"}, Headers: map[string]string{"Authorization": "sentinel"},
		SecretRefs: map[string]string{"KEY": "sentinel"}, Args: []string{"sentinel"}, Scope: captypes.ScopeApplication,
	}
	source := captypes.SourceConfig{ID: "private", Name: "before", Kind: "registry", Location: "https://example.com/?token=sentinel", Scope: captypes.ScopeApplication}
	before.Capabilities.Connections[conn.ID] = conn
	before.Capabilities.Sources[source.ID] = source
	ws.SetAppDefaults(before)
	// The production service is initialized by Workspace construction; configuration
	// is explicit setup here, never an opaque revision shortcut.
	service, err := capability.New(ws.RootPath, t.TempDir(), nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	ws.Capabilities = service
	if err := ws.Capabilities.Configure(context.Background(), ws.LoadAppSettings().Capabilities); err != nil {
		t.Fatal(err)
	}
	ws.OnAppPreferencesCommit = func(edits []setting.Edit) (setting.App, error) {
		next := ws.AppDefaults()
		err := setting.ApplyEdits(&next, edits)
		return next, err
	}
	a := &actor{ws: ws}
	fetched := fetchSettingsForTest(t, a)
	connView := fetched.Application.Capabilities.Connections["one"]
	connView.Name = "after"
	in := coreprotocol.CapabilityActionRequest{Action: captypes.Action{Operation: "save-connection", ID: "one", Scope: captypes.ScopeApplication, Connection: &connView}, ConnectionSecrets: coreprotocol.ConnectionSecretUpdates{Endpoint: coreprotocol.SecretString{Keep: true}, Args: coreprotocol.SecretStrings{Keep: true}, Environment: coreprotocol.SecretMap{Keep: true}, Headers: coreprotocol.SecretMap{Keep: true}, SecretRefs: coreprotocol.SecretMap{Keep: true}, CredentialRef: coreprotocol.SecretString{Keep: true}}}
	raw, _ := testPayload(in)
	run, apply, _ := a.prepareSettings(coreprotocol.Request{Method: coreprotocol.CapabilityAction, Payload: raw})
	out := run(context.Background())
	if out.Error != nil {
		t.Fatal(out.Error)
	}
	if strings.Contains(string(out.Payload), "sentinel") {
		t.Fatal("secret leaked")
	}
	apply(out)
	saved := ws.AppDefaults().Capabilities.Connections["one"]
	saved.Name = conn.Name
	if !reflect.DeepEqual(saved, conn) {
		t.Fatalf("private connection bytes lost: %+v", saved)
	}
	var result coreprotocol.CapabilityResult
	if err := coreprotocol.Decode(out.Payload, &result); err != nil {
		t.Fatal(err)
	}
	sourceView := result.Snapshot.Settings.Sources["private"]
	sourceView.Name = "after"
	in = coreprotocol.CapabilityActionRequest{Action: captypes.Action{Operation: "save-source", ID: "private", Scope: captypes.ScopeApplication, Source: &sourceView}, SourceLocation: coreprotocol.SecretString{Keep: true}}
	raw, _ = testPayload(in)
	run, apply, _ = a.prepareSettings(coreprotocol.Request{Method: coreprotocol.CapabilityAction, Payload: raw})
	out = run(context.Background())
	if out.Error != nil {
		t.Fatal(out.Error)
	}
	apply(out)
	if ws.AppDefaults().Capabilities.Sources["private"].Location != source.Location {
		t.Fatal("source location bytes lost")
	}
}

func TestCapabilityPresenceFollowsEachRedactedProjection(t *testing.T) {
	ws := workspace.NewWorkspace(t.TempDir(), "", "tester", setting.Settings{}, coreTestLogger{})
	defer ws.Close()
	conn := captypes.ConnectionConfig{
		ID: "one", Name: "Client", Transport: "http", URL: "https://mcp.example.test",
		Auth: "oauth", OAuthClientID: "app-client", OAuthIssuer: "https://issuer.example.test",
		CredentialRef: "secret:FIXTURE_PRIVATE_REF", Scope: captypes.ScopeApplication,
	}
	app := ws.AppDefaults()
	app.Capabilities.Connections[conn.ID] = conn
	ws.SetAppDefaults(app)
	if err := ws.WorkspaceDB.SetSetting("workspace_settings", `{"capabilities":{"connections":{"one":{"scope":"workspace","credential_ref":"","headers":{"X-Test":"FIXTURE_PRIVATE_HEADER"}}}}}`); err != nil {
		t.Fatal(err)
	}
	a := &actor{ws: ws}
	fetch := fetchSettingsForTest(t, a)
	if !reflect.DeepEqual(fetch.ApplicationConnectionSecretFields["one"], coreprotocol.ConnectionSecretPresence{CredentialRef: true}) ||
		!reflect.DeepEqual(fetch.ConnectionSecretFields["one"], coreprotocol.ConnectionSecretPresence{HeaderNames: []string{"X-Test"}}) {
		t.Fatal("the application and workspace saw the wrong stored fields")
	}
	if fetch.Application.Capabilities.Connections["one"].CredentialRef != "" ||
		len(fetch.Effective.Capabilities.Connections["one"].Headers) != 0 ||
		strings.Contains(string(fetch.Overrides.Capabilities), "FIXTURE_PRIVATE") {
		t.Fatal("settings fetch exposed a private value")
	}

	// The service can have a different observation than settings.fetch. Never
	// mark its public snapshot with fields from either independent settings layer.
	cfg := ws.LoadAppSettings().Capabilities
	conn.CredentialRef = ""
	conn.Args = []string{"FIXTURE_PRIVATE_ARGUMENT"}
	conn.SecretRefs = map[string]string{"HEADER": "secret:FIXTURE_PRIVATE_HEADER"}
	cfg.Connections["one"] = conn
	if _, err := ws.CapabilitySnapshot(t.Context()); err != nil {
		t.Fatal(err)
	}
	if err := ws.Capabilities.Configure(t.Context(), cfg); err != nil {
		t.Fatal(err)
	}
	for _, method := range []string{coreprotocol.CapabilitySnapshot, coreprotocol.CapabilityRuntime, coreprotocol.CapabilityAction} {
		payload := mustTestPayload(coreprotocol.CapabilityRuntimeRequest{})
		if method != coreprotocol.CapabilityRuntime {
			payload = mustTestPayload(coreprotocol.CapabilityActionRequest{Action: captypes.Action{Operation: "snapshot"}})
		}
		run, _, _ := a.prepareSettings(coreprotocol.Request{Method: method, Payload: payload})
		out := run(t.Context())
		if out.Error != nil || strings.Contains(string(out.Payload), "FIXTURE_PRIVATE") {
			t.Fatalf("%s failed or exposed private bytes", method)
		}
		var result coreprotocol.CapabilityResult
		if err := coreprotocol.Decode(out.Payload, &result); err != nil {
			t.Fatal(err)
		}
		if !reflect.DeepEqual(result.ConnectionSecretFields["one"], coreprotocol.ConnectionSecretPresence{Args: true, SecretRefNames: []string{"HEADER"}}) {
			t.Fatalf("%s did not describe the exact snapshot", method)
		}
	}
}

func TestCapabilityKeepRefusesStaleOAuthIdentity(t *testing.T) {
	ws := workspace.NewWorkspace(t.TempDir(), "", "tester", setting.Settings{}, coreTestLogger{})
	defer ws.Close()
	app := ws.AppDefaults()
	current := captypes.ConnectionConfig{
		ID: "one", Name: "Client", Transport: "http", URL: "https://mcp.example.test",
		Auth: "oauth", OAuthClientID: "current-client", OAuthIssuer: "https://current.example.test",
		CredentialRef: "secret:CURRENT", Scope: captypes.ScopeApplication,
	}
	app.Capabilities.Connections[current.ID] = current
	ws.SetAppDefaults(app)
	a := &actor{ws: ws}
	for _, changed := range []string{"issuer", "client"} {
		conn := current
		conn.CredentialRef = ""
		if changed == "issuer" {
			conn.OAuthIssuer = "https://earlier.example.test"
		} else {
			conn.OAuthClientID = "earlier-client"
		}
		in := coreprotocol.CapabilityActionRequest{
			Action:            captypes.Action{Operation: "save-connection", Scope: captypes.ScopeApplication, ID: current.ID, Connection: &conn},
			ConnectionSecrets: coreprotocol.ConnectionSecretUpdates{Endpoint: coreprotocol.SecretString{Keep: true}, CredentialRef: coreprotocol.SecretString{Keep: true}},
		}
		run, _, _ := a.prepareSettings(coreprotocol.Request{Method: coreprotocol.CapabilityAction, Payload: mustTestPayload(in)})
		out := run(t.Context())
		if out.Error == nil || out.Error.Code != "invalid_request" || !strings.Contains(out.Error.Message, "reference") {
			t.Fatalf("Keep did not reject an obsolete %s before persistence", changed)
		}
	}
}

func TestWorkspaceOverrideRepliesNeverExposeConnectionSecrets(t *testing.T) {
	ws := workspace.NewWorkspace(t.TempDir(), "", "tester", setting.Settings{}, coreTestLogger{})
	defer ws.Close()
	const stored = `{"capabilities":{"connections":{"one":{"scope":"workspace","disabled":false,"credential_ref":"secret:FIXTURE_PRIVATE_REF","headers":{"X-Test":"FIXTURE_PRIVATE_HEADER"}}}}}`
	if err := ws.WorkspaceDB.SetSetting("workspace_settings", stored); err != nil {
		t.Fatal(err)
	}
	a := &actor{ws: ws}
	read, _ := a.executeOwner(coreprotocol.Request{Method: coreprotocol.WorkspaceOverrides, Payload: emptyPayload})
	work, apply, _ := a.prepareWorkspacePreferences(coreprotocol.Request{
		Method: coreprotocol.WorkspaceOverridesSet, Payload: mustTestPayload(coreprotocol.WorkspacePreferencesRequest{
			Edits: []setting.Edit{{Path: []string{"theme", "preset"}, After: []byte(`"light"`)}},
		}),
	})
	save := work(t.Context())
	for method, out := range map[string]coreprotocol.Response{coreprotocol.WorkspaceOverrides: read, coreprotocol.WorkspaceOverridesSet: save} {
		if out.Error != nil {
			t.Fatal(out.Error)
		}
		if strings.Contains(string(out.Payload), "FIXTURE_PRIVATE") {
			t.Errorf("%s exposed private workspace connection fields", method)
		}
		if !strings.Contains(string(out.Payload), `"disabled":false`) {
			t.Errorf("%s dropped an explicit workspace setting", method)
		}
	}
	apply(save)
	effective := ws.LoadAppSettings()
	if effective.Theme.Preset != "light" || effective.Capabilities.Connections["one"].CredentialRef != "secret:FIXTURE_PRIVATE_REF" {
		t.Fatal("unrelated Save did not preserve the workspace reference")
	}
}
