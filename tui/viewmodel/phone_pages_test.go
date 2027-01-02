package viewmodel

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
	"unicode"

	tea "charm.land/bubbletea/v2"

	"crude/internal/termstream"
	"crude/tui/cell"
	"crude/tui/filetree"
	"crude/tui/hostterm"
	settingsui "crude/tui/screens/settingspages"
	"crude/tui/screens/shellheader"
	"crude/tui/screens/termdock"
	"crude/tui/screens/workspacehub"
	"crude/tui/theme"
	"crude/tui/ui"
	"crude/tui/window"
	"crude/types/setting"
)

// phonePage is one page of the phone, its title in the app bar and how to get
// to it.
type phonePage struct {
	name, title string
	open        func(*App) tea.Cmd
}

func phonePages() []phonePage {
	pages := []phonePage{
		{"Chats", "Chats", func(app *App) tea.Cmd { return app.showPhoneList(activityAgents) }},
		{"Files", "Files", func(app *App) tea.Cmd { return app.showPhoneList(activityFiles) }},
		{"Settings", "Settings", func(app *App) tea.Cmd { return app.showPhoneList(activitySettings) }},
		{"Problems", "Problems", func(app *App) tea.Cmd { app.toggleWorkspacePanel(termdock.PanelProblems); return nil }},
		{"Performance", "Performance", (*App).togglePerformancePanel},
	}
	for _, tab := range workspacehub.Tabs {
		pages = append(pages, phonePage{"Workspace " + string(tab), "Workspace", func(app *App) tea.Cmd { return app.showWorkspacePage(tab) }})
	}
	for _, page := range []settingsui.Page{settingsui.PageGeneral, settingsui.PageAgents, settingsui.PageErrand, settingsui.PageMemory, settingsui.PageCompaction, settingsui.PageAutoReview, settingsui.PageAccounts, settingsui.PageSkills, settingsui.PageMCP, settingsui.PageSources, settingsui.PageLanguageTools, settingsui.PageConnection} {
		pages = append(pages, phonePage{"Settings " + string(page), "", func(app *App) tea.Cmd {
			app.openSettingsAt(setting.ScopeApplication, page, "")
			app.showPhoneMain()
			return nil
		}})
	}
	return pages
}

// openPhonePages runs check on every page as a phone shows it. The choices
// that a person made for the desktop are on: none of them may shape a phone.
func openPhonePages(t *testing.T, check func(app *App, page string)) {
	t.Helper()
	root := t.TempDir()
	app := newEditorPaintApp(t, root)
	wsOf(app).RootPath = root
	desktop := app.ws.AppDefaults()
	desktop.UI.SettingsWindow = new(true)
	wsOf(app).SetAppDefaults(desktop)
	app.registerOverlayHandlers()
	hostOnBrowser(t, app)
	for _, name := range []string{"notes.md", "server.go"} {
		if err := os.WriteFile(filepath.Join(root, name), []byte("# Notes\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	app.Update(tea.WindowSizeMsg{Width: phoneTestCols, Height: phoneTestRows})
	useFinger(t, app, true)
	for _, page := range phonePages() {
		runAppCommand(t, app, page.open(app))
		app.View()
		title := page.title
		if title == "" {
			title = app.activeSettingsPage().PhoneTitle()
		}
		if bar := rowText(app, 1); !strings.Contains(bar, title) {
			t.Fatalf("%s did not open: %q", page.name, bar)
		}
		check(app, page.name)
	}
}

const phoneTestCols, phoneTestRows = 45, 47

// No page of the phone stands in a window: it has no frame and no other page
// behind it.
func TestPhonePagesNeverStandInAWindow(t *testing.T) {
	openPhonePages(t, func(app *App, page string) {
		if groups := app.Win.FloatingGroupIDs(); len(groups) != 0 {
			t.Errorf("%s opened in a window", page)
		}
		for y := range phoneTestRows {
			if row := rowText(app, y); strings.ContainsAny(row, "╭╮╰╯┌┐└┘") {
				t.Errorf("%s has a frame in row %d: %q", page, y, row)
				break
			}
		}
	})
}

// A phone that takes over a shell with windows shows each as a full page.
// Unsaved changes in it stay.
func TestPhoneTurnsOpenWindowsIntoPages(t *testing.T) {
	app := newEditorPaintApp(t, t.TempDir())
	desktop := app.ws.AppDefaults()
	desktop.UI.SettingsWindow = new(true)
	wsOf(app).SetAppDefaults(desktop)
	app.registerOverlayHandlers()
	hostOnBrowser(t, app)
	app.Update(tea.WindowSizeMsg{Width: 140, Height: 40})
	page, _ := app.openSettingsPage("appearance", "")
	model := page.Model()
	model.SetValueForTest(model.SelectedCategory(), "settings-window", "off")
	if !app.settingsWindowActive() {
		t.Fatal("Settings did not open in a window on the desktop")
	}
	app.Update(tea.WindowSizeMsg{Width: phoneTestCols, Height: phoneTestRows})
	useFinger(t, app, true)
	app.View()
	if len(app.Win.FloatingGroupIDs()) != 0 || app.settingsWindowActive() {
		t.Fatal("the window stayed on the phone")
	}
	if app.activeSettingsPage() != page || !strings.Contains(rowText(app, 1), page.PhoneTitle()) {
		t.Fatalf("the page is not on the screen: %q", rowText(app, 1))
	}
	if got := model.ValueForTest(model.SelectedCategory(), "settings-window"); got != "off" {
		t.Fatal("the unsaved change is gone")
	}
}

// A page of the phone keeps its form when the theme changes: a theme is only
// colors. Components that are made again for it must learn that they stand on
// a phone.
func TestPhonePagesKeepTheirFormAfterAThemeChange(t *testing.T) {
	light := false
	openPhonePages(t, func(app *App, page string) {
		before := shellText(app)
		light = !light
		next := theme.DefaultDark()
		if light {
			next = theme.DefaultLight()
		}
		next.Tree.Config.UseNerdFont = app.Theme.Tree.Config.UseNerdFont
		app.applyThemeFrame(next)
		app.View()
		if after := shellText(app); after != before {
			t.Errorf("%s changed with the theme.\nBefore:\n%s\nAfter:\n%s", page, before, after)
		}
	})
}

// Every page of the phone stands on the same margins: nothing starts closer to
// the left edge or ends closer to the right edge than ui.PhoneMargin. Rules
// and the scrollbar, which stands in the margin, are the exceptions, and so is
// the dock.
func TestPhonePagesShareTheMargins(t *testing.T) {
	openPhonePages(t, func(app *App, page string) {
		buffer := app.mainSurf.Buffer()
		for y := range phoneTestRows - ui.PhoneTargetRows {
			row := rowText(app, y)
			// A row of tabs runs from edge to edge above its rule
			// (TestPhoneTabsRunFromEdgeToEdge).
			if strings.Contains(row, "────────") || y > ui.PhoneTargetRows && strings.HasPrefix(rowText(app, y+1), "────────") {
				continue
			}
			for x := range phoneTestCols {
				if x >= ui.PhoneMargin && x < phoneTestCols-ui.PhoneMargin {
					continue
				}
				if x == phoneTestCols-1 && strings.ContainsRune("│┃", buffer.Get(x, y).Char) {
					continue
				}
				c := buffer.Get(x, y).Char
				if c >= 0x10F100 && c <= 0x10F3FF {
					continue // the lead of a text draws nothing (ui.LeadTitle)
				}
				if unicode.IsPrint(c) && c != ' ' || c >= 0xE000 && c <= 0xF8FF || c >= 0xF0000 {
					t.Errorf("%s has %q in the margin at column %d of row %d: %q", page, c, x, y, row)
					break
				}
			}
		}
	})
}

// Space on a phone has one scale (ui.LeadTitle): a title and the line that
// explains it stand half a row apart, less than two items do. So a muted text
// right below a plain one, on the same column, has its lead on every page.
func TestPhonePagesKeepTheSpacingScale(t *testing.T) {
	openPhonePages(t, func(app *App, page string) {
		buffer, tokens := app.mainSurf.Buffer(), app.rootHost.Tokens()
		fg, muted := tokens.Color(ui.ColorFg), tokens.Color(ui.ColorMuted)
		// starts reports a text that starts at (x, y) in ink.
		starts := func(x, y int, ink cell.Color) bool {
			c, before := buffer.Get(x, y), buffer.Get(x-1, y).Char
			return unicode.IsLetter(c.Char) && c.Char < 0xE000 && c.FG.Equal(ink) && (before == ' ' || before == 0 || before >= 0x10F100)
		}
		// lead is the mark that moves the text at (x, y).
		lead := func(x, y int) rune {
			for at := x - 1; at >= 0; at-- {
				if c := buffer.Get(at, y).Char; c >= 0x10F100 && c <= 0x10F3FF && at+int(c&0xFF) >= x {
					return c &^ 0xFF
				}
			}
			return 0
		}
		for y := ui.PhoneTargetRows; y < phoneTestRows-ui.PhoneTargetRows-1; y++ {
			for x := ui.PhoneMargin; x < phoneTestCols-ui.PhoneMargin; x++ {
				if !starts(x, y, fg) || !starts(x, y+1, muted) {
					continue
				}
				if up, down := lead(x, y), lead(x, y+1); up != 0x10F100 || down != 0x10F200 {
					t.Errorf("%s: rows %d and %d touch: %q over %q", page, y, y+1, rowText(app, y), rowText(app, y+1))
				}
			}
		}
	})
}

// The connection signal is the last item of the app bar on every page, so it
// never moves; a page's own commands stand before it.
func TestPhoneSignalIsTheLastItemOnEveryPage(t *testing.T) {
	openPhonePages(t, func(app *App, page string) {
		signal := app.headerScreen.ActionBounds(shellheader.ConnectionSignalAction)
		if signal.Empty() || signal.X+signal.W != phoneTestCols {
			t.Errorf("%s: the signal stands at %+v: %q", page, signal, rowText(app, 1))
		}
	})
}

// Back from a file lets it go and returns to the place it was opened from. Only
// a file with unsaved changes stays open.
func TestPhoneBackLetsAFileGo(t *testing.T) {
	root := t.TempDir()
	app := newEditorPaintApp(t, root)
	wsOf(app).RootPath = root
	app.registerOverlayHandlers()
	hostOnBrowser(t, app)
	app.Update(tea.WindowSizeMsg{Width: phoneTestCols, Height: phoneTestRows})
	useFinger(t, app, true)
	settle := func() { app.Update(nil); app.View() }
	back := func() {
		t.Helper()
		r := app.headerScreen.ActionBounds("phone.leave-page")
		if r.Empty() {
			t.Fatalf("the page has no Back: %q", rowText(app, 1))
		}
		rowJourneyClick(t, app, r.X+r.W/2, r.Y+1, tea.MouseLeft)
		settle()
	}
	from := func(show func() tea.Cmd, name string) {
		t.Helper()
		runAppCommand(t, app, show())
		settle()
		openEditorTabs(t, app, name)
		app.showPhoneMain()
		settle()
	}
	open := func() (names []string) {
		for _, tab := range app.Win.Tabs() {
			if tab.Resource.Kind == window.ResourceDocument {
				names = append(names, filepath.Base(tab.Resource.ID))
			}
		}
		return names
	}

	from(func() tea.Cmd { return app.showPhoneList(activityFiles) }, "a.txt")
	back()
	if got := open(); len(got) != 0 || !app.sidebarHostVisible() || app.activity.view != activityFiles {
		t.Fatalf("Back to Files left %v open: %q", got, rowText(app, 1))
	}
	if panes, _, _, ok := app.captureViewPanes(); ok {
		t.Fatalf("the file comes back with the next start: %+v", panes)
	}

	from(func() tea.Cmd { app.toggleWorkspacePanel(termdock.PanelProblems); return nil }, "b.txt")
	back()
	if got := open(); len(got) != 0 || app.phonePanel() != termdock.PanelProblems {
		t.Fatalf("Back to Problems left %v open and shows %q", got, app.phonePanel())
	}

	// A file opened from a file goes back to it, and from there to the list.
	from(func() tea.Cmd { return app.showPhoneList(activityAgents) }, "c.txt")
	openEditorTabs(t, app, "d.txt")
	settle()
	back()
	if got := open(); len(got) != 1 || got[0] != "c.txt" || !strings.Contains(rowText(app, 1), "c.txt") {
		t.Fatalf("Back from the second file shows %q with %v open", rowText(app, 1), got)
	}
	back()
	if got := open(); len(got) != 0 || app.activity.view != activityAgents || !app.sidebarHostVisible() {
		t.Fatalf("Back from the first file left %v open: %q", got, rowText(app, 1))
	}

	from(func() tea.Cmd { return app.showPhoneList(activityFiles) }, "e.txt")
	app.EditorState.Editor.InsertRune('x')
	settle()
	back()
	if got := open(); len(got) != 1 || !app.sidebarHostVisible() {
		t.Fatalf("unsaved work did not stay open: %v", got)
	}
	app.openNavigationDrawer()
	settleDrawer(t, app)
	file := drawerRow(t, app, "e.txt") // it fails when the drawer does not list the file
	rowJourneyClick(t, app, file.X+file.W/2, file.Y, tea.MouseLeft)
	settle()
	if !strings.Contains(rowText(app, 1), "e.txt") {
		t.Fatalf("the drawer did not show the unsaved file again: %q", rowText(app, 1))
	}
}

// A file that takes a moment to open keeps the list on the screen. The file
// behind the list is not where the person came from, so Back does not go to it.
func TestPhoneListStaysUntilTheFileIsReady(t *testing.T) {
	root := t.TempDir()
	app := newEditorPaintApp(t, root)
	wsOf(app).RootPath = root
	app.registerOverlayHandlers()
	f := onPhone(t, app)
	openEditorTabs(t, app, "f.txt")
	app.showPhoneMain()
	app.Update(nil)
	runAppCommand(t, app, app.showPhoneList(activityFiles))
	app.Update(nil)
	pdf := writePDFFixture(t, root, "book.pdf", 2)
	_, load := app.Update(filetree.FileSelectedMsg{Path: pdf})
	app.View()
	if !app.sidebarHostVisible() {
		t.Fatalf("the screen shows %q before the PDF is ready", rowText(app, 1))
	}
	runAppCommand(t, app, load)
	app.View()
	if app.sidebarHostVisible() || !strings.Contains(rowText(app, 1), "book.pdf") {
		t.Fatalf("the PDF did not take the screen: %q", rowText(app, 1))
	}
	f.gesture(termstream.Gesture{Name: termstream.GestureBack})
	if !app.sidebarHostVisible() || app.activity.view != activityFiles {
		t.Fatalf("Back from the PDF shows %q, not the list", rowText(app, 1))
	}
}

// A finger on a row of tabs moves the tabs. It opens the navigation drawer only
// where the tabs have nothing more to show, and everywhere else.
func TestPhoneFingerScrollsTabs(t *testing.T) {
	root := t.TempDir()
	app := newEditorPaintApp(t, root)
	wsOf(app).RootPath = root
	app.registerOverlayHandlers()
	hostOnBrowser(t, app)
	app.Update(tea.WindowSizeMsg{Width: phoneTestCols, Height: phoneTestRows})
	useFinger(t, app, true)
	runAppCommand(t, app, app.showWorkspacePage(workspacehub.TabNotices))
	app.View()
	row := -1
	for y := range phoneTestRows {
		if strings.Contains(rowText(app, y), "Notices") && strings.Contains(rowText(app, y+1), "────────") {
			row = y
		}
	}
	if row < 0 {
		t.Fatalf("the Workspace page has no tabs:\n%s", shellText(app))
	}
	finger := func(from, to int, end hostterm.GestureMsg) {
		t.Helper()
		step := 1
		if to < 0 {
			step = -1
		}
		for columns := step; columns != to+step; columns += step {
			app.Update(hostterm.GestureMsg{Name: termstream.GestureDrag, Columns: float64(columns), X: from, Y: row})
		}
		_, cmd := app.Update(end)
		app.View()
		for range 60 {
			if app.viewer.side.control == nil {
				break
			}
			app.viewer.side.startedAt = app.viewer.side.startedAt.Add(-100 * time.Millisecond)
			_, cmd = app.Update(sideDragFrameMsg{app.viewer.side.control})
			app.View()
		}
		_ = cmd
	}
	before := rowText(app, row)
	finger(30, -12, hostterm.GestureMsg{Name: termstream.GestureDragEnd})
	moved := rowText(app, row)
	if want := strings.TrimSpace(string([]rune(before)[14:34])); !strings.HasPrefix(strings.TrimSpace(string([]rune(moved)[2:])), strings.Fields(want)[0]) && !strings.Contains(moved, strings.Fields(want)[0]) {
		t.Fatalf("the tabs did not follow the finger:\n%q\n%q", before, moved)
	}
	if moved == before || app.drawerOpen() {
		t.Fatalf("the drag moved %v, the drawer is open %v", moved != before, app.drawerOpen())
	}
	// A flick lets them glide on to the end.
	finger(30, -4, hostterm.GestureMsg{Name: termstream.GestureSwipeLeft, Columns: -60})
	last := workspacehub.Tabs[len(workspacehub.Tabs)-1]
	if end := rowText(app, row); end == moved || app.viewer.side.control != nil {
		t.Fatalf("the flick did not carry the tabs to %s: %q", last, end)
	}
	// Back to the first tab, and only then to the drawer.
	finger(5, 30, hostterm.GestureMsg{Name: termstream.GestureSwipeRight, Columns: 90})
	if got := rowText(app, row); got != before || app.drawerOpen() {
		t.Fatalf("the tabs did not come back:\n%q\n%q", before, got)
	}
	app.Update(hostterm.GestureMsg{Name: termstream.GestureDrag, Columns: 6, X: 5, Y: row})
	app.View()
	if app.drawer.window == nil {
		t.Fatal("a finger to the right on the first tab did not take the drawer")
	}
}

// Every search field of a phone page is the same bar: it starts on the margin
// and is one touch target tall, with its icon and its text at the same columns.
func TestPhonePagesShareTheSearchBar(t *testing.T) {
	found := 0
	openPhonePages(t, func(app *App, page string) {
		buffer := app.mainSurf.Buffer()
		for y := range phoneTestRows - ui.PhoneTargetRows {
			row := rowText(app, y)
			at := strings.Index(strings.ToLower(row), "search")
			if at < 0 || strings.TrimSpace(row[:at]) != "" && len([]rune(strings.TrimSpace(row[:at]))) > 2 || y == 0 {
				continue
			}
			corner := []rune(ui.RoundTopLeft)[0]
			if buffer.Get(ui.PhoneMargin, y-1).Char != corner {
				continue // a sentence with the word
			}
			found++
			if !app.textAt(ui.PhoneMargin+8, y) {
				t.Errorf("%s: a tap on the search bar does not bring the keyboard: %q", page, app.rootHost.HitTest(ui.PhoneMargin+8, y))
			}
			if column := len([]rune(row[:at])); column != ui.PhoneMargin+6 {
				t.Errorf("%s: the text of the search bar starts at column %d: %q", page, column, row)
			}
			if buffer.Get(ui.PhoneMargin, y+1).Char != []rune(ui.RoundBottomLeft)[0] {
				t.Errorf("%s: the search bar is not one touch target tall", page)
			}
			// One blank row above it, on every page: below the app bar, or
			// below a row of tabs.
			above, over := strings.TrimSpace(rowText(app, y-2)), strings.TrimSpace(rowText(app, y-3))
			if above != "" || y-3 > ui.PhoneTargetRows && over == "" {
				t.Errorf("%s: want one blank row above the search bar, got %q and %q", page, over, above)
			}
			// The same gap below it, on every page. A page that has nothing to
			// list shows its picture further down, and one more control, such as
			// Application or Workspace, belongs to the search.
			if buffer.Get(ui.PhoneMargin, y+3).Char == corner {
				continue
			}
			first := y + 2
			for first < phoneTestRows && strings.TrimSpace(rowText(app, first)) == "" {
				first++
			}
			if gap := first - (y + 2); gap < ui.PhoneGroupGap || gap > ui.PhoneGroupGap && gap < 6 {
				t.Errorf("%s: %d blank rows below the search bar, want %d:\n%s", page, gap, ui.PhoneGroupGap, shellText(app))
			}
		}
	})
	if found < 8 {
		t.Fatalf("only %d pages have the search bar", found)
	}
}

// A message is a sheet as tall as its text, with buttons for a finger. Its
// details make it taller.
func TestPhoneMessageSheetFitsItsText(t *testing.T) {
	app := newEditorPaintApp(t, t.TempDir())
	app.registerOverlayHandlers()
	hostOnBrowser(t, app)
	app.Update(tea.WindowSizeMsg{Width: phoneTestCols, Height: phoneTestRows})
	useFinger(t, app, true)
	app.presentOperationIssuePrompt(operationIssuePrompt{Title: "Could not open the file", Guidance: "Try again.", Detail: strings.Repeat("One more line.\n", 12)}, "")
	app.View()
	window := app.overlayHost.Window(ui.OverlayOperationIssue)
	if window == nil {
		t.Fatal("no message")
	}
	parts := app.issues.owner.screen.Children()
	button := parts[len(parts)-1].Bounds()
	_, short := window.Size()
	if short > 12 || button.H < ui.PhoneTargetRows {
		t.Fatalf("a message of one line takes %d rows, its buttons %d", short, button.H)
	}
	result := app.issues.owner.screen.HandleAction(ui.EventContext{}, ui.Action{ID: "details"})
	app.Update(result.Cmd())
	app.View()
	_, y := window.Position()
	if _, tall := window.Size(); tall <= short+8 || y+tall != phoneTestRows {
		t.Fatalf("details: %d rows at %d, was %d", tall, y, short)
	}
}
