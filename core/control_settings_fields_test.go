package core

import (
	"context"
	"crude/agent/provider"
	"crude/agent/session"
	"crude/core/coreprotocol"
	"crude/types/control"
	"crude/types/setting"
	"crude/workspace"
	"encoding/json"
	"fmt"
	"reflect"
	"strings"
	"testing"
)

func TestAgentSpeedSchemaDoesNotConstrainAccountProtocolTiers(t *testing.T) {
	for _, path := range []string{
		"agents.Categories.default.service_tier",
		"agents.agent_profiles.reviewer.service_tier",
		"overrides.profile/reviewer.service_tier",
		"memory.memory_category.service_tier",
		"safety.auto_permission.service_tier",
	} {
		schema := controlFieldSchema(reflect.TypeFor[string](), path)
		if got, ok := schema["enum"].([]string); !ok || !strings.Contains(strings.Join(got, ","), "fast") {
			t.Fatalf("%s lacks agent speed choices: %#v", path, schema)
		}
	}
	schema := controlFieldSchema(reflect.TypeFor[string](), "accounts.example.connection.protocol.service_tier")
	if _, constrained := schema["enum"]; constrained {
		t.Fatalf("role speed choices wrongly constrain account protocol tiers: %#v", schema)
	}
}

func TestControlSessionExactRoleModelPersists(t *testing.T) {
	setCoreTestHome(t, t.TempDir())
	ws := workspace.NewWorkspace(t.TempDir(), "", "tester", setting.Settings{}, coreTestLogger{})
	t.Cleanup(ws.Close)
	cfg := &session.Config{Accounts: map[string]provider.Account{"one": {ID: "one", ProviderID: "openai", APIKey: "retained-secret", Connection: provider.Template{Name: "test", AuthType: provider.AuthBearer, APIStandard: "openai", ProviderURL: "https://example.com"}}}, Agents: session.AgentsConfig{ActiveProfile: "default", Profiles: map[string]session.ProfileConfig{"default": {Categories: map[string]session.CategoryConfig{"default": {AccountID: "one", Model: "initial"}, "crafter": {AccountID: "one", Model: "crafter-old"}}}}}}
	owner, err := ws.CreateSession(cfg, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	backend := ws.BackendSession(owner.SessionID)
	a := &actor{ws: ws}
	raw, _ := json.Marshal(map[string]any{"scope": "session", "path": "value.Agents.Categories.crafter.Model", "value": "crafter-new"})
	in := control.Request{ID: "role-model", CommandID: "settings.set", Target: control.Target{SessionID: owner.SessionID}, Input: raw}
	run, apply, _ := a.prepareControlDomain(in, coreprotocol.Owner{ClientID: "test", Epoch: 1})
	out := run(context.Background())
	if out.Fault != nil {
		t.Fatal(out.Fault)
	}
	apply(out)
	next := backend.SettingsSnapshots()
	if next.Effective.Agents.Categories["crafter"].Model != "crafter-new" || next.Effective.Agents.Categories["default"].Model != "initial" || next.Overrides["crafter"].AccountID != "" {
		t.Fatal("wrong role or lost account", next)
	}
	if strings.Contains(string(out.Output), "retained-secret") {
		t.Fatal("secret leaked")
	}
	run, _, _ = a.prepareControlDomain(in, coreprotocol.Owner{ClientID: "test", Epoch: 1})
	if got := run(context.Background()); got.Fault != nil {
		t.Fatal("repeated explicit session set rejected", got.Fault)
	}
}

func TestControlSessionNamedAgentSpeedSetAndReset(t *testing.T) {
	setCoreTestHome(t, t.TempDir())
	ws := workspace.NewWorkspace(t.TempDir(), "", "tester", setting.Settings{}, coreTestLogger{})
	t.Cleanup(ws.Close)
	cfg := &session.Config{
		Accounts: map[string]provider.Account{"one": {ID: "one", ProviderID: "openai", APIKey: "secret", Connection: provider.Template{Name: "test", AuthType: provider.AuthBearer, APIStandard: "openai", ProviderURL: "https://example.com"}}},
		Agents: session.AgentsConfig{
			ActiveProfile: "default",
			Profiles: map[string]session.ProfileConfig{"default": {Categories: map[string]session.CategoryConfig{
				"default": {AccountID: "one", Model: "main"}, "researcher": {AccountID: "one", Model: "role"},
			}}},
			AgentProfiles: map[string]setting.AgentProfile{"reviewer": {Category: "researcher", Model: "review", ServiceTier: "standard"}},
		},
	}
	owner, err := ws.CreateSession(cfg, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	backend := ws.BackendSession(owner.SessionID)
	a := &actor{ws: ws}
	call := func(command, tier string) control.Result {
		t.Helper()
		payload := map[string]any{"scope": "session", "path": "overrides.profile/reviewer.service_tier"}
		if command == "settings.set" {
			payload["value"] = tier
		}
		raw, _ := json.Marshal(payload)
		in := control.Request{ID: command + tier, CommandID: command, Target: control.Target{SessionID: owner.SessionID}, Input: raw}
		run, apply, _ := a.prepareControlDomain(in, coreprotocol.Owner{ClientID: "test", Epoch: 1})
		out := run(context.Background())
		if out.Fault == nil {
			apply(out)
		}
		return out
	}
	if out := call("settings.set", "fast"); out.Fault != nil {
		t.Fatal(out.Fault)
	}
	if got := backend.SettingsSnapshots(); got.Overrides["profile/reviewer"].ServiceTier != "fast" ||
		got.Effective.Agents.AgentProfiles["reviewer"].ServiceTier != "fast" ||
		got.Effective.Agents.Categories["researcher"].ServiceTier != "" {
		t.Fatalf("named profile was not isolated: %+v", got)
	}
	if out := call("settings.set", "invalid"); out.Fault == nil {
		t.Fatal("invalid agent tier was accepted")
	}
	if out := call("settings.reset", ""); out.Fault != nil {
		t.Fatal(out.Fault)
	}
	if got := backend.SettingsSnapshots(); got.Overrides["profile/reviewer"].ServiceTier != "" ||
		got.Effective.Agents.AgentProfiles["reviewer"].ServiceTier != "standard" {
		t.Fatalf("reset did not restore the live profile tier: %+v", got)
	}
}

func TestControlFieldsProgressiveRedactedExact(t *testing.T) {
	ws := workspace.NewWorkspace(t.TempDir(), "", "tester", setting.Settings{}, coreTestLogger{})
	t.Cleanup(ws.Close)
	app := setting.App{}
	setting.ApplyAppDefaults(&app)
	app.Agents.Categories = setting.DefaultAgentRoleCategories()
	app.Agents.AgentProfiles = map[string]setting.AgentProfile{}
	for i := range 25 {
		app.Agents.AgentProfiles[fmt.Sprintf("profile-%02d", i)] = setting.AgentProfile{Model: "model", Instructions: "lower-priority overlay"}
	}
	ws.SetAppDefaults(app)
	a := &actor{ws: ws}
	cursor := ""
	seen := map[string]controlSettingsField{}
	for range 30 {
		raw, _ := json.Marshal(controlSettingsFieldsInput{Scope: "workspace", Limit: 128, Cursor: cursor})
		run, _, ok := a.prepareControlDomain(control.Request{ID: "fields", CommandID: "settings.fields", Input: raw}, coreprotocol.Owner{ClientID: "test", Epoch: 1})
		if !ok {
			t.Fatal("not routed")
		}
		out := run(context.Background())
		if out.Fault != nil {
			t.Fatal(out.Fault)
		}
		if fault := out.Validate(); fault != nil {
			t.Fatalf("settings discovery cannot pass the control gateway: %v", fault)
		}
		if len(out.Output) > control.MaxValueBytes {
			t.Fatal("unbounded page")
		}
		var page controlSettingsFieldsPage
		if err := json.Unmarshal(out.Output, &page); err != nil {
			t.Fatal(err)
		}
		for _, field := range page.Fields {
			if _, exists := seen[field.Path]; exists {
				t.Fatal("duplicate cursor field")
			}
			seen[field.Path] = field
		}
		cursor = page.Cursor
		if cursor == "" {
			break
		}
	}
	if cursor != "" || len(seen) <= 128 {
		t.Fatal("inventory did not progress", len(seen))
	}
	for _, path := range []string{"editor.word_wrap", "lsp.languages.go.enabled", "agents.Categories.default.Model", "agents.agent_profiles.profile-01.instructions"} {
		f, ok := seen[path]
		if !ok || f.HumanOnly || f.ReadOnly || !f.Inherited {
			t.Fatalf("ordinary field missing or blocked %s: %#v", path, f)
		}
	}
	if f := seen["network.proxy_url"]; !f.HumanOnly || !f.ReadOnly || len(f.Value) != 0 {
		t.Fatal("trust/secret projection unsafe", f)
	}
	for _, field := range seen {
		if strings.Contains(field.Path, "TerminalShells") {
			t.Fatal("transient metadata exported")
		}
	}
}

func TestControlWorkspaceFalseResetSQLiteAndMap(t *testing.T) {
	setCoreTestHome(t, t.TempDir())
	ws := workspace.NewWorkspace(t.TempDir(), "", "tester", setting.Settings{}, coreTestLogger{})
	t.Cleanup(ws.Close)
	app := setting.App{}
	setting.ApplyAppDefaults(&app)
	app.Editor.WordWrap = true
	ws.SetAppDefaults(app)
	a := &actor{ws: ws}
	mutate := func(cmd, path string, value any) {
		t.Helper()
		input := map[string]any{"scope": "workspace", "path": path}
		if cmd == "settings.set" {
			input["value"] = value
		}
		raw, _ := json.Marshal(input)
		run, apply, _ := a.prepareControlDomain(control.Request{ID: cmd + path, CommandID: cmd, Input: raw}, coreprotocol.Owner{ClientID: "test", Epoch: 1})
		out := run(context.Background())
		if out.Fault != nil {
			t.Fatal(out.Fault)
		}
		apply(out)
	}
	mutate("settings.set", "editor.tab_size", 8)
	mutate("settings.set", "editor.word_wrap", false)
	mutate("settings.set", "lsp.languages.go.enabled", false)
	stored := ws.LoadWorkspaceOverrides()
	if !strings.Contains(string(stored.Editor), `"word_wrap":false`) || !strings.Contains(string(stored.LSP), `"enabled":false`) {
		t.Fatal("false not persisted", stored)
	}
	if ws.LoadAppSettings().LSP.Languages["go"].Enabled || !ws.AppDefaults().LSP.Languages["go"].Enabled {
		t.Fatal("map mutation changed application owner")
	}
	mutate("settings.reset", "editor.word_wrap", nil)
	mutate("settings.reset", "lsp.languages.go.enabled", nil)
	if !ws.LoadAppSettings().Editor.WordWrap || ws.LoadAppSettings().Editor.TabSize != 8 || !ws.LoadAppSettings().LSP.Languages["go"].Enabled {
		t.Fatal("reset lost inheritance/neighbors")
	}
}

func TestControlFieldEnumsAndMapAssignment(t *testing.T) {
	app := setting.App{}
	setting.ApplyAppDefaults(&app)
	for path, raw := range map[string]string{"editor.syntax_theme": `"bogus"`, "editor.render_whitespace": `"bogus"`, "terminal.placement": `"bogus"`, "theme.preset": `"bogus"`, "ui.context_help": `"bogus"`, "theme.pad_left": `-1`} {
		if err := controlSetField(&app, path, json.RawMessage(raw)); err != nil {
			t.Fatal(err)
		}
		if err := controlValidateField(app, path); err == nil {
			t.Fatal("invalid enum/bound accepted", path)
		}
	}
	if err := controlSetField(&app, "lsp.languages.go.Enabled", json.RawMessage(`false`)); err == nil {
		t.Fatal("case alias accepted")
	}
	if ControlSettingsAuthority("agents.Categories.default.Model") || !ControlSettingsAuthority("agents.Categories.default.AllowedTools") || !ControlSettingsAuthority("agents") {
		t.Fatal("ordinary/policy classification drift")
	}
}

func TestSettingsGetLargeProfileIsSearchableAndBounded(t *testing.T) {
	ws := workspace.NewWorkspace(t.TempDir(), "", "tester", setting.Settings{}, coreTestLogger{})
	t.Cleanup(ws.Close)
	app := setting.App{}
	setting.ApplyAppDefaults(&app)
	app.Safety.AutoPermission = setting.AutoPermission{Enabled: "on", Model: "review-small", DenyMode: "ask", Instructions: "secret-rule"}
	app.Network.ProxyURL = "https://me:private-token@example.invalid"
	app.Accounts = map[string]provider.Account{"test": {ID: "test", Label: "review account", ProviderID: "test-provider", APIKey: "private-token"}}
	app.Agents.AgentProfiles = map[string]setting.AgentProfile{}
	for i := range 160 {
		app.Agents.AgentProfiles[fmt.Sprintf("helper-%03d", i)] = setting.AgentProfile{Model: fmt.Sprintf("choice-%03d", i), Instructions: strings.Repeat("long", 512)}
	}
	ws.SetAppDefaults(app)
	a := &actor{ws: ws}
	read := func(args string) string {
		t.Helper()
		in := control.Request{ID: "get", CommandID: "settings.get", Input: json.RawMessage(args)}
		run, _, _ := a.prepareControlDomain(in, coreprotocol.Owner{ClientID: "test", Epoch: 1})
		out := control.BoundResult(in, run(t.Context()), false)
		if out.Fault != nil || len(out.Output) > 12<<10 || strings.Contains(string(out.Output), "private-token") || strings.Contains(string(out.Output), "secret-rule") {
			t.Fatalf("invalid or unsafe settings read (%d bytes): %v", len(out.Output), out.Fault)
		}
		return string(out.Output)
	}
	if s := read(`{"path":"accounts"}`); !strings.Contains(s, "review account") || !strings.Contains(s, `"api_key_present":true`) {
		t.Fatal("account identity or credential presence missing")
	}
	if s := read(`{}`); !strings.Contains(s, "safety") {
		t.Error("overview did not identify safety settings")
	}
	for _, args := range []string{`{"scope":"application","path":"safety.auto_permission"}`, `{"query":"auto review"}`} {
		if s := read(args); !strings.Contains(s, "review-small") || !strings.Contains(s, "deny_mode") {
			t.Fatalf("review not found: %.300s", s)
		}
	}
	args := `{"path":"agents.agent_profiles","query":"model"}`
	seen := 0
	for range 64 {
		s := read(args)
		seen += strings.Count(s, "choice-")
		var p struct {
			Next json.RawMessage `json:"next"`
		}
		if err := json.Unmarshal([]byte(s), &p); err != nil {
			t.Fatal(err)
		}
		if p.Next == nil {
			break
		}
		args = string(p.Next)
	}
	if seen != 160 {
		t.Fatalf("paged %d of 160 model choices", seen)
	}
}

func TestCompactionBoundsAndAuthority(t *testing.T) {
	for _, tc := range []struct {
		path      string
		good, bad int
	}{{"percent", setting.AutomaticCompaction, 101}, {"keep_tokens", 0, 999}, {"keep_tokens", setting.MinContextRetentionTokens, setting.MaxContextRetentionTokens + 1}} {
		path := "agents.compaction." + tc.path
		if !control.SettingsAuthority(path) {
			t.Fatalf("unexpected authority for %s", path)
		}
		var app setting.App
		for _, n := range []int{tc.good, tc.bad} {
			app.Agents.Compaction = setting.Compaction{Percent: &n, KeepTokens: &n}
			if err := controlValidateField(app, path); (err == nil) != (n == tc.good) {
				t.Errorf("%s=%d: %v", path, n, err)
			}
		}
	}
}
