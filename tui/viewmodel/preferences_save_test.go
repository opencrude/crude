package viewmodel

import (
	"errors"
	"testing"
	"time"

	"crude/core/shellport"
	settingsui "crude/tui/screens/settingspages"
	"crude/tui/ui"
	"crude/types/setting"
	"crude/workspace"
)

func TestPreferencesSaveIsOffUIAndPreservesDraftOnFailure(t *testing.T) {
	app, parent, body := newSettingsPromptApp(t)
	model := body.Model()
	before := model.AppSettings()
	entered, release := make(chan struct{}), make(chan struct{})
	defer close(release)
	wsOf(app).OnAppPreferencesCommit = func([]setting.Edit) (setting.App, error) {
		close(entered)
		<-release
		return setting.App{}, errors.New("client certificate cannot be read")
	}
	if !model.BeginSave() {
		t.Fatal("could not arm preference save")
	}
	started := time.Now()
	command := app.savePreferences(settingsui.SaveMsg{Target: model, Scope: setting.ScopeApplication, Edits: model.Edits()})
	if command == nil || time.Since(started) > 100*time.Millisecond {
		t.Fatal("preference save blocked UI admission")
	}
	select {
	case <-entered:
		t.Fatal("certificate/persistence work ran before the command")
	default:
	}
	done := make(chan preferencesSavedMsg, 1)
	go func() { done <- command().(preferencesSavedMsg) }()
	select {
	case <-entered:
	case <-time.After(time.Second):
		t.Fatal("persistence command did not run")
	}
	if app.overlayHost.Window(ui.OverlayWorkspaceSettings) != parent || !model.Saving() {
		t.Fatal("settings did not stay mounted during validation")
	}
	// Release once without closing the channel twice during cleanup.
	release <- struct{}{}
	result := <-done
	app.applyPreferencesSaved(result)
	if app.overlayHost.Window(ui.OverlayWorkspaceSettings) != parent || model.Saving() || model.SaveError() == "" {
		t.Fatal("failed save closed the form or stranded its busy state")
	}
	if model.AppSettings().Network != before.Network {
		t.Fatal("failed save consumed the staged network draft")
	}
}

func TestLatePreferenceSaveCannotCloseReplacementSettings(t *testing.T) {
	app, _, body := newSettingsPromptApp(t)
	model := body.Model()
	if !model.BeginSave() {
		t.Fatal("could not arm save")
	}
	command := app.savePreferences(settingsui.SaveMsg{Target: model, Scope: setting.ScopeApplication, Edits: model.Edits()})
	result := command().(preferencesSavedMsg)
	app.openApplicationSettings()
	replacement := app.overlayHost.Window(ui.OverlayWorkspaceSettings)
	app.applyPreferencesSaved(result)
	if app.overlayHost.Window(ui.OverlayWorkspaceSettings) != replacement {
		t.Fatal("late save closed a replacement overlay")
	}
}

// A draft frozen for a save whose write cannot start must not stay at
// "Saving…": the tester's Settings page never left that state.
func TestSettingsSaveThatCannotStartReleasesTheDraft(t *testing.T) {
	app, _, body := newSettingsPromptApp(t)
	stale := body.Model()
	if !stale.BeginSave() {
		t.Fatal("could not arm save")
	}
	app.openApplicationSettings()
	if command := app.savePreferences(settingsui.SaveMsg{Target: stale, Scope: setting.ScopeApplication, Edits: stale.Edits()}); command != nil {
		t.Fatal("a save for a replaced page must not write")
	}
	if stale.Saving() || stale.SaveError() == "" {
		t.Fatalf("the frozen draft stayed saving or gave no reason: saving=%v error=%q", stale.Saving(), stale.SaveError())
	}
}

// While a save waits behind another settings operation, the footer says
// what it waits for; the result clears it.
func TestSettingsSaveShowsWhatItWaitsFor(t *testing.T) {
	app, _, body := newSettingsPromptApp(t)
	model := body.Model()
	if !model.BeginSave() {
		t.Fatal("could not arm save")
	}
	app.applyPreferencesSaveProgress(shellport.PreferencesSaveProgressMsg{Owner: app.ws, Text: "Waiting for an account change to finish"})
	if got := model.SaveProgress(); got != "Waiting for an account change to finish" {
		t.Fatalf("progress = %q", got)
	}
	app.applyPreferencesSaveProgress(shellport.PreferencesSaveProgressMsg{Owner: nil, Text: "other workspace"})
	if got := model.SaveProgress(); got != "Waiting for an account change to finish" {
		t.Fatal("progress from another workspace changed this page")
	}
	model.FinishSave(nil)
	if model.SaveProgress() != "" {
		t.Fatal("finished save kept its progress text")
	}
}

func TestSettingsSaveProgressRepaintsTheRetainedWindow(t *testing.T) {
	app := newPaintableThemeApp(t)
	app.openApplicationSettings()
	window := app.overlayHost.Window(ui.OverlayWorkspaceSettings)
	body := app.settingsSurface(window)
	model := body.Model()
	if !model.BeginSave() {
		t.Fatal("could not begin save")
	}
	markPreferencesWindowChanged(window)
	app.windowManager.Render(app.compositor.Root(), app.renderCtx)
	if window.IsContentDirty() {
		t.Fatal("initial render did not settle")
	}
	app.Update(shellport.PreferencesSaveProgressMsg{Owner: app.ws, Text: "Waiting for an account change to finish"})
	if !window.IsContentDirty() {
		t.Fatal("save progress only changed the model, not its cached window")
	}
	app.windowManager.Render(app.compositor.Root(), app.renderCtx)
	if window.IsContentDirty() {
		t.Fatal("progress render did not settle")
	}
	app.Update(preferencesSavedMsg{target: model, owner: app.ws, generation: app.workspaces.switchGen.Load(),
		result: workspace.PreferencesSaveResult{Err: errors.New("account change did not finish")}, started: time.Now()})
	if model.Saving() || model.SaveError() == "" || !window.IsContentDirty() {
		t.Fatal("failed save stayed frozen or invisible")
	}
}

func TestOldSaveProgressDoesNotReplaceTheNewSave(t *testing.T) {
	app, _, body := newSettingsPromptApp(t)
	if !body.Model().BeginSave() {
		t.Fatal("could not begin save")
	}
	app.preferencesSaveGeneration = 2
	app.applyPreferencesSaveProgress(shellport.PreferencesSaveProgressMsg{Owner: app.ws, SaveID: 1, Text: "obsolete operation"})
	if body.Model().SaveProgress() != "" {
		t.Fatal("old save progress reached a new save")
	}
	app.applyPreferencesSaveProgress(shellport.PreferencesSaveProgressMsg{Owner: app.ws, SaveID: 2, Text: "Waiting for another save"})
	if body.Model().SaveProgress() != "Waiting for another save" {
		t.Fatal("current save progress was lost")
	}
}
