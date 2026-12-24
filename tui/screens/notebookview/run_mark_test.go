package notebookview

import (
	"slices"
	"strings"
	"testing"
	"unicode/utf8"

	tea "charm.land/bubbletea/v2"

	"crude/tui/ui"
)

// clickAt presses the left button at a cell of the screen.
func (hs *harness) clickAt(x, y int) {
	hs.t.Helper()
	hs.host.Handle(tea.MouseClickMsg{X: x, Y: y, Button: tea.MouseLeft})
	hs.host.Handle(tea.MouseReleaseMsg{X: x, Y: y, Button: tea.MouseLeft})
	hs.layout()
}

// A mouse finds Run in place of the count of the cell under the pointer.
func TestPointerRunsTheCellAtItsCount(t *testing.T) {
	hs, fake := fourCells(t)
	rows := hs.paint()
	y := slices.IndexFunc(rows, func(row string) bool { return strings.Contains(row, "[3]") })
	if y < 0 {
		t.Fatalf("no count:\n%s", joinRows(rows))
	}
	before, _, _ := strings.Cut(rows[y], "[3]")
	x := utf8.RuneCountInString(before) + 1
	hs.host.Handle(tea.MouseMotionMsg{X: x, Y: y})
	if row := hs.paint()[y]; strings.Contains(row, "[3]") || !strings.Contains(row, runMark.Nerd) {
		t.Fatalf("the count under the pointer did not become Run: %q", row)
	}
	if text, _, ok := hs.s.Tooltip(); !ok || text != "Run this cell" {
		t.Fatalf("tooltip %q %v", text, ok)
	}
	hs.clickAt(x, y)
	if got := executedCells(hs, fake, 1); !slices.Equal(got, []string{"c3"}) {
		t.Fatalf("ran %q", got)
	}
	hs.host.Handle(tea.MouseMotionMsg{X: 60, Y: y})
	if row := hs.paint()[y]; strings.Contains(row, runMark.Nerd) {
		t.Fatalf("Run stayed without the pointer: %q", row)
	}
}

// A phone shows the count on the row above a code cell and Run at its end, on
// the margin. The first cell has them too.
func TestPhoneRunsACellFromItsHead(t *testing.T) {
	hs, fake := fourCells(t)
	hs.w, hs.h = 45, 46
	hs.host.Resize(hs.w, hs.h)
	hs.host.SetCoarsePointer(true)
	hs.host.SetPhoneScreen(true)
	hs.host.SetViewportWidth(hs.w)
	hs.layout()
	rows := hs.paint()
	var heads []int
	for y, row := range rows {
		if strings.Contains(row, runMark.Nerd) {
			heads = append(heads, y)
			if !strings.HasPrefix(row[2:], "[") || strings.TrimSpace(rows[y-1]) != "" {
				t.Fatalf("row %d is not a head with space above it:\n%s", y, joinRows(rows))
			}
		}
	}
	if len(heads) != 3 {
		t.Fatalf("%d code cells have Run, want 3:\n%s", len(heads), joinRows(rows))
	}
	right := hs.w - ui.PhoneMargin
	hs.clickAt(right-1, heads[2]-1) // beside the icon, as a thumb does
	if got := executedCells(hs, fake, 1); !slices.Equal(got, []string{"c3"}) {
		t.Fatalf("ran %q", got)
	}
	hs.clickAt(right-2, heads[0])
	if got := executedCells(hs, fake, 2); !slices.Equal(got, []string{"c3", "c0"}) {
		t.Fatalf("ran %q", got)
	}
}
