package settingspages

import (
	"reflect"
	"strings"
	"testing"

	"crude/tui/surface"
	"crude/tui/theme"
	"crude/tui/ui"
	"crude/types/setting"
)

func TestLSPSettingsRoundTripPreservesServersAndResources(t *testing.T) {
	cfg := setting.DefaultLSP()
	cfg.Enabled = false
	cfg.MaxServers = 1
	cfg.ServerThreads = 3
	cfg.ServerMemoryMB = 512
	cfg.MaxDocumentBytes = 8 * mebibyte
	goCfg := cfg.Languages["go"]
	goCfg.Enabled = false
	goCfg.Environment = map[string]string{"GOMEMLIMIT": "500MiB"}
	goCfg.Settings = map[string]any{"buildFlags": []any{"-tags=some tag"}}
	cfg.Languages["go"] = goCfg
	cfg.Languages["python"] = setting.LSPLanguage{Enabled: true, Command: "basedpyright-langserver", Args: []string{"--stdio", "a path with spaces"}}
	cfg.Languages["ruby"] = setting.LSPLanguage{Enabled: true, Command: "ruby-lsp", LanguageID: "ruby", Extensions: []string{".rb"}, RootMarkers: []string{"Gemfile"}}
	model := New(theme.DefaultDark(), setting.App{LSP: cfg}, nil)
	got := model.AppSettings().LSP
	if got.Enabled || got.Languages["go"].Enabled || !reflect.DeepEqual(got.Languages["ruby"], cfg.Languages["ruby"]) {
		t.Fatalf("lost config: %+v", got)
	}
	if !reflect.DeepEqual(got.Languages["python"].Args, cfg.Languages["python"].Args) || !reflect.DeepEqual(got.Languages["go"].Settings, cfg.Languages["go"].Settings) {
		t.Fatal("server definitions lost")
	}
	if got.ServerThreads != 3 || got.ServerMemoryMB != 512 || got.MaxServers != 1 || got.MaxDocumentBytes != 8*mebibyte {
		t.Fatalf("resource values lost: %+v", got)
	}
	if model.hasUnsavedPreferences() {
		t.Fatal("opening settings must not create unsaved changes")
	}
}

func TestFileOnlyCodeIntelligencePreservesProjectChoice(t *testing.T) {
	app := setting.App{LSP: setting.DefaultLSP()}
	stored := setting.WorkspaceOverrides{LSP: []byte(`{"enabled":true}`)}
	effective := setting.MergeAppWorkspace(app, stored)
	effective.Entry.FileOnly = true // Another shell already opened the project.
	m := NewScoped(theme.DefaultDark(), effective, nil, setting.ScopeWorkspace, app, stored)
	field := m.fieldAt(catLSP, "enabled")
	if !field.ReadOnly || m.value(catLSP, "enabled") != "off" || !strings.Contains(field.Description, "Open folder as workspace") {
		t.Fatal("file-only switch did not explain how to open the folder")
	}
	m.SetValueForTest(catLSP, "server-threads", "4")
	if err := setting.ApplyEdits(&stored, m.Edits()); err != nil {
		t.Fatal(err)
	}
	if cfg := setting.MergeAppWorkspace(app, stored).LSP; !cfg.Enabled || cfg.ServerThreads != 4 {
		t.Fatal("saving another setting changed the project's code intelligence choice")
	}
}

func TestLSPInvalidResourceBlocksSave(t *testing.T) {
	for _, tc := range []struct{ id, value string }{{"max-servers", "33"}, {"server-threads", "-1"}, {"server-memory", "garbage"}} {
		t.Run(tc.id+tc.value, func(t *testing.T) {
			model := New(theme.DefaultDark(), setting.App{LSP: setting.DefaultLSP()}, nil)
			model.SetValueForTest(catLSP, tc.id, tc.value)
			_, ok := model.PrepareSave()
			if ok || model.saving {
				t.Fatal("invalid LSP configuration emitted SaveMsg")
			}
			if !model.fieldAt(catLSP, tc.id).HasErrors() || model.SaveError() == "" {
				t.Fatal("missing actionable validation")
			}
		})
	}
}

func TestCodeIntelligencePaintsResourcesWithUnitsAndScopedSave(t *testing.T) {
	defaults := setting.App{LSP: setting.DefaultLSP()}
	model := NewScoped(theme.DefaultDark(), defaults, nil, setting.ScopeWorkspace, defaults, setting.WorkspaceOverrides{})
	model.SelectCategory(catLSP)
	root := NewSurface(theme.DefaultDark(), model)
	host := ui.NewHost(theme.DefaultDark(), root)
	host.Resize(160, 70)
	root.form.FocusField("server-memory")
	host.Layout()
	buf := surface.NewCellBuffer(160, 70)
	host.Paint(buf)
	plain := bufferPlain(buf)
	for _, label := range []string{"Server limit", "Retire idle after", "Skip documents over", "Threads per server", "Memory per server", "seconds", "MiB"} {
		if !strings.Contains(plain, label) {
			t.Fatalf("missing painted %q", label)
		}
	}
	model.SetValueForTest(catLSP, "server-threads", "4")
	msg, ok := model.PrepareSave()
	if !ok || msg.Scope != setting.ScopeWorkspace {
		t.Fatalf("bad save %+v", msg)
	}
	overrides := setting.WorkspaceOverrides{}
	if err := setting.ApplyEdits(&overrides, msg.Edits); err != nil {
		t.Fatal(err)
	}
	if string(overrides.LSP) != `{"server_threads":4}` {
		t.Fatalf("unrelated LSP leaves overridden: %s", overrides.LSP)
	}
}

func TestLanguageServerEditorAppliesToDraft(t *testing.T) {
	model := New(theme.DefaultDark(), setting.App{LSP: setting.DefaultLSP()}, nil)
	root := NewSurface(theme.DefaultDark(), model)
	model.SelectCategory(catLanguageServers)
	root.syncModel()
	root.lsp.begin("python")
	if root.lsp.draft == nil || root.PaneTitle() != "Language Tools ▸ Python (pyright)" {
		t.Fatalf("editor not open: %q", root.PaneTitle())
	}
	root.lsp.draft.SetValue(lspFieldArgs, ui.StringValue(`--stdio "a path with spaces"`))
	if got := model.AppSettings().LSP.Languages["python"].Args; !reflect.DeepEqual(got, []string{"--stdio", "a path with spaces"}) {
		t.Fatalf("args = %#v", got)
	}
	if request, ok := model.PrepareSave(); !ok || len(request.Edits) == 0 {
		t.Fatal("a valid server edit did not save")
	}
	root.SettleSave(model, nil)
	root.lsp.back()
	if got := model.AppSettings().LSP.Languages["python"].Args; root.lsp.draft != nil || len(got) != 2 {
		t.Fatal("Back did not keep the saved server and return to the list")
	}
}

func TestLanguageServerCustomServerLifecycle(t *testing.T) {
	model := New(theme.DefaultDark(), setting.App{LSP: setting.DefaultLSP()}, nil)
	root := NewSurface(theme.DefaultDark(), model)
	model.SelectCategory(catLanguageServers)
	root.syncModel()
	before := cloneLSPLanguages(model.AppSettings().LSP.Languages)

	// Back abandons an Add: nothing is left behind and nothing is unsaved.
	root.lsp.HandleAction(ui.EventContext{}, ui.Action{ID: "lsp.add"})
	if root.lsp.editing != "custom" {
		t.Fatalf("editing %q", root.lsp.editing)
	}
	root.lsp.HandleAction(ui.EventContext{}, ui.Action{ID: "lsp.cancel"})
	if root.lsp.draft != nil || !reflect.DeepEqual(model.AppSettings().LSP.Languages, before) || root.hasUnsavedDrafts() {
		t.Fatal("Back left an abandoned server behind")
	}

	// A new server does not affect preferences until Add server succeeds.
	root.lsp.HandleAction(ui.EventContext{}, ui.Action{ID: "lsp.add"})
	root.lsp.HandleAction(ui.EventContext{}, ui.Action{ID: "lsp.add.confirm"})
	if _, ok := model.PrepareSave(); ok || root.lsp.notice == "" || root.lsp.draft == nil {
		t.Fatal("an incomplete custom server was saved or gave no guidance")
	}
	draft := root.lsp.draft
	draft.SetValue(lspFieldID, ui.StringValue("Ruby!"))
	if len(draft.Field(lspFieldID).Errors) == 0 || root.lsp.editing != "custom" {
		t.Fatal("invalid identifier renamed the server")
	}
	draft.SetValue(lspFieldID, ui.StringValue("fixture"))
	draft.SetValue(lspFieldCommand, ui.StringValue("fixture-lsp"))
	draft.SetValue(lspFieldExtensions, ui.StringValue(".fxl, .fxm"))
	draft.SetValue(lspFieldLanguageID, ui.StringValue("fixture"))
	root.lsp.HandleAction(ui.EventContext{}, ui.Action{ID: "lsp.add.confirm"})
	if _, ok := model.PrepareSave(); !ok {
		t.Fatalf("the complete server did not save: %s", model.SaveError())
	}
	root.SettleSave(model, nil)
	root.lsp.HandleAction(ui.EventContext{}, ui.Action{ID: "lsp.cancel"})
	custom, ok := model.AppSettings().LSP.Languages["fixture"]
	if root.lsp.draft != nil || !ok || custom.Command != "fixture-lsp" || !reflect.DeepEqual(custom.Extensions, []string{".fxl", ".fxm"}) {
		t.Fatalf("custom server not applied: %+v open=%v", custom, root.lsp.draft != nil)
	}
	if _, stale := model.AppSettings().LSP.Languages["custom"]; stale {
		t.Fatal("rename left the placeholder behind")
	}
}

// A health or inventory update rebuilds the page while Add server is open.
// The new server is not saved yet, so the rebuild must keep its editor.
func TestAddServerSurvivesPageRefresh(t *testing.T) {
	model := New(theme.DefaultDark(), setting.App{LSP: setting.DefaultLSP()}, nil)
	root := NewSurface(theme.DefaultDark(), model)
	model.SelectCategory(catLanguageServers)
	root.syncModel()
	root.lsp.HandleAction(ui.EventContext{}, ui.Action{ID: "lsp.add"})
	root.lsp.draft.SetValue(lspFieldID, ui.StringValue("fixture"))
	model.Update(LanguageServerHealthMsg{Target: model, Root: t.TempDir()})
	root.SetModel(model)
	if root.lsp.draft == nil || !root.lsp.adding {
		t.Fatal("a page refresh closed Add server")
	}
	if got := root.lsp.draft.Field(lspFieldID).Value.String(); got != "fixture" {
		t.Fatalf("a page refresh lost the typed identifier: %q", got)
	}
}

func TestShellWordsRoundTrip(t *testing.T) {
	for _, words := range [][]string{{"--stdio"}, {"a b", `quote"d`, `back\slash`, ""}, nil} {
		got, err := splitShellWords(joinShellWords(words))
		if err != nil || !reflect.DeepEqual(got, words) {
			t.Fatalf("%#v -> %#v (%v)", words, got, err)
		}
	}
	if _, err := splitShellWords(`"open`); err == nil {
		t.Fatal("unterminated quote accepted")
	}
}
