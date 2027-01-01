package gitdiff

import (
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"

	"crude/tui/surface"
	"crude/tui/theme"
	"crude/tui/ui"
	"crude/workspace/gitrepo"
)

const acrossW, acrossH = 60, 14

// longDiff changes line 3 to a text that ends far past the right edge. Line 40
// is far longer and stays in a folded gap. Line 20 makes a second block.
func longDiff(t *testing.T) (*Document, *ui.Host) {
	t.Helper()
	hidden := strings.Repeat("h", 900)
	before := lines(60, map[int]string{40: hidden})
	after := lines(60, map[int]string{3: strings.Repeat("abcdefgh ", 14) + "THE-END", 20: "changed", 40: hidden})
	document := New("doc", ui.NewTokenSet(theme.DefaultDark()))
	document.SetFiles(PrepareChanges([]gitrepo.ChangeComparison{comparisonItem("long.txt", before, after, gitrepo.AreaWorking)}))
	host := ui.NewHost(theme.DefaultDark(), document)
	host.Resize(acrossW, acrossH)
	return document, host
}

func acrossText(host *ui.Host) string {
	buf := surface.NewCellBuffer(acrossW, acrossH)
	host.Paint(buf)
	var out strings.Builder
	for y := range acrossH {
		for x := range acrossW {
			out.WriteString(string(max(' ', buf.Get(x, y).Char)))
		}
		out.WriteByte('\n')
	}
	return out.String()
}

// A line that ends past the right edge can be read: the bar under the diff
// drags to its end, and a wheel pans both ways.
func TestLongLinesPanUnderAVisibleBar(t *testing.T) {
	document, host := longDiff(t)
	if text := acrossText(host); strings.Contains(text, "THE-END") {
		t.Fatalf("fixture fits without panning:\n%s", text)
	}
	bar := document.acrossBar.Bounds()
	if bar.Empty() || bar.Y != acrossH-1 || bar.X != document.unifiedGutter() || document.body.H != acrossH-1 {
		t.Fatalf("no bar on the last row under the text: %+v, body %+v", bar, document.body)
	}
	_, thumb := document.across.ThumbBounds(bar.W)
	if thumb < 4 {
		t.Fatalf("thumb of %d cells is too small to grab", thumb)
	}
	host.Handle(tea.MouseClickMsg{X: bar.X, Y: bar.Y, Button: tea.MouseLeft})
	host.Handle(tea.MouseMotionMsg{X: acrossW - 1, Y: bar.Y, Button: tea.MouseLeft})
	host.Handle(tea.MouseReleaseMsg{X: acrossW - 1, Y: bar.Y, Button: tea.MouseLeft})
	if text := acrossText(host); !strings.Contains(text, "THE-END") {
		t.Fatalf("dragging the bar did not reach the end of the line:\n%s", text)
	}
	if at, last := document.across.Offset(), document.across.MaxOffset(); at != last || last > 200 {
		t.Fatalf("panned to %d of %d: a hidden line must not stretch the range", at, last)
	}
	for _, wheel := range []tea.MouseWheelMsg{
		{Button: tea.MouseWheelLeft},
		{Button: tea.MouseWheelUp, Mod: tea.ModShift},
		{Button: tea.MouseWheelUp, Mod: tea.ModAlt}, // Windows Terminal keeps Shift+wheel
	} {
		was, row := document.across.Offset(), document.scroll.Offset()
		wheel.X, wheel.Y = 30, 5
		host.Handle(wheel)
		if document.across.Offset() >= was || document.scroll.Offset() != row {
			t.Fatalf("%v moved the text from %d to %d and the rows from %d to %d", wheel, was, document.across.Offset(), row, document.scroll.Offset())
		}
	}
}

// The range follows what is on show: it grows with an expanded gap, and a
// folded file needs no bar.
func TestPanRangeFollowsTheShownLines(t *testing.T) {
	document, host := longDiff(t)
	acrossText(host)
	narrow := document.across.MaxOffset()
	document.expanded[document.gapKey(0, len(document.files[0].blocks))] = true
	document.rebuild()
	host.MarkLayout()
	acrossText(host)
	if document.across.MaxOffset() <= narrow+500 {
		t.Fatalf("range %d does not reach the end of the expanded line", document.across.MaxOffset())
	}
	// Open the short gap between the blocks only: the long line stays hidden.
	clear(document.expanded)
	document.expanded[document.gapKey(0, 1)] = true
	document.rebuild()
	host.MarkLayout()
	acrossText(host)
	if got := document.across.MaxOffset(); got != narrow {
		t.Fatalf("range %d with a short gap open, want %d", got, narrow)
	}
	document.SetAllCollapsed(true)
	host.MarkLayout()
	acrossText(host)
	if !document.acrossBar.Bounds().Empty() || document.across.Offset() != 0 {
		t.Fatal("a folded file kept its bar")
	}
}

// The status letter of a file and the buttons of its hunks share one right edge.
// It leaves a blank column before the scrollbar and does not move when the
// scrollbar goes away.
func TestHeadersShareOneEdgeClearOfTheScrollbar(t *testing.T) {
	document, host := longDiff(t)
	for _, height := range []int{acrossH, 80} {
		host.Resize(acrossW, height)
		host.Layout()
		_, _, counts := document.headerCounts(document.actionEnd())
		header, _ := document.headerLayout(0, document.actionEnd())
		hunk := document.hunkLayout(0, 0, document.actionEnd())
		if len(header) == 0 || len(hunk) == 0 {
			t.Fatal("fixture has no buttons")
		}
		a, b := header[len(header)-1], hunk[len(hunk)-1]
		letter := strings.LastIndexAny(strings.Split(acrossText(host), "\n")[0], "M")
		if b.x+b.w != acrossW-2 || a.x+a.w > counts-2 || letter < 0 {
			t.Fatalf("height %d: the buttons end at %d and %d, and the counts start at %d", height, a.x+a.w, b.x+b.w, counts)
		}
	}
}
