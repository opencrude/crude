package updatework

import (
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"

	"crude/tui/surface"
	"crude/tui/theme"
	"crude/tui/ui"
)

func manyRows(n int) []Row {
	rows := make([]Row, 0, n+1)
	for i := range n {
		name := "Agent " + string(rune('A'+i%26)) + string(rune('0'+i/26))
		rows = append(rows, Row{Key: name, Kind: KindAgent, Group: "crude", Name: name, Detail: "Working", Inspect: true})
	}
	rows = append(rows, Row{Key: "t", Kind: KindTerminal, Group: "other", Name: "Build", Detail: "Running go.", Inspect: true})
	return rows
}

func mount(s *Screen, w, h int) *ui.Host {
	host := ui.NewHost(theme.DefaultDark(), s)
	s.SetFocusHandler(func(id ui.ComponentID) { host.Focus(id) }, host.Focused)
	host.Resize(w, h)
	host.Layout()
	return host
}

func paint(host *ui.Host, w, h int) []string {
	buf := surface.NewCellBuffer(w, h)
	host.MarkLayout()
	host.Paint(buf)
	lines := make([]string, h)
	for y := range h {
		var b strings.Builder
		for x := range w {
			if c := buf.Get(x, y); c.Char != 0 {
				b.WriteRune(c.Char)
			} else {
				b.WriteByte(' ')
			}
		}
		lines[y] = b.String()
	}
	return lines
}

// report runs the screen's command and returns its choice.
func report(t *testing.T, result ui.EventResult) ActionMsg {
	t.Helper()
	cmd := result.Cmd
	if cmd == nil {
		t.Fatal("the dialog reported nothing")
	}
	msg, ok := cmd().(ActionMsg)
	if !ok {
		t.Fatalf("the dialog reported %T", cmd())
	}
	return msg
}

func TestSearchNarrowsTheWorkAndKeepsItsGroup(t *testing.T) {
	s := New(theme.DefaultDark(), State{Version: "v1.1.0", Rows: manyRows(3)})
	s.filter.SetValue("build")
	s.rebuild(false)
	var labels []string
	for _, item := range s.list.Items() {
		labels = append(labels, item.Label)
	}
	if strings.Join(labels, ",") != "other,Build" {
		t.Fatalf("search rows = %v", labels)
	}
	s.filter.SetValue("nothing like it")
	s.rebuild(false)
	if items := s.list.Items(); len(items) != 1 || items[0].Label != "No running work matches the search." {
		t.Fatalf("empty search = %+v", items)
	}
	// A status refresh keeps the person's search.
	s.SetState(State{Version: "v1.1.0", Rows: manyRows(4)})
	if s.filter.Value() != "nothing like it" || len(s.list.Items()) != 1 {
		t.Fatal("a refresh dropped the search")
	}
}

// A long list scrolls inside the dialog at desktop and phone sizes. The
// buttons stay on screen, and a click on a row's Inspect reports that row.
func TestLongListScrollsAndInspectReportsItsRow(t *testing.T) {
	for _, size := range [][2]int{{84, 22}, {44, 16}} {
		s := New(theme.DefaultDark(), State{Version: "v1.1.0", Rows: manyRows(40)})
		host := mount(s, size[0], size[1])
		lines := paint(host, size[0], size[1])
		text := strings.Join(lines, "\n")
		for _, want := range []string{"[ Force Update Now ]", "[ Cancel Update ]", "Agent A0", "crude"} {
			if !strings.Contains(text, want) {
				t.Fatalf("%dx%d does not show %q:\n%s", size[0], size[1], want, text)
			}
		}
		if s.list.Scroll().Content() <= s.list.Scroll().Viewport() {
			t.Fatalf("%dx%d: the list does not scroll:\n%s", size[0], size[1], text)
		}
		y := -1
		for i, line := range lines {
			if strings.Contains(line, "Agent A0") && strings.Contains(line, "Inspect") {
				y = i
			}
		}
		if y < 0 {
			t.Fatalf("%dx%d: the first row has no Inspect:\n%s", size[0], size[1], text)
		}
		x := len([]rune(lines[y][:strings.Index(lines[y], "Inspect")]))
		msg := report(t, host.Handle(tea.MouseClickMsg{X: x, Y: y, Button: tea.MouseLeft}))
		host.Handle(tea.MouseReleaseMsg{X: x, Y: y, Button: tea.MouseLeft})
		if msg.Action != ActionInspect || msg.Row.Name != "Agent A0" {
			t.Fatalf("%dx%d: Inspect reported %+v", size[0], size[1], msg)
		}
		// The wheel scrolls the rows, not the dialog.
		host.Handle(tea.MouseWheelMsg{X: x, Y: y, Button: tea.MouseWheelDown})
		if s.list.Scroll().Offset() == 0 {
			t.Fatalf("%dx%d: the wheel did not scroll the list", size[0], size[1])
		}
	}
}

// Esc is Cancel Update; Cancel Update has focus, so Enter cannot force.
func TestEscCancelsAndCancelHasFocus(t *testing.T) {
	s := New(theme.DefaultDark(), State{Version: "v1.1.0", Rows: manyRows(2)})
	host := mount(s, 84, 22)
	host.Focus(ActionsID)
	if msg := report(t, host.Handle(tea.KeyPressMsg{Code: tea.KeyEnter})); msg.Action != ActionCancel {
		t.Fatalf("Enter on the first focus = %q", msg.Action)
	}
	host.Focus(ListID)
	if msg := report(t, host.Handle(tea.KeyPressMsg{Code: tea.KeyEsc})); msg.Action != ActionCancel {
		t.Fatalf("Esc = %q", msg.Action)
	}
	// Enter on a row opens it.
	if msg := report(t, host.Handle(tea.KeyPressMsg{Code: tea.KeyEnter})); msg.Action != ActionInspect || msg.Row.Name != "Agent A0" {
		t.Fatalf("Enter on a row = %+v", msg)
	}
	// Tab goes from the list to the buttons, then to the search.
	host.Handle(tea.KeyPressMsg{Code: tea.KeyTab})
	if host.Focused() != ActionsID {
		t.Fatalf("Tab from the list focused %q", host.Focused())
	}
	host.Handle(tea.KeyPressMsg{Code: tea.KeyTab})
	if host.Focused() != FilterID {
		t.Fatalf("Tab from the buttons focused %q", host.Focused())
	}
}
