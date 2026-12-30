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
// with the fill of another surface, ink that does not show and a button with
// brackets. A find belongs to a shared control: correct it there.
//
// CRUDE_DESIGN_SWEEP names a folder. The sweep then paints all themes, writes
// each screen there as text and lists the words that are cut, which are worth a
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
		for _, size := range [][2]int{{150, 42}, {92, 28}} {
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
		if len(places) > 3 {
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
	var out []sweepFind
	look := func(where string) {
		app.forceFrame()
		_ = app.View()
		at := fmt.Sprintf("%s (%s %dx%d)", where, preset, width, height)
		out = append(out, sweepCells(app, at, folder != "")...)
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
					if dx, dy := max(fx-x, x-fx-fw2, 0), max(fy-y, y-fy-fh, 0); dx > 4 || dy > 2 {
						out = append(out, sweepFind{fmt.Sprintf("%s (%s %dx%d)", place, preset, width, height), "a menu far from its place", fmt.Sprintf("%s: %d columns, %d rows", fw.ID, dx, dy)})
					}
				}
				closeAll(place)
			}
		}
	}
	look("start")
	probe("start")
	openEditorTabs(t, app, "main.go", "README.md")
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
	for _, page := range settingsui.AllPages() {
		app.openSettingsPage(page, "")
		app.Update(tea.WindowSizeMsg{Width: width, Height: height})
		look("settings " + string(page))
	}
	return out
}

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
				case blank(next) && fileicons.IsWide(string(c.Char)) && !blank(at(x+2, y)) && !icon(at(x+2, y)) && isWordStart(at(x+2, y).Char):
					add("a wide icon has one column", around(x, y))
				}
			}
			if !blank(c) && (isWordStart(c.Char) || icon(c)) && !c.FG.IsDefault() && !c.BG.IsDefault() && cell.ContrastRatio(c.FG, c.BG) < 1.9 {
				add("ink that hardly shows", around(x, y))
			}
		}
		if text := bracketButton.FindString(row.String()); text != "" && !tokens.Lines() {
			add("a button with brackets", text)
		}
		if report && strings.Contains(row.String(), "…") {
			for _, part := range regexp.MustCompile(`\S+(?: \S+)?…`).FindAllString(row.String(), -1) {
				add("cut", part)
			}
		}
	}
	page, window := tokens.Color(ui.ColorBg), tokens.Color(ui.ColorPopupBg)
	windows := shownWindows(app)
	if len(windows) > 0 {
		fw := windows[len(windows)-1] // the others are behind it
		x, y := fw.Position()
		w, h := fw.Size()
		if frame, ok := fw.Content.(interface{ Frame() *ui.WindowFrame }); ok && frame.Frame() != nil {
			chrome := frame.Frame().TitleChrome()
			if chrome.CloseW > 0 {
				closed := false
				for col := range chrome.CloseW {
					closed = closed || !blank(at(x+chrome.CloseX+col, y+chrome.Row))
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
		if group, pane := paneGroupFromOverlay(ui.OverlayID(fw.ID)); pane && !app.isSettingsWindow(group) {
			return out // an editor in a window has the fill of the page
		}
		if !page.Equal(window) && total > 0 && wrong*5 > total {
			add("a block of another fill", fmt.Sprintf("%s: %d%%", fw.ID, wrong*100/total))
		}
	}
	return out
}

func shownWindows(app *App) []*wm.FloatingWindow {
	var out []*wm.FloatingWindow
	for _, fw := range app.windowManager.StackedWindows() {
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
