package viewmodel

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"

	"crude/lsp/lspclient"
	"crude/tui/editor"
	"crude/tui/ui"
	"crude/types/insight"
	"crude/types/setting"
	"crude/workspace"
)

type typingCompletionCall struct {
	text      string
	line, col int
	trigger   insight.LSPCompletionContext
}

type typingCompletionRuntime struct {
	base       renameConnectedRuntime
	calls      []typingCompletionCall // guarded by base.mu
	incomplete bool
	response   string
}

type typingCompletionClient struct {
	*renameConnectedClient
	owner *typingCompletionRuntime
}

func (r *typingCompletionRuntime) NewClient(spec setting.LSPServerSpec, root string, admit func() error) lspclient.Client {
	return &typingCompletionClient{r.base.NewClient(spec, root, admit).(*renameConnectedClient), r}
}

func (c *typingCompletionClient) RequestCompletions(_ context.Context, path string, line, col int, trigger insight.LSPCompletionContext) (insight.LSPCompletionResponse, error) {
	r := c.owner
	r.base.mu.Lock()
	defer r.base.mu.Unlock()
	d := c.docs[path]
	r.calls = append(r.calls, typingCompletionCall{d.text, line, col, trigger})
	// Like many real servers, return candidates and their filter/ranking data;
	// the client must narrow the list, not guess edits from labels.
	raw := `[
		{"label":"printValue","kind":3,"sortText":"2","insertText":"printValue"},
		{"label":"privateValue","kind":6,"sortText":"1","insertText":"privateValue"},
		{"label":"run","kind":2,"insertText":"run"},
		{"label":"reset","kind":2,"insertText":"reset"}
	]`
	if strings.HasPrefix(d.text, "device.") {
		raw = `[{"label":"run","kind":2,"sortText":"1"},{"label":"reset","kind":2,"sortText":"2"}]`
	}
	if r.response != "" {
		raw = r.response
	}
	if r.incomplete {
		raw = `{"isIncomplete":true,"items":` + raw + `}`
	}
	return insight.LSPCompletionResponse{WireVersion: d.version, JSON: []byte(raw)}, nil
}

func newTypingCompletionFixture(t *testing.T, initial string) ([]remoteJourneyShell, []*editor.Editor, *workspace.Workspace, *typingCompletionRuntime, string) {
	t.Helper()
	engine := &typingCompletionRuntime{}
	shells, eds, owned, path := newTypingCompletionFixtureWithRuntime(t, initial, engine)
	return shells, eds, owned, engine, path
}

func newTypingCompletionFixtureWithRuntime(t *testing.T, initial string, engine lspclient.Runtime) ([]remoteJourneyShell, []*editor.Editor, *workspace.Workspace, string) {
	t.Helper()
	root := t.TempDir()
	path := filepath.Join(root, "main.go")
	for name, text := range map[string]string{path: initial, filepath.Join(root, "go.mod"): "module journey\n\ngo 1.22\n"} {
		if err := os.WriteFile(name, []byte(text), 0600); err != nil {
			t.Fatal(err)
		}
	}
	executable, err := exec.LookPath("go")
	if err != nil {
		t.Fatal(err)
	}
	var owned *workspace.Workspace
	runtime := remoteJourneyRuntime(t, "http://unused.invalid", func(w *workspace.Workspace) {
		owned = w
		w.LSPMgr.SetRuntime(engine)
		settings := w.AppDefaults()
		settings.LSP = setting.DefaultLSP()
		settings.LSP.AutoDetect = false
		settings.LSP.Languages = map[string]setting.LSPLanguage{"go": {Enabled: true, Command: executable, RootMarkers: []string{"go.mod"}}}
		w.SetAppDefaults(settings)
		grantSemanticFixture(t, w)
	})
	shells := []remoteJourneyShell{newRemoteJourneyShell(t, runtime, root), newRemoteJourneyShell(t, runtime, root)}
	eds := []*editor.Editor{liveTestOpen(t, shells[0].app, path), liveTestOpen(t, shells[1].app, path)}
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	if _, _, err := owned.LSPMgr.ProbeHover(ctx, path, insight.LSPSourcePosition{Line: 1, Column: 1}); err != nil {
		t.Fatal(err)
	}
	remoteJourneyUntil(t, shells, func() bool {
		_, ready := eds[0].CurrentInsightSource()
		return ready && shells[0].app.ws.LSPMgr().ServerReady()
	})
	shells[0].app.setFocusEditor()
	shells[0].app.composer.input.SetInput("private draft")
	eds[0].SetCursorPosition(0, editor.LineVisualWidth(initial, editor.DefaultTabWidth))
	return shells, eds, owned, path
}

func TestConnectedTypingOffersNamesAndMembersAndTabAccepts(t *testing.T) {
	for _, tc := range []struct{ name, initial, typed, want string }{
		{"name", "pr", "i", "privateValue"},
		{"member", "device", ".", "device.run"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			shells, eds, _, engine, path := newTypingCompletionFixture(t, tc.initial)
			app := shells[0].app
			renameConnectedKey(t, shells[0], tea.KeyPressMsg{Code: []rune(tc.typed)[0], Text: tc.typed})
			remoteJourneyUntil(t, shells, func() bool {
				runAppCommand(t, app, app.autoCompletionCmd(time.Now()))
				return app.lsp.completion != nil && app.lsp.completion.screen != nil
			})
			engine.base.mu.Lock()
			calls := append([]typingCompletionCall(nil), engine.calls...)
			engine.base.mu.Unlock()
			if len(calls) != 1 || calls[0].text != tc.initial+tc.typed || calls[0].col != len(tc.initial+tc.typed) {
				t.Fatalf("typing did not query the exact synchronized source once: %+v", calls)
			}
			if tc.name == "name" {
				completionRequireText(t, app, []string{"privateValue", "printValue"}, []string{" reset", " run"})
			}
			// Two real choices: nothing is chosen or accepted until the user
			// picks a row. Down chooses the first row; Tab accepts it.
			if app.lsp.completion.screen.SelectedID() != "" {
				t.Fatal("typing chose a suggestion by itself")
			}
			renameConnectedKey(t, shells[0], tea.KeyPressMsg{Code: tea.KeyDown})
			renameConnectedKey(t, shells[0], tea.KeyPressMsg{Code: tea.KeyTab})
			remoteJourneyUntil(t, shells, func() bool { return eds[0].Value() == tc.want && eds[1].Value() == tc.want })
			if app.lsp.completion != nil || shells[1].app.lsp.completion != nil || app.composer.input.Value() != "private draft" {
				t.Fatal("acceptance reopened suggestions or changed another input owner")
			}
			if data, err := os.ReadFile(path); err != nil || string(data) != tc.initial {
				t.Fatalf("completion must remain an unsaved editor change: %q %v", data, err)
			}
		})
	}
}

func TestConnectedCompletionSettingsApplyWithoutRestartAndPreserveManualRequest(t *testing.T) {
	shells, eds, _, engine, _ := newTypingCompletionFixture(t, "pr")
	app := shells[0].app
	app.openWorkspaceSettings()
	body := app.activeSettingsPage()
	for index, category := range body.Model().Categories() {
		if category.Name == "Code Intelligence" {
			body.Model().SelectCategory(index)
			body.SetModel(body.Model())
		}
	}
	body.FocusForm()
	var form *ui.Form
	for _, child := range body.Children() {
		if candidate, ok := child.(*ui.Form); ok {
			form = candidate
		}
	}
	if form == nil || !form.FocusField("auto-complete") {
		t.Fatal("completion preference is not reachable in Settings")
	}
	app.paintShellFrame()
	renameConnectedKey(t, shells[0], tea.KeyPressMsg{Code: ' ', Text: " "})
	if !form.FocusField("completion-delay") {
		t.Fatal("suggestion delay is not reachable")
	}
	renameConnectedKey(t, shells[0], tea.KeyPressMsg{Code: 'a', Mod: tea.ModCtrl})
	renameConnectedKey(t, shells[0], tea.KeyPressMsg{Code: '0', Text: "0"})
	form.FocusField("completion-accept")
	renameConnectedKey(t, shells[0], tea.KeyPressMsg{Code: tea.KeyLeft})
	renameConnectedKey(t, shells[0], tea.KeyPressMsg{Code: tea.KeyLeft})
	body.FocusActions()
	renameConnectedKey(t, shells[0], tea.KeyPressMsg{Code: tea.KeyEnter})
	if body.Model().SaveError() != "" || len(body.Model().Edits()) != 0 {
		t.Fatalf("completion settings did not save: %s", body.Model().SaveError())
	}
	remoteJourneyUntil(t, shells, func() bool {
		settings := shells[1].app.ws.LSPMgr().Settings()
		return !settings.AutoComplete && settings.CompletionDelay() == 0 && settings.CompletionAcceptance() == "tab"
	})
	renameConnectedKey(t, shells[0], tea.KeyPressMsg{Code: 'w', Mod: tea.ModCtrl})
	if r, mounted := app.screenRectOf(app.editor.screen.ID()); !mounted || r.Empty() {
		t.Fatal("closing Settings did not return the editor's caret geometry before the next key")
	}
	app.setFocusEditor()
	renameConnectedKey(t, shells[0], tea.KeyPressMsg{Code: 'i', Text: "i"})
	remoteJourneyUntil(t, shells, func() bool {
		_, current := eds[0].CurrentInsightSource()
		return current && eds[1].Value() == "pri"
	})
	engine.base.mu.Lock()
	requests, clients := len(engine.calls), len(engine.base.clients)
	engine.base.mu.Unlock()
	if requests != 0 || clients != 1 || app.lsp.completion != nil || app.lsp.completionIntent != nil {
		t.Fatal("saving Off still requested suggestions or restarted the language server", requests, clients)
	}
	renameConnectedKey(t, shells[0], tea.KeyPressMsg{Code: ' ', Mod: tea.ModCtrl})
	if app.lsp.completion == nil && app.lsp.completionIntent == nil {
		source, current := eds[0].CurrentInsightSource()
		enabled, feature := app.ws.LSPMgr().CompletionsState()
		t.Fatalf("manual completion did not start: focus=%v editor=%t enabled=%t feature=%v current=%t kind=%s popup=%v", app.focusTarget(), app.EditorState.Editor == eds[0], enabled, feature, current, source.Kind, app.focusedPopup() != nil)
	}
	remoteJourneyUntil(t, shells, func() bool { return app.lsp.completion != nil && app.lsp.completion.screen != nil })
	completionRequireText(t, app, []string{"privateValue"}, []string{"Tab: accept"})
	renameConnectedKey(t, shells[0], tea.KeyPressMsg{Code: tea.KeyTab})
	remoteJourneyUntil(t, shells, func() bool { return eds[0].Value() == "privateValue" && eds[1].Value() == "privateValue" })
}

func TestConnectedSuggestionSettingsSaveByPointer(t *testing.T) {
	shells, _, _, _, _ := newTypingCompletionFixture(t, "pr")
	app := shells[0].app
	app.Update(tea.WindowSizeMsg{Width: 80, Height: 24})
	app.openWorkspaceSettings()
	parent := app.activeSettingsPage()
	body := parent
	selectSettingsCategory(t, body, "Code Intelligence")
	body.FocusForm()
	var form *ui.Form
	for _, child := range body.Children() {
		if candidate, ok := child.(*ui.Form); ok {
			form = candidate
		}
	}
	if form == nil || !form.FocusField("auto-complete") {
		t.Fatal("automatic suggestions setting is not reachable")
	}
	app.paintShellFrame()
	renameConnectedKey(t, shells[0], tea.KeyPressMsg{Code: ' ', Text: " "})
	col, row := settingsTextCell(t, app, parent, "[ Save ]")
	x, y := 0, 0
	for _, msg := range []tea.Msg{
		tea.MouseMotionMsg{X: x + col + 3, Y: y + row},
		tea.MouseClickMsg{X: x + col + 3, Y: y + row, Button: tea.MouseLeft},
		tea.MouseReleaseMsg{X: x + col + 3, Y: y + row, Button: tea.MouseLeft},
	} {
		_, cmd := app.Update(msg)
		runAppCommand(t, app, cmd)
	}
	if body.Model().SaveError() != "" || len(body.Model().Edits()) != 0 {
		t.Fatalf("clicking Save did not save the suggestion setting: error=%q edits=%+v",
			body.Model().SaveError(), body.Model().Edits())
	}
	remoteJourneyUntil(t, shells, func() bool { return !shells[1].app.ws.LSPMgr().Settings().AutoComplete })
}

func TestConnectedCompletionNarrowsAfterMoreTypingAndBackspace(t *testing.T) {
	shells, eds, _, _, _ := newTypingCompletionFixture(t, "pr")
	app := shells[0].app
	for _, key := range []tea.KeyPressMsg{
		{Code: 'i', Text: "i"}, {Code: 'n', Text: "n"}, {Code: tea.KeyBackspace},
	} {
		renameConnectedKey(t, shells[0], key)
		if key.Code == 'n' {
			// One obvious suggestion is shown inline at the caret, without a list.
			remoteJourneyUntil(t, shells, func() bool {
				_, ghost, ok := eds[0].GhostText()
				return app.lsp.completion != nil && app.lsp.completion.shown && !app.lsp.completion.stale && ok && ghost == "tValue"
			})
			if app.overlayHost.IsOpen(ui.OverlayCompletion) {
				t.Fatal("a single obvious suggestion opened a list")
			}
			continue
		}
		remoteJourneyUntil(t, shells, func() bool {
			return app.lsp.completion != nil && app.lsp.completion.shown && !app.lsp.completion.stale && app.lsp.completion.screen != nil
		})
		completionRequireText(t, app, []string{"printValue", "privateValue"}, nil)
	}
	// Down chooses the first row; the second Down reaches printValue.
	renameConnectedKey(t, shells[0], tea.KeyPressMsg{Code: tea.KeyDown})
	renameConnectedKey(t, shells[0], tea.KeyPressMsg{Code: tea.KeyDown})
	renameConnectedKey(t, shells[0], tea.KeyPressMsg{Code: tea.KeyTab})
	remoteJourneyUntil(t, shells, func() bool { return eds[0].Value() == "printValue" && eds[1].Value() == "printValue" })
}

func TestConnectedCompletionPeerEditRetiresTheOldInsertion(t *testing.T) {
	shells, eds, _, _, _ := newTypingCompletionFixture(t, "pr")
	app := shells[0].app
	renameConnectedKey(t, shells[0], tea.KeyPressMsg{Code: 'i', Text: "i"})
	remoteJourneyUntil(t, shells, func() bool { return app.lsp.completion != nil && app.lsp.completion.screen != nil })
	shells[1].app.setFocusEditor()
	eds[1].SetCursorPosition(0, 0)
	renameConnectedKey(t, shells[1], tea.KeyPressMsg{Code: 'x', Text: "x"})
	remoteJourneyUntil(t, shells, func() bool { return eds[0].Value() == "xpri" && app.lsp.completion == nil })
	renameConnectedKey(t, shells[0], tea.KeyPressMsg{Code: tea.KeyTab})
	remoteJourneyUntil(t, shells, func() bool { return eds[0].Value() == "xpri    " && eds[1].Value() == "xpri    " })
	if app.composer.input.Value() != "private draft" {
		t.Fatal("peer invalidation changed the private input draft")
	}
}

func TestConnectedAutomaticCompletionKeepsShortSuggestionsCompact(t *testing.T) {
	shells, eds, _, _, _ := newTypingCompletionFixture(t, "pr")
	app := shells[0].app
	app.Update(tea.WindowSizeMsg{Width: 160, Height: 40})
	renameConnectedKey(t, shells[0], tea.KeyPressMsg{Code: 'i', Text: "i"})
	remoteJourneyUntil(t, shells, func() bool { return app.lsp.completion != nil && app.lsp.completion.screen != nil })

	for _, size := range [][2]int{{160, 40}, {80, 24}, {160, 40}} {
		app.Update(tea.WindowSizeMsg{Width: size[0], Height: size[1]})
		app.View()
		fw := app.overlayHost.Window(ui.OverlayCompletion)
		if fw == nil {
			t.Fatal("resizing closed the current suggestions")
		}
		w, h := fw.Size()
		if w > 76 || h > 10 {
			t.Fatalf("%dx%d: two short suggestions obscure the editor with a %dx%d chooser",
				size[0], size[1], w, h)
		}
		// No row is chosen while typing, so no empty documentation pane or
		// key hints take space next to the suggestions.
		completionRequireText(t, app, []string{"privateValue", "printValue"}, []string{"No documentation available.", "Tab"})
		if eds[0].Value() != "pri" || app.composer.input.Value() != "private draft" {
			t.Fatal("showing or resizing suggestions changed the source or private draft")
		}
	}
	// Two real choices show no inline text; Tab accepts only a chosen row.
	renameConnectedKey(t, shells[0], tea.KeyPressMsg{Code: tea.KeyDown})
	renameConnectedKey(t, shells[0], tea.KeyPressMsg{Code: tea.KeyTab})
	remoteJourneyUntil(t, shells, func() bool { return eds[0].Value() == "privateValue" && eds[1].Value() == "privateValue" })
}

func (c *typingCompletionClient) AssistanceCapabilities(string) insight.LSPAssistanceCapabilities {
	return insight.LSPAssistanceCapabilities{Completion: true, CompletionTriggers: []string{".", ":", "@"}, SignatureHelp: true, SignatureTriggers: []string{"(", ","}}
}

func TestConnectedCompletionTriggerAndIncompleteContexts(t *testing.T) {
	shells, eds, _, engine, _ := newTypingCompletionFixture(t, "unit")
	app := shells[0].app
	engine.base.mu.Lock()
	engine.incomplete = true
	engine.base.mu.Unlock()
	for i, key := range []string{":", "p", "r", "i"} {
		if i == 2 {
			engine.base.mu.Lock()
			engine.incomplete = false
			engine.base.mu.Unlock()
		}
		renameConnectedKey(t, shells[0], tea.KeyPressMsg{Code: []rune(key)[0], Text: key})
		remoteJourneyUntil(t, shells, func() bool {
			return app.lsp.completion != nil && app.lsp.completion.shown && !app.lsp.completion.stale && eds[1].Value() == eds[0].Value()
		})
		engine.base.mu.Lock()
		calls := append([]typingCompletionCall(nil), engine.calls...)
		engine.base.mu.Unlock()
		if len(calls) != i+1 {
			t.Fatalf("one request per edit: %+v", calls)
		}
		wantKind, wantChar := insight.LSPCompletionTriggerIncomplete, ""
		if i == 0 {
			wantKind, wantChar = insight.LSPCompletionTriggerCharacter, ":"
		}
		if i == 3 {
			wantKind = insight.LSPCompletionInvoked
		}
		call := calls[i]
		if call.trigger.TriggerKind != wantKind || call.trigger.TriggerCharacter != wantChar || call.text != eds[0].Value() || call.trigger.Producer.InstanceID == "" {
			t.Fatalf("wrong current-source trigger after %q: %+v", key, call)
		}
		if shells[1].app.lsp.completion != nil || app.focusTarget() != FocusEditor || app.focusedPopup() != nil {
			t.Fatal("suggestions took focus or leaked to the other shell")
		}
	}
	renameConnectedKey(t, shells[0], tea.KeyPressMsg{Code: tea.KeyDown})
	renameConnectedKey(t, shells[0], tea.KeyPressMsg{Code: tea.KeyTab})
	remoteJourneyUntil(t, shells, func() bool { return eds[0].Value() == "unit:privateValue" && eds[1].Value() == eds[0].Value() })
	renameConnectedKey(t, shells[0], tea.KeyPressMsg{Code: 'z', Mod: tea.ModCtrl})
	remoteJourneyUntil(t, shells, func() bool { return eds[0].Value() == "unit:pri" && eds[1].Value() == eds[0].Value() })
}
