package viewmodel

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"

	"crude/core/shellport"
	"crude/lsp/lspclient"
	"crude/types/insight"
	"crude/types/setting"
	"crude/workspace"
)

type regressionLogger struct{}

func (regressionLogger) Info(string, string, ...any)  {}
func (regressionLogger) Warn(string, string, ...any)  {}
func (regressionLogger) Error(string, string, ...any) {}
func (regressionLogger) Debug(string, string, ...any) {}

func newRealShellApp(t *testing.T) (*App, *workspace.Workspace) {
	t.Helper()
	dir := t.TempDir()
	home := t.TempDir()
	t.Setenv("USERPROFILE", home)
	t.Setenv("HOME", home)
	if err := os.WriteFile(filepath.Join(dir, "main.go"), []byte("package main\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	ws := workspace.NewWorkspace(dir, "openrouter", "test", setting.Settings{}, regressionLogger{})
	ws.SetBackendConfig(testAccountConfig(), home)
	ws.SetAppDefaults(setting.App{Accounts: ws.AllAccounts()})
	ws.SetEventSender(noopEventSender{})
	t.Setenv("MODELS_DEV_URL", "http://127.0.0.1:9/models-dev-unreachable")
	app := NewApp(shellport.Local(ws), nil)
	t.Cleanup(func() {
		app.StopAsyncIO()
		ws.Close()
	})
	// These tests exercise the tab-close/launcher flow, not LSP. A real
	// language server subprocess would inherit the workspace DB handle on
	// Windows and wedge the temp-dir cleanup; NewApp installs the editor
	// runtime, so the no-op runtime must be swapped in after.
	ws.LSPMgr.SetRuntime(noopLSPRuntime{})
	_, _ = app.Update(tea.WindowSizeMsg{Width: 100, Height: 30})
	_ = app.View()
	return app, ws
}

// noopLSPRuntime never spawns a server; it keeps session flows deterministic
// in tests that do not exercise LSP.
type noopLSPRuntime struct{}

type noopLSPClient struct{ admit func() error }

func (noopLSPRuntime) NewClient(_ setting.LSPServerSpec, _ string, startAdmission func() error) lspclient.Client {
	return noopLSPClient{admit: startAdmission}
}

func (noopLSPClient) OnDiagnostics(func(insight.DiagnosticPublication)) {}
func (c noopLSPClient) Start(context.Context) error                     { return c.admit() }
func (noopLSPClient) Stop() error                                       { return nil }
func (noopLSPClient) Done() <-chan struct{}                             { return nil }
func (noopLSPClient) OpenFile(context.Context, string, string, string, insight.Boundary) (int, error) {
	return 1, nil
}
func (noopLSPClient) UpdateFile(context.Context, string, string, insight.Boundary) (int, error) {
	return 1, nil
}
func (noopLSPClient) CloseFile(context.Context, string)                           {}
func (noopLSPClient) NotifySave(context.Context, string, string, int, bool) error { return nil }
func (noopLSPClient) NotifyWatchedFilesChanged(context.Context, []lspclient.WatchedFile) {
}
func (noopLSPClient) SyncFileFromDisk(context.Context, string, int) {}
func (noopLSPClient) RequestNavigation(context.Context, string, string, int, int, bool) (insight.LSPNavigationResponse, error) {
	return insight.LSPNavigationResponse{}, context.Canceled
}
func (noopLSPClient) RequestDocumentSymbols(context.Context, string) []insight.LSPSymbol {
	return nil
}
func (noopLSPClient) RequestHover(context.Context, string, int, int) (insight.LSPHover, error) {
	return insight.LSPHover{}, nil
}
func (noopLSPClient) RequestSignatureHelp(context.Context, string, int, int, insight.LSPSignatureContext) (insight.LSPSignatureHelp, error) {
	return insight.LSPSignatureHelp{}, nil
}
func (noopLSPClient) RequestRename(context.Context, string, int, int, string) (insight.LSPRenameEdit, error) {
	return insight.LSPRenameEdit{}, nil
}
func (noopLSPClient) RequestCodeActions(context.Context, string, int, int, int, int) (insight.LSPCodeActionResponse, error) {
	return insight.LSPCodeActionResponse{}, context.Canceled
}
func (noopLSPClient) ResolveCodeAction(context.Context, string, int, []byte) (insight.LSPCodeActionResponse, error) {
	return insight.LSPCodeActionResponse{}, context.Canceled
}
func (noopLSPClient) RequestInlayHints(context.Context, string, insight.LSPInlayRange) (insight.LSPInlayResponse, error) {
	return insight.LSPInlayResponse{}, context.Canceled
}
func (noopLSPClient) ResolveInlayHint(context.Context, string, int, []byte) (insight.LSPInlayResponse, error) {
	return insight.LSPInlayResponse{}, context.Canceled
}
func (noopLSPClient) RequestCompletions(context.Context, string, int, int, insight.LSPCompletionContext) (insight.LSPCompletionResponse, error) {
	return insight.LSPCompletionResponse{}, context.Canceled
}
func (noopLSPClient) ResolveCompletion(context.Context, string, int, []byte) (insight.LSPCompletionResponse, error) {
	return insight.LSPCompletionResponse{}, context.Canceled
}

// clickLastTabClose clicks the close glyph of the LAST tab through the real
// dispatch path and drains any returned cmd.
func clickLastTabClose(t *testing.T, app *App) {
	t.Helper()
	app.paintShellFrame()
	tabs := app.panes.tabs.TabsControl()
	closeLocal := tabs.CloseLocalX(0)
	if closeLocal < 0 {
		t.Fatal("no close local X for the last tab")
	}
	// Screen X of the close glyph: the strip's rail column plus the local X
	// the control reports (the bar reserves one separator column by the nav
	// rail; tabBarRailCol owns that offset).
	screenX := app.tabBarRailCol() + closeLocal
	idx, closeHit := app.tabBarHitTest(screenX)
	if idx != 0 || !closeHit {
		t.Fatalf("tabBarHitTest(%d)=(%d,%v) want (0,true)", screenX, idx, closeHit)
	}
	_, cmd := app.dispatchMouseClick(tea.MouseClickMsg{X: screenX, Y: app.shellTopRow(), Button: tea.MouseLeft})
	runAppCommand(t, app, cmd)
}

// assertLauncherBack checks the launcher took the screen back after the last
// tab closed. Only agents with work or unproven ownership stay restorable.
func assertLauncherBack(t *testing.T, app *App, retainedAgents int) {
	t.Helper()
	if app.Win.TabCount() != 0 {
		t.Fatalf("tabs=%d want 0 after closing last tab", app.Win.TabCount())
	}
	if app.AgentView.VisibleCount() != 0 {
		t.Fatalf("surfaced agents=%d want 0", app.AgentView.VisibleCount())
	}
	if got := app.ws.AgentMgr().Count(); got != retainedAgents {
		t.Fatalf("retained agents=%d want %d", got, retainedAgents)
	}
	// A minimized idle agent remains in the aggregate agent report, which is
	// how the status bar advertises backgrounded work from the launcher.
	if got := testIdleAgentCount(app); got != retainedAgents {
		t.Fatalf("idle agents=%d want %d after closing last tab", got, retainedAgents)
	}
	if got := testActiveAgentCount(app); got != 0 {
		t.Fatalf("active agents=%d want 0 after closing last tab", got)
	}
	items := app.agentSidebarItems()
	if retainedAgents == 0 {
		if len(items) != 1 || items[0].ID != sidebarItemNewAgent {
			t.Fatalf("Agents panel disagrees with closed lifecycle: %#v", items)
		}
	} else {
		got := 0
		for _, item := range items {
			if item.Command {
				continue
			}
			got++
			if !item.Selectable() {
				t.Fatalf("a minimized agent must stay clickable to restore: %#v", item)
			}
			if !strings.Contains(item.Detail, "minimized") {
				t.Fatalf("minimized agent row should say so: %#v", item)
			}
		}
		if got != retainedAgents {
			t.Fatalf("Agents panel must list minimized agents: %#v", items)
		}
	}
	app.paintShellFrame()
	if !app.shellSlotActive(shellLauncherSlot) {
		t.Fatal("launcher slot must be active after last tab close")
	}
	if app.shellSlotActive(shellChatSlot) || app.shellSlotActive(shellEditorSlot) {
		t.Fatal("chat/editor slot must be inactive after last tab close")
	}
	for range 5 {
		app.paintShellFrame()
	}
	if n := countNonBlankGlyphs(app.mainSurf.Buffer()); n < 50 {
		t.Fatalf("launcher frame after close too sparse: %d glyphs", n)
	}
	_, _ = app.handleTick()
	_ = app.View()
}

// TestRealSessionLastTabCloseSwitchesToLauncher drives the REAL
// launcher session flow (NewAgentSession: session DB + orchestrator)
// then closes the last tab via the tab-bar close click.
func TestRealSessionLastTabCloseSwitchesToLauncher(t *testing.T) {
	app, ws := newRealShellApp(t)
	t.Cleanup(func() { ws.Close() })

	cmd := app.launcherNewSession()
	if cmd != nil {
		_ = cmd
	}
	if app.Win.TabCount() != 1 {
		t.Fatalf("agent tab count=%d want 1 after launcherNewSession", app.Win.TabCount())
	}
	if app.ws.AgentMgr().Count() != 1 {
		t.Fatalf("agents=%d want 1", app.ws.AgentMgr().Count())
	}
	app.paintShellFrame()
	if !app.shellSlotActive(shellChatSlot) || app.shellSlotActive(shellLauncherSlot) {
		t.Fatalf("after real session open: chat=%v launcher=%v", app.shellSlotActive(shellChatSlot), app.shellSlotActive(shellLauncherSlot))
	}

	id := app.ActiveSession.SessionID
	clickLastTabClose(t, app)
	assertLauncherBack(t, app, 0)
	if ws.SessionsByID[id] != nil || app.ActiveSession != nil {
		t.Fatal("the unused session still owns the composer or a live runtime")
	}
	for _, row := range ws.ListSessions() {
		if row.ID == id {
			t.Fatal("the accidental agent was left in Previous agents")
		}
	}
	t.Log("real-session last-tab close OK")
	ws.Close()
}

// TestAgentLastTabCloseSwitchesToLauncher: session agent tab open →
// close the LAST tab via the tab-bar close click → launcher comes back.
func TestAgentLastTabCloseSwitchesToLauncher(t *testing.T) {
	app, ws := newRealShellApp(t)
	defer ws.Close()
	if !app.shellSlotActive(shellLauncherSlot) {
		t.Fatal("precondition: launcher active at startup")
	}
	app.AddOrchestrator(
		"agent-1")

	if app.Win.TabCount() != 1 {
		t.Fatalf("agent tab count=%d want 1", app.Win.TabCount())
	}
	app.paintShellFrame()
	if !app.shellSlotActive(shellChatSlot) || app.shellSlotActive(shellLauncherSlot) {
		t.Fatalf("after session open: chat=%v launcher=%v", app.shellSlotActive(shellChatSlot), app.shellSlotActive(shellLauncherSlot))
	}
	clickLastTabClose(t, app)
	assertLauncherBack(t, app, 1)
	t.Log("agent last-tab close OK")
}

// TestEditorLastTabCloseSwitchesToLauncher: editor tab open → close
// the LAST tab via the tab-bar close click → launcher comes back.
func TestEditorLastTabCloseSwitchesToLauncher(t *testing.T) {
	app, ws := newRealShellApp(t)
	defer ws.Close()
	path := filepath.Join(app.ws.RootPath(), "main.go")
	if _, err := app.openEditorTab(path); err != nil {
		t.Fatal(err)
	}
	if app.Win.TabCount() != 1 {
		t.Fatalf("editor tab count=%d want 1", app.Win.TabCount())
	}
	app.paintShellFrame()
	if !app.shellSlotActive(shellEditorSlot) || app.shellSlotActive(shellLauncherSlot) {
		t.Fatalf("after editor open: editor=%v launcher=%v", app.shellSlotActive(shellEditorSlot), app.shellSlotActive(shellLauncherSlot))
	}
	clickLastTabClose(t, app)
	assertLauncherBack(t, app, 0)
	t.Log("editor last-tab close OK")
}

func (noopLSPClient) AwaitDiagnostics(context.Context, string) (insight.DiagnosticPublication, bool) {
	return insight.DiagnosticPublication{}, true
}

func (noopLSPClient) AssistanceCapabilities(string) insight.LSPAssistanceCapabilities {
	return insight.LSPAssistanceCapabilities{Completion: true, CompletionTriggers: []string{"."}, SignatureHelp: true, SignatureTriggers: []string{"(", ","}}
}
