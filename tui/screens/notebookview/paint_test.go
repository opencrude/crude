package notebookview

import (
	"slices"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"

	"crude/tui/theme"
)

func sampleNotebook() string {
	return notebook(
		testCell{typ: "markdown", source: "# Title\n\nSome *text* here."},
		testCell{typ: "code", source: "import math\nfor i in range(3):\n    print(i, math.pi)", count: 4,
			outputs: []map[string]any{
				{"output_type": "stream", "name": "stdout", "text": "0 3.14\n1 3.14\n"},
				{"output_type": "execute_result", "execution_count": 4, "metadata": map[string]any{},
					"data": map[string]any{"text/plain": "42"}},
				{"output_type": "error", "ename": "ValueError", "evalue": "bad value",
					"traceback": []string{"\x1b[31mTraceback (most recent call last)\x1b[0m", "line 1"}},
			}},
		testCell{typ: "raw", source: "raw text"},
		testCell{typ: "code", source: ""},
	)
}

func TestPaintSnapshotWide(t *testing.T) {
	hs := newHarness(t, 64, 22)
	hs.open(sampleNotebook())
	want := []string{
		" \uf10c No kernel service  [ \uf04b  ] [ \ueb9e  ] [ \uf04d  ] [ \U000f0709  ] [ \uf141  ] [ \uf1e6  ]",
		" ▌           Title",
		" ▌",
		" ▌          Some text here.",
		"",
		"    In [4]:  import math",
		"             for i in range(3):",
		"                 print(i, math.pi)",
		"            0 3.14",
		"            1 3.14",
		"   Out [4]: 42",
		"            ValueError: bad value",
		"            Traceback (most recent call last)",
		"            line 1",
		"",
		"             raw text",
		"",
		"    In [ ]:",
		"",
		"",
		"",
		"",
	}
	checkSnapshot(t, hs.paint(), want)
}

func TestPaintSnapshotNarrow(t *testing.T) {
	hs := newHarness(t, 36, 16)
	hs.open(sampleNotebook())
	hs.key("j")
	want := []string{
		" \uf10c No kernel service  [ \uf04b  ] [ \uf141  ]",
		"        Title                      ┃",
		"                                   ┃",
		"       Some text here.             ┃",
		"                                   ┃",
		" ▌ [4]  import math                ┃",
		" ▌      for i in range(3):         ┃",
		" ▌          print(i, math.pi)      ┃",
		" ▌     0 3.14                      ┃",
		" ▌     1 3.14                      ┃",
		" ▌ [4] 42                          ┃",
		" ▌     ValueError: bad value       ┃",
		" ▌     Traceback (most recent      ┃",
		" ▌     call last)                  │",
		" ▌     line 1                      │",
		"                                   │",
	}
	checkSnapshot(t, hs.paint(), want)
}

func checkSnapshot(t *testing.T, got, want []string) {
	t.Helper()
	if !slices.Equal(got, want) {
		t.Fatalf("paint differs:\ngot:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
}

// bigNotebook has n code cells, each with source and a stream output.
func bigNotebook(n int) string {
	cells := make([]testCell, n)
	for i := range cells {
		cells[i] = testCell{typ: "code", source: "x" + itoa(i) + " = compute(" + itoa(i) + ")\nprint(x" + itoa(i) + ")",
			count: i + 1, outputs: []map[string]any{
				{"output_type": "stream", "name": "stdout", "text": strings.Repeat("value line\n", 5)}}}
		if i%10 == 0 {
			cells[i] = testCell{typ: "markdown", source: "## Section " + itoa(i) + "\n\nSome *Markdown* text."}
		}
	}
	return notebook(cells...)
}

func TestFiveHundredCellsOpenAndScrollFast(t *testing.T) {
	text := bigNotebook(500)
	hs := newHarness(t, 120, 50)
	start := time.Now()
	hs.open(text)
	hs.paint()
	opened := time.Since(start)
	rendered := 0
	for _, m := range hs.s.meta {
		if m.render != nil {
			rendered++
		}
	}
	if rendered > 60 {
		t.Errorf("opening rendered %d cells; only the cells in view should render", rendered)
	}
	start = time.Now()
	for range 200 {
		hs.host.Handle(tea.MouseWheelMsg{X: 40, Y: 20, Button: tea.MouseWheelDown})
		hs.host.Layout()
		hs.paint()
	}
	scrolled := time.Since(start)
	// Generous bounds: the race detector slows the code several times.
	if opened > 2*time.Second || scrolled > 4*time.Second {
		t.Fatalf("open took %v, 200 scroll steps took %v", opened, scrolled)
	}
	if hs.s.scroll.Offset() < 500 {
		t.Fatalf("offset = %d after 200 wheel steps", hs.s.scroll.Offset())
	}
	// Going to the end selects and shows the last cell.
	hs.key("G")
	rows := hs.paint()
	if !containsRow(rows, "x499 = compute(499)") {
		t.Fatalf("the last cell is not in view:\n%s", joinRows(rows))
	}
	t.Logf("open %v, scroll step %v", opened, scrolled/200)
}

func TestSelectionStaysInViewAfterHeightsBecomeExact(t *testing.T) {
	hs := newHarness(t, 80, 20)
	hs.open(bigNotebook(60))
	for range 40 {
		hs.key("j")
		sel := hs.s.cellIndex(hs.s.SelectedCell())
		visible := false
		for _, vc := range hs.s.visible {
			if vc.index == sel && vc.y >= 0 && vc.y < hs.s.body.H {
				visible = true
			}
		}
		if !visible {
			t.Fatalf("cell %d is selected but not in view", sel)
		}
	}
}

func TestNotebookToolbarUsesFontPreference(t *testing.T) {
	hs := newHarness(t, 135, 22)
	hs.open(sampleNotebook())
	for _, nerd := range []bool{false, true, false} {
		th := theme.DefaultDark()
		th.Tree.Config.UseNerdFont = &nerd
		hs.host.SetTheme(th)
		hs.layout()
		row := hs.paint()[0]
		want := []string{"Run", "Run all", "Stop", "Restart", "Clear", "...", "Kernel"}
		if nerd {
			want = []string{"\uf04b ", "\ueb9e ", "\uf04d ", "\U000f0709 ", "\uf12d ", "\uf141 ", "\uf1e6 "}
		} else {
			for _, r := range row {
				if r > 127 {
					t.Fatalf("non-ASCII fallback in %q", row)
				}
			}
		}
		for _, label := range want {
			if !strings.Contains(row, "[ "+label+" ]") {
				t.Fatalf("missing %q in %q", label, row)
			}
		}
	}
}

func TestNotebookToolbarShortcuts(t *testing.T) {
	hs := newHarness(t, 135, 22)
	hs.open(sampleNotebook())
	for index, want := range map[int]string{interruptButton: "Interrupt kernel (Press I twice)", restartButton: "Restart kernel (Press 0 twice)", runAllButton: "Run all cells"} {
		if tip, _, ok := hs.s.buttons[index].Tooltip(); !ok || tip != want {
			t.Errorf("button %d: %s", index, tip)
		}
	}
}
