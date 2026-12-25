package findinfiles

import (
	"testing"

	"crude/tui/cell"
	"crude/tui/surface"
	"crude/workspace/fileio"
)

func TestExactHighlightsIncludeWholeGraphemesAfterIndent(t *testing.T) {
	const line = "  ae\u0301bc"
	for _, tc := range []struct {
		hit  fileio.ProjectSearchMatch
		want string
	}{
		{fileio.ProjectSearchMatch{Column: 4, EndColumn: 5}, "-+--"},
		{fileio.ProjectSearchMatch{Column: 4, EndColumn: 4}, "----"},
		{fileio.ProjectSearchMatch{Line: 1, Column: 4, EndLine: 2, EndColumn: 1}, "-+++"},
		{fileio.ProjectSearchMatch{FuzzyOnly: true, TextMatches: []int{2, 5}}, "+-+-"},
	} {
		tc.hit.LineText = line
		buf := surface.NewCellBuffer(4, 1)
		match := cell.NewTrueColor(255, 0, 0)
		writeHighlightedFrom(buf, 0, 4, 0, line, lineHighlights(tc.hit), 2, cell.NoColor, match, cell.NoColor, 0, cell.AttrBold)
		for i, mark := range tc.want {
			if (buf.Get(i, 0).FG == match) != (mark == '+') {
				t.Fatalf("wrong highlight for %q at cell %d", tc.want, i)
			}
		}
	}
}

// A Hebrew result line reads right to left, and the matched letter stays
// highlighted where it is shown.
func TestHighlightedResultArrangesRightToLeftText(t *testing.T) {
	buf := surface.NewCellBuffer(10, 1)
	fg, match := cell.NoColor, cell.NewTrueColor(255, 0, 0)
	end := writeHighlightedClipped(buf, 0, 10, 0, "אבג", []int{0}, fg, match, cell.NoColor, 0, cell.AttrBold)
	if end != 3 {
		t.Fatalf("end = %d, want 3", end)
	}
	if got := string([]rune{buf.Get(0, 0).Char, buf.Get(1, 0).Char, buf.Get(2, 0).Char}); got != "גבא" {
		t.Fatalf("row = %q, want visual order", got)
	}
	if buf.Get(2, 0).FG != match || buf.Get(0, 0).FG == match {
		t.Fatal("the highlight did not move with the matched letter")
	}
}
