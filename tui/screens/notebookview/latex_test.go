package notebookview

import (
	"slices"
	"strings"
	"testing"
)

func TestTeXInline(t *testing.T) {
	for _, tc := range []struct{ src, want string }{
		{`\alpha + \beta = \gamma`, "α + β = γ"},
		{`\Gamma \Delta \Omega \varepsilon \varphi`, "ΓΔΩεφ"},
		{`x^2 + y^{10} - z_{ij}`, "x² + y¹⁰ − zᵢⱼ"},
		{`a_1^2`, "a₁²"},
		{`x^{n+1}`, "xⁿ⁺¹"},
		{`e^{i\pi}`, "e^(iπ)"},
		{`x_{\max}`, "xₘₐₓ"},
		{`\frac{a}{b}`, "a/b"},
		{`\frac{a+b}{c}`, "(a + b)/c"},
		{`\frac{1}{2} + \tfrac{3}{4}`, "½ + ¾"},
		{`\dfrac{x}{y+1}`, "x/(y + 1)"},
		{`\sqrt{x}`, "√x"},
		{`\sqrt{x+1}`, "√(x + 1)"},
		{`\sqrt[3]{8}`, "∛8"},
		{`\sqrt[n]{x}`, "ⁿ√x"},
		{`\sum_{k=1}^{n} k`, "∑ₖ₌₁ⁿ k"},
		{`\int_0^\infty f(x)\,dx`, "∫₀^∞ f(x) dx"},
		{`\prod_{i} x_i`, "∏ᵢ xᵢ"},
		{`\lim_{x \to 0} f(x)`, "lim_(x→0) f(x)"},
		{`\mathbb{R}^n \to \mathbb{C}`, "ℝⁿ → ℂ"},
		{`\mathcal{L} \mathfrak{g} \mathbb{1}`, "ℒ𝔤𝟙"},
		{`\mathrm{d}x \mathbf{v}`, "dxv"},
		{`\left( \frac{a}{b} \right)`, "(a/b)"},
		{`\left\{ x \right.`, "{x"},
		{`\leq \geq \neq \approx \equiv`, "≤ ≥ ≠ ≈ ≡"},
		{`a \leq b`, "a ≤ b"},
		{`-x + 1`, "−x + 1"},
		{`a = -b`, "a = −b"},
		{`\sin x + \cos(y)`, "sin x + cos(y)"},
		{`2\sin\theta`, "2 sin θ"},
		{`a \times b \cdot c \pm d`, "a × b · c ± d"},
		{`x \in A \cup B`, "x ∈ A ∪ B"},
		{`\forall x \exists y`, "∀x∃y"},
		{`\infty \partial \nabla \hbar`, "∞∂∇ℏ"},
		{`f'(x) + g''`, "f′(x) + g′′"},
		{`90^\circ`, "90°"},
		{`A^T A^{-1}`, "AᵀA⁻¹"},
		{`\hat{x}`, "x̂"},
		{`\vec{v}`, "v⃗"},
		{`\overline{AB}`, "A̅B̅"},
		{`\text{if } x > 0`, "if x > 0"},
		{`\operatorname{rank} A`, "rank A"},
		{`\not= \not\in`, "≠ ∉"},
		{`\binom{n}{k}`, "C(n, k)"},
		{`\begin{pmatrix} 1 & 2 \\ 3 & 4 \end{pmatrix}`, "(1, 2; 3, 4)"},
		{`\begin{bmatrix} a & b \end{bmatrix}`, "[a, b]"},
		{`\displaystyle \left[ 1, \  2\right]`, "[1, 2]"},
		{`a \quad b`, "a  b"},
		{`x \bmod 3`, "x mod 3"},
		{`a \pmod{n}`, "a (mod n)"},
		{`1.5 \times 10^{-3}`, "1.5 × 10⁻³"},
		{`x % comment` + "\n" + `+ y`, "x + y"},
		{`\{1, 2\}`, "{1, 2}"},
		{`\langle u, v \rangle`, "⟨u, v⟩"},
		{`\overset{!}{=}`, "=^!"},
		{`\color{red}{x} \textcolor{blue}{y}`, "xy"},
	} {
		rows, ok := texToUnicode(tc.src, false)
		if !ok || len(rows) != 1 || rows[0] != tc.want {
			t.Errorf("%s: got %q (ok %v), want %q", tc.src, rows, ok, tc.want)
		}
	}
}

func TestTeXDisplayStacks(t *testing.T) {
	for _, tc := range []struct {
		src  string
		want []string
	}{
		{`\frac{a+b}{c-d}`, []string{"a + b", "─────", "c − d"}},
		{`\frac{1}{x}`, []string{"1", "─", "x"}},
		{`\sum_{k=1}^{n} k^2`, []string{" n", " ∑  k²", "k=1"}},
		{`\lim_{x \to 0} \frac{\sin x}{x} = 1`, []string{"    sin x", "lim ───── = 1", "x→0   x"}},
		{`e^{i\pi} + 1 = 0`, []string{" iπ", "e   + 1 = 0"}},
		{`\left( \frac{a}{b} \right)^2`, []string{"⎛a⎞", "⎜─⎟²", "⎝b⎠"}},
		{`\begin{pmatrix} 1 & 2 \\ 3 & 4 \end{pmatrix}`, []string{"⎛1  2⎞", "⎝3  4⎠"}},
		{`\begin{bmatrix} 1 \\ 2 \\ 3 \end{bmatrix}`, []string{"⎡1⎤", "⎢2⎥", "⎣3⎦"}},
		{`|x| = \begin{cases} x & x \geq 0 \\ -x & \text{otherwise} \end{cases}`,
			[]string{"|x| = ⎰x   x ≥ 0", "      ⎱−x  otherwise"}},
		{`\begin{aligned} a &= b + c \\ &= d \end{aligned}`, []string{"a = b + c", "  = d"}},
		{`x = 1 \\ y = 2`, []string{"x = 1", "y = 2"}},
		{`\binom{n}{k}`, []string{"⎛n⎞", "⎝k⎠"}},
		{`\overset{def}{=}`, []string{"def", " ="}},
		{`\frac{\frac{1}{2}}{3}`, []string{"1", "─", "2", "─", "3"}},
	} {
		rows, ok := texToUnicode(tc.src, true)
		if !ok || !slices.Equal(rows, tc.want) {
			t.Errorf("%s:\ngot  %q (ok %v)\nwant %q", tc.src, rows, ok, tc.want)
		}
	}
}

func TestTeXDisplayCentersMatrixColumns(t *testing.T) {
	rows, ok := texToUnicode(`\begin{pmatrix} 10 & 2 \\ 3 & 400 \end{pmatrix}`, true)
	if !ok {
		t.Fatal("matrix not read")
	}
	if !slices.Equal(rows, []string{"⎛10   2 ⎞", "⎝3   400⎠"}) {
		t.Fatalf("rows = %q", rows)
	}
}

func TestTeXFailsClosed(t *testing.T) {
	for _, src := range []string{
		``, `   `, `\unknowncommand`, `\frac{a}`, `{x`, `x}`, `x^2^3`, `x_1_2`, `\begin{foo} x \end{foo}`,
		`\begin{matrix} a \end{pmatrix}`, `\left( x`, `a & b`, `#`, `$x$`, `\sqrt[3{x}`,
		strings.Repeat("{", maxMathDepth+2) + "x" + strings.Repeat("}", maxMathDepth+2),
		strings.Repeat("x", maxMathBytes+1),
	} {
		if rows, ok := texToUnicode(src, true); ok {
			t.Errorf("%q converted to %q", src, rows)
		}
		if rows, ok := texToUnicode(src, false); ok {
			t.Errorf("%q converted inline to %q", src, rows)
		}
	}
}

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
