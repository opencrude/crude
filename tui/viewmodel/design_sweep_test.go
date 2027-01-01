package viewmodel

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"

	"crude/tui/cell"
	"crude/tui/fileicons"
	"crude/tui/screens/gitpanel"
	settingsui "crude/tui/screens/settingspages"
	"crude/tui/theme"
	"crude/tui/ui"
	"crude/tui/wm"
	"crude/types/conversation"
)

// The sweep opens what a person can open from the command palette and in
// Settings, and reads the painted cells for the defects that the eye finds
// first: an icon that touches its word, text at the edge of a window, a block
// with the fill of another surface, ink that does not show, a button with
// brackets and list or table headings out of line with their rows. A find belongs to
// a shared control: correct it there.
//
// CRUDE_DESIGN_SWEEP names a folder. The sweep then paints all themes, writes
// each screen there as text and lists mixed menu icons and cut words, worth a
// look and no defect in themselves.

// sweepSkip are commands that leave the machine, wait for it or end the app.
var sweepSkip = []string{
	"app.quit", "app.toggleTheme", "terminal.new", "voice.talk", "voice.dictate", "voice.read", "voice.stop", "voice.choose",
	"update.check", "update.restart", "remote.pair", "lsp.restart", "git.lfs.install", "git.lfs.pull", "notifications.test",
	"diagnostics.report", "history.snapshot", "edit.formatProject", "file.new",
}

type sweepFind struct{ where, rule, text string }

func TestEveryScreenKeepsTheDesign(t *testing.T) {
	folder := os.Getenv("CRUDE_DESIGN_SWEEP")
	report := folder != ""
	presets := []string{"dark", "light"}
	if report {
		presets = theme.AllPresetNames
	}
	found := map[sweepFind][]string{}
	for _, preset := range presets {
		for _, size := range [][2]int{{150, 42}, {92, 28}, {60, 22}, {45, 80}} {
			for _, find := range sweepShell(t, preset, size[0], size[1], folder) {
				key := sweepFind{rule: find.rule, text: find.text}
				if at := find.where; !slices.Contains(found[key], at) {
					found[key] = append(found[key], at)
				}
			}
		}
	}
	lines := make([]string, 0, len(found))
	for find, places := range found {
		if !report && len(places) > 3 {
			places = append(places[:3:3], fmt.Sprintf("%d more", len(places)-3))
		}
		lines = append(lines, fmt.Sprintf("%s: %q in %s", find.rule, find.text, strings.Join(places, ", ")))
	}
	slices.Sort(lines)
	if report {
		if err := os.WriteFile(filepath.Join(folder, "finds.txt"), []byte(strings.Join(lines, "\n")), 0o600); err != nil {
			t.Fatal(err)
		}
		return
	}
	if len(lines) > 0 {
		t.Errorf("%d defects:\n%s", len(lines), strings.Join(lines, "\n"))
	}
}

func sweepShell(t *testing.T, preset string, width, height int, folder string) []sweepFind {
	t.Helper()
	app, _ := newRealShellApp(t)
	for name, text := range map[string]string{
		"README.md": "# Title\n\nSome text with `code`.\n\n- one\n- two\n", "notes.txt": "one\ntwo\n",
		"drawing.svg": `<svg xmlns="http://www.w3.org/2000/svg" width="20" height="10"><rect width="20" height="10"/></svg>`,
	} {
		if err := os.WriteFile(filepath.Join(app.ws.RootPath(), name), []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	runGitFixture(t, app.ws.RootPath(), "init", "-b", "main")
	runGitFixture(t, app.ws.RootPath(), "add", ".")
	runGitFixture(t, app.ws.RootPath(), "commit", "-m", "Add the first files")
	if err := os.WriteFile(filepath.Join(app.ws.RootPath(), "notes.txt"), []byte("one\nchanged\nthree\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	settings := wsOf(app).LoadAppSettings()
	settings.UI.ShowIcons, settings.UI.UseNerdFont, settings.Theme.Preset = new(true), new(true), preset
	if err := wsOf(app).SaveAppSettings(settings); err != nil {
		t.Fatal(err)
	}
	app.ApplyThemePreset(preset)
	app.Update(tea.WindowSizeMsg{Width: width, Height: height})
	if width == 45 && height == 80 {
		useFinger(t, app, true)
		if !app.phoneChrome() {
			t.Fatal("phone sweep did not enter touch mode")
		}
	}
	var out []sweepFind
	seen := map[string]bool{} // windows and lists that were tried already
	look := func(where string) {
		app.forceFrame()
		_ = app.View()
		at := fmt.Sprintf("%s (%s %dx%d)", where, preset, width, height)
		out = append(out, sweepCells(app, at, folder != "")...)
		for _, find := range append(sweepKeys(t, app, seen), sweepChecks(t, app, seen)...) {
			find.where = at
			out = append(out, find)
		}
		if folder != "" {
			name := strings.NewReplacer(" ", "-", "(", "", ")", "").Replace(at)
			if err := os.WriteFile(filepath.Join(folder, name+".txt"), []byte(sweepText(app)), 0o600); err != nil {
				t.Fatal(err)
			}
		}
	}
	open := func() bool {
		return app.overlayHost.IsOpen(ui.OverlayContextMenu) || len(shownWindows(app)) > 0
	}
	closeAll := func(after string) {
		if app.details.open {
			app.closeDetails() // a panel at the side, not a window over the page
		}
		for range 6 {
			if !open() {
				return
			}
			_, command := app.Update(tea.KeyPressMsg{Code: tea.KeyEsc})
			runAppCommand(t, app, command)
			_ = app.View()
		}
		if windows := shownWindows(app); len(windows) > 0 {
			id := windows[len(windows)-1].ID
			if group, pane := paneGroupFromOverlay(ui.OverlayID(id)); pane {
				app.dockPaneWindow(group) // it stays until the person closes it
				return
			}
			out = append(out, sweepFind{after, "a window that Esc does not close", id})
			app.windowManager.RemoveWindow(id)
		}
	}
	// probe opens the menu of what is on the screen, all over the screen. A menu
	// belongs to the place that the person pressed.
	probe := func(where string) {
		for y := 1; y < height; y += 4 {
			for x := 2; x < width; x += 9 {
				for _, msg := range []tea.Msg{tea.MouseClickMsg{X: x, Y: y, Button: tea.MouseRight}, tea.MouseReleaseMsg{X: x, Y: y, Button: tea.MouseRight}} {
					_, command := app.Update(msg)
					runAppCommand(t, app, command)
				}
				if !open() {
					continue
				}
				_ = app.View()
				place := fmt.Sprintf("%s, menu at %d,%d", where, x, y)
				look(place)
				if windows := shownWindows(app); len(windows) > 0 {
					fw := windows[len(windows)-1]
					fx, fy := fw.Position()
					fw2, fh := fw.Size()
					if _, frame := phoneSheetFrame(fw); frame != nil && frame.IsSheet() {
						if fy+fh != height {
							out = append(out, sweepFind{fmt.Sprintf("%s (%s %dx%d)", place, preset, width, height), "a sheet away from the bottom", fw.ID})
						}
					} else if dx, dy := max(fx-x, x-fx-fw2, 0), max(fy-y, y-fy-fh, 0); dx > 4 || dy > 2 {
						out = append(out, sweepFind{fmt.Sprintf("%s (%s %dx%d)", place, preset, width, height), "a menu far from its place", fmt.Sprintf("%s: %d columns, %d rows", fw.ID, dx, dy)})
					}
				}
				closeAll(place)
			}
		}
	}
	// Inspect real prompts, then leave without saving a trust choice,
	// deleting a file or approving an action. A missing prompt is not a pass.
	checkScreen := func(name, want string) {
		t.Helper()
		look(name)
		if text := sweepText(app); !strings.Contains(text, want) {
			t.Fatalf("%s %dx%d: %s did not show %q:\n%s", preset, width, height, name, want, text)
		}
	}
	look("start")
	app.showWorkspaceTrustPrompt(true)
	checkScreen("trust prompt", "Trust this folder?")
	closeAll("trust prompt")
	app.startDeleteInTree(filepath.Join(app.ws.RootPath(), "notes.txt"))
	checkScreen("delete prompt", `Delete "notes.txt"?`)
	closeAll("delete prompt")
	probe("start")
	paths := openEditorTabs(t, app, "main.go", "README.md")
	app.showDirtyClosePrompt(paths[1])
	checkScreen("save prompt", "Save the changes to")
	closeAll("save prompt")
	_, cmd := app.toggleCommandPalette()
	runAppCommand(t, app, cmd)
	checkScreen("command palette", "Search commands")
	closeAll("command palette")
	readGitSnapshotNow(t, app)
	look("editor")
	probe("editor")
	for _, action := range app.actionRegistry.All() {
		id := string(action.ID)
		if slices.Contains(sweepSkip, id) || action.DisplayOnly || action.Contextual {
			continue
		}
		runAppCommand(t, app, app.executePaletteCommand(id))
		if app.Quit {
			t.Fatalf("%s ended the app: add it to sweepSkip", id)
		}
		look(id)
		closeAll(id)
	}
	runAppCommand(t, app, app.openGitPanel(gitpanel.ModeChanges))
	readGitSnapshotNow(t, app)
	look("git changes")
	probe("git changes")
	runAppCommand(t, app, app.openGitPanel(gitpanel.ModeHistory))
	look("git history")
	probe("git history")
	runAppCommand(t, app, app.openGitPanel(gitpanel.ModeBranches))
	look("git branches")
	app.terminals.dock.ClosePanel()
	runAppCommand(t, app, app.executePaletteCommand("agent.newSession"))
	for i, text := range []string{"Please **check** the parser.", "It reads `main.go`:\n\n```go\npackage main\n```\n\n| File | State |\n|---|---|\n| main.go | Ready |\n\n- one\n- two\n\n1. first\n2. second"} {
		role := conversation.RoleUser
		if i == 1 {
			role = conversation.RoleAssistant
		}
		app.appendActiveMessage(conversation.ChatMessage{Role: role, Content: text, Time: time.Unix(100+int64(i), 0)})
	}
	look("chat")
	probe("chat")
	owner := app.activeAgentTabID()
	const question = "Allow edits to notes.txt?"
	app.handleAgentEvent(AgentEventMsg{AgentID: owner, Type: "blocking", Data: map[string]string{
		"block_id": "sweep-edit", "operation": "Update", "tool": "apply_patch", "target": "notes.txt",
		"question": question, "reason": "Correct the spelling in the notes.",
	}})
	letPromptAppear(app)
	checkScreen("permission prompt", question)
	app.dismissAgentPromptBlock(owner, "sweep-edit")
	for _, page := range settingsui.AllPages() {
		app.openSettingsPage(page, "")
		app.Update(tea.WindowSizeMsg{Width: width, Height: height})
		look("settings " + string(page))
	}
	return out
}

var cutWord = regexp.MustCompile(`\S+(?: \S+)?…`)
var bracketButton = regexp.MustCompile(`\[ [A-Z][^\]]* \]`)

func sweepCells(app *App, where string, report bool) []sweepFind {
	buf, tokens := app.compositor.CurrentBuffer(), app.rootHost.Tokens()
	var out []sweepFind
	add := func(rule, text string) { out = append(out, sweepFind{where, rule, strings.TrimSpace(text)}) }
	at := func(x, y int) cell.Cell { return buf.Get(x, y) }
	blank := func(c cell.Cell) bool { return c.Char == 0 || c.Char == ' ' || c.Char == '\u00a0' }
	icon := func(c cell.Cell) bool {
		return ui.IsIcon(string(c.Char)) && (c.Char < 0xe0a0 || c.Char > 0xe0d7) // no round ends
	}
	around := func(x, y int) string {
		var b strings.Builder
		for i := x; i < min(buf.Width(), x+16); i++ {
			if c := at(i, y); c.Width > 0 {
				b.WriteString(contentOf(c))
			}
		}
		return b.String()
	}
	// The scrim deliberately dims the page behind the sheet or drawer.
	// Judge the ink in the window, not the shaded content behind it.
	windows := shownWindows(app)
	foreground := ui.Rect{W: buf.Width(), H: buf.Height()}
	for _, fw := range windows {
		if _, frame := phoneSheetFrame(fw); fw == app.drawer.window || frame != nil && frame.IsSheet() {
			foreground.X, foreground.Y = fw.Position()
			foreground.W, foreground.H = fw.Size()
		}
	}
	for y := range buf.Height() {
		var row strings.Builder
		for x := range buf.Width() {
			c := at(x, y)
			if c.Width > 0 {
				row.WriteString(contentOf(c))
			}
			if icon(c) && x+2 < buf.Width() {
				switch next := at(x+1, y); {
				case !blank(next) && !icon(next) && isWordStart(next.Char):
					add("an icon touches its word", around(x, y))
				case blank(next) && fileicons.IsWide(string(c.Char)) && !blank(at(x+2, y)) && !icon(at(x+2, y)) && isWordStart(at(x+2, y).Char) && !sweepTab(app, x, y):
					add("a wide icon has one column", around(x, y))
				}
			}
			if foreground.Contains(x, y) && !blank(c) && (isWordStart(c.Char) || icon(c)) && !c.FG.IsDefault() && !c.BG.IsDefault() && cell.ContrastRatio(c.FG, c.BG) < 1.9 {
				if !sweepTabFade(app, x, y) {
					add("ink that hardly shows", around(x, y))
				}
			}
		}
		if text := bracketButton.FindString(row.String()); text != "" && !tokens.Lines() {
			add("a button with brackets", text)
		}
		if report && strings.Contains(row.String(), "…") {
			for _, part := range cutWord.FindAllString(row.String(), -1) {
				add("cut", part)
			}
		}
	}
	page, window := tokens.Color(ui.ColorBg), tokens.Color(ui.ColorPopupBg)
	host, ox, oy := app.rootHost, 0, 0
	if len(windows) > 0 {
		top := windows[len(windows)-1]
		host = windowContentHost(top)
		ox, oy = top.Position()
	}
	if host != nil {
		// Compare what was painted, not the insets used to lay out the list.
		column := func(r ui.Rect, row int) int {
			y := oy + r.Y + row
			if y < 0 || y >= buf.Height() {
				return -1
			}
			for x := max(0, ox+r.X); x < min(buf.Width(), ox+r.X+r.W); x++ {
				c := at(x, y)
				if c.Width > 0 && !blank(c) && (c.Char < 0xe0a0 || c.Char > 0xe0d7) {
					return x
				}
			}
			return -1
		}
		sweepCollections(host, column, add, report)
	}
	if len(windows) > 0 {
		fw := windows[len(windows)-1] // the others are behind it
		x, y := fw.Position()
		w, h := fw.Size()
		if frame, ok := fw.Content.(interface{ Frame() *ui.WindowFrame }); ok && frame.Frame() != nil {
			// On a sheet the whole corner closes, and the mark is in its second row.
			if button := frame.Frame().CloseBounds(); !button.Empty() {
				closed := false
				for cell := range button.W * button.H {
					closed = closed || !blank(at(x+button.X+cell%button.W, y+button.Y+cell/button.W))
				}
				if !closed {
					add("a window without its close button", fw.ID)
				}
			}
		}
		wrong, total := 0, 0
		for row := y + 1; row < min(buf.Height(), y+h-1); row++ {
			for _, edge := range []int{x + 1, x + w - 2} {
				if edge < 0 || edge >= buf.Width() {
					continue
				}
				if c := at(edge, row); !blank(c) && isWordStart(c.Char) {
					add("text at the edge of a window", fw.ID+": "+around(edge, row))
				}
			}
			for col := max(0, x+1); col < min(buf.Width(), x+w-1); col++ {
				total++
				if at(col, row).BG.Equal(page) {
					wrong++
				}
			}
		}
		// A phone shows a window as a page. Elsewhere no cell of a window has
		// the fill of the page, also not in a panel or an editor in a window.
		if !page.Equal(window) && total > 0 && (wrong*5 > total || wrong > 0 && !app.phoneChrome()) {
			add("a block of another fill", fmt.Sprintf("%s: %d%%", fw.ID, wrong*100/total))
		}
	}
	return out
}

// A phone tab strip fades at the screen edges to show that it scrolls.
// A label can extend into the margin, outside the strip's hit rectangle.
func sweepTabFade(app *App, x, y int) bool {
	const fade = 5 // ui.Tabs.showPhoneRow
	if !app.phoneChrome() || min(x, app.width-1-x) >= fade {
		return false
	}
	host := app.rootHost
	id := host.HitTest(max(ui.PhoneMargin, min(app.width-1-ui.PhoneMargin, x)), y)
	_, tabs := host.Component(id).(*ui.Tabs)
	return tabs
}

// sweepTab reports a tab at x,y. Its icon stands one column from its name, so
// that a tab reads as one piece.
func sweepTab(app *App, x, y int) bool {
	host, id := app.rootHost, app.rootHost.HitTest(x, y)
	if windows := shownWindows(app); len(windows) > 0 {
		fw := windows[len(windows)-1]
		if frame, ok := fw.Content.(*ui.WindowFrameWidget); ok && fw.ContainsPoint(x, y) {
			left, top := fw.Position()
			host = frame.Host()
			id = host.HitTest(x-left, y-top)
		}
	}
	_, tabs := host.Component(id).(*ui.Tabs)
	return tabs
}

// Headings follow the first group: the icon column if every row starts
// with an icon, otherwise the label column. Marks in a later group do
// not move the headings. Measure the painted cells, not the list insets.
func sweepCollections(host *ui.Host, column func(ui.Rect, int) int, add func(string, string), report bool) {
	var visit func(ui.Component)
	visit = func(c ui.Component) {
		if c == nil {
			return
		}
		if parent, ok := c.(ui.Parent); ok {
			for _, child := range parent.Children() {
				visit(child)
			}
		}
		if table, ok := c.(*ui.Table); ok {
			if r, visible := host.ScreenRect(table.ID()); visible && !r.Empty() {
				sweepTableColumns(table, r, column, add)
			}
			return
		}
		list, ok := c.(*ui.List)
		if !ok {
			return
		}
		r, ok := host.ScreenRect(list.ID())
		if !ok || r.Empty() {
			return
		}
		if report {
			sweepMenuIcons(list, host.Tokens(), add)
		}
		start := -1
		firstGroup := true
		type heading struct {
			text string
			x    int
		}
		var headings []heading
		for row := range r.H {
			item, ok := list.ItemAtRow(row)
			if start >= 0 && (item.Separator || item.Header) {
				firstGroup = false
			}
			if !ok || item.Separator || item.Spacer || item.Label == "" || (!firstGroup && !item.Header) {
				continue
			}
			x := column(r, row)
			if x < 0 {
				continue
			}
			if item.Header {
				headings = append(headings, heading{item.Label, x})
			} else {
				start = max(start, x)
			}
		}
		for _, head := range headings {
			if start >= 0 && head.x != start {
				add("a list heading is out of line", fmt.Sprintf("%s: %s at column %d, rows at %d", list.ID(), head.text, head.x+1, start+1))
			}
		}
	}
	visit(host.Root())
}

// Limit the scan to each cell, but compare the first painted ink rather
// than the layout's common origin. Cards have no table headings.
func sweepTableColumns(table *ui.Table, r ui.Rect, column func(ui.Rect, int) int, add func(string, string)) {
	if _, ok := table.ItemAtRow(0); ok {
		return
	}
	top := table.Scroll().Offset()
	for i, col := range table.Columns() {
		if col.Align != ui.TableAlignLeft || col.Label == "" {
			continue
		}
		cell, ok := table.CellBounds(top, i)
		if !ok || cell.Y != 1 {
			continue
		}
		area := ui.Rect{X: r.X + cell.X, Y: r.Y, W: cell.W, H: r.H}
		head := column(area, 0)
		if head < 0 {
			continue
		}
		for y := 1; y < r.H; y++ {
			row, ok := table.ItemAtRow(y)
			if !ok || i >= len(row.Cells) || row.Cells[i].Text == "" {
				continue
			}
			if x := column(area, y); x >= 0 && x != head {
				add("a table heading is out of line", fmt.Sprintf("%s: %s at column %d, %s at %d", table.ID(), col.Label, head+1, row.Cells[i].Text, x+1))
				break
			}
		}
	}
}

// A check on the right is not a leading icon. Keep groups independent even
// when a sheet has no separator or a search lists several submenu levels.
func sweepMenuIcons(list *ui.List, tokens *ui.TokenSet, add func(string, string)) {
	type group struct {
		menu  *ui.ContextMenuState
		index int
	}
	type sample struct{ with, without string }
	seen := map[group]sample{}
	for _, row := range list.Items() {
		p, ok := row.Payload.(ui.ContextMenuPayload)
		if !ok {
			continue
		}
		item, ok := p.Item()
		if !ok {
			continue
		}
		key := group{p.Menu, p.SectionIdx}
		pair := seen[key]
		if pair.with != "" && pair.without != "" {
			continue
		}
		if item.Mark != "" || tokens.FileIconWidth(item.FilePath) > 0 {
			pair.with = item.Label
		} else {
			pair.without = item.Label
		}
		seen[key] = pair
		if pair.with != "" && pair.without != "" {
			section := p.Menu.Sections[p.SectionIdx].SectionLabel
			if section != "" {
				section += ": "
			}
			add("mixed menu icons", fmt.Sprintf("%sicon on %s, none on %s", section, pair.with, pair.without))
		}
	}
}

func shownWindows(app *App) []*wm.FloatingWindow {
	var out []*wm.FloatingWindow
	for _, fw := range app.windowManager.StackedWindows() {
		// The snackbar is a timed notice, not an Esc target or a window.
		if fw.ID == string(ui.OverlaySnackbar) {
			continue
		}
		if w, h := fw.Size(); fw.Visible() && w >= 6 && h >= 3 {
			out = append(out, fw)
		}
	}
	return out
}

func sweepText(app *App) string {
	buf := app.compositor.CurrentBuffer()
	var b strings.Builder
	for y := range buf.Height() {
		var row strings.Builder
		for x := range buf.Width() {
			if c := buf.Get(x, y); c.Width > 0 {
				row.WriteString(contentOf(c))
			}
		}
		b.WriteString(strings.TrimRight(row.String(), " ") + "\n")
	}
	return b.String()
}

func contentOf(c cell.Cell) string {
	switch {
	case c.Content != "":
		return c.Content
	case c.Char == 0:
		return " "
	}
	return string(c.Char)
}

func isWordStart(r rune) bool {
	return r >= '0' && r <= '9' || r >= 'A' && r <= 'Z' || r >= 'a' && r <= 'z'
}
