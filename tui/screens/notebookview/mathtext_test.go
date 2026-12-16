package notebookview

import (
	"slices"
	"testing"
)

func TestSplitMathFindsDelimiters(t *testing.T) {
	type seg struct {
		text          string
		math, display bool
		block         bool
	}
	got := func(src string) []seg {
		var out []seg
		for _, s := range splitMath(src) {
			out = append(out, seg{s.text, s.math, s.display, s.block})
		}
		return out
	}
	for _, tc := range []struct {
		src  string
		want []seg
	}{
		{"area $\\pi r^2$ here", []seg{{"area ", false, false, false}, {"\\pi r^2", true, false, false},
			{" here", false, false, false}}},
		{"costs $5 and $10 today", []seg{{"costs $5 and $10 today", false, false, false}}},
		{"a $ b $ c", []seg{{"a $ b $ c", false, false, false}}},
		{"`$x$` and $y$", []seg{{"`$x$` and ", false, false, false}, {"y", true, false, false}}},
		{"```\n$x$\n```\n$y$", []seg{{"```\n$x$\n```\n", false, false, false}, {"y", true, false, false}}},
		{"text\n$$\nx^2\n$$\nmore", []seg{{"text\n", false, false, false}, {"\nx^2\n", true, true, true},
			{"\nmore", false, false, false}}},
		{"inline $$x$$ display", []seg{{"inline ", false, false, false}, {"x", true, true, false},
			{" display", false, false, false}}},
		{`escaped \$x\$ stays`, []seg{{`escaped \$x\$ stays`, false, false, false}}},
		{"no\n\nbreak $a\n\nb$", []seg{{"no\n\nbreak $a\n\nb$", false, false, false}}},
	} {
		if g := got(tc.src); !slices.Equal(g, tc.want) {
			t.Errorf("%q:\ngot  %+v\nwant %+v", tc.src, g, tc.want)
		}
	}
}

func TestMarkdownMathConversion(t *testing.T) {
	parts := convertMarkdownMath("Euler: $e^{i\\pi} + 1 = 0$ and $a*b$.\n\n$$\n\\frac{a}{b}\n$$\n\nEnd $\\bad$.", 40)
	if len(parts) != 3 {
		t.Fatalf("parts = %+v", parts)
	}
	if parts[0].markdown != "Euler: e\\^\\(iπ\\) \\+ 1 \\= 0 and a ∗ b.\n\n" {
		t.Errorf("first part = %q", parts[0].markdown)
	}
	if !slices.Equal(parts[1].rows, []string{"a", "─", "b"}) {
		t.Errorf("display rows = %q", parts[1].rows)
	}
	if parts[2].markdown != "\n\nEnd $\\bad$." {
		t.Errorf("unreadable math must keep its source: %q", parts[2].markdown)
	}
	// Display math wider than the reader is one row of text.
	parts = convertMarkdownMath("$$\\frac{aaaaaaaa}{b}$$", 4)
	if len(parts) != 1 || parts[0].markdown != `aaaaaaaa\/b` {
		t.Errorf("narrow display = %+v", parts)
	}
}

func TestLaTeXOutputs(t *testing.T) {
	for _, tc := range []struct {
		src  string
		want []string
		ok   bool
	}{
		{`$\displaystyle x^{2} + 1$`, []string{"x² + 1"}, true},
		{`$$\frac{1}{x}$$`, []string{"1", "─", "x"}, true},
		{`\[ \alpha \]`, []string{"α"}, true},
		{`\begin{equation} E = mc^2 \end{equation}`, []string{"E = mc²"}, true},
		{`The root is $\sqrt{2}$ here.`, []string{"The root is √2 here."}, true},
		{`Text $$\frac{a}{b}$$ after`, []string{"Text", "a", "─", "b", "after"}, true},
		{`\alpha without delimiters`, nil, false},
		{`$\unknown$`, nil, false},
		{`$unclosed`, nil, false},
	} {
		rows, ok := latexOutput(tc.src, 40)
		if ok != tc.ok || (ok && !slices.Equal(rows, tc.want)) {
			t.Errorf("%s: got %q (ok %v), want %q (ok %v)", tc.src, rows, ok, tc.want, tc.ok)
		}
	}
}

func TestEscapeMarkdown(t *testing.T) {
	if got := escapeMarkdown("a*b_[c]·2"); got != `a\*b\_\[c\]·2` {
		t.Fatalf("escape = %q", got)
	}
}
