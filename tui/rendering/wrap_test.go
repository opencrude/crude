package rendering

import (
	"strings"
	"testing"
)

// Code wraps after a space when one fits and keeps every byte, so wrapped diff
// rows never split a word that fits and copy gives back the line.
func TestWrapCodeBreaksAfterSpacesAndKeepsEveryByte(t *testing.T) {
	line := `fmt.Fprintf(&b, "**Considering step %d**\n\nI check ` + "`ScrollModel.MaxOffset`" + ` and the *pane* rows before step %d.\n\n", i, i+1)`
	for _, width := range []int{8, 20, 37, 60} {
		rows := WrapCode(line, width)
		if strings.Join(rows, "") != line {
			t.Fatalf("width %d lost bytes: %q", width, rows)
		}
		for i, row := range rows {
			if VisibleWidth(row) > width {
				t.Fatalf("width %d row %d is %d columns: %q", width, i, VisibleWidth(row), row)
			}
			if i+1 < len(rows) && !strings.HasSuffix(row, " ") && strings.Contains(row, " ") && !strings.HasPrefix(rows[i+1], " ") {
				t.Fatalf("width %d split a word although a space fits: %q | %q", width, row, rows[i+1])
			}
		}
	}
	if got := WrapCode(strings.Repeat("x", 25), 10); len(got) != 3 || got[0] != strings.Repeat("x", 10) {
		t.Fatalf("a long token is not broken at the width: %q", got)
	}
}
