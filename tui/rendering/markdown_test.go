package rendering

import (
	"runtime"
	"strings"
	"testing"

	"crude/tui/cell"
	"crude/tui/surface"
	"crude/tui/theme"

	"github.com/charmbracelet/x/ansi"
)

func TestMarkdownKeepsEstablishedVisualHierarchy(t *testing.T) {
	for _, th := range []*theme.Theme{theme.DefaultDark(), theme.DefaultLight()} {
		t.Run(th.Name, func(t *testing.T) {
			md := MakeMdRenderer(110, th)
			raw, err := md.Render("# MainTitle\n\n## SectionTitle\n\nBody text with `literal` and [Reference](https://example.test/guide).")
			if err != nil {
				t.Fatal(err)
			}
			var title, section, code, label, href AnsiRun
			for _, run := range ParseAnsiRuns(raw) {
				switch {
				case strings.Contains(run.Text, "MainTitle"):
					title = run
				case strings.Contains(run.Text, "SectionTitle"):
					section = run
				case strings.Contains(run.Text, "literal"):
					code = run
				case strings.Contains(run.Text, "Reference"):
					label = run
				case strings.Contains(run.Text, "https://example.test/guide") && run.Attr&cell.AttrUnderline != 0:
					href = run
				}
			}
			if title.Text == "" || title.BG.IsDefault() || title.Attr&cell.AttrBold == 0 {
				t.Errorf("level-one heading lost its established bold, filled treatment: %+v", title)
			}
			if code.Text == "" || code.BG.IsDefault() || code.FG.Equal(section.FG) {
				t.Errorf("inline code and headings lost their distinct treatments: code=%+v heading=%+v", code, section)
			}
			if label.Text == "" || href.Text == "" || label.FG.Equal(href.FG) {
				t.Errorf("link label and destination collapsed to the same ink: label=%+v href=%+v", label, href)
			}
		})
	}
}

// Chat text is not HTML. Glamour sanitizes recognized tags away, which deleted
// words from model output and delegated assignments; they must stay literal
// while ordinary Markdown keeps rendering.
func TestMarkdownKeepsLiteralTagsAsText(t *testing.T) {
	md := MakeMdRenderer(110, theme.DefaultDark())
	raw, err := md.Render("**Audit** the <task> handling for Vec<T>:\n\n- first\n\n<context>\nrepo uses <b>go</b>\n</context>\n\nSee <https://example.test/a>.")
	if err != nil {
		t.Fatal(err)
	}
	var text strings.Builder
	var bold bool
	for _, run := range ParseAnsiRuns(raw) {
		text.WriteString(run.Text)
		bold = bold || strings.Contains(run.Text, "Audit") && run.Attr&cell.AttrBold != 0
	}
	plain := text.String()
	for _, want := range []string{"the <task> handling for Vec<T>:", "<context>", "repo uses <b>go</b>", "</context>", "https://example.test/a"} {
		if !strings.Contains(plain, want) {
			t.Errorf("rendered Markdown dropped %q: %q", want, plain)
		}
	}
	if !bold || strings.Contains(plain, "**") || !strings.Contains(plain, "• first") {
		t.Errorf("ordinary Markdown stopped rendering: bold=%t text=%q", bold, plain)
	}
}

func TestANSIControlsDoNotBecomePaintedText(t *testing.T) {
	for _, wrapper := range []struct{ name, start, end string }{
		{"OSC-ST", "\x1b]8;id=7;https://example.test/hidden\x1b\\", "\x1b]8;;\x1b\\"},
		{"OSC-BEL", "\x1b]8;;https://example.test/hidden\a", "\x1b]8;;\a"},
		{"OSC-C1", "\x9d8;;https://example.test/hidden\x9c", "\x9d8;;\x9c"},
	} {
		t.Run(wrapper.name, func(t *testing.T) {
			input := "before " + wrapper.start + "\x1b[1;4mLink\x1b[0m" + wrapper.end + " after"
			var text strings.Builder
			for _, run := range ParseAnsiRuns(input) {
				text.WriteString(run.Text)
			}
			if text.String() != "before Link after" {
				t.Fatalf("hyperlink metadata leaked into text: %q", text.String())
			}
			buf := surface.NewCellBuffer(80, 1)
			RenderToBufferAt(buf, 0, 0, input)
			var painted strings.Builder
			for x := range 17 {
				painted.WriteRune(buf.Get(x, 0).Char)
			}
			if painted.String() != "before Link after" {
				t.Fatalf("surface parser leaked metadata or shifted text: %q", painted.String())
			}
		})
	}
}

// An unlabeled code fence asks chroma for the lexer named "". Chroma globs
// every file pattern twice before it analyses the text (about 3 ms), on
// every render: a dense transcript repaints many such fences.
func BenchmarkMarkdownUnlabeledFence(b *testing.B) {
	renderer := MakeMdRenderer(100, theme.DefaultDark())
	source := "Output:\n\n```\nok  \tcrude/tui/rendering\t3.307s\nPASS\n```\n\n```go\npackage main\n```\n"
	b.ReportAllocs()
	for b.Loop() {
		if _, err := renderer.Render(source); err != nil {
			b.Fatal(err)
		}
	}
}

// Each nested quote or list takes columns. When none were left, 100 ">" took
// seconds and a gigabyte, and a longer line ended the program.
func TestMarkdownNestingIsBounded(t *testing.T) {
	for _, width := range []int{12, 40, 80} {
		renderer := MakeMdRenderer(width, theme.DefaultDark())
		for name, source := range map[string]string{
			"quotes": strings.Repeat(">", 100) + " end",
			"lists":  strings.Repeat("- ", 50) + "end",
			"mixed":  strings.Repeat("> - ", 25) + "end",
		} {
			var before, after runtime.MemStats
			runtime.ReadMemStats(&before)
			out, err := renderer.Render(source)
			runtime.ReadMemStats(&after)
			if err != nil || !strings.Contains(ansi.Strip(out), "end") {
				t.Errorf("%s at %d columns lost the text: %v", name, width, err)
			}
			if used := (after.TotalAlloc - before.TotalAlloc) >> 20; used > 40 && !raceDetector {
				t.Errorf("%s at %d columns: %d MB were allocated for one line", name, width, used)
			}
		}
	}
	doc := MakeMdRenderer(80, theme.DefaultDark()).Parse(strings.Repeat(">", 1<<20))
	depth := 0
	for n := doc.node; n != nil; n = n.FirstChild() {
		depth++
	}
	if depth > maxMarkdownNesting+3 {
		t.Fatalf("%d levels", depth)
	}
}
