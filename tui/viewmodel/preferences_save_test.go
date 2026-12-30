package viewmodel

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"crude/core/shellport"
	settingsui "crude/tui/screens/settingspages"
	"crude/tui/surface"

	"crude/types/setting"
	"crude/types/usertext"
	"crude/workspace"
)

func TestCommittedWorkspacePreferencesClearFooterWhenRefreshFails(t *testing.T) {
	app, _, _ := newSettingsPromptApp(t)
	app.openWorkspaceSettings()
	window := app.activeSettingsPage()
	body := window
	selectSettingsCategory(t, body, "Code Intelligence")
	draft := body.Model()
	before := app.ws.LoadAppSettings()
	want := before.LSP.MaxServers + 1
	body.Model().SetValueForTest(draft.SelectedCategory(), "max-servers", fmt.Sprint(want))
	if _, ok := draft.PrepareSave(); !ok {
		t.Fatal("could not start Settings save")
	}
	migrateSettingsTestSave(app, body)
	effective := before
	effective.LSP.MaxServers = want
	overrides := app.ws.LoadWorkspaceOverrides()
	overrides.LSP, _ = json.Marshal(map[string]int{"max_servers": want})
	app.Update(preferencesSavedMsg{
		target: draft, owner: app.ws, generation: app.workspaces.switchGen.Load(), started: time.Now(),
		result: workspace.PreferencesSaveResult{Scope: setting.ScopeWorkspace, Effective: effective, Overrides: overrides, RefreshErr: context.DeadlineExceeded},
	})
	if model := body.Model(); model.Saving() || model.SaveError() != "" || len(model.Edits()) != 0 || model.AppSettings().LSP.MaxServers != want {
		t.Fatalf("the draft did not settle on the saved value: limit=%d edits=%v error=%q", model.AppSettings().LSP.MaxServers, model.Edits(), model.SaveError())
	}
	if app.ws.LoadAppSettings().LSP.MaxServers != before.LSP.MaxServers {
		t.Fatal("a save receipt replaced the live replica")
	}
	frame := settingsHostForTest(app, window)
	w, h := app.width, app.height
	buf := surface.NewCellBuffer(w, h)
	frame.Paint(buf)
	if strings.Contains(bufferPlain(buf), "Save the changes") {
		t.Fatal("the Settings footer still presents the committed preference as unsaved")
	}
}

func TestSavedApplicationDraftKeepsObservedAccounts(t *testing.T) {
	core := remoteJourneyRuntime(t, "http://127.0.0.1:1")
	app := newRemoteJourneyShell(t, core, t.TempDir()).app
	app.openApplicationSettings()
	body := app.activeSettingsPage()
	selectSettingsCategory(t, body, "Appearance")
	draft := body.Model()
	before := app.ws.AppDefaults()
	if before.Accounts["test"].ID != "test" {
		t.Fatal("the connected shell did not have an observed account")
	}
	draft.SetValueForTest(draft.SelectedCategory(), "preset", "light")
	if _, ok := draft.PrepareSave(); !ok {
		t.Fatal("could not start Settings save")
	}
	migrateSettingsTestSave(app, body)
	saved := before
	saved.Theme.Preset, saved.Accounts = "light", nil // public receipt excludes the account catalog
	app.Update(preferencesSavedMsg{target: draft, owner: app.ws, generation: app.workspaces.switchGen.Load(),
		started: time.Now(), result: workspace.PreferencesSaveResult{Scope: setting.ScopeApplication, AppSettings: saved, RefreshErr: context.Canceled}})
	model := body.Model()
	if got := model.AppSettings(); got.Theme.Preset != "light" || got.Accounts["test"].ID != "test" || len(model.Edits()) != 0 {
		t.Fatalf("appearance did not settle: preset=%q account present=%t pending settings=%v", got.Theme.Preset, got.Accounts["test"].ID == "test", editPaths(model.Edits()))
	}
}

func TestPreferencesSaveIsOffUIAndPreservesDraftOnFailure(t *testing.T) {
	app, parent, body := newSettingsPromptApp(t)
	model := body.Model()
	selectSettingsCategory(t, body, "Connection")
	model.SetValueForTest(model.SelectedCategory(), "network-connect-timeout", "45")
	before := model.AppSettings()
	entered, release := make(chan struct{}), make(chan struct{})
	defer close(release)
	wsOf(app).OnAppPreferencesCommit = func([]setting.Edit) (setting.App, error) {
		close(entered)
		<-release
		return setting.App{}, errors.New("client certificate cannot be read")
	}
	stageTestPreference(t, model)
	if _, ok := model.PrepareSave(); !ok {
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
	if app.activeSettingsPage() != parent || !model.Saving() {
		t.Fatal("settings did not stay mounted during validation")
	}
	// Release once without closing the channel twice during cleanup.
	release <- struct{}{}
	result := <-done
	app.applyPreferencesSaved(result)
	if app.activeSettingsPage() != parent || model.Saving() || model.SaveError() == "" {
		t.Fatal("failed save closed the form or stranded its busy state")
	}
	if model.AppSettings().Network != before.Network {
		t.Fatal("failed save consumed the staged network draft")
	}
}

func TestLatePreferenceSaveCannotCloseReplacementSettings(t *testing.T) {
	app, _, body := newSettingsPromptApp(t)
	model := body.Model()
	stageTestPreference(t, model)
	if _, ok := model.PrepareSave(); !ok {
		t.Fatal("could not arm save")
	}
	command := app.savePreferences(settingsui.SaveMsg{Target: model, Scope: setting.ScopeApplication, Edits: model.Edits()})
	result := command().(preferencesSavedMsg)
	app.openApplicationSettings()
	replacement := app.activeSettingsPage()
	app.applyPreferencesSaved(result)
	if app.activeSettingsPage() != replacement {
		t.Fatal("late save closed a replacement overlay")
	}
}

// A draft frozen for a save whose write cannot start must not stay at
// "Saving…": the tester's Settings page never left that state.
func TestSettingsSaveThatCannotStartReleasesTheDraft(t *testing.T) {
	app, _, body := newSettingsPromptApp(t)
	stale := body.Model()
	stageTestPreference(t, stale)
	if _, ok := stale.PrepareSave(); !ok {
		t.Fatal("could not arm save")
	}
	other, _ := app.openSettingsAt(setting.ScopeApplication, "editor", "")
	app.releaseSettingsPage(body)
	if app.activeSettingsPage() != other {
		t.Fatal("fixture did not replace the page")
	}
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
	stageTestPreference(t, model)
	if _, ok := model.PrepareSave(); !ok {
		t.Fatal("could not arm save")
	}
	migrateSettingsTestSave(app, body)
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
	body := app.activeSettingsPage()
	window := floatSettingsForTest(app)
	model := body.Model()
	stageTestPreference(t, model)
	if _, ok := model.PrepareSave(); !ok {
		t.Fatal("could not begin save")
	}
	migrateSettingsTestSave(app, body)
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
	stageTestPreference(t, body.Model())
	if _, ok := body.Model().PrepareSave(); !ok {
		t.Fatal("could not begin save")
	}
	app.settings.saveGeneration = 2
	app.settings.saves = map[uint64]*settingsui.Model{2: body.Model()}
	app.applyPreferencesSaveProgress(shellport.PreferencesSaveProgressMsg{Owner: app.ws, SaveID: 1, Text: "obsolete operation"})
	if body.Model().SaveProgress() != "" {
		t.Fatal("old save progress reached a new save")
	}
	app.applyPreferencesSaveProgress(shellport.PreferencesSaveProgressMsg{Owner: app.ws, SaveID: 2, Text: "Waiting for another save"})
	if body.Model().SaveProgress() != "Waiting for another save" {
		t.Fatal("current save progress was lost")
	}
}

func stageTestPreference(t *testing.T, model *settingsui.Model) {
	t.Helper()
	if len(model.Edits()) != 0 {
		return
	}
	page := model.Page()
	model.SelectPage("editor")
	model.SetValueForTest(model.SelectedCategory(), "tab-size", "7")
	model.SelectPage(page)
}

// A failed save held its page: each click on the close button tried the same
// save again and asked the person to wait for it.
func TestFailedSaveDoesNotHoldItsPage(t *testing.T) {
	const reason = "Port 7340 is in use by another program."
	app, _, body := newSettingsPromptApp(t)
	model := body.Model()
	attempts := 0
	wsOf(app).OnAppPreferencesCommit = func([]setting.Edit) (setting.App, error) {
		attempts++
		return setting.App{}, usertext.InputError(reason)
	}
	stageTestPreference(t, model)
	request, ok := model.PrepareSave()
	if !ok {
		t.Fatal("could not arm the save")
	}
	command := app.savePreferences(request)
	// Closing waits for the running save. Its failure shows the reason first.
	app.closeSettingsPage(model)
	app.applyPreferencesSaved(command().(preferencesSavedMsg))
	if app.settingsOwner(model) == nil || !strings.Contains(model.SaveError(), reason) {
		t.Fatalf("the reason is not on the page: %q", model.SaveError())
	}
	if blocked := app.settingsLeaveReason(); blocked != "" || app.settingsQuitBlocked() {
		t.Fatalf("a failed save holds Crude open: %q", blocked)
	}
	app.closeSettingsPage(model)
	if app.settingsOwner(model) != nil || attempts != 1 {
		t.Fatalf("the page stayed open after %d attempts", attempts)
	}
}

// The other scope has other values, so a scope change once replaced a page
// whose value was refused, and the draft was lost without a word.
func TestScopeChangeKeepsAnUnsavedValue(t *testing.T) {
	app, _, body := newSettingsPromptApp(t)
	model := body.Model()
	wsOf(app).OnAppPreferencesCommit = func([]setting.Edit) (setting.App, error) {
		return setting.App{}, usertext.InputError("The disk is full.")
	}
	stageTestPreference(t, model)
	request, ok := model.PrepareSave()
	if !ok {
		t.Fatal("could not arm the save")
	}
	app.applyPreferencesSaved(app.savePreferences(request)().(preferencesSavedMsg))
	if app.changeSettingsScope(setting.ScopeWorkspace, false) || body.Model() != model || len(model.Edits()) == 0 {
		t.Fatal("the scope change dropped the value")
	}
	app.closeSettingsPage(model)
	if !app.changeSettingsScope(setting.ScopeWorkspace, false) {
		t.Fatal("the scope stays blocked after the page closed")
	}
}

func TestPageClosesWhenItsSaveEnds(t *testing.T) {
	app, _, body := newSettingsPromptApp(t)
	model := body.Model()
	stageTestPreference(t, model)
	request, ok := model.PrepareSave()
	if !ok {
		t.Fatal("could not arm the save")
	}
	command := app.savePreferences(request)
	app.closeSettingsPage(model)
	if app.settingsOwner(model) == nil {
		t.Fatal("the page closed before its save ended")
	}
	app.applyPreferencesSaved(command().(preferencesSavedMsg))
	if app.settingsOwner(model) != nil {
		t.Fatal("the person has to close the page again")
	}
}
