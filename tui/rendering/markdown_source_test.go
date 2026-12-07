package rendering

import (
	"strings"
	"testing"

	"crude/tui/theme"
)

func TestMappedMarkdownKeepsLiteralCodeAndSourceWhitespace(t *testing.T) {
	for _, tc := range []struct{ source, want string }{
		{"```text\r\n\tfirst  \r\n\r\n\tsecond\r\n```", "\tfirst  \r\n\r\n\tsecond\r\n"},
		{"> ~~~~text\n> a\\*b &lt;tag&gt;\n> ```\n> ~~~~", "a\\*b &lt;tag&gt;\n```\n"},
		{"```text\nx\x1b_fake\x1b\\y\n```", "x\x1b_fake\x1b\\y\n"},
	} {
		source := tc.source
		p, err := MakeMdRenderer(80, theme.DefaultDark()).RenderMapped(source)
		if err != nil {
			t.Fatal(err)
		}
		parser := p.Parser()
		var code *CopyText
		for line := range strings.SplitSeq(p.ANSI, "\n") {
			runs := parser.ParseLine(line)
			for _, run := range runs {
				if run.Copy.Text != nil && !run.Copy.Valid() {
					t.Fatalf("invalid source range: %+v", run.Copy)
				}
			}
			for _, run := range runs {
				if run.Copy.Valid() && run.Copy.Text.Code {
					code = run.Copy.Text
				}
			}
		}
		if code == nil || code.Value != tc.want {
			t.Fatalf("block source=%+v want %q", code, tc.want)
		}
	}
}
func TestMappedMarkdownDoesNotTreatSourceControlsAsCopyMetadata(t *testing.T) {
	input := "hello &#27;_1&#27;\\ world\n\n```text\nx\n```"
	p, err := MakeMdRenderer(80, theme.DefaultDark()).RenderMapped(input)
	if err != nil {
		t.Fatal(err)
	}
	parser := p.Parser()
	for line := range strings.SplitSeq(p.ANSI, "\n") {
		for _, run := range parser.ParseLine(line) {
			if strings.ContainsRune(run.Text, '\x1b') || run.Copy.Valid() && !run.Copy.Text.Code && run.Copy.Text.Block != 0 {
				t.Fatalf("source control changed the painted text or map: %+v", run)
			}
		}
	}
}

func TestLiteralCodeWrapKeepsWhitespaceAndMapsEveryGrapheme(t *testing.T) {
	// The prose wrapper dropped the leading spaces and split the combining
	// mark from its space, attributing the parentheses to unrelated bytes.
	const line = "first="
	literal := line + strings.Repeat(" ", 40) + "é\u2009\u0301()\t界  "
	for _, width := range []int{14, 30, 80} {
		p, err := MakeMdRenderer(width, theme.DefaultDark()).RenderMapped(" > ```bash\n > " + literal + "\n > ```")
		if err != nil {
			t.Fatal(err)
		}
		parser := p.Parser()
		at := 0
		for row := range strings.SplitSeq(p.ANSI, "\n") {
			runs := parser.ParseLine(row)
			columns := 0
			for _, run := range runs {
				columns += VisibleWidth(run.Text)
				if !run.Copy.Valid() || !run.Copy.Text.Code {
					continue
				}
				r := run.Copy
				if r.End == at && r.String() == "\t" {
					continue
				} // one expanded tab across two rows
				if r.Start != at || r.String() != run.Text && r.String() != "\t" {
					t.Fatalf("width %d source at %d: %q maps to %q (%d:%d)", width, at, run.Text, r.String(), r.Start, r.End)
				}
				at = r.End
			}
			if columns > width {
				t.Fatalf("width %d overflowed with %d columns", width, columns)
			}
		}
		if at != len(literal) {
			t.Fatalf("width %d mapped %d of %d bytes", width, at, len(literal))
		}
	}
}
