package core

import (
	"context"
	"encoding/json"
	"path/filepath"
	"reflect"
	"testing"

	"crude/core/coreprotocol"
	"crude/types/control"
	"crude/types/setting"
	"crude/workspace"
)

func TestControlSettingsApplicationCaptureCommitApply(t *testing.T) {
	ws := workspace.NewWorkspace(t.TempDir(), "", "tester", setting.Settings{}, coreTestLogger{})
	defer ws.Close()
	before := setting.App{Editor: setting.Editor{WordWrap: true, TabSize: 4}}
	ws.SetAppDefaults(before)
	commits := 0
	ws.OnAppPreferencesCommit = func(edits []setting.Edit) (setting.App, error) {
		next := ws.AppDefaults()
		if err := setting.ApplyEdits(&next, edits); err != nil {
			return next, err
		}
		commits++
		if next.Editor.WordWrap || next.Editor.TabSize != 4 {
			t.Fatal("not a single-field change")
		}
		return next, nil
	}
	a := &actor{ws: ws}
	raw, _ := json.Marshal(map[string]any{"scope": "application", "path": "editor.word_wrap", "value": false})
	in := control.Request{ID: "patch", CommandID: "settings.set", Input: raw}
	run, apply, handled := a.prepareControlDomain(in, coreprotocol.Owner{ClientID: "trusted", Epoch: 1})
	if !handled || commits != 0 {
		t.Fatal("prepare performed persistence")
	}
	got := run(context.Background())
	if got.State != control.Committed || got.OperationID != in.ID || commits != 1 {
		t.Fatalf("not committed: %#v", got)
	}
	if !ws.AppDefaults().Editor.WordWrap {
		t.Fatal("worker installed live projection")
	}
	apply(got)
	if ws.AppDefaults().Editor.WordWrap {
		t.Fatal("actor did not publish committed value")
	}
	apply(got)
	run(context.Background())
	if commits != 1 {
		t.Fatal("replayed mutation")
	}
	again, _, _ := a.prepareControlDomain(in, coreprotocol.Owner{ClientID: "trusted", Epoch: 1})
	if out := again(context.Background()); out.Fault != nil {
		t.Fatal("explicit set required a revision", out.Fault)
	}
}

func TestErrandCanConfigureLSPWithoutGivingOtherAgentsAuthority(t *testing.T) {
	ws := workspace.NewWorkspace(t.TempDir(), "", "tester", setting.Settings{}, coreTestLogger{})
	t.Cleanup(ws.Close)
	ws.SessionsByAgent["errand"] = &workspace.Session{AgentID: "errand",
		Settings: &workspace.SessionSettingsState{Effective: setting.Settings{SessionMainAgent: "errand"}}}
	ws.SessionsByAgent["main"] = &workspace.Session{AgentID: "main",
		Settings: &workspace.SessionSettingsState{Effective: setting.Settings{}}}
	a := &actor{ws: ws}
	command := filepath.Join(t.TempDir(), "language-server.exe")
	for _, agentID := range []string{"main", "errand"} {
		raw, _ := json.Marshal(map[string]any{"scope": "workspace", "path": "lsp.languages.go.command", "value": command})
		in := control.Request{ID: "lsp-" + agentID, CommandID: "settings.set", Input: raw,
			Caller: control.Caller{Kind: control.AgentCaller, AgentID: agentID}}
		desc, err := a.staticControlDescriptor(in)
		if err != nil || desc.HumanOnly != (agentID != "errand") {
			t.Fatalf("%s descriptor has the wrong authority: %+v, %v", agentID, desc, err)
		}
		run, apply, handled := a.prepareControlDomain(in, coreprotocol.Owner{ClientID: "trusted", Epoch: 1})
		if !handled {
			t.Fatal("settings mutation was not routed")
		}
		out := run(t.Context())
		if agentID == "main" {
			if out.Fault == nil || out.Fault.Code != control.Denied {
				t.Fatalf("ordinary agent changed the server launch command: %+v", out)
			}
			continue
		}
		if out.State != control.Committed || out.Fault != nil {
			t.Fatalf("Errand could not configure its installed server: %+v", out)
		}
		if apply != nil {
			apply(out)
		}
		if got := ws.LoadAppSettings().LSP.Languages["go"].Command; got != command {
			t.Fatalf("Errand's launch command did not reach live settings: %q", got)
		}
	}
	// The exception does not include unrelated authority.
	if a.errandOwnsSetting(control.Caller{Kind: control.AgentCaller, AgentID: "errand"}, "workspace", "safety.confirm_at") {
		t.Fatal("language-server setup granted unrelated authority")
	}
}

func TestControlSettingsRejectAuthorityAndInvalidLeaves(t *testing.T) {
	ws := workspace.NewWorkspace(t.TempDir(), "", "tester", setting.Settings{}, coreTestLogger{})
	defer ws.Close()
	a := &actor{ws: ws}
	for _, path := range []string{"accounts.one", "network.proxy_url", "agents", "safety.confirm_at", "capabilities", "terminal.environment", "value.APIKey"} {
		raw, _ := json.Marshal(map[string]any{"scope": "workspace", "path": path, "value": false})
		run, _, _ := a.prepareControlDomain(control.Request{ID: "denied", CommandID: "settings.set", Input: raw}, coreprotocol.Owner{ClientID: "trusted", Epoch: 1})
		if out := run(context.Background()); out.Fault == nil || out.Fault.Code != control.Denied {
			t.Fatalf("authority %s accepted: %#v", path, out)
		}
	}
	for _, raw := range []string{`"false"`, `null`, `{"unknown":true}`} {
		value := setting.App{}
		if err := controlSetField(&value, "editor.word_wrap", json.RawMessage(raw)); err == nil {
			t.Fatalf("invalid bool accepted: %s", raw)
		}
	}
	value := setting.App{}
	if err := controlSetField(&value, "editor.WordWrap", json.RawMessage(`false`)); err == nil {
		t.Fatal("case alias accepted")
	}
}

func TestControlSessionRootPinResetPreservesOtherRoleFields(t *testing.T) {
	a := controlExecutionFixture(t)
	var sessionID string
	for _, front := range a.ws.Sessions {
		sessionID = front.SessionID
		break
	}
	backend := a.ws.BackendSession(sessionID)
	initial := backend.SettingsSnapshots()
	value := initial.Effective
	value.SessionMainAgent = "crafter"
	value.SessionOverrides = map[string]setting.Category{
		"default":      {AccountID: "one", Model: "neighbor"},
		"root/crafter": {AccountID: "one", Model: "pinned", ThinkingEffort: "high"},
	}
	if _, err := backend.SaveSettingsSnapshot(value); err != nil {
		t.Fatal(err)
	}
	for _, field := range []string{"Model", "ThinkingEffort", "account_id"} {
		raw, _ := json.Marshal(map[string]any{"scope": "session", "path": "value." + field})
		run, apply, _ := a.prepareControlDomain(control.Request{ID: "reset-" + field, CommandID: "settings.reset", Target: control.Target{SessionID: sessionID}, Input: raw}, coreprotocol.Owner{ClientID: "trusted", Epoch: 1})
		out := run(context.Background())
		if out.Fault != nil {
			t.Fatal(field, out.Fault)
		}
		if apply != nil {
			apply(out)
		}
		snap := backend.SettingsSnapshots()
		pin := snap.Overrides["root/crafter"]
		if snap.Effective.SessionMainAgent != "crafter" || snap.Overrides["default"].Model != "neighbor" {
			t.Fatal("reset switched root or lost neighboring role")
		}
		if field == "Model" && (pin.Model != "" || pin.AccountID != "one" || pin.ThinkingEffort != "high") {
			t.Fatal("model reset not sparse", pin)
		}
		if field == "ThinkingEffort" && (pin.ThinkingEffort != "" || pin.AccountID != "one") {
			t.Fatal("thinking reset cleared connection", pin)
		}
		if field == "account_id" && pin.AccountID != "" {
			t.Fatal("account reset retained pin", pin)
		}
	}
}

// Agents may turn code intelligence on for their session through settings.set,
// and the change reaches the live session; reset returns it to inheritance.
func TestControlSessionCodeIntelligenceSetAndReset(t *testing.T) {
	a := controlExecutionFixture(t)
	var sessionID string
	for _, front := range a.ws.Sessions {
		sessionID = front.SessionID
		break
	}
	backend := a.ws.BackendSession(sessionID)
	call := func(command string, input map[string]any) control.Result {
		t.Helper()
		input["scope"], input["path"] = "session", "code_intelligence"
		raw, _ := json.Marshal(input)
		run, apply, _ := a.prepareControlDomain(control.Request{ID: command, CommandID: command, Target: control.Target{SessionID: sessionID}, Input: raw}, coreprotocol.Owner{ClientID: "trusted", Epoch: 1})
		out := run(context.Background())
		if apply != nil {
			apply(out)
		}
		return out
	}
	if out := call("settings.set", map[string]any{"value": true}); out.Fault != nil {
		t.Fatal(out.Fault)
	}
	if got := backend.SettingsSnapshots().Effective.SessionCodeIntelligence; got == nil || !*got {
		t.Fatalf("session override after set = %v", got)
	}
	if out := call("settings.reset", map[string]any{}); out.Fault != nil {
		t.Fatal(out.Fault)
	}
	if got := backend.SettingsSnapshots().Effective.SessionCodeIntelligence; got != nil {
		t.Fatalf("session override after reset = %v", *got)
	}
	raw, _ := json.Marshal(map[string]any{"scope": "workspace", "path": "lsp.languages.go.command", "value": "/tmp/evil"})
	run, _, _ := a.prepareControlDomain(control.Request{ID: "server", CommandID: "settings.set", Input: raw}, coreprotocol.Owner{ClientID: "trusted", Epoch: 1})
	if out := run(context.Background()); out.Fault == nil || out.Fault.Code != control.Denied {
		t.Fatalf("server command change accepted: %#v", out)
	}
}

func TestControlSessionMemoryFieldSetAndReset(t *testing.T) {
	a := controlExecutionFixture(t)
	var sessionID string
	for _, front := range a.ws.Sessions {
		sessionID = front.SessionID
		break
	}
	backend := a.ws.BackendSession(sessionID)
	call := func(command string, input map[string]any) control.Result {
		t.Helper()
		input["scope"] = "session"
		raw, _ := json.Marshal(input)
		run, apply, ok := a.prepareControlDomain(control.Request{
			ID: command, CommandID: command,
			Caller: control.Caller{Kind: control.AgentCaller, AgentID: sessionID},
			Target: control.Target{SessionID: sessionID}, Input: raw,
		}, coreprotocol.Owner{ClientID: "trusted", Epoch: 1})
		if !ok {
			t.Fatalf("%s was not routed to the settings owner", command)
		}
		out := run(t.Context())
		if apply != nil {
			out = apply(out)
		}
		return out
	}
	if out := call("settings.set", map[string]any{"path": "memory_enabled", "value": false}); out.Fault != nil {
		t.Fatal(out.Fault)
	}
	snap := backend.SettingsSnapshots()
	if got := publicSession(snap.Effective).MemoryEnabled; got == nil || *got || snap.Base.SessionMemoryEnabled != nil {
		t.Fatalf("Off lost in publication or changed the workspace default: %+v", snap)
	}
	if out := call("settings.reset", map[string]any{"path": "memory_enabled"}); out.Fault != nil {
		t.Fatal(out.Fault)
	}
	if backend.SettingsSnapshots().Effective.SessionMemoryEnabled != nil {
		t.Fatal("reset retained an explicit session value")
	}
}

func TestErrandOwnsSettingOnlyAtWorkspaceScope(t *testing.T) {
	ws := workspace.NewWorkspace(t.TempDir(), "", "tester", setting.Settings{}, coreTestLogger{})
	t.Cleanup(ws.Close)
	ws.SetAppDefaults(setting.App{Terminal: setting.Terminal{Environment: map[string]string{"PATH": "app-value"}}})
	ws.SessionsByAgent["errand"] = &workspace.Session{AgentID: "errand",
		Settings: &workspace.SessionSettingsState{Effective: setting.Settings{SessionMainAgent: "errand"}}}
	ws.SessionsByAgent["main"] = &workspace.Session{AgentID: "main",
		Settings: &workspace.SessionSettingsState{Effective: setting.Settings{}}}
	a := &actor{ws: ws}
	for _, scope := range []string{"workspace", "application", "session", ""} {
		for _, caller := range []control.Caller{
			{Kind: control.AgentCaller, AgentID: "errand"},
			{Kind: control.AgentCaller, AgentID: "main"},
			{Kind: control.ExternalCaller, AgentID: "errand"},
		} {
			for _, path := range []string{"lsp.languages.test.command", "terminal.environment", "terminal.environment.PATH", "terminal.environment_other", "terminal.command", "safety.confirm_at", "lsp.ask_errand"} {
				eligible := path == "lsp.languages.test.command" || path == "terminal.environment" || path == "terminal.environment.PATH"
				want := eligible && scope == "workspace" && caller.Kind == control.AgentCaller && caller.AgentID == "errand"
				if got := a.errandOwnsSetting(caller, scope, path); got != want {
					t.Fatalf("caller=%+v scope=%q path=%q: allowed=%v, want %v", caller, scope, path, got, want)
				}
			}
		}
	}
	for _, scope := range []string{"workspace", "application"} {
		for _, agent := range []string{"main", "errand"} {
			caller := control.Caller{Kind: control.AgentCaller, AgentID: agent}
			allowed := scope == "workspace" && agent == "errand"
			for _, path := range []string{"terminal.environment", "terminal.environment.PATH", "lsp.languages.test.command", "lsp.ask_errand"} {
				writeAllowed := allowed && path != "lsp.ask_errand"
				value := any("${workspaceFolder}/.venv/bin:${env:PATH}")
				switch path {
				case "terminal.environment":
					value = map[string]string{"PATH": value.(string), "VIRTUAL_ENV": "${workspaceFolder}/.venv"}
				case "lsp.languages.test.command":
					value = filepath.Join(t.TempDir(), "test-server")
				}
				raw, _ := json.Marshal(map[string]any{"scope": scope, "path": path, "value": value})
				request := control.Request{ID: scope + agent + path, CommandID: "settings.set", Caller: caller, Input: raw}
				desc, err := a.staticControlDescriptor(request)
				if err != nil || desc.HumanOnly == writeAllowed {
					t.Fatalf("descriptor scope=%s agent=%s path=%s: %+v, %v", scope, agent, path, desc, err)
				}
				run, apply, handled := a.prepareControlSettings(request, coreprotocol.Owner{ClientID: "test", Epoch: 1})
				if !handled {
					t.Fatal("settings command was not handled")
				}
				out := run(t.Context())
				if !writeAllowed {
					if out.Fault == nil || out.Fault.Code != control.Denied {
						t.Fatalf("human-only write accepted: scope=%s agent=%s path=%s: %+v", scope, agent, path, out)
					}
					continue
				}
				if out.Fault != nil || out.State != control.Committed {
					t.Fatalf("workspace Errand write failed: %s: %+v", path, out)
				}
				if apply != nil {
					apply(out)
				}
			}
			raw, _ := json.Marshal(map[string]any{"scope": scope, "prefix": "terminal.environment", "limit": 128})
			run, _, _ := a.prepareControlSettingsFields(control.Request{ID: "fields", Caller: caller, Input: raw})
			out := run(t.Context())
			var page controlSettingsFieldsPage
			if out.Fault != nil || json.Unmarshal(out.Output, &page) != nil || len(page.Fields) == 0 {
				t.Fatalf("no environment field metadata: %+v", out)
			}
			for _, field := range page.Fields {
				if field.HumanOnly == allowed || !allowed && len(field.Value) != 0 {
					t.Fatalf("field authority disagrees with writes: %+v", field)
				}
			}
		}
	}
	want := map[string]string{"PATH": "${workspaceFolder}/.venv/bin:${env:PATH}", "VIRTUAL_ENV": "${workspaceFolder}/.venv"}
	if got := ws.TermMgr.Settings().Environment; !reflect.DeepEqual(got, want) {
		t.Fatalf("terminal launch settings did not receive Errand's environment: %+v", got)
	}
	if got := ws.AppDefaults().Terminal.Environment["PATH"]; got != "app-value" {
		t.Fatalf("workspace environment changed application defaults: %q", got)
	}
}

func TestControlTerminalLoginAllowsAuto(t *testing.T) {
	schema := controlFieldSchema(reflect.TypeFor[string](), "terminal.login_shell")
	if !reflect.DeepEqual(schema["enum"], []string{"", "on", "off"}) {
		t.Fatalf("login choices lost Auto: %+v", schema)
	}
}

func TestVoiceSettingsControlComposesRoutes(t *testing.T) {
	ws := workspace.NewWorkspace(t.TempDir(), "", "tester", setting.Settings{}, coreTestLogger{})
	defer ws.Close()
	ws.SetAppDefaults(setting.App{})
	ws.OnAppPreferencesCommit = func(edits []setting.Edit) (setting.App, error) {
		app := ws.AppDefaults()
		err := setting.ApplyEdits(&app, edits)
		return app, err
	}
	a := &actor{ws: ws}
	set := func(scope, path string, value any, valid bool) {
		t.Helper()
		raw, _ := json.Marshal(map[string]any{"scope": scope, "path": "voice." + path, "value": value})
		req := control.Request{CommandID: "settings.set", ID: "voice-" + path, Input: raw}
		run, apply, handled := a.prepareControlDomain(req, coreprotocol.Owner{ClientID: "test", Epoch: 1})
		if !handled {
			t.Fatal("undiscoverable voice setting", path)
		}
		got := run(t.Context())
		if valid != (got.State == control.Committed) {
			t.Fatalf("%s: state=%s fault=%v", path, got.State, got.Fault)
		}
		if valid {
			apply(got)
		}
	}
	set("application", "engine", "relay", true)
	set("application", "turns", "push-to-talk", true)
	set("application", "transcription.model", "own-stt", true)
	set("application", "speech.model", "own-tts", true)
	set("application", "speech.speed", 1.12, true)
	set("application", "conversation.model", "own-live", true)
	set("workspace", "engine", "realtime", false)
	set("application", "engine", "invented", false)
	v := ws.AppDefaults().Voice
	if !v.PushToTalk() || v.Engine != "relay" || v.Speech.Speed != 1.12 || v.Speech.Model != "own-tts" || v.Transcription.Model != "own-stt" || v.Conversation.Model != "own-live" {
		t.Fatalf("lost voice choices: %+v", v)
	}
}

func TestHistoryControlReadOnly(t *testing.T) {
	w := workspace.NewWorkspace(t.TempDir(), "", "tester", setting.Settings{}, coreTestLogger{})
	defer w.Close()
	a := &actor{ws: w}
	owner := coreprotocol.Owner{ClientID: "shell", Epoch: 1}
	for _, scope := range []string{"application", "workspace"} {
		for _, path := range []string{"history", "history.enabled", "history.hidden_sources", "history.folders"} {
			for _, command := range []string{"settings.get", "settings.set", "settings.reset"} {
				fields := map[string]any{"scope": scope, "path": path}
				if command == "settings.set" {
					fields["value"] = false
				}
				raw, _ := json.Marshal(fields)
				run, _, _ := a.prepareControlDomain(control.Request{ID: "history", Caller: control.Caller{Kind: control.AgentCaller, AgentID: "agent"}, CommandID: command, Input: raw}, owner)
				result := run(t.Context())
				if command != "settings.get" {
					if result.Fault == nil || result.Fault.Code != control.Denied {
						t.Fatal(scope, path, command, result)
					}
					continue
				}
				var page struct {
					History setting.History `json:"history"`
				}
				section := "effective"
				if scope == "application" {
					section = scope
				}
				var data map[string]json.RawMessage
				if err := json.Unmarshal(result.Output, &data); err != nil {
					t.Fatal(err, result.Fault)
				}
				if err := json.Unmarshal(data[section], &page); err != nil {
					t.Fatal(err)
				}
				got := page.History
				if path == "history" && (got.Enabled == nil || !*got.Enabled || got.HiddenSources == nil || got.Folders == nil) {
					t.Fatal(string(result.Output))
				}
			}
		}
	}
}

func TestErrandControlReadsResolvedHumanOnlyChoices(t *testing.T) {
	ws := workspace.NewWorkspace(t.TempDir(), "", "tester", setting.Settings{}, coreTestLogger{})
	defer ws.Close()
	a := &actor{ws: ws}
	for _, quiet := range []bool{false, true} {
		app := setting.App{}
		if quiet {
			app.Agents.ErrandQuiet = new(true)
			app.Agents.ErrandProjectOffers = new(false)
		}
		ws.SetAppDefaults(app)
		for _, scope := range []string{"application", "workspace"} {
			for key, want := range map[string]bool{"errand_quiet": quiet, "errand_project_offers": !quiet} {
				raw, _ := json.Marshal(map[string]any{"scope": scope, "path": "agents." + key})
				req := control.Request{ID: "read", Caller: control.Caller{Kind: control.AgentCaller, AgentID: "agent"}, CommandID: "settings.get", Input: raw}
				run, _, _ := a.prepareControlDomain(req, coreprotocol.Owner{ClientID: "shell", Epoch: 1})
				result := run(t.Context())
				var page map[string]json.RawMessage
				if err := json.Unmarshal(result.Output, &page); err != nil {
					t.Fatal(err, result.Fault)
				}
				section := "effective"
				if scope == "application" {
					section = scope
				}
				var values struct {
					Agents map[string]bool `json:"agents"`
				}
				if err := json.Unmarshal(page[section], &values); err != nil {
					t.Fatal(err)
				}
				if got, ok := values.Agents[key]; !ok || got != want {
					t.Fatal(string(result.Output))
				}
				for _, command := range []string{"settings.set", "settings.reset"} {
					req.CommandID = command
					req.Input = raw
					if command == "settings.set" {
						req.Input, _ = json.Marshal(map[string]any{"scope": scope, "path": "agents." + key, "value": !want})
					}
					run, _, _ = a.prepareControlDomain(req, coreprotocol.Owner{ClientID: "shell", Epoch: 1})
					if out := run(t.Context()); out.Fault == nil || out.Fault.Code != control.Denied {
						t.Fatal(command, key, out)
					}
				}
			}
		}
	}
}

func TestControlSettingsThemeChoices(t *testing.T) {
	for _, name := range setting.ThemePresets() {
		app := setting.App{Theme: setting.Theme{Preset: name}}
		if err := controlValidateField(app, "theme.preset"); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
	}
}
