package viewmodel

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"crude/workspace/projectstore"

	tea "charm.land/bubbletea/v2"

	"crude/agent/session"
	"crude/agent/sessiondb"
	"crude/tui/screens/operationissue"
	"crude/tui/surface"
	"crude/tui/ui"
	"crude/types/setting"
	"crude/workspace"
)

func TestNewSessionWithoutAccountOpensAddAccountDirectly(t *testing.T) {
	app := newTestAppWithLauncher(t)
	wsOf(app).RootPath = t.TempDir()
	wsOf(app).WorkspaceDir = t.TempDir()
	app.registerOverlayHandlers()
	cfg := testAccountConfig()
	cfg.Accounts = nil
	wsOf(app).SetBackendConfig(cfg, t.TempDir())
	app.ws.SetEventSender(noopEventSender{})

	priorSession := app.ActiveSession
	result := app.ws.NewAgentSession()
	if result == nil || !result.NeedsAccount || !strings.Contains(result.Error, session.ErrAccountRequired.Error()) {
		t.Fatalf("no-account create result = %+v, want an explicit account-required failure", result)
	}
	if len(app.ws.Sessions()) != 0 || len(app.ws.SessionsByID()) != 0 || app.ActiveSession != priorSession {
		t.Fatal("account-required failure created or activated a session")
	}

	if cmd := app.launcherNewSession(); cmd != nil {
		t.Fatal("failed creation should not enqueue an agent")
	}
	if app.ws.AgentMgr().Count() != 0 || len(app.ws.Sessions()) != 0 || len(app.ws.SessionsByID()) != 0 || app.ActiveSession != priorSession || app.launcher.screen == nil || app.overlayHost.IsOpen(ui.OverlayOperationIssue) {
		t.Fatal("setup must retain the launcher without creating a session or generic recovery dialog")
	}
	fw := app.windowManager.Window(string(ui.OverlayWorkspaceSettings))
	if fw == nil {
		t.Fatal("New Session did not open Add Account")
	}
	cw, ok := fw.Content.(*ui.WindowFrameWidget)
	if !ok {
		t.Fatal("warning has no retained component frame")
	}
	w, h := fw.Size()
	cw.Host().Resize(w, h)
	cw.Host().Layout()
	buf := surface.NewCellBuffer(w, h)
	cw.Host().Paint(buf)
	painted := bufferPlain(buf)
	for _, want := range []string{"Add account", "Account name", "Close"} {
		if !strings.Contains(painted, want) {
			t.Fatalf("missing painted warning %q:\n%s", want, painted)
		}
	}
	if strings.Contains(painted, "provider standard:") || strings.Contains(painted, "is unavailable") {
		t.Fatalf("setup exposed an internal error:\n%s", painted)
	}
	settingsWindow := app.windowManager.Window(string(ui.OverlayWorkspaceSettings))
	settingsWidget := settingsWidgetForTest(t, settingsWindow)
	model := settingsWidget.ModelForTest()
	selected := model.SelectedCategory()
	for _, item := range model.CategoryItems() {
		if item.Label == "Accounts" && item.Payload == selected {
			return
		}
	}
	t.Fatal("recovery opened settings without selecting Accounts")
}

func TestNewSessionWithSavedAccountsOpensMainAgentSelection(t *testing.T) {
	app := newTestAppWithLauncher(t)
	wsOf(app).RootPath, wsOf(app).WorkspaceDir = t.TempDir(), t.TempDir()
	app.registerOverlayHandlers()
	cfg := testAccountConfig()
	profile := cfg.Agents.Profiles[cfg.Agents.ActiveProfile]
	main := profile.Categories[session.CategoryDefault]
	main.AccountID = ""
	profile.Categories[session.CategoryDefault] = main
	cfg.Agents.Profiles[cfg.Agents.ActiveProfile] = profile
	wsOf(app).SetBackendConfig(cfg, t.TempDir())
	app.ws.SetEventSender(noopEventSender{})
	wsOf(app).SetAppDefaults(setting.App{Accounts: cfg.Accounts,
		Agents: setting.Agents{Categories: map[string]setting.Category{session.CategoryDefault: {Model: "test-model"}}}})
	app.launcherNewSession()
	if app.ws.AgentMgr().Count() != 0 || app.overlayHost.IsOpen(ui.OverlayOperationIssue) {
		t.Fatal("incomplete Main Agent setup must not create a session or generic dialog")
	}
	fw := app.windowManager.Window(string(ui.OverlayWorkspaceSettings))
	if fw == nil {
		t.Fatal("Main Agent account action did not open settings")
	}
	model := settingsWidgetForTest(t, fw).ModelForTest()
	mainSelected := false
	for _, item := range model.CategoryItems() {
		if item.Label == "Agents" && item.Payload == model.SelectedCategory() {
			mainSelected = true
		}
	}
	if !mainSelected || app.ws.AgentMgr().Count() != 0 {
		t.Fatal("recovery chose an account automatically or opened the wrong settings page")
	}
}

func TestResumeUnpinnedSessionKeepsHistoryAndOpensConnectionPicker(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	app := newTestAppWithLauncher(t)
	root := t.TempDir()
	wsOf(app).RootPath = root
	wsOf(app).SessionsByID = make(map[string]*workspace.Session)
	wsOf(app).SessionsByAgent = make(map[string]*workspace.Session)
	dataDir, err := projectstore.Dir(root)
	if err != nil {
		t.Fatal(err)
	}
	wsOf(app).WorkspaceDir = dataDir
	app.ws.SetEventSender(noopEventSender{})
	cfg := testAccountConfig()
	home := t.TempDir()
	wsOf(app).SetBackendConfig(cfg, home)
	sessionDir := filepath.Join(dataDir, "sessions")
	original, err := session.NewWithSessionDir("", cfg, home, sessionDir)
	if err != nil {
		t.Fatal(err)
	}
	id := original.SessionID()
	if err := original.AppendWorkspaceHistoryEvent("previous work", "Prior work"); err != nil {
		t.Fatal(err)
	}
	if err := sessiondb.SaveAgentSettingOverrides(original.DB(), id, map[string]sessiondb.AgentSettingOverride{"default": {AccountID: "removed-account"}}); err != nil {
		t.Fatal(err)
	}
	original.Close()

	app.launcherResumeSession(id, &sessiondb.SessionMeta{ID: id, ProjectPath: root})
	if app.ActiveSession == nil || !errors.Is(app.ActiveSessionConnectionIssue(), session.ErrAccountRequired) {
		t.Fatal("old transcript silently adopted today's account or failed to open")
	}
	if !app.overlayHost.IsOpen(ui.OverlayOperationIssue) ||
		!strings.Contains(paintedOperationIssue(t, app), "Choose account") {
		t.Fatal("resumed history did not show connection recovery")
	}
	if _, err := os.Stat(filepath.Join(sessionDir, id+".db")); err != nil {
		t.Fatal("recovery discarded existing transcript", err)
	}
	app.handleOperationIssueAction(operationissue.ActionMsg{Screen: app.operationIssue.screen, Action: "repair"})
	projection := app.activeSessionDeck()
	if projection == nil || projection.deck.Active() == nil || projection.deck.Active().ID != sessionSettingsPanelID {
		t.Fatal("choose connection did not open the session settings panel")
	}
	if app.overlayHost.IsOpen(ui.OverlayOperationIssue) {
		t.Fatal("recovery dialog still blocks the session picker")
	}
	// Startup --resume already has an active backend before the TUI receives
	// its first measured terminal size; that route must show the same warning.
	app.width, app.height = 0, 0
	_, _ = app.Update(tea.WindowSizeMsg{Width: 80, Height: 24})
	if !app.overlayHost.IsOpen(ui.OverlayOperationIssue) {
		t.Fatal("startup resume did not present connection recovery")
	}
	stale := app.operationIssue.screen
	app.closeSessionPanel(sessionSettingsPanelID)
	app.ActiveSession = workspace.NewSession("other-session", root, nil, nil)
	if cmd := app.handleOperationIssueAction(operationissue.ActionMsg{Screen: stale, Action: "repair"}); cmd != nil ||
		app.overlayHost.IsOpen(ui.OverlayWorkspaceSettings) || app.sessionDeckFocused() {
		t.Fatal("an old account prompt targeted a different session")
	}
	wsOf(app).CloseAllSessions()
}
