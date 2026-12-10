package viewmodel

import (
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"

	"crude/agent/provider"
	settingsui "crude/tui/screens/settingspages"
	"crude/tui/surface"
	"crude/tui/ui"
	"crude/tui/wm"
	"crude/types/setting"
)

func newSettingsPromptApp(t *testing.T) (*App, *wm.FloatingWindow, *settingsui.WorkspaceSettingsSurface) {
	t.Helper()
	app := newTestApp(t)
	wsOf(app).Logger = noopLogger{}
	app.width, app.height = 160, 40
	app.registerOverlayHandlers()
	wsOf(app).SetAppDefaults(setting.App{

		Accounts: map[string]provider.Account{
			"work": {ID: "work", ProviderID: "openrouter", Label: "Work", Connection: provider.DefaultTemplates()["openrouter"]},
			"home": {ID: "home", ProviderID: "openrouter", Label: "Home", Connection: provider.DefaultTemplates()["openrouter"]},
		},
	})
	app.openApplicationSettings()
	parent := app.overlayHost.Window(ui.OverlayWorkspaceSettings)
	if parent == nil || app.settingsSurface(parent) == nil {
		t.Fatal("settings window did not mount")
	}
	return app, parent, app.settingsSurface(parent)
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

func TestSettingsPromptStacksAboveMovedParentAndKeepsSelection(t *testing.T) {
	app, parent, body := newSettingsPromptApp(t)
	body.ShowAccounts()
	body.Model().SelectAccountForTest("work")
	parent.SetPosition(18, 7)
	px, py := parent.Position()
	pw, ph := parent.Size()
	msg := requestSettingsPrompt(t, app, body, "settings.account.remove")
	if msg.Kind != settingsui.PromptRemoveAccount || app.overlayHost.Top().ID != ui.OverlaySettingsPrompt || len(app.overlayHost.All()) != 2 {
		t.Fatal("account removal did not stack a separate settings prompt")
	}
	prompt := app.overlayHost.Window(ui.OverlaySettingsPrompt)
	w, h := prompt.Size()
	x, y := prompt.Position()
	if x != px+(pw-w)/2 || y != py+(ph-h)/2 {
		t.Fatalf("prompt at (%d,%d), not centered over moved settings (%d,%d,%d,%d)", x, y, px, py, pw, ph)
	}
	if app.overlayHost.Window(ui.OverlayWorkspaceSettings) != parent || app.settingsSurface(parent) != body || body.Model() != msg.Target {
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
	if app.overlayHost.IsOpen(ui.OverlaySettingsPrompt) || app.overlayHost.Window(ui.OverlayWorkspaceSettings) != parent || !body.PromptRelevant(msg) {
		t.Fatal("safe Enter did not keep the selected account and window")
	}
	nx, ny := parent.Position()
	nw, nh := parent.Size()
	if nx != px || ny != py || nw != pw || nh != ph {
		t.Fatal("dismissal changed the settings window rect")
	}
}

func TestSettingsPromptMouseAcceptAndConflictFailClosed(t *testing.T) {
	app, parent, body := newSettingsPromptApp(t)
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
	if cmd == nil || app.overlayHost.IsOpen(ui.OverlaySettingsPrompt) || app.overlayHost.Window(ui.OverlayWorkspaceSettings) != parent {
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
	body.ShowAccounts()
	body.Model().SelectAccountForTest("work")
	requestSettingsPrompt(t, app, body, "settings.account.remove")
	body.Model().SelectAccountForTest("home")
	app.handleSettingsPromptKey(tea.KeyPressMsg{Code: tea.KeyLeft})
	if cmd := app.handleSettingsPromptKey(tea.KeyPressMsg{Code: tea.KeyEnter}); cmd != nil {
		t.Fatal("changed selection produced a removal command")
	}
	if app.overlayHost.IsOpen(ui.OverlaySettingsPrompt) || app.overlayHost.Window(ui.OverlayWorkspaceSettings) != parent {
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
	parent := app.overlayHost.Window(ui.OverlayWorkspaceSettings)
	body := app.settingsSurface(parent)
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
	if app.overlayHost.Window(ui.OverlayWorkspaceSettings) != parent {
		t.Fatal("Esc closed narrow settings window")
	}
}

func TestSettingsDirtyCloseXShowsExactDraftAndCanKeepIt(t *testing.T) {
	app, parent, body := newSettingsPromptApp(t)
	for _, item := range body.Model().CategoryItems() {
		if item.Label == "Appearance" {
			body.Model().SelectCategory(item.Payload.(int))
			break
		}
	}
	body.Model().SetValueForTest(body.Model().SelectedCategory(), "preset", "light")
	px, py := parent.Position()
	pw, _ := parent.Size()
	_, cmd := app.Update(tea.MouseClickMsg{X: px + pw - 2, Y: py, Button: tea.MouseLeft})
	if cmd == nil {
		t.Fatal("dirty × did not close Settings")
	}
	runAppCommand(t, app, cmd)
	prompt := app.overlayHost.Window(ui.OverlaySettingsPrompt)
	if prompt == nil {
		t.Fatal("× discarded the draft without a decision")
	}
	windowTextCell(t, prompt, "Appearance:")
	app.handleSettingsPromptKey(tea.KeyPressMsg{Code: tea.KeyEsc})
	if app.overlayHost.Window(ui.OverlayWorkspaceSettings) != parent || app.overlayHost.IsOpen(ui.OverlaySettingsPrompt) ||
		body.Model().AppSettings().Theme.Preset != "light" {
		t.Fatal("keeping Settings open lost the original draft")
	}
}

func TestSettingsPendingFieldsHavePointerAndKeyboardDetails(t *testing.T) {
	app, parent, body := newSettingsPromptApp(t)
	selectSettingsCategory(t, body, "Code Intelligence")
	model := body.Model()
	model.SetValueForTest(model.SelectedCategory(), "max-servers", "7")
	selectSettingsCategory(t, body, "Editor")
	model.SetValueForTest(model.SelectedCategory(), "word-wrap-column", "invalid-draft-value")
	cx, cy := windowTextCell(t, parent, "Unsaved changes")
	px, py := parent.Position()
	_, cmd := app.Update(tea.MouseMotionMsg{X: px + cx, Y: py + cy})
	runAppCommand(t, app, cmd)
	tip := app.overlayHost.Window(ui.OverlayTooltip)
	if tip == nil {
		t.Fatal("hover did not open the mounted footer's help")
	}
	windowTextCell(t, tip, "Code Intelligence: Server limit")
	windowTextCell(t, tip, "Editor: Word wrap column")
	body.FocusActions()
	_, cmd = app.Update(tea.KeyPressMsg{Code: tea.KeyTab, Mod: tea.ModShift})
	runAppCommand(t, app, cmd)
	_, cmd = app.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	runAppCommand(t, app, cmd)
	details := app.overlayHost.Window(ui.OverlaySettingsPrompt)
	if details == nil || app.settings.prompt.request.Kind != settingsui.PromptPendingSettings {
		t.Fatal("keyboard did not open the same unsaved-change details")
	}
	windowTextCell(t, details, "Code Intelligence: Server limit")
	windowTextCell(t, details, "Editor: Word wrap column")
	if strings.Contains(app.settings.prompt.request.Label, "invalid-draft-value") {
		t.Fatal("unsaved-change details exposed the draft value")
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
	if app.overlayHost.IsOpen(ui.OverlaySettingsPrompt) || app.overlayHost.Window(ui.OverlayWorkspaceSettings) != parent || body.PaneTitle() != "Accounts" {
		t.Fatalf("Back did not return to the same settings catalog: %q", body.PaneTitle())
	}
}
func TestCleanSettingsEscAtRootClosesThroughCancelMsg(t *testing.T) {
	app, parent, body := newSettingsPromptApp(t)
	for _, item := range body.Model().CategoryItems() {
		if item.Label == "Appearance" {
			body.Model().SelectCategory(item.Payload.(int))
			break
		}
	}
	result := body.HandleAction(ui.EventContext{}, ui.Action{ID: "settings.cancel"})
	if result.Cmd == nil || app.overlayHost.Window(ui.OverlayWorkspaceSettings) != parent {
		t.Fatal("Esc closed before its CancelMsg was applied")
	}
	msg := result.Cmd()
	if _, ok := msg.(settingsui.CancelMsg); !ok {
		t.Fatalf("Esc returned %T instead of CancelMsg", msg)
	}
	_, _ = app.Update(msg)
	if app.overlayHost.IsOpen(ui.OverlayWorkspaceSettings) {
		t.Fatal("CancelMsg did not close settings")
	}
}
