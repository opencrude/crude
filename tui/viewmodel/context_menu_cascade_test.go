package viewmodel

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"

	"crude/tui/ui"
	"crude/types/setting"
)

// cascadeFixture is a three-level menu: More opens a level whose Further row
// opens a third level.
func cascadeFixture(ran *string) (root, second, third *ui.ContextMenuState) {
	leaf := func(name string) ui.ContextMenuItem {
		return ui.ContextMenuItem{Label: name, Action: func() { *ran = name }}
	}
	third = &ui.ContextMenuState{Title: "Further", Sections: []ui.ContextMenuSection{{Items: []ui.ContextMenuItem{leaf("Deep one"), leaf("Deep two")}}}}
	second = &ui.ContextMenuState{Title: "More", Sections: []ui.ContextMenuSection{{Items: []ui.ContextMenuItem{
		leaf("Inner"), {Label: "Further", Submenu: third},
	}}}}
	root = &ui.ContextMenuState{SearchPlaceholder: "Find an action", Sections: []ui.ContextMenuSection{{Items: []ui.ContextMenuItem{
		leaf("First"), {Label: "More", Detail: "Two", Submenu: second}, leaf("Last"),
	}}}}
	return root, second, third
}

func openCascade(t *testing.T, x, y int) (*App, *string, *ui.ContextMenuState, *ui.ContextMenuState) {
	t.Helper()
	app := newTestAppForPopupMouse(t)
	app.registerOverlayHandlers()
	t.Cleanup(app.closeContextMenu)
	ran := new(string)
	root, second, _ := cascadeFixture(ran)
	app.openContextMenuState(tea.Mouse{X: x, Y: y}, root)
	if app.windowManager.Window(string(ui.OverlayContextMenu)) == nil {
		t.Fatal("menu did not open")
	}
	return app, ran, root, second
}

// menuKey presses a key without painting a frame; the popup test app has no
// compositor.
func menuKey(app *App, code rune) {
	key := tea.KeyPressMsg{Code: code}
	if code >= ' ' && code < tea.KeyExtended {
		key.Text = string(code)
	}
	_, _ = app.Update(key)
}

func levelWindowOpen(app *App, depth int) bool {
	return app.overlayHost.IsOpen(ui.ContextMenuLevelID(depth))
}

func TestEditorMenuKeepsPrimaryActionsVisibleAtCompactSize(t *testing.T) {
	app := goToLineApp(t, 30)
	paneJourneySize(app, 80, 24)
	ed := app.EditorState.Editor
	ed.SetSelection(0, 0, 0, 4)
	r, ok := app.screenRectOf(app.editor.screen.ID())
	if !ok {
		t.Fatal("editor not mounted")
	}
	_, _ = app.Update(tea.MouseClickMsg{X: r.X + 8, Y: r.Y + 1, Button: tea.MouseRight})
	paneRequireMenuBounds(t, app)
	menu, _, _ := app.contextMenuLevel(0)
	for _, label := range []string{"Copy selection", "Cut", "Paste", "Find", "Format document", "Ask Crude"} {
		if row := menuItem(t, menu, label); row.Disabled || row.Submenu != nil || row.Action == nil {
			t.Errorf("%s is not a direct editor action", label)
		}
	}
	if _, atRoot := contextMenuItem(menu, "Go to line"); atRoot {
		t.Fatal("a secondary navigation action took another root row")
	}
	paneChooseMenuPath(t, app, false, "Find and go to", "Go to line")
	if app.TextPrompt == nil || app.TextPrompt.Title != "Go to line" || levelWindowOpen(app, 0) {
		t.Fatal("the nested action did not reach the existing line prompt")
	}
}

// Hovering a row with a submenu opens the next level beside it: its first
// row is on the hovered row, the parent does not move, and the keyboard
// stays with the parent. A row without a submenu closes the level.
func TestContextMenuSubmenuOpensBesideItsRow(t *testing.T) {
	app, _, root, second := openCascade(t, 10, 5)
	parent := app.windowManager.Window(string(ui.OverlayContextMenu))
	px, py := parent.Position()
	pw, _ := parent.Size()
	more := py + ui.ContextMenuFirstRowY(root) + 1
	_, _ = app.Update(tea.MouseMotionMsg{X: px + 2, Y: more})
	child := app.windowManager.Window(string(ui.ContextMenuLevelID(1)))
	if child == nil || app.menus.levels[0] != second {
		t.Fatal("hovering More did not open its level")
	}
	cx, cy := child.Position()
	if cx != px+pw || cy+ui.ContextMenuFirstRowY(second) != more {
		t.Fatalf("level at %d,%d; want its first row beside the More row at %d,%d", cx, cy, px+pw, more)
	}
	if x, y := parent.Position(); x != px || y != py {
		t.Fatal("opening a level moved its parent")
	}
	if app.activeContextMenuDepth() != 0 {
		t.Fatal("hovering took the keyboard into the new level")
	}
	_, _ = app.Update(tea.MouseMotionMsg{X: px + 2, Y: more + 1})
	if levelWindowOpen(app, 1) {
		t.Fatal("hovering a row without a submenu left the level open")
	}
}

func TestContextMenuPassiveSearchableSubmenu(t *testing.T) {
	app, ran, _, child := openCascade(t, 10, 5)
	child.SearchPlaceholder = "Find a document"
	child.Sections[0].Items = child.Sections[0].Items[:1]
	_, parent, body := app.contextMenuLevel(0)
	px, py := parent.Position()
	parentList, _ := body.Host().ScreenRect(ui.ContextMenuListID)
	trigger := py + parentList.Y + 1
	_, _ = app.Update(tea.MouseMotionMsg{X: px + parentList.X, Y: trigger})
	check := func() (*ui.ComponentWidget, int, int) {
		t.Helper()
		_, win, frame := app.contextMenuLevel(1)
		if frame == nil {
			t.Fatal("hover did not open the child")
		}
		x, y := win.Position()
		field, _ := frame.Host().ScreenRect(ui.ContextMenuFilterID)
		rows, _ := frame.Host().ScreenRect(ui.ContextMenuListID)
		if y+rows.Y != trigger || rows.Y != field.Y+field.H+1 || rows.H != len(child.Sections[0].Items) {
			t.Errorf("trigger at %d, child at %d: field %+v, rows %+v", trigger, y, field, rows)
		}
		if _, _, hit := ui.ContextMenuRowAt(frame, rows.X, field.Y+field.H); hit {
			t.Error("the gap targets the first action")
		}
		if _, _, ok := ui.ContextMenuSelection(frame); ok {
			t.Error("the child selected an action before the pointer entered")
		}
		return frame, x + rows.X, y + rows.Y
	}
	frame, _, _ := check()
	child.Sections[0].Items = append(child.Sections[0].Items, ui.ContextMenuItem{Label: "Next"})
	child.Build()
	ui.RefreshContextMenu(frame)
	app.fitContextMenuResults(1)
	frame, x, y := check()
	_, _ = app.Update(tea.MouseMotionMsg{X: x, Y: y})
	if row, _, ok := ui.ContextMenuSelection(frame); !ok || row.ItemIdx != 0 {
		t.Fatal("pointer did not select the first row")
	}
	menuKey(app, tea.KeyEnter)
	if *ran != "Inner" {
		t.Fatalf("Enter ran %q", *ran)
	}
}

func TestContextMenuTouchOpensNeutralSearchableSubmenu(t *testing.T) {
	app := newEditorPaintApp(t, t.TempDir())
	app.registerOverlayHandlers()
	hostOnBrowser(t, app)
	app.Update(tea.WindowSizeMsg{Width: 48, Height: 18})
	useFinger(t, app, true)
	var ran string
	root, child, _ := cascadeFixture(&ran)
	child.SearchPlaceholder = "Find a document"
	child.Sections[0].Items = child.Sections[0].Items[:1]
	app.openContextMenuState(tea.Mouse{X: 1, Y: 3, Button: tea.MouseRight}, root)
	t.Cleanup(app.closeContextMenu)
	tap := func(x, y int) {
		app.Update(tea.MouseClickMsg{X: x, Y: y, Button: tea.MouseLeft})
		app.Update(tea.MouseReleaseMsg{X: x, Y: y, Button: tea.MouseLeft})
	}
	_, parent, body := app.contextMenuLevel(0)
	if _, _, selected := ui.ContextMenuSelection(body); selected {
		t.Fatal("pointer-opened root already has a selection")
	}
	px, py := parent.Position()
	col, more := menuRowLines(t, body, px, py, "More")
	if len(more) < 2 {
		t.Fatalf("More is not a touch row: lines %v", more)
	}
	tap(col, more[len(more)-1]) // the last line of More, without any hover
	_, win, frame := app.contextMenuLevel(1)
	if frame == nil {
		t.Fatal("tap did not open More")
	}
	x, y := win.Position()
	col, inner := menuRowLines(t, frame, x, y, "Inner")
	if len(inner) < 2 {
		t.Fatalf("Inner is not a touch row: lines %v", inner)
	}
	rows, _ := frame.Host().ScreenRect(ui.ContextMenuListID)
	tap(col, y+rows.Y-1) // gap below search
	if _, _, selected := ui.ContextMenuSelection(frame); selected || ran != "" {
		t.Fatal("opening the submenu or tapping the gap chose an action")
	}
	tap(col, inner[len(inner)-1])
	if ran != "Inner" || levelWindowOpen(app, 0) {
		t.Fatalf("tap on the last line ran %q, menu still open: %v", ran, levelWindowOpen(app, 0))
	}
}

// menuRowLines is the screen column inside a menu's rows and the screen
// lines of the row labelled label: one line with a mouse, a touch row's
// lines with a finger. wx, wy is the menu window's position.
func menuRowLines(t *testing.T, frame *ui.ComponentWidget, wx, wy int, label string) (int, []int) {
	t.Helper()
	rows, _ := frame.Host().ScreenRect(ui.ContextMenuListID)
	var lines []int
	for y := rows.Y; y < rows.Y+rows.H; y++ {
		if row, _, ok := ui.ContextMenuRowAt(frame, rows.X+1, y); ok {
			if item, valid := row.Item(); valid && item.Label == label {
				lines = append(lines, wy+y)
			}
		}
	}
	if len(lines) == 0 {
		t.Fatalf("the menu has no %q row", label)
	}
	return wx + rows.X + 1, lines
}

// The keyboard walks every level: Right or Enter enters a submenu, Left and
// Esc return, and an action in the third level runs once and closes all.
func TestContextMenuKeyboardWalksTheCascade(t *testing.T) {
	app, ran, _, _ := openCascade(t, 10, 5)
	menuKey(app, tea.KeyDown) // More
	menuKey(app, tea.KeyRight)
	if !levelWindowOpen(app, 1) || app.activeContextMenuDepth() != 1 {
		t.Fatal("Right did not enter More")
	}
	menuKey(app, tea.KeyLeft)
	if levelWindowOpen(app, 1) || app.activeContextMenuDepth() != 0 || !levelWindowOpen(app, 0) {
		t.Fatal("Left did not return to the first level")
	}
	menuKey(app, tea.KeyEnter) // More is still selected
	menuKey(app, tea.KeyDown)  // Further
	menuKey(app, tea.KeyEnter)
	if !levelWindowOpen(app, 2) || app.activeContextMenuDepth() != 2 {
		t.Fatal("Enter did not enter Further")
	}
	menuKey(app, tea.KeyEscape)
	if levelWindowOpen(app, 2) || !levelWindowOpen(app, 1) || app.activeContextMenuDepth() != 1 {
		t.Fatal("Esc did not return one level")
	}
	menuKey(app, tea.KeyRight)
	menuKey(app, tea.KeyDown) // Deep two
	menuKey(app, tea.KeyEnter)
	if *ran != "Deep two" {
		t.Fatalf("ran %q", *ran)
	}
	for depth := range 3 {
		if levelWindowOpen(app, depth) {
			t.Fatalf("level %d stayed open after the action", depth)
		}
	}
}

// A search on the first level finds a row in a submenu that is not open,
// shows where it is, and runs it.
func TestContextMenuSearchRunsARowInAClosedSubmenu(t *testing.T) {
	app, ran, root, _ := openCascade(t, 10, 5)
	if !root.Searchable() {
		t.Fatal("the menu did not offer its requested search field")
	}
	for _, r := range "deep t" {
		menuKey(app, r)
	}
	_, _, cw := app.contextMenuLevel(0)
	row, _, ok := ui.ContextMenuSelection(cw)
	if item, _ := row.Item(); !ok || item.Label != "Deep two" || row.Path != "More › Further" {
		t.Fatalf("the first result is %q in %q", item.Label, row.Path)
	}
	menuKey(app, tea.KeyEnter)
	if *ran != "Deep two" || levelWindowOpen(app, 0) {
		t.Fatalf("search ran %q and left the menu open=%v", *ran, levelWindowOpen(app, 0))
	}
}

func TestContextMenuClickClearRestoresMenuSize(t *testing.T) {
	app, ran, _, _ := openCascade(t, 10, 5)
	_, fw, cw := app.contextMenuLevel(0)
	_, full := fw.Size()
	menuKey(app, 'z')
	w, filtered := fw.Size()
	cw.Host().Resize(w, filtered)
	cw.Host().Layout()
	field, _ := cw.Host().ScreenRect(ui.ContextMenuFilterID)
	x, y := fw.Position()
	app.dispatchMouseClick(tea.MouseClickMsg{X: x + field.X + field.W - 2, Y: y + field.Y, Button: tea.MouseLeft})
	if _, got := fw.Size(); got != full || filtered >= full || ui.ContextMenuQuery(cw) != "" || *ran != "" || !levelWindowOpen(app, 0) {
		t.Fatalf("menu heights %d → %d → %d, query=%q action=%q", full, filtered, got, ui.ContextMenuQuery(cw), *ran)
	}
}

// Esc first clears the search; only then does it close the menu.
func TestContextMenuEscClearsSearchFirst(t *testing.T) {
	app, _, _, _ := openCascade(t, 10, 5)
	menuKey(app, 'z')
	menuKey(app, tea.KeyEscape)
	if !levelWindowOpen(app, 0) {
		t.Fatal("Esc closed the menu instead of clearing the search")
	}
	menuKey(app, tea.KeyEscape)
	if levelWindowOpen(app, 0) {
		t.Fatal("the second Esc did not close the menu")
	}
}

// Near the right edge a level opens on the left of its parent and stays
// inside the shell.
func TestContextMenuSubmenuOpensLeftAtTheEdge(t *testing.T) {
	app := newTestAppForPopupMouse(t)
	app.registerOverlayHandlers()
	t.Cleanup(app.closeContextMenu)
	ran := new(string)
	root, _, _ := cascadeFixture(ran)
	app.openContextMenuState(tea.Mouse{X: app.width - 2, Y: 5}, root)
	parent := app.windowManager.Window(string(ui.OverlayContextMenu))
	px, py := parent.Position()
	_, _ = app.Update(tea.MouseMotionMsg{X: px + 2, Y: py + ui.ContextMenuFirstRowY(root) + 1})
	child := app.windowManager.Window(string(ui.ContextMenuLevelID(1)))
	if child == nil {
		t.Fatal("the level did not open")
	}
	cx, _ := child.Position()
	cw, _ := child.Size()
	if cx+cw != px || cx < 0 {
		t.Fatalf("level spans %d..%d; want it to end at the parent's left edge %d", cx, cx+cw, px)
	}
}

// The tab menu shows the file's language, opens the language list beside the
// row, and a choice repaints the file, is remembered, and is checked when
// the menu opens again, including after the tab is reopened.
func TestFileLanguageChoiceFromTheTabMenuIsRemembered(t *testing.T) {
	app, ws := newRealShellApp(t)
	var mu sync.Mutex
	var pending []tea.Msg
	defer installDetachedMessageSinkForTest(app, func(msg tea.Msg) {
		mu.Lock()
		pending = append(pending, msg)
		mu.Unlock()
	})()
	deliver := func() {
		asyncIOStateFor(app).detachedCommands.Wait()
		mu.Lock()
		msgs := pending
		pending = nil
		mu.Unlock()
		for _, msg := range msgs {
			_, _ = app.Update(msg)
		}
		_ = app.View()
	}
	key := ""
	// A detached command counts as done before its message reaches the
	// sink, so one deliver can miss a save. Deliver until it lands.
	awaitSaved := func(want string) string {
		t.Helper()
		deadline := time.Now().Add(10 * time.Second)
		for {
			deliver()
			got, ok := ws.LoadAppSettings().Editor.FileLanguages[key]
			if got == want && ok == (want != "") || time.Now().After(deadline) {
				return got
			}
			time.Sleep(10 * time.Millisecond)
		}
	}
	path := filepath.Join(app.ws.RootPath(), "notes.txt")
	if err := os.WriteFile(path, []byte("<p>Some text</p>\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	openEditorTabs(t, app, "notes.txt")
	ed := app.EditorState.Editor
	automatic := ed.LanguageName()

	paneOpenTabMenu(t, app, app.Win.ActiveTab().ID)
	tabMenu, _, root := app.contextMenuLevel(0)
	if _, mounted := root.Host().ScreenRect(ui.ContextMenuFilterID); mounted {
		t.Fatal("the tab menu gained a search field outside the Language submenu")
	}
	direct := make(map[string]string)
	for _, section := range tabMenu.Sections {
		for _, item := range section.Items {
			if item.Action != nil && item.Submenu == nil {
				direct[item.Label] = section.SectionLabel
			}
		}
	}
	for action, section := range map[string]string{
		"Close other tabs": "Tabs", "Close saved files": "File",
		"Split right": "Pane", "Copy path": "File",
		"Move beside a pane": "Pane", "Open in window": "Pane",
	} {
		if got := direct[action]; got != section {
			t.Errorf("%q is in %q, want a direct action in %q", action, got, section)
		}
	}
	paneChooseMenu(t, app, "Language", false)
	if !levelWindowOpen(app, 1) || app.menus.levels[0].Title != "Language" {
		t.Fatal("Language did not open the language list")
	}
	menu, child, _ := app.contextMenuLevel(1)
	if len(menu.FlatItems) < 250 {
		t.Fatal("the tab language picker does not show the bundled inventory")
	}
	_, beforeHeight := child.Size()
	for _, r := range "html" {
		paneJourneyKey(app, r, 0)
	}
	if _, height := child.Size(); height >= beforeHeight {
		t.Fatal("the filtered language list kept the height of the full inventory")
	}
	paneJourneyKey(app, tea.KeyEnter, 0)
	if levelWindowOpen(app, 0) {
		t.Fatal("choosing a language left the menu open")
	}
	if ed.LanguageName() != "HTML" {
		t.Fatalf("the editor shows %q after the HTML choice", ed.LanguageName())
	}
	if !strings.Contains(frameText(app), "HTML") {
		t.Fatal("the status bar does not show the chosen language")
	}
	key = setting.FileLanguageKey(path)
	if got := awaitSaved("html"); got != "html" {
		t.Fatalf("saved choice %q", got)
	}

	app.closeEditorTab()
	_ = app.View()
	openEditorTabs(t, app, "notes.txt")
	reopened := app.EditorState.Editor
	if reopened.LanguageName() != "HTML" {
		t.Fatalf("a reopened file shows %q", reopened.LanguageName())
	}
	checked := ""
	picker := app.fileLanguageMenu(reopened)
	picker.Build()
	for _, section := range picker.Sections {
		for _, item := range section.Items {
			if item.Checked {
				checked += item.Label
			}
		}
	}
	if checked != "HTML" {
		t.Fatalf("the language list checks %q", checked)
	}

	// A later choice must win even while the first save awaits publication.
	app.setFileLanguage(reopened, "go")
	app.setFileLanguage(reopened, "python")
	deliver()
	if reopened.LanguageName() != "Python" {
		t.Fatal("an older save replaced the current choice")
	}
	if got := awaitSaved("python"); got != "python" {
		t.Fatalf("rapid choices persisted %q instead of the last choice", got)
	}

	app.setFileLanguage(reopened, "")
	awaitSaved("")
	if _, ok := ws.LoadAppSettings().Editor.FileLanguages[key]; ok || reopened.LanguageName() != automatic {
		t.Fatalf("Automatic kept the choice: %q", reopened.LanguageName())
	}
}

// A searchable sheet stands on the bottom edge of a phone. It stays there
// when its rows arrive later and while the person types in its search bar.
func TestPhoneMenuSheetKeepsItsPlace(t *testing.T) {
	app := newEditorPaintApp(t, t.TempDir())
	app.registerOverlayHandlers()
	hostOnBrowser(t, app)
	app.Update(tea.WindowSizeMsg{Width: 45, Height: 40})
	useFinger(t, app, true)
	menu := &ui.ContextMenuState{Title: "Model", SearchPlaceholder: "Find a model…", Sections: []ui.ContextMenuSection{
		{Searchable: true, Items: []ui.ContextMenuItem{{Label: "Loading…", Disabled: true}}},
	}}
	app.openContextMenuState(tea.Mouse{X: 1, Y: 3, Button: tea.MouseRight}, menu)
	t.Cleanup(app.closeContextMenu)
	place := func() (top, height int) {
		t.Helper()
		_, win, _ := app.contextMenuLevel(0)
		x, y := win.Position()
		w, h := win.Size()
		if x != 0 || w != app.width || y+h != app.height {
			t.Fatalf("the sheet is at %d,%d with %dx%d on a %dx%d phone", x, y, w, h, app.width, app.height)
		}
		return y, h
	}
	place()

	menu.Sections[0].Items = nil
	for i := range 6 {
		menu.Sections[0].Items = append(menu.Sections[0].Items, ui.ContextMenuItem{Label: fmt.Sprint("choice ", i)})
	}
	_, _, frame := app.contextMenuLevel(0)
	menu.Build()
	ui.RefreshContextMenu(frame)
	app.fitContextMenuResults(0)
	top, height := place()

	bar, _ := frame.Host().ScreenRect(ui.ContextMenuFilterID)
	if bar.H != ui.PhoneTargetRows {
		t.Fatalf("the search bar has %d rows", bar.H)
	}
	frame.Focus(ui.ContextMenuFilterID)
	typeText(app, "choice 4")
	if rows := ui.ContextMenuList(frame).Items(); len(rows) != 1 || rows[0].Label != "choice 4" {
		t.Fatalf("the search did not narrow the rows: %+v", rows)
	}
	if y, h := place(); y != top || h != height {
		t.Fatalf("typing moved the sheet from %d (%d rows) to %d (%d rows)", top, height, y, h)
	}
}
