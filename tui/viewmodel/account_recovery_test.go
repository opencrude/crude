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

	runAppCommand(t, app, app.launcherNewSession())
	if app.ws.AgentMgr().Count() != 0 || len(app.ws.Sessions()) != 0 || len(app.ws.SessionsByID()) != 0 || app.ActiveSession != priorSession || app.launcher.screen == nil || app.overlayHost.IsOpen(ui.OverlayOperationIssue) {
		t.Fatal("setup must retain the launcher without creating a session or generic recovery dialog")
	}
	fw := app.activeSettingsPage()
	if fw == nil {
		t.Fatal("New Session did not open Add Account")
	}
	cw := settingsHostForTest(app, fw)
	if cw == nil {
		t.Fatal("warning has no retained component frame")
	}
	w, h := app.width, app.height
	cw.Resize(w, h)
	cw.Layout()
	buf := surface.NewCellBuffer(w, h)
	cw.Paint(buf)
	painted := bufferPlain(buf)
	for _, want := range []string{"Accounts", "Add account", "ChatGPT", "Custom", "Enter your server address", "Use an API key"} {
		if !strings.Contains(painted, want) {
			t.Fatalf("account wizard did not show %q:\n%s", want, painted)
		}
	}
	if strings.Contains(painted, "Account name") {
		t.Fatal("the wizard skipped the connection choice")
	}
	if strings.Contains(painted, "provider standard:") || strings.Contains(painted, "is unavailable") {
		t.Fatalf("setup exposed an internal error:\n%s", painted)
	}
	for _, key := range []rune{tea.KeyDown, tea.KeyEnter} {
		_, cmd := app.Update(tea.KeyPressMsg{Code: key})
		runAppCommand(t, app, cmd)
	}
	app.paintShellFrame()
	painted = bufferPlain(app.mainSurf.Buffer())
	for _, want := range []string{"Account name", "Server address", "API format"} {
		if !strings.Contains(painted, want) {
			t.Fatalf("Custom did not open its connection fields, missing %q:\n%s", want, painted)
		}
	}
	settingsWindow := app.activeSettingsPage()
	settingsWidget := settingsWindow
	model := settingsWidget.Model()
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
	runAppCommand(t, app, app.launcherNewSession())
	if app.ws.AgentMgr().Count() != 0 || app.overlayHost.IsOpen(ui.OverlayOperationIssue) {
		t.Fatal("incomplete Main Agent setup must not create a session or generic dialog")
	}
	if !app.overlayHost.IsOpen(ui.OverlayContextMenu) || app.activeSettingsPage() != nil {
		t.Fatal("the new agent does not ask for its account")
	}
	menuItem(t, app.LastContextMenu, "Choose for every new agent…").Action()
	fw := app.activeSettingsPage()
	if fw == nil {
		t.Fatal("Main Agent account action did not open settings")
	}
	model := fw.Model()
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

	runAppCommand(t, app, app.launcherResumeSession(id, &sessiondb.SessionMeta{ID: id, ProjectPath: root}))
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
	app.handleOperationIssueAction(operationissue.ActionMsg{Screen: app.issues.owner.screen, Action: "repair"})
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
	stale := app.issues.owner.screen
	app.closeSessionPanel(sessionSettingsPanelID)
	app.ActiveSession = workspace.NewSession("other-session", root, nil, nil)
	if cmd := app.handleOperationIssueAction(operationissue.ActionMsg{Screen: stale, Action: "repair"}); cmd != nil ||
		app.activeSettingsPage() != nil || app.sessionDeckFocused() {
		t.Fatal("an old account prompt targeted a different session")
	}
	wsOf(app).CloseAllSessions()
}
