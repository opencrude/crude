package viewmodel

import (
	"testing"

	tea "charm.land/bubbletea/v2"

	"crude/tui/screens/activitylist"
)

func TestSettingsRailScrollSurvivesPointerEvents(t *testing.T) {
	app, _, body := newSettingsPromptApp(t)
	app.width, app.height = 80, 24
	app.openSettingsRail()
	host := settingsHostForTest(app, body)
	list, ok := host.ScreenRect(activitylist.ListID)
	if !ok {
		t.Fatal("Settings categories not mounted in the shared sidebar")
	}
	for range 4 {
		app.Update(tea.MouseWheelMsg{X: list.X + 2, Y: list.Y + 2, Button: tea.MouseWheelDown})
	}
	before := app.activity.list.ViewState().Offset
	if before == 0 {
		t.Fatal("category list did not scroll")
	}
	app.Update(tea.MouseMotionMsg{X: list.X + 2, Y: list.Y + 1})
	app.View()
	if app.activity.list.ViewState().Offset != before || app.activeSettingsPage() != body {
		t.Fatal("pointer hover moved the sidebar or changed pages")
	}
}

func TestSettingsSearchActivatesAndReusesCategoryTab(t *testing.T) {
	app, _, _ := newSettingsPromptApp(t)
	app.openSettingsRail()
	settingsHostForTest(app, app.activeSettingsPage()).Focus(activitylist.FilterID)
	tab := app.Win.ActiveTab().ID
	for _, r := range "Connection" {
		_, cmd := app.Update(tea.KeyPressMsg{Code: r, Text: string(r)})
		runAppCommand(t, app, cmd)
	}
	rowJourneyKey(t, app, tea.KeyEnter)
	if body := app.activeSettingsPage(); body == nil || body.Model().Page() != "connection" || app.Win.ActiveTab().ID == tab || app.Win.TabByID(tab) == nil {
		t.Fatal("search did not open a separate Connection tab")
	}
	connection := app.Win.ActiveTab().ID
	app.openSettingsRail()
	rowJourneyKey(t, app, tea.KeyEnter)
	if app.Win.ActiveTab().ID != connection {
		t.Fatal("the same search created a second Connection tab")
	}
}
