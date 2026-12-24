package notebookview

import (
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
)

// A drag over the cells copies the source: a wrapped line of code has no
// break, a tab stays a tab, and Markdown has its own text.
func TestDragCopiesTheSource(t *testing.T) {
	code := "total = " + strings.Repeat("value + ", 12) + "0\n\tindented = 1"
	output := strings.Repeat("result ", 14) + "end"
	hs := newHarness(t, 50, 40)
	hs.host.SetPointerTextSelection(true)
	hs.open(notebook(
		testCell{typ: "code", source: code, count: 1, outputs: []map[string]any{{"output_type": "stream", "name": "stdout", "text": output + "\n"}}},
		testCell{typ: "markdown", source: "Some **bold** words that are long enough to take more than one row here."},
	))
	hs.host.Resize(50, 40)
	find := func(text string, last bool) (x, y int) {
		t.Helper()
		y = -1
		for row, line := range hs.paint() {
			if at := strings.Index(line, text); at >= 0 && (y < 0 || last) {
				x, y = len([]rune(line[:at])), row
			}
		}
		if y < 0 {
			t.Fatalf("no %q:\n%s", text, joinRows(hs.paint()))
		}
		return x, y
	}
	drag := func(from, to string) string {
		t.Helper()
		x0, y0 := find(from, false)
		x1, y1 := find(to, true)
		x1 += len([]rune(to)) - 1
		hs.host.Handle(tea.MouseClickMsg{X: x0, Y: y0, Button: tea.MouseLeft})
		hs.host.Handle(tea.MouseMotionMsg{X: x1, Y: y1, Button: tea.MouseLeft})
		hs.host.Handle(tea.MouseReleaseMsg{X: x1, Y: y1, Button: tea.MouseLeft})
		hs.paint()
		text, _ := hs.host.PointerTextSelectionOf(hs.s.ID())
		return text
	}
	if got := drag("total", "indented = 1"); got != code {
		t.Errorf("the code copies as %q", got)
	}
	if got := drag("result", "end"); got != output {
		t.Errorf("the output copies as %q", got)
	}
	if got := drag("indented", "end"); got != "indented = 1\n"+output {
		t.Errorf("source and output copy as %q", got)
	}
	if got := drag("Some", "here."); strings.Contains(got, "\n") || !strings.HasPrefix(got, "Some ") || !strings.HasSuffix(got, "row here.") {
		t.Errorf("the Markdown copies as %q", got)
	}
	if hs.s.Mode() != "command" {
		t.Error("a drag started to edit a cell")
	}
}
