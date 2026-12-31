package filepicker

import (
	"testing"

	tea "charm.land/bubbletea/v2"

	"crude/tui/surface"
	"crude/tui/ui"
)

func TestPickerDirectoryActivationRequiresMatchingRelease(t *testing.T) {
	for _, same := range []bool{false, true} {
		_, h := pickerHost(t, ModeFile)
		h.Focus(ListID)
		h.Paint(surface.NewCellBuffer(80, 14))
		r, ok := h.ScreenRect(ListID)
		if !ok {
			t.Fatal("no mounted tree")
		}
		press := h.Handle(tea.MouseClickMsg{X: r.X + 3, Y: r.Y, Button: tea.MouseLeft})
		if press.Cmd != nil {
			t.Error("directory opened before release")
		}
		y := r.Y
		if !same {
			y++
		}
		res := h.Handle(tea.MouseReleaseMsg{X: r.X + 3, Y: y, Button: tea.MouseLeft})
		if same {
			if got := commandMessage[LoadMsg](t, res).Path; got != pickerPath("src") {
				t.Fatal(got)
			}
		} else if res.Cmd != nil {
			t.Error("different row opened the pressed directory")
		}
	}
}

func clickPickerRow(h *ui.Host, click tea.MouseClickMsg) ui.EventResult {
	h.Handle(click)
	return h.Handle(tea.MouseReleaseMsg(click))
}

func TestPickerLeavingAndReturningDisarmsPress(t *testing.T) {
	for _, stop := range []string{"leave", "refresh", "resize", "blur", "replace", "search"} {
		t.Run(stop, func(t *testing.T) {
			s, h := pickerHost(t, ModeFile)
			h.Focus(ListID)
			h.Paint(surface.NewCellBuffer(80, 14))
			r, _ := h.ScreenRect(ListID)
			click := tea.MouseClickMsg{X: r.X + 4, Y: r.Y, Button: tea.MouseLeft}
			h.Handle(click)
			switch stop {
			case "leave":
				h.Handle(tea.MouseMotionMsg{X: click.X, Y: click.Y + 1, Button: tea.MouseLeft})
				h.Handle(tea.MouseMotionMsg(click))
			case "refresh":
				s.SetDirectoryChildren(s.Current(), pickerEntries())
			case "resize":
				h.Resize(79, 14)
				h.Layout()
			case "blur":
				h.Focus(FilterID)
				h.Focus(ListID)
			case "replace":
				s.SetDirectory(s.Current(), pickerEntries())
			case "search":
				s.BeginPathSearch("src")
			}
			if end := h.Handle(tea.MouseReleaseMsg(click)); end.Cmd != nil || end.Action != nil {
				t.Fatalf("%s activated the directory", stop)
			}
		})
	}
}
