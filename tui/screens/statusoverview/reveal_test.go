package statusoverview

import (
	"fmt"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"

	"crude/tui/surface"
	"crude/tui/theme"
	"crude/tui/ui"
)

// revealProjection lists more agents than the list can show; the last one
// has details taller than half the list.
func revealProjection() []Item {
	items := make([]Item, 0, 12)
	for index := range 11 {
		id := fmt.Sprintf("agent:%02d", index)
		items = append(items, Item{ID: id, Label: fmt.Sprintf("Agent %02d", index), Summary: "Idle",
			Lines: []DetailLine{{Label: "Turns", Value: fmt.Sprintf("%d turns", index)}}})
	}
	lines := make([]DetailLine, 0, 6)
	for index := range 6 {
		lines = append(lines, DetailLine{Label: fmt.Sprintf("Line %d", index), Value: fmt.Sprintf("LAST_DETAIL_%d", index)})
	}
	items = append(items, Item{ID: "agent:last", Label: "Last agent", Summary: "Working", Lines: lines})
	return items
}

func paintOverview(host *ui.Host, width, height int) string {
	host.Layout()
	buf := surface.NewCellBuffer(width, height)
	host.Paint(buf)
	return bufferText(buf, width, height)
}

// Opening the details of a row at the bottom of the list scrolls them into
// view. Details taller than the list keep the row itself on screen.
func TestOpeningBottomRowScrollsDetailsIntoView(t *testing.T) {
	for _, height := range []int{12, 6} {
		t.Run(fmt.Sprint(height), func(t *testing.T) {
			screen := NewDocked(theme.DefaultDark(), revealProjection())
			host := ui.NewHost(theme.DefaultDark(), screen)
			host.Resize(80, height)
			paintOverview(host, 80, height)
			host.Focus(ListID)
			host.Handle(tea.KeyPressMsg{Code: tea.KeyEnd})
			if item, ok := screen.Selected(); !ok || item.ID != "agent:last" {
				t.Fatalf("setup: End selected %+v", item)
			}
			host.Handle(tea.KeyPressMsg{Code: tea.KeyRight})
			host.MarkLayout()
			painted := paintOverview(host, 80, height)
			if !strings.Contains(painted, "Last agent") || !strings.Contains(painted, "LAST_DETAIL_0") {
				t.Fatalf("the opened row or its details are hidden:\n%s", painted)
			}
			if height == 12 && !strings.Contains(painted, "LAST_DETAIL_5") {
				t.Fatalf("details that fit are cut off:\n%s", painted)
			}
		})
	}
}
