package chatprojection

import (
	"strings"
	"testing"

	"crude/tui/cell"
	"crude/tui/theme"
	"crude/tui/ui"
)

func TestMarkdownReaderTextKeepsStylesOnTheirWords(t *testing.T) {
	text, runs, _ := MarkdownReaderContent("```go\nfunc Answer() int\n```\n\nReturns the **BOLD_WORD** value.\n\n- first item", 40, theme.DefaultDark(), nil)
	for _, marker := range []string{"```", "**"} {
		if strings.Contains(text, marker) {
			t.Fatalf("Markdown markers left in reader text:\n%s", text)
		}
	}
	for _, want := range []string{"func Answer() int", "Returns the BOLD_WORD value.", "first item"} {
		if !strings.Contains(text, want) {
			t.Fatalf("missing %q in reader text:\n%s", want, text)
		}
	}
	for _, line := range strings.Split(text, "\n") {
		if strings.HasSuffix(line, " ") {
			t.Fatalf("layout padding left at the end of %q", line)
		}
	}
	start := len([]rune(text[:strings.Index(text, "BOLD_WORD")]))
	styled := func(offset int) (ui.TextStyle, bool) {
		for _, run := range runs {
			if run.Start <= offset && offset < run.End {
				return run.Style, true
			}
		}
		return ui.TextStyle{}, false
	}
	for offset := start; offset < start+len("BOLD_WORD"); offset++ {
		if style, ok := styled(offset); !ok || style.Attr&cell.AttrBold == 0 {
			t.Fatalf("rune %d of the bold word is not bold: %+v %t", offset-start, style, ok)
		}
	}
	if style, ok := styled(start - 2); ok && style.Attr&cell.AttrBold != 0 {
		t.Fatal("bold leaked onto the text before the bold word")
	}
	for i, run := range runs {
		if run.End <= run.Start || i > 0 && run.Start < runs[i-1].End {
			t.Fatalf("style runs are empty or overlap: %+v", runs)
		}
	}
}
