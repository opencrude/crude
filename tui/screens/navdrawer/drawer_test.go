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
			{Items: []Item{{ID: "files", Label: "Files", Active: true}, {ID: "agents", Label: "Agents", Badge: "2"}, {ID: "remotes", Label: "Remotes"}}},
			{Items: []Item{{ID: "terminal", Label: "Terminal", Badge: "3"}, {ID: "git", Label: "Git"}, {ID: "stop", Label: "Stop current run", Danger: true}}},
		},
		Pinned: []Item{{ID: "settings", Label: "Settings"}},
		Touch:  touch,
	}
}

func paintDrawer(t *testing.T, p Projection, w, h int) (*Screen, *ui.Host, []string) {
	t.Helper()
	screen := New(theme.DefaultDark())
	screen.SetProjection(p)
	host := ui.NewHost(theme.DefaultDark(), screen)
	host.Resize(w, h)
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
	return screen, host, rows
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
func choose(host *ui.Host, x, y int) string {
	res := host.Handle(tea.MouseClickMsg{X: x, Y: y, Button: tea.MouseLeft})
	if res.Cmd == nil {
		return ""
	}
	msg, _ := res.Cmd().(ActionMsg)
	return msg.ID
}

// A finger gets two-line rows when they fit: the second line of a row is
// part of its press area. Settings stays pinned at the bottom.
func TestTouchDrawerRowsAreTwoLinesTall(t *testing.T) {
	_, host, rows := paintDrawer(t, drawerProjection(true), 30, 26)
	if !strings.Contains(rows[1], "crude") || !strings.Contains(rows[2], "main") {
		t.Fatalf("drawer header: %q", rows[:4])
	}
	files, agents := rowOf(rows, "Files"), rowOf(rows, "Agents")
	if files < 0 || agents-files != 2 {
		t.Fatalf("touch rows are not two lines: Files at %d, Agents at %d\n%s", files, agents, strings.Join(rows, "\n"))
	}
	if !strings.Contains(rows[agents], "2") || !strings.Contains(rows[rowOf(rows, "Terminal")], "3") {
		t.Fatalf("badges missing:\n%s", strings.Join(rows, "\n"))
	}
	for _, y := range []int{agents, agents + 1} {
		if got := choose(host, 10, y); got != "agents" {
			t.Fatalf("press on line %d of Agents chose %q", y, got)
		}
	}
	if settings := rowOf(rows, "Settings"); settings != 26-2 {
		t.Fatalf("Settings is not pinned at the bottom: row %d\n%s", settings, strings.Join(rows, "\n"))
	}
	if got := choose(host, 3, rowOf(rows, "Settings")); got != "settings" {
		t.Fatalf("Settings press chose %q", got)
	}
}

// A short sheet gives rows one line and scrolls the list; the pinned row
// stays put. The keyboard moves a row cursor and Esc asks to close.
func TestShortDrawerScrollsAndTakesKeys(t *testing.T) {
	screen, host, rows := paintDrawer(t, drawerProjection(true), 30, 8)
	if files, agents := rowOf(rows, "Files"), rowOf(rows, "Agents"); agents-files != 1 {
		t.Fatalf("short sheet keeps two-line rows: %d, %d\n%s", files, agents, strings.Join(rows, "\n"))
	}
	if rowOf(rows, "Stop current run") >= 0 {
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
	if !strings.Contains(text, "Stop current run") || !strings.Contains(text, "Settings") {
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
