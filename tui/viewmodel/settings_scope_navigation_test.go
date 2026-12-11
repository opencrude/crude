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
