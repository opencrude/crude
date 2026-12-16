package notebookview

import (
	"slices"
	"testing"
)

func TestLaTeXOutputs(t *testing.T) {
	for _, tc := range []struct {
		src  string
		want []string
		ok   bool
	}{
		{`$\displaystyle x^{2} + 1$`, []string{"x² + 1"}, true},
		{`$$\frac{1}{x}$$`, []string{"1", "─", "x"}, true},
		{`\[ \alpha \]`, []string{"α"}, true},
		{`\frac{a}{b}`, []string{"a", "─", "b"}, true},
		{`\pi`, []string{"π"}, true},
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
