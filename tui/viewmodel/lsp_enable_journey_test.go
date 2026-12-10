package viewmodel

import (
	"crude/tui/screens/activitylist"
	"encoding/json"
	"os"
	"path/filepath"
	goruntime "runtime"
	"strings"
	"testing"

	"github.com/charmbracelet/x/ansi"

	settingsui "crude/tui/screens/settingspages"
	"crude/tui/screens/termdock"
	"crude/tui/ui"
	"crude/types/control"
	"crude/types/insight"
	"crude/types/setting"
	"crude/workspace"
)

func TestConnectedLSPEnableSaveStartsProjectCheckAndOpenSource(t *testing.T) {
	program := "gopls"
	if goruntime.GOOS == "windows" {
		program += ".exe"
	}
	// Resolve a catalog-named program so the real assembly keeps its project
	// coverage rules. The injected runtime handles requests, not this file.
	executable := filepath.Join(t.TempDir(), program)
	if err := os.WriteFile(executable, []byte("test provider is injected\n"), 0700); err != nil {
		t.Fatal(err)
	}
	for _, alreadyOpen := range []bool{false, true} {
		t.Run(map[bool]string{false: "open-after-save", true: "already-open"}[alreadyOpen], func(t *testing.T) {
			root := t.TempDir()
			path := filepath.Join(root, "main.go")
			if err := os.WriteFile(path, []byte("package main\nvar _ = missingEnableIdentifier\n"), 0600); err != nil {
				t.Fatal(err)
			}
			server := &immediateTreeDiagRuntime{filePath: path, diags: []insight.LSPDiagnostic{{Severity: insight.DiagError, Message: "undefined: missingEnableIdentifier"}}}
			saved := filepath.Join(t.TempDir(), "application.json")
			runtime := remoteJourneyRuntime(t, "http://unused.invalid", func(w *workspace.Workspace) {
				w.LSPMgr.SetRuntime(server)
				s := w.AppDefaults()
				s.LSP.Enabled = false
				s.LSP.Languages["go"] = setting.LSPLanguage{Enabled: true, Command: executable}
				w.SetAppDefaults(s)
				grantSemanticFixture(t, w)
				w.OnAppPreferencesCommit = func(edits []setting.Edit) (setting.App, error) {
					after := w.AppDefaults()
					if err := setting.ApplyEdits(&after, edits); err != nil {
						return after, err
					}
					raw, err := json.Marshal(after)
					if err == nil {
						err = os.WriteFile(saved, raw, 0600)
					}
					return after, err
				}
			})
			one := newRemoteJourneyShell(t, runtime, root)
			openSource := func() {
				t.Helper()
				cmd, err := one.app.openEditorTab(path)
				if err != nil {
					t.Fatal(err)
				}
				runAppCommand(t, one.app, cmd)
				runAppCommand(t, one.app, one.app.drainLiveEditorCommands())
				if tab := one.app.EditorState.Tabs[path]; tab == nil || !tab.Editor.IsOpen() {
					t.Fatal("source did not open through the connected editor")
				}
			}
			if alreadyOpen {
				openSource()
			}
			invoke := func(id string, op ui.ControlOperation) {
				t.Helper()
				if result := journeySettingsControl(t, runtime, []remoteJourneyShell{one}, one, id, op); result.State != control.Applied {
					t.Fatalf("%s: %+v", id, result)
				}
			}
			requestShellForTest(t, runtime, []remoteJourneyShell{one}, one, "settings.open", map[string]any{"scope": "application"}, nil)
			invoke(string(activitylist.FilterID), ui.ControlOperation{Verb: "set_value", Value: json.RawMessage(`"Code Intelligence"`)})
			invoke(string(activitylist.FilterID), ui.ControlOperation{Verb: "activate"})
			invoke("workspace-settings/form/enabled", ui.ControlOperation{Verb: "set_value", Value: json.RawMessage(`"on"`)})
			body := one.app.activeSettingsPage()
			if !body.Model().AppSettings().LSP.Enabled {
				t.Fatalf("enable did not stage a changed setting: effective=%t initial=%t", body.Model().AppSettings().LSP.Enabled, one.app.ws.AppDefaults().LSP.Enabled)
			}
			invoke(string(settingsui.WorkspaceSettingsSaveID), ui.ControlOperation{Verb: "activate"})
			remoteJourneyUntil(t, []remoteJourneyShell{one}, func() bool { return one.app.ws.LSPMgr().Settings().Enabled })
			if result := requestShellForTest(t, runtime, []remoteJourneyShell{one}, one, "tab.close", map[string]any{"tab_id": one.app.Win.ActiveTab().ID}, nil); result.State != control.Applied {
				t.Fatal(result)
			}
			if !alreadyOpen {
				one.app.toggleWorkspacePanel(termdock.PanelProblems)
				one.app.paintShellFrame()
				// Enabling in a trusted project starts the whole-project
				// check that the assembly plan names, without opening any
				// source. Opening a file then shares that one process.
				remoteJourneyUntil(t, []remoteJourneyShell{one}, func() bool {
					server.mu.Lock()
					defer server.mu.Unlock()
					return len(server.rootURIs) == 1
				})
				paint := ansi.Strip(one.app.View().RenderContent())
				if strings.Contains(paint, "No language server") {
					t.Fatalf("saved enabled state is misleading:\n%s", paint)
				}
				if tab := one.app.EditorState.Tabs[path]; tab != nil {
					t.Fatal("the project check opened a source tab")
				}
				openSource()
				server.mu.Lock()
				started := len(server.rootURIs)
				server.mu.Unlock()
				if started != 1 {
					t.Fatalf("opening a file started a second server: %d", started)
				}
			}
			remoteJourneyUntil(t, []remoteJourneyShell{one}, func() bool { return one.app.ws.LSPMgr().ProjectInsights().Errors == 1 })
			one.app.hideWorkspacePanel()
			one.app.toggleWorkspacePanel(termdock.PanelProblems)
			if paint := ansi.Strip(one.app.View().RenderContent()); !strings.Contains(paint, "missingEnableIdentifier") || strings.Contains(paint, "No results yet. Open a source file") {
				t.Fatalf("opened source diagnostics not rendered:\n%s", paint)
			}
			if !one.app.ws.LoadAppSettings().LSP.Enabled || !one.app.ws.AppDefaults().LSP.Enabled {
				t.Fatal("Save did not retain application LSP enable")
			}
			raw, err := os.ReadFile(saved)
			if err != nil {
				t.Fatal(err)
			}
			var persisted setting.App
			if err := json.Unmarshal(raw, &persisted); err != nil || !persisted.LSP.Enabled {
				t.Fatalf("Save did not persist LSP enable: enabled=%t error=%v", persisted.LSP.Enabled, err)
			}
		})
	}
}
