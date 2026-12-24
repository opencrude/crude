package statusoverview

import (
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"

	"crude/tui/surface"
	"crude/tui/theme"
	"crude/tui/ui"
)

func paintedStatus(host *ui.Host, w, h int) string {
	host.Layout()
	buffer := surface.NewCellBuffer(w, h)
	host.Paint(buffer)
	var out strings.Builder
	for y := range h {
		for x := range w {
			out.WriteString(string(max(' ', buffer.Get(x, y).Char)))
		}
		out.WriteByte('\n')
	}
	return out.String()
}

// On a phone a tap opens the item. The list itself never discloses details,
// for which it has no room.
func TestPhoneStatusRowsOpenWithOneTap(t *testing.T) {
	for _, docked := range []bool{true, false} {
		item := Item{ID: "one", Label: "Bo stopped", Summary: "2m", NotificationID: "n1", PrimaryAction: "status.switch", PrimaryLabel: "Open agent", PrimaryEnabled: true,
			Lines: []DetailLine{{Label: "Source", Value: "Bo"}}}
		title, detail := "Bo stopped", "2m"
		screen := NewDocked(theme.DefaultDark(), []Item{item})
		if !docked {
			item.Label, item.Context, item.Summary = "Dec 23 10:00", "add a route for the ridge", "1 attached"
			title, detail = item.Context, "Dec 23 10:00 · 1 attached"
			screen = NewStats(theme.DefaultDark(), []Item{item})
		}
		host := ui.NewHost(theme.DefaultDark(), screen)
		host.SetCoarsePointer(true)
		host.Resize(41, 20)
		text := paintedStatus(host, 41, 20)
		if !strings.Contains(text, title) || !strings.Contains(text, detail) {
			t.Fatalf("docked %v: the row misses %q or %q:\n%s", docked, title, detail, text)
		}
		y := strings.Count(text[:strings.Index(text, title)], "\n")
		result := host.Handle(tea.MouseClickMsg{Button: tea.MouseLeft, X: 8, Y: y})
		if release := host.Handle(tea.MouseReleaseMsg{Button: tea.MouseLeft, X: 8, Y: y}); result.Cmd == nil {
			result = release
		}
		if result.Cmd == nil {
			t.Fatalf("docked %v: the tap did nothing", docked)
		}
		if open, ok := result.Cmd().(OpenMsg); !ok || open.Item.ID != "one" || open.Target != screen {
			t.Fatalf("docked %v: the tap sent %#v", docked, result.Cmd())
		}
		if after := paintedStatus(host, 41, 20); strings.Contains(after, "Source") || screen.IsExpanded("one") {
			t.Fatalf("docked %v: the tap opened details in the list:\n%s", docked, after)
		}
		// A wider screen without a finger discloses details again.
		host.SetCoarsePointer(false)
		host.Resize(100, 20)
		paintedStatus(host, 100, 20)
		screen.FocusList()
		screen.list.list.Selection().SetIndex(0)
		if changed, _ := screen.toggleSelected(true, false); !changed || !screen.IsExpanded("one") {
			t.Fatalf("docked %v: the desktop list does not disclose details", docked)
		}
	}
}
