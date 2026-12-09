package ui

import (
	"testing"

	tea "charm.land/bubbletea/v2"

	"crude/tui/surface"
	"crude/tui/theme"
)

type textSelectionFixture struct {
	host   *Host
	list   *List
	copied []string
	buf    *surface.CellBuffer
}

func newTextSelectionFixture(t *testing.T, enabled bool) *textSelectionFixture {
	t.Helper()
	th := theme.DefaultDark()
	list := NewList("rows", NewTokenSet(th))
	list.SetActivateAction("rows.choose")
	list.SetItems([]ListItem{{ID: "a", Label: "alpha choice"}, {ID: "b", Label: "beta choice"}, {ID: "c", Label: "gamma choice"}})
	f := &textSelectionFixture{list: list, buf: surface.NewCellBuffer(24, 3)}
	f.host = NewHost(th, list)
	f.host.SetPointerTextSelection(enabled)
	f.host.SetClipboardCopy(func(text string) tea.Cmd {
		f.copied = append(f.copied, text)
		return nil
	})
	f.host.Resize(24, 3)
	f.host.Layout()
	f.host.Paint(f.buf)
	return f
}

func TestHostCopyMenuCanClearSelectionWhileHoldingFocus(t *testing.T) {
	f := newTextSelectionFixture(t, true)
	f.host.Handle(tea.MouseClickMsg{X: 2, Y: 0, Button: tea.MouseLeft})
	f.host.Handle(tea.MouseMotionMsg{X: 5, Y: 0, Button: tea.MouseLeft})
	f.host.Handle(tea.MouseReleaseMsg{X: 5, Y: 0, Button: tea.MouseLeft})
	text, clear := f.host.SelectionForCopyAt(3, 0)
	if text != "lpha" || clear == nil || len(f.copied) != 0 {
		t.Fatalf("opening the menu should only read the source: %q, writes %q", text, f.copied)
	}
	f.host.SetFocusActive(false) // the menu owns input, not the range
	if !clear() {
		t.Fatal("menu focus must not invalidate the mounted range")
	}
	if _, selected := f.host.PointerTextSelection(); selected {
		t.Fatal("executing the menu action must clear the highlight")
	}
}

func TestHostDragSelectsPaintedListTextWithoutChoosing(t *testing.T) {
	f := newTextSelectionFixture(t, true)
	press := f.host.Handle(tea.MouseClickMsg{X: 2, Y: 0, Button: tea.MouseLeft})
	if press.Action != nil {
		t.Fatalf("press chose %q before the gesture ended", press.Action.ID)
	}
	f.host.Handle(tea.MouseMotionMsg{X: 5, Y: 1, Button: tea.MouseLeft})
	f.host.Paint(f.buf)
	if text, ok := f.host.PointerTextSelection(); !ok || text == "" {
		t.Fatalf("drag selection = %q, %v", text, ok)
	}
	if got := f.buf.Get(3, 0); got.BG != f.host.Tokens().Color(ColorTextSelection) {
		t.Fatalf("selected cell is not marked: %+v", got)
	}
	release := f.host.Handle(tea.MouseReleaseMsg{X: 5, Y: 1, Button: tea.MouseLeft})
	if release.Action != nil || release.Cmd != nil || len(f.copied) != 0 {
		t.Fatal("selecting row text activated the row or copied on release")
	}
	if f.host.HasPointerCapture() {
		t.Fatal("release kept pointer capture")
	}
	f.host.Paint(f.buf)
	if got := f.buf.Get(3, 0); got.BG != f.host.Tokens().Color(ColorTextSelection) {
		t.Fatal("release lost the selection mark")
	}
	want := "lpha choice\n beta" // rows paint after a one-cell inset
	f.host.Handle(tea.KeyPressMsg{Code: 'c', Mod: tea.ModCtrl})
	if len(f.copied) != 1 || f.copied[0] != want {
		t.Fatalf("copied %q, want %q", f.copied, want)
	}
	if text, ok := f.host.PointerTextSelectionAt(4, 0); !ok || text != want {
		t.Fatalf("right-click over the selected text: %q, %t", text, ok)
	}
	if _, ok := f.host.PointerTextSelectionAt(1, 0); ok {
		t.Fatal("right-click outside offered to copy")
	}
	if res := f.host.Handle(tea.KeyPressMsg{Code: tea.KeyEsc}); !res.Handled {
		t.Fatal("Esc should clear the range before closing the reader")
	}
	f.host.Paint(f.buf)
	if f.buf.Get(3, 0).BG == f.host.Tokens().Color(ColorTextSelection) {
		t.Fatal("Esc kept the selection mark")
	}
}

func TestHostPaintedCopyUsesFinalEndpointAndDoesNotFollowReplacedText(t *testing.T) {
	f := newTextSelectionFixture(t, true)
	f.host.Handle(tea.MouseClickMsg{X: 1, Y: 0, Button: tea.MouseLeft})
	f.host.Handle(tea.MouseMotionMsg{X: 2, Y: 0, Button: tea.MouseLeft})
	release := f.host.Handle(tea.MouseReleaseMsg{X: 5, Y: 0, Button: tea.MouseLeft})
	if release.Action != nil || release.Cmd != nil || len(f.copied) != 0 {
		t.Fatal("release activated or copied")
	}
	key := tea.KeyPressMsg{Code: 'c', Mod: tea.ModCtrl}
	f.host.Handle(key) // No frame between motion, release and Copy.
	if len(f.copied) != 1 || f.copied[0] != "alpha" {
		t.Fatalf("copy before repaint = %q", f.copied)
	}
	f.list.SetItems([]ListItem{{ID: "different", Label: "other choice"}})
	f.host.Paint(f.buf)
	f.host.Handle(key)
	if len(f.copied) != 1 || f.buf.Get(3, 0).BG == f.host.Tokens().Color(ColorTextSelection) {
		t.Fatal("the range followed new text into the same cells")
	}
}

func TestHostClickOnSelectableTextSelectsBeforeOpening(t *testing.T) {
	f := newTextSelectionFixture(t, true)
	if res := clickTextRow(f, 1); res.Action != nil || f.list.Selection().Index() != 1 || f.host.Focused() != f.list.ID() {
		t.Fatalf("first click did not only focus and select row b: %+v", res)
	}
	res := clickTextRow(f, 1)
	if res.Action == nil || res.Action.ID != "rows.choose" {
		t.Fatalf("click action = %+v, want rows.choose", res.Action)
	}
	if item, ok := res.Action.Payload.(ListItem); !ok || item.ID != "b" {
		t.Fatalf("click chose %+v, want b", res.Action.Payload)
	}
	if len(f.copied) != 0 {
		t.Fatalf("click copied %q", f.copied)
	}
}

func TestHostWithoutTextSelectionSelectsBeforeOpening(t *testing.T) {
	f := newTextSelectionFixture(t, false)
	if res := clickTextRow(f, 2); res.Action != nil || f.list.Selection().Index() != 2 {
		t.Fatalf("first click did not only select row c: %+v", res)
	}
	res := clickTextRow(f, 2)
	if res.Action == nil || res.Action.ID != "rows.choose" {
		t.Fatalf("second click action = %+v, want rows.choose", res.Action)
	}
}

func clickTextRow(f *textSelectionFixture, y int) EventResult {
	press := f.host.Handle(tea.MouseClickMsg{X: 2, Y: y, Button: tea.MouseLeft})
	release := f.host.Handle(tea.MouseReleaseMsg{X: 2, Y: y, Button: tea.MouseLeft})
	if press.Action != nil {
		return press
	}
	return release
}

func TestHostListFirstClickKeepsPrePressFocus(t *testing.T) {
	for _, deferred := range []bool{false, true} {
		f := newTextSelectionFixture(t, deferred)
		f.host.Focus(RootID)
		// The collection has a selected row, but it does not have focus.
		f.host.Handle(tea.MouseMotionMsg{X: 2, Y: 0})
		if res := clickTextRow(f, 0); res.Action != nil || f.host.Focused() != f.list.ID() {
			t.Fatalf("deferred=%t: first click on an unfocused selection = %+v", deferred, res)
		}
		f.host.SetFocusActive(false)
		if res := clickTextRow(f, 0); res.Action != nil {
			t.Fatalf("deferred=%t: a remembered focus in an inactive host opened a row", deferred)
		}
		f.host.SetFocusActive(true)
		if res := f.host.Handle(tea.KeyPressMsg{Code: tea.KeyEnter}); res.Action == nil || res.Action.Payload.(ListItem).ID != "a" {
			t.Fatalf("deferred=%t: Enter did not open the focused selection: %+v", deferred, res)
		}
	}
}

func TestHostListDropsDeferredClickWhenItsRowChanges(t *testing.T) {
	for _, name := range []string{"removed", "sorted", "scrolled", "keyboard", "blur"} {
		t.Run(name, func(t *testing.T) {
			f := newTextSelectionFixture(t, true)
			f.list.SetItems(append(f.list.Items(), ListItem{ID: "d", Label: "delta choice"}))
			clickTextRow(f, 1) // select b
			f.host.Handle(tea.MouseClickMsg{X: 2, Y: 1, Button: tea.MouseLeft})
			switch name {
			case "removed":
				f.list.SetItemsStable([]ListItem{{ID: "a"}, {ID: "c"}})
			case "sorted":
				f.list.SetItemsStable([]ListItem{{ID: "b"}, {ID: "a"}, {ID: "c"}})
			case "scrolled":
				f.list.Scroll().ScrollTo(1)
			case "keyboard":
				f.host.Handle(tea.KeyPressMsg{Code: tea.KeyDown})
			case "blur":
				f.host.SetFocusActive(false)
				f.host.SetFocusActive(true)
			}
			before := f.list.Selection().Index()
			res := f.host.Handle(tea.MouseReleaseMsg{X: 2, Y: 1, Button: tea.MouseLeft})
			if res.Action != nil || f.list.Selection().Index() != before || f.host.HasPointerCapture() {
				t.Fatalf("release retargeted the held click: %+v", res)
			}
		})
	}
}

func TestHostListPreservesImmediateChoicesAndCommands(t *testing.T) {
	for _, mode := range []string{"choice", "command", "menu"} {
		t.Run(mode, func(t *testing.T) {
			f := newTextSelectionFixture(t, true)
			f.host.Focus(RootID)
			switch mode {
			case "choice":
				f.list.SetActivateOnClick(true)
			case "command":
				f.list.Items()[1].Command = true
			case "menu":
				f.list.SetFollowPointer(true)
			}
			if res := clickTextRow(f, 1); res.Action == nil || res.Action.Payload.(ListItem).ID != "b" {
				t.Fatalf("first click did not open choice b: %+v", res)
			}
		})
	}
}

func TestHostListSameRowRefreshKeepsDeferredClick(t *testing.T) {
	f := newTextSelectionFixture(t, true)
	clickTextRow(f, 1)
	f.host.Handle(tea.MouseClickMsg{X: 2, Y: 1, Button: tea.MouseLeft})
	f.list.SetItemsStable([]ListItem{{ID: "a"}, {ID: "b", Label: "updated detail"}, {ID: "c"}})
	res := f.host.Handle(tea.MouseReleaseMsg{X: 2, Y: 1, Button: tea.MouseLeft})
	if res.Action == nil || res.Action.Payload.(ListItem).ID != "b" {
		t.Fatalf("same-identity refresh lost the click: %+v", res)
	}
}
