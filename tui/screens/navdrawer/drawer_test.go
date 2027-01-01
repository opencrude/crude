package navdrawer

import (
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"

	"crude/tui/surface"
	"crude/tui/theme"
	"crude/tui/ui"
)

func drawerProjection(touch bool) Projection {
	return Projection{
		Title: "crude", Subtitle: "main",
		Sections: []Section{
			{Title: "Places", Items: []Item{{ID: "files", Label: "Files", Active: true}, {ID: "agents", Label: "Agents", Badge: "2"}, {ID: "remotes", Label: "Remotes"}}},
			{Title: "Tools", Items: []Item{{ID: "terminal", Label: "Terminal", Badge: "3"}, {ID: "git", Label: "Git"}, {ID: "stop", Label: "Stop agent", Danger: true}}},
		},
		Header: Item{ID: "switch", Label: "Switch workspace"},
		Pinned: []Item{{ID: "settings", Label: "Settings"}},
		Touch:  touch,
	}
}

func paintDrawer(t *testing.T, p Projection, w, h int) (*Screen, *ui.Host, []string) {
	t.Helper()
	th := theme.DefaultDark()
	if p.Touch {
		th.Shapes = theme.ShapeCells
	}
	screen := New(th)
	screen.SetProjection(p)
	host := ui.NewHost(th, screen)
	host.Resize(w, h)
	return screen, host, repaint(host, w, h)
}

func repaint(host *ui.Host, w, h int) []string {
	buf := surface.NewCellBuffer(w, h)
	host.Paint(buf)
	rows := make([]string, h)
	for y := range h {
		var b strings.Builder
		for x := range w {
			if c := buf.Get(x, y); c.Char != 0 {
				b.WriteRune(c.Char)
			} else {
				b.WriteRune(' ')
			}
		}
		rows[y] = b.String()
	}
	return rows
}

func rowOf(rows []string, label string) int {
	for y, row := range rows {
		if strings.Contains(row, label) {
			return y
		}
	}
	return -1
}

// choose presses a cell and returns the row the drawer reports.
func choose(host *ui.Host, x, y int) ActionMsg {
	res := host.Handle(tea.MouseClickMsg{X: x, Y: y, Button: tea.MouseLeft})
	if res.Cmd == nil {
		return ActionMsg{}
	}
	msg, _ := res.Cmd().(ActionMsg)
	return msg
}

// A finger always gets rows of one touch target: every line of a row is part
// of its press area. The sections have names and Settings stays pinned at the
// bottom.
func TestTouchDrawerRowsAreOneTouchTargetTall(t *testing.T) {
	const height = 36
	_, host, rows := paintDrawer(t, drawerProjection(true), 30, height)
	// The name and its branch are one thing, half a row apart (ui.LeadTitle).
	if !strings.Contains(rows[1], "\U0010F118crude") || !strings.Contains(rows[2], "\U0010F218main") || strings.TrimSpace(rows[3]) != "" {
		t.Fatalf("drawer header: %q", rows[:6])
	}
	if places, tools := rowOf(rows, "Places"), rowOf(rows, "Tools"); places < 0 || tools < places || rowOf(rows, "Terminal") < tools {
		t.Fatalf("sections are not named:\n%s", strings.Join(rows, "\n"))
	}
	files, agents := rowOf(rows, "Files"), rowOf(rows, "Agents")
	if files < 0 || agents-files != ui.PhoneTargetRows {
		t.Fatalf("touch rows are not one touch target: Files at %d, Agents at %d\n%s", files, agents, strings.Join(rows, "\n"))
	}
	if !strings.Contains(rows[agents], "2") || !strings.Contains(rows[rowOf(rows, "Terminal")], "3") {
		t.Fatalf("badges missing:\n%s", strings.Join(rows, "\n"))
	}
	for _, y := range []int{agents - 1, agents, agents + 1} {
		if got := choose(host, 10, y); got.ID != "agents" || got.Close {
			t.Fatalf("press on line %d of Agents chose %+v", y, got)
		}
	}
	if settings := rowOf(rows, "Settings"); settings != height-2 {
		t.Fatalf("Settings is not pinned at the bottom: row %d\n%s", settings, strings.Join(rows, "\n"))
	}
	if got := choose(host, 3, rowOf(rows, "Settings")); got.ID != "settings" {
		t.Fatalf("Settings press chose %+v", got)
	}
	// The workspace name is a control over all its lines.
	for _, y := range []int{0, 1, 2} {
		if got := choose(host, 6, y); got.ID != "switch" {
			t.Fatalf("press on header line %d chose %+v", y, got)
		}
	}
}

// Rows never shrink to fit: a shorter sheet scrolls, one row for each row of
// the finger, and keeps the pinned rows in place.
func TestTouchDrawerScrollsWithTheFinger(t *testing.T) {
	screen, host, rows := paintDrawer(t, drawerProjection(true), 30, 24)
	if files, agents := rowOf(rows, "Files"), rowOf(rows, "Agents"); agents-files != ui.PhoneTargetRows {
		t.Fatalf("rows shrank on a short sheet:\n%s", strings.Join(rows, "\n"))
	}
	host.SetCoarsePointer(true)
	before := rowOf(rows, "Remotes")
	host.Handle(tea.MouseWheelMsg{X: 5, Y: 10, Button: tea.MouseWheelDown})
	host.Handle(tea.MouseWheelMsg{X: 5, Y: 10, Button: tea.MouseWheelDown})
	rows = repaint(host, 30, 24)
	if got := rowOf(rows, "Remotes"); got != before-2 || rowOf(rows, "Settings") != 22 {
		t.Fatalf("two rows of the finger moved Remotes from %d to %d:\n%s", before, got, strings.Join(rows, "\n"))
	}
	for range 40 {
		host.Handle(tea.MouseWheelMsg{X: 5, Y: 10, Button: tea.MouseWheelDown})
	}
	rows = repaint(host, 30, 24)
	stop := rowOf(rows, "Stop agent")
	if stop < 0 || choose(host, 10, stop).ID != "stop" {
		t.Fatalf("the last row is out of reach:\n%s", strings.Join(rows, "\n"))
	}
	// Too short for a list beside pinned rows: they join the list.
	host.Resize(30, 14)
	repaint(host, 30, 14)
	screen.Select("settings")
	host.MarkLayout() // the shell lays out after it moves the row cursor
	rows = repaint(host, 30, 14)
	settings := rowOf(rows, "Settings")
	if settings < 0 || choose(host, 10, settings).ID != "settings" {
		t.Fatalf("Settings is out of reach on a very short sheet:\n%s", strings.Join(rows, "\n"))
	}
}

// An open file has a close control at the end of its row. It is a touch
// target of its own and never opens the file.
func TestTouchDrawerClosesAnOpenFile(t *testing.T) {
	p := drawerProjection(true)
	p.Sections[0].Items[0].Closable = true
	p.Sections[0].Items[0].Badge = "●"
	_, host, rows := paintDrawer(t, p, 36, 40)
	files := rowOf(rows, "Files")
	if !strings.Contains(rows[files], "●") {
		t.Fatalf("the unsaved mark is missing: %q", rows[files])
	}
	for y := files - 1; y <= files+1; y++ {
		if got := choose(host, 35, y); got.ID != "files" || !got.Close {
			t.Fatalf("the end of line %d chose %+v", y, got)
		}
		if got := choose(host, 20, y); got.ID != "files" || got.Close {
			t.Fatalf("the middle of line %d chose %+v", y, got)
		}
	}
}

// A drawer for a mouse has one-line rows and scrolls a short sheet; the
// pinned row stays put. The keyboard moves a row cursor and Esc asks to
// close.
func TestShortDrawerScrollsAndTakesKeys(t *testing.T) {
	screen, host, rows := paintDrawer(t, drawerProjection(false), 30, 8)
	if files, agents := rowOf(rows, "Files"), rowOf(rows, "Agents"); agents-files != 1 {
		t.Fatalf("a mouse drawer has tall rows: %d, %d\n%s", files, agents, strings.Join(rows, "\n"))
	}
	if rowOf(rows, "Stop agent") >= 0 {
		t.Fatalf("expected the list to scroll on 8 rows:\n%s", strings.Join(rows, "\n"))
	}
	host.Handle(tea.MouseWheelMsg{X: 5, Y: 3, Button: tea.MouseWheelDown})
	host.Handle(tea.MouseWheelMsg{X: 5, Y: 3, Button: tea.MouseWheelDown})
	host.Handle(tea.MouseWheelMsg{X: 5, Y: 3, Button: tea.MouseWheelDown})
	buf := surface.NewCellBuffer(30, 8)
	host.Paint(buf)
	text := ""
	for y := range 8 {
		for x := range 30 {
			if c := buf.Get(x, y); c.Char != 0 {
				text += string(c.Char)
			}
		}
		text += "\n"
	}
	if !strings.Contains(text, "Stop agent") || !strings.Contains(text, "Settings") {
		t.Fatalf("wheel did not reveal the last rows:\n%s", text)
	}

	screen.Select("git")
	host.Focus(ScreenID)
	res := host.Handle(tea.KeyPressMsg{Code: tea.KeyEnter})
	if res.Cmd == nil {
		t.Fatal("Enter chose nothing")
	}
	if msg, ok := res.Cmd().(ActionMsg); !ok || msg.ID != "git" {
		t.Fatalf("Enter chose %#v, want git", res.Cmd())
	}
	host.Handle(tea.KeyPressMsg{Code: tea.KeyDown})
	if res := host.Handle(tea.KeyPressMsg{Code: tea.KeyEnter}); res.Cmd == nil || res.Cmd().(ActionMsg).ID != "stop" {
		t.Fatal("Down did not move to the next row")
	}
	if res := host.Handle(tea.KeyPressMsg{Code: tea.KeyEsc}); res.Cmd == nil {
		t.Fatal("Esc did not ask to close")
	} else if _, ok := res.Cmd().(CloseMsg); !ok {
		t.Fatalf("Esc sent %#v", res.Cmd())
	}
}
