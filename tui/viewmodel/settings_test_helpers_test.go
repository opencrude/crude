package viewmodel

import (
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"

	settingsui "crude/tui/screens/settingspages"
	"crude/tui/surface"
	"crude/tui/ui"
	"crude/tui/wm"
)

func settingsHostForTest(app *App, page *settingsui.WorkspaceSettingsSurface) *ui.Host {
	app.configureShell()
	app.rootHost.Resize(app.width, app.height)
	app.rootHost.MarkLayout()
	app.rootHost.Layout()
	if page != nil {
		return app.hostFor(page.ID())
	}
	return app.rootHost
}

func settingsTextCell(t *testing.T, app *App, page *settingsui.WorkspaceSettingsSurface, text string) (int, int) {
	t.Helper()
	host := settingsHostForTest(app, page)
	rect, ok := host.ScreenRect(page.ID())
	if !ok {
		t.Fatal("Settings page is not mounted")
	}
	buf := surface.NewCellBuffer(app.width, app.height)
	host.Paint(buf)
	for y := rect.Y; y < rect.Y+rect.H; y++ {
		for x := rect.X; x+len([]rune(text)) <= rect.X+rect.W; x++ {
			match := true
			for col, char := range []rune(text) {
				if buf.Get(x+col, y).Char != char {
					match = false
					break
				}
			}
			if match {
				return x, y
			}
		}
	}
	t.Fatalf("Settings did not paint %q:\n%s", text, bufferPlain(buf))
	return 0, 0
}

func closeSettingsForTest(app *App) {
	if body := app.activeSettingsPage(); body != nil {
		app.closeSettingsPage(body.Model())
	}
}

func settingsTabCloseClick(t *testing.T, app *App) tea.MouseClickMsg {
	t.Helper()
	settingsHostForTest(app, app.activeSettingsPage())
	active := app.Win.ActiveTab()
	group := app.panes.layout.groups[active.Group]
	tabs := group.tabs.TabsControl()
	r, ok := app.rootHost.ScreenRect(tabs.ID())
	if ok {
		for x := 0; x < r.W; x++ {
			index, close := tabs.HitTest(x)
			if close && index >= 0 && index < len(app.Win.GroupTabs(active.Group)) && app.Win.GroupTabs(active.Group)[index].ID == active.ID {
				return tea.MouseClickMsg{X: r.X + x, Y: r.Y, Button: tea.MouseLeft}
			}
		}
	}
	t.Fatal("Settings tab has no close hit target")
	return tea.MouseClickMsg{}
}

func settingsPaintForTest(app *App, page *settingsui.WorkspaceSettingsSurface) *surface.CellBuffer {
	host := settingsHostForTest(app, page)
	buf := surface.NewCellBuffer(app.width, app.height)
	host.Paint(buf)
	return buf
}

func floatSettingsForTest(app *App) *wm.FloatingWindow {
	app.openTabInWindow(app.Win.ActiveTab().ID)
	return app.windowManager.Window(string(paneWindowID(app.Win.ActiveGroup())))
}

func migrateSettingsTestSave(app *App, body *settingsui.WorkspaceSettingsSurface) {
	app.settings.saves = map[uint64]*settingsui.Model{0: body.Model()}
	app.markSettingsChanged(body)
}

func settingsControlIDForTest(app *App, id string) string {
	if page := app.activeSettingsPage(); page != nil &&
		(strings.HasPrefix(id, "workspace-settings/") || strings.HasPrefix(id, "settings/agents/") ||
			strings.HasPrefix(id, "settings/language-") || strings.HasPrefix(id, "settings/capabilities/")) {
		return string(page.ControlID(ui.ComponentID(id)))
	}
	return id
}
