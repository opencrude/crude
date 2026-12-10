package viewmodel

import (
	"encoding/json"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"

	"crude/core/shellport"
	"crude/tui/screens/activitylist"
	settingsui "crude/tui/screens/settingspages"
	"crude/tui/screens/termdock"
	"crude/tui/ui"
	"crude/tui/window"
	"crude/types/setting"
)

func TestSettingsPlacementKeepsTheSavingOwner(t *testing.T) {
	app, _, _ := newSettingsPromptApp(t)
	wsOf(app).OnAppPreferencesCommit = func(edits []setting.Edit) (setting.App, error) {
		after := app.ws.AppDefaults()
		err := setting.ApplyEdits(&after, edits)
		return after, err
	}
	page, _ := app.openSettingsPage(setting.ScopeApplication, "editor", "")
	target, tab := page.Model(), app.Win.ActiveTab()
	target.SetValueForTest(target.SelectedCategory(), "tab-size", "7")
	save := page.HandleAction(ui.EventContext{}, ui.Action{ID: "settings.save"})
	if save.Cmd == nil {
		t.Fatal("edited page has no Save command")
	}
	cmd := app.savePreferences(save.Cmd().(settingsui.SaveMsg))
	if cmd == nil {
		t.Fatal("save was not admitted")
	}
	// Open a second group with its own working Settings page; the old group
	// still owns the same busy model after all three placement changes.
	neighbor := app.Win.SplitPane(app.Win.PaneRoot().ID, ui.Horizontal, false)
	if neighbor == 0 || !app.Win.MoveTabToGroup(tab.ID, neighbor, 0) {
		t.Fatal("could not move the tab to a split")
	}
	app.handleTabSwitch()
	app.openTabInWindow(tab.ID)
	if !app.Win.IsFloating(app.Win.GroupOf(tab.ID)) || app.activeSettingsPage() != page {
		t.Fatal("floating opened a second editor")
	}
	app.Win.FocusGroup(app.Win.DockedGroup())
	_ = app.handleSidebarActivate(ui.ListItem{ID: "appearance"})
	other := app.activeSettingsPage()
	if other == page || other.Model().Page() != "appearance" {
		t.Fatal("sidebar retargeted the moved page")
	}
	other.Model().SetValueForTest(other.Model().SelectedCategory(), "preset", "light")
	app.dockSettingsTab(tab.ID)
	owner := app.activeSettingsDeck()
	if owner != page || page.Model() != target || !target.Saving() || !other.Unsaved() {
		t.Fatal("deck promotion lost the in-flight write or another draft")
	}
	app.applyPreferencesSaveProgress(shellport.PreferencesSaveProgressMsg{Owner: app.ws, SaveID: app.settings.saveGeneration, Text: "Waiting for settings"})
	if target.SaveProgress() == "" || other.Model().SaveProgress() != "" {
		t.Fatal("progress did not reach its original owner")
	}
	app.openPanelAsTab(string(page.ID()))
	if app.activeSettingsPage() != page {
		t.Fatal("tab promotion changed owner")
	}
	result := cmd().(preferencesSavedMsg)
	app.applyPreferencesSaved(result)
	if result.result.Err != nil || page.Model().Saving() || len(page.Model().Edits()) != 0 || page.Model().AppSettings().Editor.TabSize != 7 || !other.Unsaved() {
		t.Fatalf("receipt did not settle only the exact moved draft: %v", result.result.Err)
	}
	tabID := app.Win.ActiveTab().ID
	app.applyPreferencesSaved(preferencesSavedMsg{owner: app.ws, generation: app.workspaces.switchGen.Load(), target: target, result: result.result})
	if app.Win.ActiveTab().ID != tabID || !other.Unsaved() {
		t.Fatal("replayed receipt changed placement or another draft")
	}
}

func TestSettingsDeckCloseAndPlacementRestore(t *testing.T) {
	app, _, _ := newSettingsPromptApp(t)
	page, _ := app.openSettingsPage(setting.ScopeApplication, "appearance", "")
	page.Model().SetValueForTest(page.Model().SelectedCategory(), "preset", "light")
	app.dockSettingsTab(app.Win.ActiveTab().ID)
	app.openSettingsRail()
	if app.activeSettingsDeck() != page || app.termDockOwnsKeys() || app.rootHost.Focused() != activitylist.FilterID {
		t.Fatal("the gear must focus category search without removing the page from the bottom panel")
	}
	host := settingsHostForTest(app, page)
	id := ui.NewID(termdock.HeaderID, termdock.ActionClosePanel)
	r, ok := host.ScreenRect(id)
	if !ok {
		t.Fatal("bottom panel close not mounted")
	}
	_, cmd := app.Update(tea.MouseClickMsg{X: r.X + 1, Y: r.Y, Button: tea.MouseLeft})
	runAppCommand(t, app, cmd)
	if !app.settingsPromptOnTop() {
		t.Fatal("Close did not ask about the dirty page")
	}
	app.handleSettingsPromptKey(tea.KeyPressMsg{Code: tea.KeyEsc})
	if app.activeSettingsDeck() != page || !page.Unsaved() {
		t.Fatal("cancel removed the deck page or draft")
	}
	app.openSettingsPage(setting.ScopeWorkspace, settingsui.PageGeneral, "")
	if _, err := json.Marshal(app.captureViewMemory()); err != nil {
		t.Fatal(err)
	}
	memory := app.captureViewMemory()
	raw, err := json.Marshal(memory)
	if err != nil || strings.Contains(string(raw), `"light"`) {
		t.Fatalf("layout contains a draft: %s (%v)", raw, err)
	}
	restored, _, _ := newSettingsPromptApp(t)
	closeSettingsForTest(restored)
	restored.installViewMemory(memory)
	if len(restored.settings.pages) != 2 || restored.activeSettingsPage() == nil || restored.activeSettingsPage().Model().Scope() != setting.ScopeWorkspace {
		t.Fatal("view memory did not restore the Settings tab and scope")
	}
	for _, body := range restored.settings.pages {
		if body.Unsaved() {
			t.Fatal("view memory restored an unsaved value")
		}
		if body.Model().Page() == "appearance" && restored.terminals.dock.Panel(string(body.ID())) != body {
			t.Fatal("appearance did not restore to the deck")
		}
	}
}

func TestSettingsShortcutAndSidebarDoNotLeaveModal(t *testing.T) {
	app, _, _ := newSettingsPromptApp(t)
	closeSettingsForTest(app)
	_, cmd := app.Update(tea.KeyPressMsg{Code: ',', Mod: tea.ModCtrl})
	runAppCommand(t, app, cmd)
	if app.Win.ActiveTab() == nil || app.Win.ActiveTab().Resource.Kind != window.ResourceSettings || app.focusedPopup() != nil {
		t.Fatal("Ctrl+, did not open a shared Settings tab")
	}
	if app.activity.bar.Active() != activitySettings || app.rootHost.Component(activitylist.FilterID) == nil {
		t.Fatal("Settings did not use the shared sidebar")
	}
	id := app.Win.ActiveTab().ID
	_ = app.toggleActivity(activityAgents)
	if app.Win.IndexOf(id) < 0 {
		t.Fatal("changing the rail destination closed Settings")
	}
}
