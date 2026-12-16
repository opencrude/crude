package notebookview

import (
	"strings"

	"crude/tui/mathtext"
	"crude/tui/rendering"
)

// Math in Markdown and in text/latex outputs. Jupyter writes inline math
// as $…$ and display math as $$…$$; MathJax also reads \(…\) and \[…\] in
// LaTeX outputs. Math inside code spans and fenced code blocks stays text.

// mathSegment is a part of a text: plain text or math.
type mathSegment struct {
	text    string // the plain text, or the math source without delimiters
	source  string // the segment as written, delimiters included
	math    bool
	display bool
	// block reports display math that has its own lines.
	block bool
}

// splitMath cuts Markdown text into plain text and math. It does not look
// for math in code spans or fenced code blocks, and a $ that a digit
// follows does not close inline math, so prices stay text.
func splitMath(src string) []mathSegment {
	var segs []mathSegment
	var text strings.Builder
	flush := func() {
		if text.Len() > 0 {
			segs = append(segs, mathSegment{text: text.String(), source: text.String()})
			text.Reset()
		}
	}
	fence := ""
	lineStart := 0
	for i := 0; i < len(src); {
		if i == lineStart {
			end := strings.IndexByte(src[i:], '\n')
			if end < 0 {
				end = len(src)
			} else {
				end += i + 1
			}
			line := src[i:end]
			if marker := fenceMarker(line); marker != "" && (fence == "" || strings.HasPrefix(marker, fence[:1]) && len(marker) >= len(fence)) {
				if fence == "" {
					fence = marker
				} else {
					fence = ""
				}
				text.WriteString(line)
				i, lineStart = end, end
				continue
			}
			if fence != "" {
				text.WriteString(line)
				i, lineStart = end, end
				continue
			}
		}
		c := src[i]
		switch {
		case c == '\n':
			text.WriteByte(c)
			i++
			lineStart = i
			continue
		case c == '\\' && i+1 < len(src):
			text.WriteString(src[i : i+2])
			i += 2
			if src[i-1] == '\n' {
				lineStart = i
			}
			continue
		case c == '`':
			n := runLength(src[i:], '`')
			if end := closingRun(src, i+n, n); end >= 0 {
				span := src[i:end]
				text.WriteString(span)
				if nl := strings.LastIndexByte(span, '\n'); nl >= 0 {
					lineStart = i + nl + 1
				}
				i = end
				continue
			}
			text.WriteString(src[i : i+n])
			i += n
			continue
		case c == '$':
			if seg, end, ok := mathAt(src, i, lineStart); ok {
				flush()
				segs = append(segs, seg)
				if nl := strings.LastIndexByte(src[i:end], '\n'); nl >= 0 {
					lineStart = i + nl + 1
				}
				i = end
				continue
			}
		}
		text.WriteByte(c)
		i++
	}
	flush()
	return segs
}

// fenceMarker returns the ``` or ~~~ run that opens or closes a fenced
// code block on line, or "".
func fenceMarker(line string) string {
	trimmed := strings.TrimLeft(line, " ")
	if len(line)-len(trimmed) > 3 || len(trimmed) < 3 {
		return ""
	}
	c := trimmed[0]
	if c != '`' && c != '~' {
		return ""
	}
	n := runLength(trimmed, c)
	if n < 3 {
		return ""
	}
	return trimmed[:n]
}

func runLength(s string, c byte) int {
	n := 0
	for n < len(s) && s[n] == c {
		n++
	}
	return n
}

// closingRun finds the end of the code span that n backticks open at from.
func closingRun(src string, from, n int) int {
	for i := from; i < len(src); {
		j := strings.IndexByte(src[i:], '`')
		if j < 0 {
			return -1
		}
		j += i
		if strings.Contains(src[i:j], "\n\n") {
			return -1
		}
		m := runLength(src[j:], '`')
		if m == n {
			return j + m
		}
		i = j + m
	}
	return -1
}

// mathAt reads math that starts with the $ at i.
func mathAt(src string, i, lineStart int) (mathSegment, int, bool) {
	if strings.HasPrefix(src[i:], "$$") {
		body := i + 2
		for j := body; j+1 < len(src); j++ {
			switch {
			case src[j] == '\\':
				j++
			case src[j] == '$' && src[j+1] == '$':
				inner := src[body:j]
				if strings.TrimSpace(inner) == "" || strings.Contains(inner, "\n\n") {
					return mathSegment{}, 0, false
				}
				end := j + 2
				rest := src[end:]
				if nl := strings.IndexByte(rest, '\n'); nl >= 0 {
					rest = rest[:nl]
				}
				block := strings.TrimLeft(src[lineStart:i], " ") == "" && i-lineStart <= 3 && strings.TrimSpace(rest) == ""
				return mathSegment{text: inner, source: src[i:end], math: true, display: true, block: block}, end, true
			}
		}
		return mathSegment{}, 0, false
	}
	body := i + 1
	if body >= len(src) || src[body] == ' ' || src[body] == '\t' || src[body] == '\n' || src[body] == '$' {
		return mathSegment{}, 0, false
	}
	for j := body; j < len(src); j++ {
		switch src[j] {
		case '\\':
			j++
		case '\n':
			if j+1 < len(src) && src[j+1] == '\n' {
				return mathSegment{}, 0, false
			}
		case '$':
			prev := src[j-1]
			if prev == ' ' || prev == '\t' || prev == '\n' {
				continue
			}
			if j+1 < len(src) && src[j+1] >= '0' && src[j+1] <= '9' {
				continue
			}
			return mathSegment{text: src[body:j], source: src[i : j+1], math: true}, j + 1, true
		}
	}
	return mathSegment{}, 0, false
}

// mathPart is a part of a Markdown document after its math is converted:
// Markdown text, or the rows of a display formula.
type mathPart struct {
	markdown string
	rows     []string
}

// convertMarkdownMath converts the math of a Markdown document. Inline
// math becomes escaped Markdown text. Display math on its own lines becomes
// rows of its own when it fits width; otherwise it becomes one row of text.
// Math that the converter cannot read keeps its source.
func convertMarkdownMath(src string, width int) []mathPart {
	if !strings.Contains(src, "$") {
		return []mathPart{{markdown: src}}
	}
	var parts []mathPart
	var md strings.Builder
	for _, seg := range splitMath(src) {
		if !seg.math {
			md.WriteString(seg.text)
			continue
		}
		if seg.display && seg.block {
			if rows, ok := mathtext.ToUnicode(seg.text, true); ok && widest(rows) <= width {
				if md.Len() > 0 {
					parts = append(parts, mathPart{markdown: md.String()})
					md.Reset()
				}
				parts = append(parts, mathPart{rows: rows})
				continue
			}
		}
		if rows, ok := mathtext.ToUnicode(seg.text, false); ok {
			md.WriteString(escapeMarkdown(rows[0]))
			continue
		}
		md.WriteString(seg.source)
	}
	if md.Len() > 0 || len(parts) == 0 {
		parts = append(parts, mathPart{markdown: md.String()})
	}
	return parts
}

func widest(rows []string) int {
	w := 0
	for _, row := range rows {
		w = max(w, rendering.VisibleWidth(row))
	}
	return w
}

// escapeMarkdown escapes the ASCII punctuation of text, so Markdown shows
// it as written.
func escapeMarkdown(text string) string {
	var b strings.Builder
	for i := 0; i < len(text); i++ {
		c := text[i]
		alnum := c >= '0' && c <= '9' || c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z'
		if c < 0x80 && c > ' ' && !alnum {
			b.WriteByte('\\')
		}
		b.WriteByte(c)
	}
	return b.String()
}

// maxLaTeXBytes is the longest text/latex output that is converted.
const maxLaTeXBytes = 64 << 10

// latexOutput converts a text/latex output to rows. A text that is one
// formula shows as display math, which may use several rows; text around
// formulas stays as it is. It reports false when the text has no math or a
// formula cannot be read, or when the rows do not fit width.
func latexOutput(src string, width int) ([]string, bool) {
	src = strings.TrimSpace(src)
	if src == "" || len(src) > maxLaTeXBytes {
		return nil, false
	}
	segs := splitLaTeX(src)
	if len(segs) == 0 {
		return nil, false
	}
	if len(segs) == 1 && segs[0].math {
		if rows, ok := mathtext.ToUnicode(segs[0].text, true); ok && widest(rows) <= width {
			return rows, true
		}
		if rows, ok := mathtext.ToUnicode(segs[0].text, false); ok {
			return rows, true
		}
		return nil, false
	}
	hasMath := false
	var rows []string
	var line strings.Builder
	for _, seg := range segs {
		if !seg.math {
			text := strings.Join(strings.Fields(seg.text), " ")
			if text != "" {
				if line.Len() > 0 {
					line.WriteByte(' ')
				}
				line.WriteString(text)
			}
			continue
		}
		hasMath = true
		if seg.display {
			if math, ok := mathtext.ToUnicode(seg.text, true); ok && widest(math) <= width {
				if line.Len() > 0 {
					rows = append(rows, line.String())
					line.Reset()
				}
				rows = append(rows, math...)
				continue
			}
		}
		math, ok := mathtext.ToUnicode(seg.text, false)
		if !ok {
			return nil, false
		}
		if line.Len() > 0 {
			line.WriteByte(' ')
		}
		line.WriteString(math[0])
	}
	if line.Len() > 0 {
		rows = append(rows, line.String())
	}
	return rows, hasMath
}

// splitLaTeX cuts a LaTeX output into text and math: $…$, $$…$$, \(…\),
// \[…\] and the display environments. A text that starts with a display
// environment is all math.
func splitLaTeX(src string) []mathSegment {
	if strings.HasPrefix(src, `\begin{`) {
		return []mathSegment{{text: src, source: src, math: true, display: true}}
	}
	var segs []mathSegment
	start := 0
	for i := 0; i < len(src); i++ {
		var open, closing string
		display := false
		switch {
		case strings.HasPrefix(src[i:], "$$"):
			open, closing, display = "$$", "$$", true
		case src[i] == '$':
			open, closing = "$", "$"
		case strings.HasPrefix(src[i:], `\[`):
			open, closing, display = `\[`, `\]`, true
		case strings.HasPrefix(src[i:], `\(`):
			open, closing = `\(`, `\)`
		case src[i] == '\\':
			i++
			continue
		default:
			continue
		}
		body := i + len(open)
		end := -1
		for j := body; j+len(closing) <= len(src); j++ {
			if strings.HasPrefix(src[j:], closing) {
				end = j
				break
			}
			if src[j] == '\\' && closing == "$" || src[j] == '\\' && closing == "$$" {
				j++
			}
		}
		if end < 0 {
			return nil
		}
		if i > start {
			segs = append(segs, mathSegment{text: src[start:i], source: src[start:i]})
		}
		segs = append(segs, mathSegment{text: src[body:end], source: src[i : end+len(closing)], math: true, display: display})
		i = end + len(closing) - 1
		start = end + len(closing)
	}
	if start < len(src) {
		segs = append(segs, mathSegment{text: src[start:], source: src[start:]})
	}
	return segs
}
