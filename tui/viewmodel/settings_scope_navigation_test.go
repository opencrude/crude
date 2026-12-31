package viewmodel

import (
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"

	"crude/tui/screens/activitylist"
	"crude/tui/screens/gitpanel"
	settingsui "crude/tui/screens/settingspages"
	"crude/tui/ui"
	"crude/types/setting"
)

func TestSettingsBackFollowsParentsNotVisits(t *testing.T) {
	for _, windowed := range []bool{false, true} {
		app, _, _ := newSettingsPromptApp(t)
		size := tea.WindowSizeMsg{Width: 152, Height: 38}
		app.Update(size)
		cfg := app.ws.AppDefaults()
		cfg.UI.SettingsWindow = &windowed
		wsOf(app).SetAppDefaults(cfg)
		app.openSettingsPage(settingsui.PageAccounts, "")
		app.Update(size)
		if nav := app.statusHeaderNavSegments(); len(nav) != 2 || nav[0].Action != "" || nav[1].Action != "" {
			t.Fatalf("root shows unavailable navigation: %+v", nav)
		}
		page, _ := app.openSettingsPage(settingsui.PageAgents, "role/memory")
		app.Update(size)
		page.ShowAgent("role/crafter")
		app.markSettingsChanged(page)
		app.Update(size)
		if nav := app.statusHeaderNavSegments(); len(nav) != 2 || nav[1].Action != "" || (nav[0].Action == "nav.back") == windowed {
			t.Fatalf("window=%v: incorrect shell navigation: %+v", windowed, nav)
		}
		app.Update(tea.KeyPressMsg{Code: tea.KeyLeft, Mod: tea.ModAlt})
		if app.activeSettingsPage() != page || page.Record() != "" || app.canNavigate(true) {
			t.Fatalf("window=%v: Back must stop at Agents, got %q", windowed, app.activeSettingsPage().PaneTitle())
		}
		app.Update(tea.MouseClickMsg{Button: tea.MouseBackward})
		if app.activeSettingsPage() != page || page.Record() != "" {
			t.Fatalf("window=%v: Back left the category", windowed)
		}
	}
}

func TestSettingsHistoryRevisitsDetails(t *testing.T) {
	for _, windowed := range []bool{false, true} {
		app, _, _ := newSettingsPromptApp(t)
		app.Update(tea.WindowSizeMsg{Width: 152, Height: 38})
		cfg := app.ws.AppDefaults()
		cfg.UI.SettingsWindow = &windowed
		wsOf(app).SetAppDefaults(cfg)
		page, _ := app.openSettingsPage(settingsui.PageAgents, "")
		app.Update(tea.WindowSizeMsg{Width: 152, Height: 38})
		app.View()
		page.ShowAgent("role/memory")
		app.markSettingsChanged(page)
		app.Update(tea.WindowSizeMsg{Width: 152, Height: 38})
		if text := app.View().RenderContent(); strings.Contains(text, "[ Back ]") {
			t.Fatal("duplicate Back in the footer")
		}
		group := app.Win.ActiveGroup()
		if windowed {
			host := app.mainHost()
			back, ok := host.ScreenRect(ui.NewID(page.ID(), "back"))
			search, _ := host.ScreenRect(windowSearchID)
			if !ok || back.Empty() || back.Y != search.Y {
				t.Fatalf("misaligned window header: %v search %v", back, search)
			}
			x, y := app.panes.layout.windows[group].fw.Position()
			rowJourneyClick(t, app, x+back.X+1, y+back.Y, tea.MouseLeft)
		} else {
			app.Update(tea.MouseClickMsg{Button: tea.MouseBackward})
		}
		if app.activeSettingsPage() != page || page.Record() != "" {
			t.Fatalf("window=%v: Back skipped the list: %q", windowed, page.Record())
		}
		if !app.canNavigate(false) {
			t.Fatalf("window=%v: missing forward path: %+v", windowed, app.navigationHistory())
		}
		app.Update(tea.KeyPressMsg{Code: tea.KeyRight, Mod: tea.ModAlt})
		if page.Record() != "role/memory" || app.Win.ActiveGroup() != group {
			t.Fatalf("window=%v: Forward lost the detail: %q, registry=%v history=%+v", windowed, page.Record(), app.actionRegistry != nil, app.navigationHistory())
		}
		app.Update(tea.KeyPressMsg{Code: tea.KeyLeft, Mod: tea.ModAlt})
		if page.Record() != "" {
			t.Fatal("Alt+Left did not leave the detail")
		}
		page.ShowAgent("role/crafter")
		app.Update(tea.MouseClickMsg{Button: tea.MouseForward})
		if page.Record() != "role/crafter" || app.canNavigate(false) {
			t.Fatal("a new visit did not clear the forward path")
		}
	}
}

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
	app.Update(tea.WindowSizeMsg{Width: 120, Height: 30})
	app.View()
	if !app.sidebarHostVisible() || app.activeSettingsPage() != editor {
		t.Fatal("widening lost the Settings sidebar or the selected page")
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

// A 42-row desktop has room for the same three group breaks as the sidebar,
// without scrolling the last category out of view.
func TestWindowedSettingsKeepsCategorySpacing(t *testing.T) {
	app, _, _ := newSettingsPromptApp(t)
	app.Update(tea.WindowSizeMsg{Width: 171, Height: 42})
	cfg := app.ws.AppDefaults()
	cfg.UI.SettingsWindow = new(true)
	wsOf(app).SetAppDefaults(cfg)
	app.openSettingsRail()
	app.paintShellFrame()
	frame := app.panes.layout.windows[app.Win.ActiveGroup()].fw
	for _, pair := range [][2]string{{"Local History", "AI"}, {"Installs", "Security"}, {"Auto Review Policy", "Network"}} {
		_, last := windowTextCell(t, frame, pair[0])
		_, heading := windowTextCell(t, frame, pair[1])
		if heading != last+2 {
			t.Errorf("expected a blank row between %s (row %d) and %s (row %d)", pair[0], last, pair[1], heading)
		}
	}
	windowTextCell(t, frame, "Remote access")
	// A smaller window scrolls. Its groups should not run together as
	// soon as the last category moves below the bottom edge.
	w, _ := frame.Size()
	frame.SetSize(w, 22)
	app.syncPaneWindows()
	_, last := windowTextCell(t, frame, "Local History")
	_, heading := windowTextCell(t, frame, "AI")
	if heading != last+2 {
		t.Errorf("resizing removed the space above AI (rows %d and %d)", last, heading)
	}
	app.mainHost().Focus(windowListID)
	rowJourneyKey(t, app, tea.KeyEnd)
	col, row := windowTextCell(t, frame, "Remote access")
	x, y := frame.Position()
	rowJourneyClick(t, app, x+col, y+row, tea.MouseLeft)
	if got := app.activeSettingsPage().Model().Page(); got != settingsui.PageRemoteAccess {
		t.Fatalf("click on the last category opened %q", got)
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
		if !app.isSettingsWindow(group) || app.activity.view == activitySettings {
			t.Fatalf("%v: Settings did not open in its own window", size)
		}
		host := app.mainHost()
		frame := app.panes.layout.windows[group].fw
		x, y := frame.Position()
		search, ok := host.ScreenRect(windowSearchID)
		if !ok || search.Empty() || host.Focused() != windowSearchID || app.LastContextMenu != nil {
			t.Fatalf("%v: no focused category search in the window: %v %q", size, search, host.Focused())
		}
		scope, ok := host.ScreenRect(ui.NewID(windowScopeID, "workspace"))
		if !ok || scope.Empty() || scope.Y != search.Y+2 {
			t.Fatalf("the scope is not between the search and the pages: %v %v", search, scope)
		}
		if size.W > 60 {
			form, ok := host.ScreenRect(appearance.ID())
			if !ok || form.X < search.X+search.W || form.Y != search.Y {
				t.Fatalf("not a two-pane window: search=%v scope=%v form=%v", search, scope, form)
			}
		} else if host.Component(appearance.ID()) != nil {
			t.Fatal("narrow window squeezed the form beside the navigator")
		}
		rowJourneyClick(t, app, x+scope.X+1, y+scope.Y, tea.MouseLeft)
		if appearance.Model().Scope() != setting.ScopeWorkspace {
			t.Fatal("scope did not update existing page")
		}
		if size.W > 60 {
			col, row := windowTextCell(t, frame, "Editor")
			rowJourneyClick(t, app, x+col, y+row, tea.MouseLeft)
		} else {
			rowJourneyClick(t, app, x+search.X+1, y+search.Y, tea.MouseLeft)
			app.Update(tea.PasteMsg{Content: "Editor"})
			rowJourneyKey(t, app, tea.KeyEnter)
		}
		app.paintShellFrame()
		page := app.activeSettingsPage()
		if page == nil || page.Model().Page() != "editor" || page.Model().Scope() != setting.ScopeWorkspace || app.mainHost() != host || app.Win.ActiveGroup() != group {
			t.Fatalf("%v: page did not switch in place: focus=%q search=%q", size, host.Focused(), app.settings.window.nav.Query())
		}
		if host.Component(app.panes.layout.groups[group].tabs.ID()) != nil || host.Component(appearance.ID()) != nil || host.Component(page.ID()) != page || len(app.Win.FloatingGroupIDs()) != 1 {
			t.Fatal("tab strip, inactive form or extra window mounted")
		}
		if size.W <= 60 {
			link, ok := host.ScreenRect(ui.NewID(page.ID(), "categories"))
			if !ok || link.Empty() {
				t.Fatal("no compact category link")
			}
			rowJourneyClick(t, app, x+link.X, y+link.Y, tea.MouseLeft)
			if host.Focused() != windowSearchID || host.Component(page.ID()) != nil {
				t.Fatal("compact link did not return to search")
			}
			rowJourneyKey(t, app, tea.KeyEsc)
			rowJourneyKey(t, app, tea.KeyEsc)
			if host.Component(page.ID()) != page {
				t.Fatal("Esc did not return to form")
			}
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
	group := app.Win.ActiveGroup()
	runAppCommand(t, app, app.closePaneWindowTabs(group))
	runAppCommand(t, app, app.activateSettingsPrompt(0))
	if len(app.settings.pages) != 0 || app.Win.IsFloating(group) {
		t.Fatal("discard left other categories mounted")
	}
}

func TestWindowedSettingsMouseClose(t *testing.T) {
	app, _, _ := newSettingsPromptApp(t)
	cfg := app.ws.AppDefaults()
	cfg.UI.SettingsWindow = new(true)
	wsOf(app).SetAppDefaults(cfg)
	app.openSettingsPage("editor", "")
	app.View()
	group := app.Win.ActiveGroup()
	frame := app.panes.layout.windows[group].fw
	x, y := closePoint(frame)
	rowJourneyClick(t, app, 1, 1, tea.MouseLeft)
	if !frame.Modal() || !app.settingsWindowActive() {
		t.Fatal("outside click moved focus out of Settings")
	}
	rowJourneyClick(t, app, x, y, tea.MouseLeft)
	if len(app.settings.pages) != 0 || app.Win.IsFloating(group) || app.overlayHost.IsOpen(paneWindowID(group)) {
		t.Fatal("clicking the title-bar close button left Settings open")
	}
}

// Escape leaves an open detail first, and closes the window from a page or from
// the list of pages beside it.
func TestEscapeClosesTheSettingsWindow(t *testing.T) {
	for name, focus := range map[string]func(*App){
		"page":  func(*App) {},
		"pages": func(app *App) { app.focusWindowNavigation() },
	} {
		t.Run(name, func(t *testing.T) {
			app, _, _ := newSettingsPromptApp(t)
			closeSettingsForTest(app)
			cfg := app.ws.AppDefaults()
			cfg.UI.SettingsWindow = new(true)
			wsOf(app).SetAppDefaults(cfg)
			runAppCommand(t, app, app.openApplicationMainAgent())
			app.View()
			_, cmd := app.Update(tea.KeyPressMsg{Code: tea.KeyEsc})
			runAppCommand(t, app, cmd)
			if !app.settingsWindowActive() {
				t.Fatal("the first Escape left the agent and closed the window as well")
			}
			focus(app)
			app.View()
			_, cmd = app.Update(tea.KeyPressMsg{Code: tea.KeyEsc})
			runAppCommand(t, app, cmd)
			if app.settingsWindowActive() || len(app.settings.pages) != 0 {
				t.Fatal("Escape left Settings open")
			}
		})
	}
}

// A bottom panel keeps the keyboard until Settings opens over it. The keys then
// belong to the window, in a wide and in a narrow shell.
func TestEscapeClosesTheSettingsWindowAboveABottomPanel(t *testing.T) {
	for _, size := range [][2]int{{150, 42}, {92, 28}, {60, 22}} {
		app, _, _ := newSettingsPromptApp(t)
		closeSettingsForTest(app)
		cfg := app.ws.AppDefaults()
		cfg.UI.SettingsWindow = new(true)
		wsOf(app).SetAppDefaults(cfg)
		app.Update(tea.WindowSizeMsg{Width: size[0], Height: size[1]})
		runAppCommand(t, app, app.openGitPanel(gitpanel.ModeHistory))
		app.View()
		app.openSettingsPage(settingsui.PageGeneral, "")
		app.View()
		_, cmd := app.Update(tea.KeyPressMsg{Code: tea.KeyEsc})
		runAppCommand(t, app, cmd)
		if app.settingsWindowActive() {
			t.Errorf("%v: Escape left Settings open", size)
		}
	}
}

func TestSettingsTabsReturnToPreviousSidebar(t *testing.T) {
	for _, visible := range []bool{true, false} {
		app, _, _ := newSettingsPromptApp(t)
		closeSettingsForTest(app)
		app.setActivity(activityAgents, true)
		app.Tree.Width, app.Tree.Visible = 34, visible
		app.activity.list.RestoreViewState(activitylist.ViewState{Filter: "test"})
		app.toggleActivity(activitySettings)
		app.openSettingsPage("editor", "")
		for i := range 2 {
			click := settingsTabCloseClick(t, app)
			rowJourneyClick(t, app, click.X, click.Y, tea.MouseLeft)
			if i == 0 && app.activity.view != activitySettings {
				t.Fatal("left Settings before closing the last page")
			}
		}
		if app.activity.view != activityAgents || app.Tree.Visible != visible || app.Tree.Width != 34 || app.activity.list.Query() != "test" {
			t.Fatalf("expected Agents (visible=%t) with earlier width and search, got %v visible=%t width=%d query=%q", visible, app.activity.view, app.Tree.Visible, app.Tree.Width, app.activity.list.Query())
		}
	}
}

func TestSettingsTabsReturnAfterRestoreAndRespectLaterNavigation(t *testing.T) {
	app, _, _ := newSettingsPromptApp(t)
	app.setActivity(activityAgents, true)
	app.openSettingsRail()
	restored, _, _ := newSettingsPromptApp(t)
	closeSettingsForTest(restored)
	restored.installViewMemory(app.captureViewMemory())
	if restored.activeSettingsPage() == nil {
		t.Fatal("Settings did not restore")
	}
	closeSettingsForTest(restored)
	if restored.activity.view != activityAgents || !restored.Tree.Visible {
		t.Fatal("restore lost the prior sidebar")
	}
	app.setActivity(activityFiles, true)
	closeSettingsForTest(app)
	if app.activity.view != activityFiles || !app.Tree.Visible {
		t.Fatal("closing a tab replaced a more recent sidebar choice")
	}
}

func TestSettingsPlacementToggleAndModalShortcuts(t *testing.T) {
	app, _, _ := newSettingsPromptApp(t)
	wsOf(app).OnAppPreferencesCommit = func(edits []setting.Edit) (setting.App, error) {
		a := app.ws.AppDefaults()
		err := setting.ApplyEdits(&a, edits)
		return a, err
	}
	appearance, _ := app.openSettingsPage("appearance", "")
	app.View()
	x, y := settingsTextCell(t, app, appearance, "Window")
	rowJourneyClick(t, app, x+1, y, tea.MouseLeft)
	app.openSettingsRail()
	if !app.settingsWindowActive() {
		t.Fatal("Window segment did not switch placement")
	}
	app.View()
	group := app.Win.ActiveGroup()
	frame := app.panes.layout.windows[group].fw
	fx, fy := frame.Position()
	visible := app.Tree.Visible
	_, cmd := app.Update(tea.KeyPressMsg{Code: 'b', Mod: tea.ModCtrl})
	runAppCommand(t, app, cmd)
	if app.Tree.Visible != visible || !app.settingsWindowActive() {
		t.Fatal("shortcut changed the sidebar behind Settings")
	}
	x, y = windowTextCell(t, frame, "Tabs")
	rowJourneyClick(t, app, fx+x+1, fy+y, tea.MouseLeft)
	app.openSettingsRail()
	app.View()
	if app.Win.IsFloating(group) || app.activeSettingsPage() != appearance || app.activity.view != activitySettings || !app.sidebarHostVisible() {
		t.Fatal("Tabs segment did not restore the page in the main area")
	}
}
