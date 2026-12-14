package viewmodel

import (
	"testing"

	tea "charm.land/bubbletea/v2"

	"crude/tui/screens/activitylist"
	settingsui "crude/tui/screens/settingspages"
	"crude/tui/ui"
	"crude/types/setting"
)

func TestSettingsSidebarScopeSwitchKeepsEachPageInItsTab(t *testing.T) {
	for _, size := range []ui.Size{{W: 160, H: 40}, {W: 80, H: 24}, {W: 56, H: 24}} {
		app, _, _ := newSettingsPromptApp(t)
		app.width, app.height = size.W, size.H
		appearance, _ := app.openSettingsPage("appearance", "")
		editor, _ := app.openSettingsPage("editor", "")
		editorTab := app.Win.ActiveTab().ID
		accounts, _ := app.openSettingsPage(settingsui.PageAccounts, "")
		accountModel := accounts.Model()
		app.openSettingsRail()
		host := settingsHostForTest(app, nil)
		for _, scope := range []struct {
			label string
			want  setting.Scope
		}{{"workspace", setting.ScopeWorkspace}, {"application", setting.ScopeApplication}} {
			id := ui.NewID(settingsScopeSwitchID, scope.label)
			r, ok := host.ScreenRect(id)
			if !ok || r.Empty() {
				t.Fatalf("%+v: %s has no visible hit target", size, scope.label)
			}
			rowJourneyClick(t, app, r.X+r.W/2, r.Y, tea.MouseLeft)
			if appearance.Model().Scope() != scope.want || editor.Model().Scope() != scope.want || accounts.Model() != accountModel {
				t.Fatalf("%+v: shared scope did not update existing pages or changed Accounts", size)
			}
		}
		if revealed, created := app.openSettingsPage("editor", ""); revealed != editor || created || app.Win.ActiveTab().ID != editorTab {
			t.Fatal("opening an existing page created a second tab")
		}
	}
}

func TestPhoneSettingsNavigatorReturnsToSamePageWithKeyboard(t *testing.T) {
	app, _, _ := newSettingsPromptApp(t)
	app.Update(tea.WindowSizeMsg{Width: 50, Height: 22})
	editor, _ := app.openSettingsPage("editor", "")
	frame := settingsHostForTest(app, editor)
	if app.sidebarHostVisible() || frame.Component(editor.ID()) == nil {
		t.Fatal("phone page did not take the content column")
	}
	app.openSettingsRail()
	if frame.Component(editor.ID()) != nil || frame.Focused() != activitylist.FilterID {
		t.Fatal("opening the navigator did not replace the page and focus its search")
	}
	rowJourneyKey(t, app, tea.KeyTab)
	if frame.Focused() != settingsScopeSwitchID {
		t.Fatal("Tab did not reach scope from the navigator search")
	}
	rowJourneyKey(t, app, tea.KeyRight)
	if editor.Model().Scope() != setting.ScopeWorkspace {
		t.Fatal("Right on the scope switch did not change Workspace scope")
	}
	rowJourneyKey(t, app, tea.KeyEsc)
	if app.sidebarHostVisible() || app.activeSettingsPage() != editor {
		t.Fatal("Back did not return to the same Settings tab")
	}
}

func TestSettingsScopeClickWaitsForWriteWithoutLosingLatestValue(t *testing.T) {
	app, _, _ := newSettingsPromptApp(t)
	wsOf(app).OnAppPreferencesCommit = func(edits []setting.Edit) (setting.App, error) {
		values := app.ws.AppDefaults()
		err := setting.ApplyEdits(&values, edits)
		return values, err
	}
	page, _ := app.openSettingsPage("editor", "")
	model := page.Model()
	model.SetValueForTest(model.SelectedCategory(), "tab-size", "7")
	first := app.startSettingsSave(model)
	if first == nil {
		t.Fatal("first edit did not start its write")
	}
	model.SetValueForTest(model.SelectedCategory(), "tab-size", "8")
	app.openSettingsRail()
	r, ok := settingsHostForTest(app, nil).ScreenRect(ui.NewID(settingsScopeSwitchID, "workspace"))
	if !ok {
		t.Fatal("scope choice is not mounted")
	}
	_, pointer := app.Update(tea.MouseClickMsg{X: r.X + r.W/2, Y: r.Y, Button: tea.MouseLeft})
	_, release := app.Update(tea.MouseReleaseMsg{X: r.X + r.W/2, Y: r.Y, Button: tea.MouseLeft})
	if app.settingsScope() != setting.ScopeApplication || page.Model() != model {
		t.Fatal("scope changed before the prior page's write had settled")
	}
	runAppCommand(t, app, tea.Batch(first, pointer, release))
	if app.settingsScope() != setting.ScopeWorkspace || app.activeSettingsPage() != page ||
		app.ws.AppDefaults().Editor.TabSize != 8 || page.Model().Scope() != setting.ScopeWorkspace {
		t.Fatal("one scope click did not finish the pending writes and reveal the new scope")
	}
}

func TestWindowedSettingsCategoryNavigation(t *testing.T) {
	for _, size := range []ui.Size{{W: 152, H: 38}, {W: 52, H: 20}} {
		app, _, _ := newSettingsPromptApp(t)
		app.Update(tea.WindowSizeMsg{Width: size.W, Height: size.H})
		wsOf(app).OnAppPreferencesCommit = func(edits []setting.Edit) (setting.App, error) {
			a := app.ws.AppDefaults()
			err := setting.ApplyEdits(&a, edits)
			return a, err
		}
		appearance, _ := app.openSettingsPage("appearance", "")
		model := appearance.Model()
		model.SetValueForTest(model.SelectedCategory(), "settings-window", "on")
		runAppCommand(t, app, app.startSettingsSave(model))
		app.openSettingsRail()
		app.paintShellFrame()
		group := app.Win.ActiveGroup()
		if !app.Win.IsFloating(group) || app.sidebarHostVisible() {
			t.Fatalf("%v: Settings did not open in its own window", size)
		}
		host := app.mainHost()
		screen := app.panes.layout.windows[group]
		x, y := screen.fw.Position()
		if app.LastContextMenu != nil {
			app.Update(tea.KeyPressMsg{Code: tea.KeyEsc})
		}
		r, ok := host.ScreenRect("settings-window/categories")
		if !ok || r.Empty() {
			t.Fatal("no category picker")
		}
		rowJourneyClick(t, app, x+r.X+1, y+r.Y, tea.MouseLeft)
		if app.LastContextMenu == nil || !app.LastContextMenu.Searchable() {
			t.Fatal("Categories did not open search")
		}
		app.Update(tea.PasteMsg{Content: "Editor"})
		_, cmd := app.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
		runAppCommand(t, app, cmd)
		app.paintShellFrame()
		page := app.activeSettingsPage()
		if page == nil || page.Model().Page() != "editor" || app.mainHost() != host || app.Win.ActiveGroup() != group {
			t.Fatalf("%v: page did not switch in place: %s", size, app.View().RenderContent())
		}
		if host.Component(app.panes.layout.groups[group].tabs.ID()) != nil || host.Component(appearance.ID()) != nil || host.Component(page.ID()) != page {
			t.Fatal("tab strip or inactive form mounted")
		}
		if len(app.Win.FloatingGroupIDs()) != 1 {
			t.Fatal("extra window")
		}
		scope, ok := host.ScreenRect(ui.NewID("settings-window/scope", "workspace"))
		if !ok || scope.Empty() {
			t.Fatal("missing Workspace choice")
		}
		rowJourneyClick(t, app, x+scope.X+1, y+scope.Y, tea.MouseLeft)
		if page.Model().Scope() != setting.ScopeWorkspace || appearance.Model().Scope() != setting.ScopeWorkspace {
			t.Fatal("window scope switch did not change both pages")
		}
		app.openSettingsPage("appearance", "")
		if app.activeSettingsPage() != appearance {
			t.Fatal("page owner replaced")
		}
		memory := app.captureViewMemory()
		restored, _, _ := newSettingsPromptApp(t)
		closeSettingsForTest(restored)
		wsOf(restored).SetAppDefaults(app.ws.AppDefaults())
		restored.installViewMemory(memory)
		restored.paintShellFrame()
		groups := restored.Win.FloatingGroupIDs()
		if len(groups) != 1 || !restored.isSettingsWindow(groups[0]) || restored.Win.GroupActiveTab(groups[0]).Resource.ID != "appearance" {
			t.Fatal("did not restore one window on the last page")
		}
		runAppCommand(t, app, app.closePaneWindowTabs(group))
		if len(app.settings.pages) != 0 || app.Win.IsFloating(group) {
			t.Fatal("closing the window left hidden pages")
		}
	}
}

func TestWindowedSettingsRevealsUnfinishedEditorBeforeClose(t *testing.T) {
	app, _, _ := newSettingsPromptApp(t)
	cfg := app.ws.AppDefaults()
	cfg.UI.SettingsWindow = new(true)
	wsOf(app).SetAppDefaults(cfg)
	page, _ := app.openSettingsPage(settingsui.PageAccounts, "")
	page.HandleAction(ui.EventContext{}, ui.Action{ID: "settings.account.edit"})
	page.Model().SetValueForTest(page.Model().SelectedCategory(), "account-label", "Unsaved name")
	app.openSettingsPage("editor", "")
	runAppCommand(t, app, app.closePaneWindowTabs(app.Win.ActiveGroup()))
	if app.activeSettingsPage() != page || app.overlayHost.Window(ui.OverlaySettingsPrompt) == nil {
		t.Fatal("close did not reveal the account editor and ask before discarding it")
	}
	runAppCommand(t, app, app.activateSettingsPrompt(1))
	if !page.Unfinished() || app.findSettingsPage("editor") == nil {
		t.Fatal("cancel lost the draft or closed another page")
	}
}
