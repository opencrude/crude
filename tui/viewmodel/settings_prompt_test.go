package viewmodel

import (
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"

	"crude/agent/provider"
	settingsui "crude/tui/screens/settingspages"
	"crude/tui/surface"
	"crude/tui/ui"
	"crude/types/setting"
)

func newSettingsPromptApp(t *testing.T) (*App, *settingsui.WorkspaceSettingsSurface, *settingsui.WorkspaceSettingsSurface) {
	t.Helper()
	app := newFullTestApp(t)
	wsOf(app).Logger = noopLogger{}
	wsOf(app).RootPath = t.TempDir()
	app.width, app.height = 160, 40
	app.registerOverlayHandlers()
	wsOf(app).SetAppDefaults(setting.App{

		Accounts: map[string]provider.Account{
			"work": {ID: "work", ProviderID: "openrouter", Label: "Work", Connection: provider.DefaultTemplates()["openrouter"]},
			"home": {ID: "home", ProviderID: "openrouter", Label: "Home", Connection: provider.DefaultTemplates()["openrouter"]},
		},
	})
	app.openApplicationSettings()
	parent := app.activeSettingsPage()
	if parent == nil {
		t.Fatal("settings window did not mount")
	}
	return app, parent, parent
}

func requestSettingsPrompt(t *testing.T, app *App, body *settingsui.WorkspaceSettingsSurface, action string) settingsui.PromptMsg {
	t.Helper()
	res := body.HandleAction(ui.EventContext{}, ui.Action{ID: action})
	if res.Cmd == nil {
		t.Fatalf("%s did not request confirmation", action)
	}
	msg, ok := res.Cmd().(settingsui.PromptMsg)
	if !ok {
		t.Fatalf("%s returned %T", action, res.Cmd())
	}
	_, _ = app.Update(msg)
	return msg
}

func TestSettingsAgentRemovalPrompt(t *testing.T) {
	for _, size := range []ui.Size{{W: 152, H: 38}, {W: 50, H: 22}} {
		app, _, _ := newSettingsPromptApp(t)
		cfg := app.ws.AppDefaults()
		cfg.UI.SettingsWindow = new(true)
		cfg.Agents.AgentProfiles = map[string]setting.AgentProfile{"review": {Category: "crafter"}}
		wsOf(app).SetAppDefaults(cfg)
		app.Update(tea.WindowSizeMsg{Width: size.W, Height: size.H})
		page, _ := app.openSettingsPage(settingsui.PageAgents, "")
		app.View()
		click := func(text string) {
			t.Helper()
			x, y := settingsTextCell(t, app, page, text)
			ox, oy := app.panes.layout.windows[app.Win.ActiveGroup()].fw.Position()
			rowJourneyClick(t, app, ox+x, oy+y, tea.MouseLeft)
		}
		click("review ·")
		for _, key := range []rune{tea.KeyEnter, tea.KeyEsc, tea.KeyLeft} {
			click("Remove")
			if !app.settingsPromptOnTop() || app.settings.prompt.request.ID != "review" {
				t.Fatalf("%v: Remove did not open a dialog over Settings", size)
			}
			frame := app.overlayHost.Window(ui.OverlaySettingsPrompt)
			host := frame.Content.(*ui.ComponentWidget).Host()
			if host.Focused() != ui.ConfirmButtonID(1) {
				t.Fatal("Keep agent is not the default")
			}
			w, h := frame.Size()
			buf := surface.NewCellBuffer(w, h)
			host.Paint(buf)
			if text := bufferPlain(buf); !strings.Contains(text, `"review"`) || !strings.Contains(text, "Keep agent") {
				t.Fatalf("%v: missing agent or safe choice:\n%s", size, text)
			}
			rowJourneyKey(t, app, key)
			if key == tea.KeyLeft {
				rowJourneyKey(t, app, tea.KeyEnter)
			}
			_, kept := page.Model().AppSettings().Agents.AgentProfiles["review"]
			if kept != (key != tea.KeyLeft) || app.settingsPromptOnTop() || app.activeSettingsPage() != page {
				t.Fatalf("%v: wrong removal result for key %d, kept=%v", size, key, kept)
			}
		}
	}
}

func TestSettingsAgentDiscardPrompt(t *testing.T) {
	app, _, _ := newSettingsPromptApp(t)
	page, _ := app.openSettingsPage(settingsui.PageAgents, "")
	app.View()
	x, y := settingsTextCell(t, app, page, "[ Add ]")
	rowJourneyClick(t, app, x+2, y, tea.MouseLeft)
	page.Model().SetValueForTest(page.Model().SelectedCategory(), "agent-name", "unsaved")
	for _, keep := range []bool{true, false} {
		runAppCommand(t, app, page.HistoryBack())
		app.View()
		if !app.settingsPromptOnTop() || !page.Unfinished() {
			t.Fatal("leaving the agent form did not ask before discarding the draft")
		}
		if !keep {
			rowJourneyKey(t, app, tea.KeyLeft)
		}
		rowJourneyKey(t, app, tea.KeyEnter)
		if page.Unfinished() != keep || app.settingsPromptOnTop() || app.activeSettingsPage() != page {
			t.Fatalf("wrong editor after discard prompt, keep=%t", keep)
		}
	}
	if _, saved := page.Model().AppSettings().Agents.AgentProfiles["unsaved"]; saved {
		t.Fatal("discard added the agent")
	}
}

func TestSettingsPromptStacksAboveMovedParentAndKeepsSelection(t *testing.T) {
	app, parent, body := newSettingsPromptApp(t)
	selectSettingsCategory(t, body, "Accounts")
	body.ShowAccounts()
	body.Model().SelectAccountForTest("work")

	px, py := 0, 0
	pw, ph := app.width, app.height
	msg := requestSettingsPrompt(t, app, body, "settings.account.remove")
	if msg.Kind != settingsui.PromptRemoveAccount || app.overlayHost.Top().ID != ui.OverlaySettingsPrompt || len(app.overlayHost.All()) != 1 {
		t.Fatal("account removal did not stack a separate settings prompt")
	}
	prompt := app.overlayHost.Window(ui.OverlaySettingsPrompt)
	w, h := prompt.Size()
	x, y := prompt.Position()
	if x != px+(pw-w)/2 || y != py+(ph-h)/2 {
		t.Fatalf("prompt at (%d,%d), not centered over moved settings (%d,%d,%d,%d)", x, y, px, py, pw, ph)
	}
	if app.activeSettingsPage() != parent || parent != body || body.Model() != msg.Target {
		t.Fatal("prompt replaced the settings window or model")
	}
	cw := prompt.Content.(*ui.ComponentWidget)
	ww, hh := prompt.Size()
	cw.Host().Resize(ww, hh)
	cw.Host().Layout()
	buf := surface.NewCellBuffer(ww, hh)
	cw.Host().Paint(buf)
	if painted := bufferPlain(buf); !strings.Contains(painted, "Remove account") || !strings.Contains(painted, "Work") || !strings.Contains(painted, "Keep account") {
		t.Fatalf("immutable account preview was not painted: %s", painted)
	}
	if cw.Host().Focused() != ui.ConfirmButtonID(1) {
		t.Fatal("destructive prompt does not default to Keep account")
	}
	_, _ = app.Update(tea.MouseClickMsg{X: px + 1, Y: py + 2, Button: tea.MouseLeft})
	if app.overlayHost.Top().ID != ui.OverlaySettingsPrompt || !body.PromptRelevant(msg) {
		t.Fatal("outside click reached settings beneath modal prompt")
	}
	_, _ = app.Update(tea.MouseClickMsg{X: px + 1, Y: py + 2, Button: tea.MouseRight})
	if app.overlayHost.Top().ID != ui.OverlaySettingsPrompt || app.overlayHost.IsOpen(ui.OverlayContextMenu) {
		t.Fatal("outside right click escaped the modal prompt")
	}
	_, _ = app.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	if app.overlayHost.IsOpen(ui.OverlaySettingsPrompt) || app.activeSettingsPage() != parent || !body.PromptRelevant(msg) {
		t.Fatal("safe Enter did not keep the selected account and window")
	}
	nx, ny := 0, 0
	nw, nh := app.width, app.height
	if nx != px || ny != py || nw != pw || nh != ph {
		t.Fatal("dismissal changed the settings window rect")
	}
}

func TestSettingsPromptMouseAcceptAndConflictFailClosed(t *testing.T) {
	app, parent, body := newSettingsPromptApp(t)
	selectSettingsCategory(t, body, "Accounts")
	body.ShowAccounts()
	body.Model().SelectAccountForTest("work")
	msg := requestSettingsPrompt(t, app, body, "settings.account.remove")
	prompt := app.overlayHost.Window(ui.OverlaySettingsPrompt)
	cw := prompt.Content.(*ui.ComponentWidget)
	w, h := prompt.Size()
	cw.Host().Resize(w, h)
	cw.Host().Layout()
	r, ok := cw.Host().ScreenRect(ui.ConfirmButtonID(0))
	if !ok {
		t.Fatal("confirm button has no hit bounds")
	}
	x, y := prompt.Position()
	_, cmd := app.Update(tea.MouseClickMsg{X: x + r.X + r.W/2, Y: y + r.Y, Button: tea.MouseLeft})
	if cmd == nil || app.overlayHost.IsOpen(ui.OverlaySettingsPrompt) || app.activeSettingsPage() != parent {
		t.Fatal("mouse accept did not return asynchronous change while keeping settings")
	}
	if change, ok := cmd().(settingsui.AccountChangeMsg); !ok || change.Target != msg.Target || change.Change.ID != msg.ID || change.Change.After != nil {
		t.Fatalf("mouse accept did not return the selected account removal: %T", cmd())
	}
	if _, ok := body.Model().AppSettings().Accounts[msg.ID]; !ok {
		t.Fatal("mouse accept mutated account data before async completion")
	}
	// Delivering a prompt after its parent has been replaced must not reopen it.
	app.openApplicationSettings()
	_, _ = app.Update(msg)
	if app.overlayHost.IsOpen(ui.OverlaySettingsPrompt) {
		t.Fatal("old settings model opened a prompt on replacement settings")
	}
}

func TestSettingsPromptRejectsChangedSelectionOnAccept(t *testing.T) {
	app, parent, body := newSettingsPromptApp(t)
	selectSettingsCategory(t, body, "Accounts")
	body.ShowAccounts()
	body.Model().SelectAccountForTest("work")
	requestSettingsPrompt(t, app, body, "settings.account.remove")
	body.Model().SelectAccountForTest("home")
	app.handleSettingsPromptKey(tea.KeyPressMsg{Code: tea.KeyLeft})
	if cmd := app.handleSettingsPromptKey(tea.KeyPressMsg{Code: tea.KeyEnter}); cmd != nil {
		t.Fatal("changed selection produced a removal command")
	}
	if app.overlayHost.IsOpen(ui.OverlaySettingsPrompt) || app.activeSettingsPage() != parent {
		t.Fatal("conflict closed or replaced settings")
	}
	found := false
	for _, notice := range app.ws.Status().Notifications(true) {
		if notice.Summary == "The settings changed. Open the confirmation again." {
			found = true
		}
	}
	if !found {
		t.Fatal("stale confirmation did not report the conflict")
	}
}

func TestSettingsPromptNarrowTerminalKeepsSafeChoiceVisible(t *testing.T) {
	app, _, _ := newSettingsPromptApp(t)
	app.width, app.height = 70, 18
	app.openApplicationSettings()
	parent := app.activeSettingsPage()
	body := parent
	selectSettingsCategory(t, body, "Accounts")
	body.ShowAccounts()
	body.Model().SelectAccountForTest("work")
	requestSettingsPrompt(t, app, body, "settings.account.remove")
	prompt := app.overlayHost.Window(ui.OverlaySettingsPrompt)
	x, y := prompt.Position()
	w, h := prompt.Size()
	if x < 0 || y < 0 || x+w > app.width || y+h > app.height {
		t.Fatalf("prompt outside 70x18 terminal: (%d,%d,%d,%d)", x, y, w, h)
	}
	cw := prompt.Content.(*ui.ComponentWidget)
	cw.Host().Resize(w, h)
	cw.Host().Layout()
	buf := surface.NewCellBuffer(w, h)
	cw.Host().Paint(buf)
	if !strings.Contains(bufferPlain(buf), "Keep account") || cw.Host().Focused() != ui.ConfirmButtonID(1) {
		t.Fatal("narrow prompt lost its safe visible default")
	}
	app.handleSettingsPromptKey(tea.KeyPressMsg{Code: tea.KeyEsc})
	if app.activeSettingsPage() != parent {
		t.Fatal("Esc closed narrow settings window")
	}
}

func TestSettingsAccountCloseCanKeepTheOpenEditor(t *testing.T) {
	app, _, _ := newSettingsPromptApp(t)
	body, _ := app.openSettingsPage(settingsui.PageAccounts, "")
	body.HandleAction(ui.EventContext{}, ui.Action{ID: "settings.account.edit"})
	body.Model().SetValueForTest(body.Model().SelectedCategory(), "account-label", "Uncommitted label")
	_, cmd := app.Update(settingsTabCloseClick(t, app))
	runAppCommand(t, app, cmd)
	if !app.settingsPromptOnTop() {
		t.Fatal("close did not ask about the account editor")
	}
	app.handleSettingsPromptKey(tea.KeyPressMsg{Code: tea.KeyEsc})
	if app.activeSettingsPage() != body || !body.Unfinished() || app.settingsPromptOnTop() {
		t.Fatal("Keep editing discarded the account changes")
	}
}

// Back is cancel for an editor: it returns to the same catalog, discards the
// edit and schedules no persistence.
func TestSettingsDirtyEditorBackReturnsToCatalog(t *testing.T) {
	app, parent, body := newSettingsPromptApp(t)
	for _, item := range body.Model().CategoryItems() {
		if item.Label == "Accounts" {
			body.Model().SelectCategory(item.Payload.(int))
			break
		}
	}
	body.HandleAction(ui.EventContext{}, ui.Action{ID: "settings.account.edit"})
	body.Model().SetValueForTest(body.Model().SelectedCategory(), "account-label", "Unsaved edit")
	result := body.HandleAction(ui.EventContext{}, ui.Action{ID: "settings.account.cancel-edit"})
	if result.Cmd != nil {
		t.Fatal("Back scheduled persistence or a decision")
	}
	if app.overlayHost.IsOpen(ui.OverlaySettingsPrompt) || app.activeSettingsPage() != parent || body.PaneTitle() != "Accounts" {
		t.Fatalf("Back did not return to the same settings catalog: %q", body.PaneTitle())
	}
}
func TestCleanSettingsTabCloseReturnsTheExactCancelOwner(t *testing.T) {
	app, parent, body := newSettingsPromptApp(t)
	for _, item := range body.Model().CategoryItems() {
		if item.Label == "Appearance" {
			body.Model().SelectCategory(item.Payload.(int))
			break
		}
	}
	result := body.RequestClose()
	if result.Cmd == nil || app.activeSettingsPage() != parent {
		t.Fatal("Esc closed before its CancelMsg was applied")
	}
	msg := result.Cmd()
	if _, ok := msg.(settingsui.CancelMsg); !ok {
		t.Fatalf("Esc returned %T instead of CancelMsg", msg)
	}
	_, _ = app.Update(msg)
	if app.activeSettingsPage() != nil {
		t.Fatal("CancelMsg did not close settings")
	}
}
