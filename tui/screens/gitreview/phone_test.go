package gitreview

import (
	"strings"
	"testing"

	"crude/tui/surface"
	"crude/tui/ui"
)

func renderPhone(t *testing.T, screen *Screen, width, height int) (*ui.Host, []string) {
	t.Helper()
	host := ui.NewHost(screen.th, screen)
	screen.SetFocusHandler(host.Focus, host.Focused)
	host.SetCoarsePointer(true)
	host.SetPhoneScreen(true)
	host.SetViewportWidth(width)
	return host, paintHost(host, width, height)
}

func paintHost(host *ui.Host, width, height int) []string {
	host.Resize(width, height)
	host.MarkLayout() // the shell lays out after each change
	host.Layout()
	buf := surface.NewCellBuffer(width, height)
	host.Paint(buf)
	return strings.Split(bufferText(buf), "\n")
}

// On a phone the files take the whole screen. Commands are tools, not a row
// of clipped buttons, and find is a touch bar above the files.
func TestPhoneReviewTools(t *testing.T) {
	screen := New(nil)
	screen.ShowChanges(reviewFiles(), "main")
	host, rows := renderPhone(t, screen, 45, 40)
	page := strings.Join(rows, "\n")
	if !strings.Contains(rows[1], "3 files") || !strings.Contains(rows[1], "main") {
		t.Fatalf("the summary row reads %q", rows[1])
	}
	for _, absent := range []string{"Refresh", "[ ", "Ctrl+F"} {
		if strings.Contains(page, absent) {
			t.Fatalf("the page shows %q:\n%s", absent, page)
		}
	}
	var labels []string
	for _, tool := range screen.Tools() {
		labels = append(labels, tool.Label)
	}
	if got := strings.Join(labels, ","); got != "Find,Refresh,Collapse all files,Expand all files" {
		t.Fatalf("tools %s", got)
	}

	screen.HandleAction(ui.EventContext{}, ui.Action{ID: actionExpandAll})
	if screen.Tools()[0].Action != ui.ActionOpenFind {
		t.Fatalf("Find in the tools asks for %q", screen.Tools()[0].Action)
	}

	// One changed file names itself in its own header.
	screen.SetScope("src/main.go")
	rows = paintHost(host, 45, 40)
	if !strings.Contains(rows[1], "main.go") {
		t.Fatalf("a review of one file starts with %q", rows[1])
	}
}
