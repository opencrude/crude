package ui

import (
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"

	"crude/tui/cell"
	"crude/tui/rendering"
	"crude/tui/surface"
	"crude/tui/theme"
)

// A click on a bar button reaches the owner with the owner's payload, never
// the button's label, so one handler can act on the right view.
func TestNoticeBarClickCarriesOwnerPayload(t *testing.T) {
	tokens := NewTokenSet(theme.DefaultDark())
	bar := NewNoticeBar("bar", tokens)
	owner := &struct{ name string }{"editor"}
	bar.Set("Changed on disk. Conflicts with your unsaved edits.", ColorWarning, owner,
		ActionBarButton{Label: "Compare", Action: "compare", Enabled: true},
		ActionBarButton{Label: "Discard", Action: "discard", Enabled: true})
	h := NewHost(theme.DefaultDark(), bar)
	h.Resize(90, 1)
	h.Layout()
	buf := surface.NewCellBuffer(90, 1)
	h.Paint(buf)
	row := noticeRow(buf, 90)
	before, _, found := strings.Cut(row, "Discard")
	x := rendering.VisibleWidth(before)
	prefix := "  " + WarningIcon.ForFont(tokens.NerdFont()) + "  Changed on disk."
	if !found || !strings.HasPrefix(row, prefix) || strings.Contains(row, "[") || buf.Get(x, 0).Attr&cell.AttrUnderline == 0 {
		t.Fatalf("bar paints %q", row)
	}
	res := h.Handle(tea.MouseClickMsg{X: x + 2, Y: 0, Button: tea.MouseLeft})
	if res.Action == nil || res.Action.ID != "discard" || res.Action.Payload != owner {
		t.Fatalf("click must carry the owner's payload: %+v", res.Action)
	}
	// Narrow: the buttons keep their room; the message is cut.
	h.Resize(40, 1)
	h.Layout()
	narrow := surface.NewCellBuffer(40, 1)
	h.Paint(narrow)
	row = noticeRow(narrow, 40)
	if !strings.Contains(row, "Compare") || !strings.Contains(row, "Discard") {
		t.Fatalf("narrow bar lost a decision: %q", row)
	}
}

func TestNoticeBarStacksActionsAndRestoresOneRow(t *testing.T) {
	bar := NewNoticeBar("bar", NewTokenSet(theme.DefaultDark()))
	bar.Set("File deleted from disk.", ColorWarning, "notes",
		ActionBarButton{Label: "Recreate", Action: "recreate", Enabled: true},
		ActionBarButton{Label: "Close", Action: "close", Enabled: true})
	host := NewHost(theme.DefaultDark(), bar)
	for _, width := range []int{100, 32, 48} {
		height := bar.Measure(LayoutContext{}, Constraints{MaxW: width, MaxH: 2}).H
		if (height == 2) != (width == 32) {
			t.Fatalf("width %d: unexpected height %d", width, height)
		}
		host.Resize(width, height)
		host.Layout()
		buf := surface.NewCellBuffer(width, height)
		host.Paint(buf)
		if row := noticeRow(buf, width); !strings.Contains(row, "File deleted from disk.") {
			t.Fatalf("missing message: %q", row)
		}
		for _, action := range []string{"recreate", "close"} {
			r, ok := bar.actions.ButtonBounds(action)
			x := bar.actions.Bounds().X + r.X + 1
			if !ok || buf.Get(x, height-1).Attr&cell.AttrUnderline == 0 {
				t.Fatalf("missing link %s at %d", action, width)
			}
			res := host.Handle(tea.MouseClickMsg{X: x, Y: height - 1, Button: tea.MouseLeft})
			if res.Action == nil || res.Action.ID != action || res.Action.Payload != "notes" {
				t.Fatalf("width %d: %s routed to %+v", width, action, res.Action)
			}
			host.Handle(tea.MouseReleaseMsg{X: x, Y: height - 1, Button: tea.MouseLeft})
		}
	}
}

func noticeRow(buf *surface.CellBuffer, w int) string {
	var b strings.Builder
	for x := range w {
		if c := buf.Get(x, 0).Content; c != "" {
			b.WriteString(c)
		} else {
			b.WriteByte(' ')
		}
	}
	return b.String()
}
