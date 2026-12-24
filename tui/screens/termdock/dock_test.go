package termdock

import (
	"testing"

	tea "charm.land/bubbletea/v2"

	"crude/tui/screens/shellterm"
	"crude/tui/surface"
	"crude/tui/theme"
	"crude/tui/ui"
)

func TestDockAttentionSetAndClearedOnActivate(t *testing.T) {
	th := theme.DefaultDark()
	dock := New(th)
	a := shellterm.New(th, "t1", "one")
	b := shellterm.New(th, "t2", "two")
	t.Cleanup(a.Close)
	t.Cleanup(b.Close)
	dock.Mount("t1", a)
	dock.Mount("t2", b)

	// t2 is active; a bell in t1 flags it.
	dock.SetAttention("t1", true)
	if !dock.HasAttention("t1") {
		t.Fatal("attention not recorded for background tab")
	}
	// Bells on the active tab are already seen: never flagged.
	dock.SetAttention("t2", true)
	if dock.HasAttention("t2") {
		t.Fatal("active tab must not collect attention")
	}
	if !dock.SetActive("t1") {
		t.Fatal("SetActive failed")
	}
	if dock.HasAttention("t1") {
		t.Fatal("activating the tab must clear its attention flag")
	}
}

func TestDockHeaderActionsEmitPanelCommands(t *testing.T) {
	th := theme.DefaultDark()
	th.Tree.Config.UseNerdFont = new(true)
	dock := New(th)
	a := shellterm.New(th, "t1", "one")
	t.Cleanup(a.Close)
	dock.Mount("t1", a)
	host := ui.NewHost(th, dock)
	host.Resize(80, 12)
	host.Layout()

	if len(dock.actions) != 5 {
		t.Fatalf("header actions=%d want 5 (kill, picker, tab, float, hide)", len(dock.actions))
	}
	buf := surface.NewCellBuffer(80, 12)
	host.Paint(buf)
	header := dock.header.Bounds()
	for i, want := range []rune{'\uf014', '\ueb94', '\U000f04e9', '\U000f03cc', '\ueab4'} {
		if got := buf.Get(header.X+dock.actions[i].rect.X+1, header.Y).Char; got != want {
			t.Errorf("%s: got %U, want %U", dock.actions[i].id, got, want)
		}
	}
	click := func(i int) ui.EventResult {
		r := dock.actions[i].rect
		result := host.Handle(tea.MouseClickMsg{Button: tea.MouseLeft, X: header.X + r.X + 1, Y: header.Y})
		host.Handle(tea.MouseReleaseMsg{Button: tea.MouseLeft, X: header.X + r.X + 1, Y: header.Y})
		return result
	}
	button := dock.newButton.Bounds()
	res := host.Handle(tea.MouseClickMsg{Button: tea.MouseLeft, X: button.X + 1, Y: button.Y})
	host.Handle(tea.MouseReleaseMsg{Button: tea.MouseLeft, X: button.X + 1, Y: button.Y})
	if res.Action == nil || res.Action.ID != ActionNew {
		t.Fatalf("new icon action=%+v want %s", res.Action, ActionNew)
	}
	res = click(2)
	if res.Action == nil || res.Action.ID != ActionOpenAsTab || res.Action.Payload != PanelTerminal {
		t.Fatal("terminal has no open-as-tab action", res)
	}
	res = click(3)
	if res.Action == nil || res.Action.ID != shellterm.ActionPromote {
		t.Fatalf("float icon action=%+v want %s", res.Action, shellterm.ActionPromote)
	}
	if id, _ := res.Action.Payload.(string); id != "t1" {
		t.Fatalf("float payload=%v want t1", res.Action.Payload)
	}
	res = click(0)
	if res.Action == nil || res.Action.ID != shellterm.ActionClose {
		t.Fatalf("close icon action=%+v want %s", res.Action, shellterm.ActionClose)
	}

	if got := dock.Active().Bounds().Y; got != dividerH+ui.StripHeight {
		t.Fatalf("terminal body starts at %d want tab strip below divider", got)
	}
}

// A phone gives its width to the terminal's text. The commands are in the app
// bar, so the row above the text has only tabs, and one terminal has no row.
func TestPhoneTerminalTakesTheScreen(t *testing.T) {
	th := theme.DefaultDark()
	dock := New(th)
	first, second := shellterm.New(th, "t1", "one"), shellterm.New(th, "t2", "two")
	t.Cleanup(first.Close)
	t.Cleanup(second.Close)
	dock.Mount("t1", first)
	host := ui.NewHost(th, dock)
	host.SetCoarsePointer(true)
	host.Resize(44, 30)
	host.Layout()
	if got := first.Bounds(); got != (ui.Rect{Y: 1, W: 44, H: 28}) {
		t.Fatalf("one terminal takes %+v of the screen, want all but a row above and below", got)
	}
	host.Resize(44, 10)
	host.Layout()
	if got := first.Bounds(); got != (ui.Rect{W: 44, H: 10}) {
		t.Fatalf("one terminal takes %+v of a short screen", got)
	}
	host.Resize(44, 30)
	dock.Mount("t2", second)
	dock.SetActive("t2")
	host.MarkLayout()
	host.Layout()
	if len(dock.actions) != 0 || !dock.newButton.Bounds().Empty() {
		t.Fatalf("commands stand beside the tabs: %+v", dock.actions)
	}
	if tabs := dock.tabs.Bounds(); tabs.X != ui.PhoneMargin || tabs.X+tabs.W != 44-ui.PhoneMargin {
		t.Fatalf("the tabs take %+v", tabs)
	}
	if got := second.Bounds(); got.X != 0 || got.W != 44 || got.Y != dock.tabs.Bounds().Y+ui.StripHeight+1 || got.Y+got.H != 29 {
		t.Fatalf("the text takes %+v", got)
	}
}

func TestDockAttentionClearedOnUnmount(t *testing.T) {
	th := theme.DefaultDark()
	dock := New(th)
	a := shellterm.New(th, "t1", "one")
	b := shellterm.New(th, "t2", "two")
	t.Cleanup(a.Close)
	t.Cleanup(b.Close)
	dock.Mount("t1", a)
	dock.Mount("t2", b)
	dock.SetAttention("t1", true)
	dock.Unmount("t1")
	if dock.HasAttention("t1") {
		t.Fatal("unmount left a stale attention flag")
	}
}

// A surface's header moves it to a tab or a window, naming which surface.
func TestDockSurfaceHeaderEmitsPlacementActions(t *testing.T) {
	dock := New(theme.DefaultDark())
	dock.SetPanel(PanelProblems, ui.NewLabel("problems/body", "Problems", theme.DefaultDark()))
	dock.ShowPanel(PanelProblems)
	host := ui.NewHost(theme.DefaultDark(), dock)
	host.Resize(80, 12)
	host.Layout()
	header := dock.header.Bounds()
	for index, want := range []string{ActionOpenAsTab, ActionOpenAsWindow, ActionHide} {
		r := dock.actions[index].rect
		res := host.Handle(tea.MouseClickMsg{Button: tea.MouseLeft, X: header.X + r.X + 1, Y: header.Y})
		host.Handle(tea.MouseReleaseMsg{Button: tea.MouseLeft, X: header.X + r.X + 1, Y: header.Y})
		if res.Action == nil || res.Action.ID != want {
			t.Fatalf("action %d = %+v, want %s", index, res.Action, want)
		}
		if want != ActionHide && res.Action.Payload != PanelProblems {
			t.Fatalf("%s payload = %v", want, res.Action.Payload)
		}
	}
}
