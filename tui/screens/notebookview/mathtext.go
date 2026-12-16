package notebookview

import (
	"strings"

	"crude/tui/mathtext"
	"crude/tui/rendering"
)

// Only MIME text/latex needs a mixed plain text and formula reader.
// Markdown cells are parsed by mdsyntax with other Markdown documents.
type mathSegment struct {
	text          string
	math, display bool
}

func widest(rows []string) int {
	w := 0
	for _, row := range rows {
		w = max(w, rendering.VisibleWidth(row))
	}
	return w
}

// maxLaTeXBytes is the longest text/latex output that is converted.
const maxLaTeXBytes = 64 << 10

func singleFormula(src, mime string) string {
	src = strings.TrimSpace(src)
	if len(src) > maxLaTeXBytes {
		return ""
	}
	if mime == mimeTypst {
		return src
	}
	if parts := splitLaTeX(src); len(parts) == 1 && parts[0].math {
		return parts[0].text
	}
	return ""
}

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
		return []mathSegment{{text: src, math: true, display: true}}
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
			if src[j] == '\\' {
				j++
			}
		}
		if end < 0 {
			return nil
		}
		if i > start {
			segs = append(segs, mathSegment{text: src[start:i]})
		}
		segs = append(segs, mathSegment{text: src[body:end], math: true, display: display})
		i = end + len(closing) - 1
		start = end + len(closing)
	}
	if start < len(src) {
		segs = append(segs, mathSegment{text: src[start:]})
	}
	// A kernel can send a bare equation without MathJax delimiters.
	if start == 0 && len(segs) == 1 && (strings.ContainsAny(src, "^_={") ||
		strings.HasPrefix(src, `\`) && !strings.ContainsAny(src, " \t\r\n")) {
		segs[0].math, segs[0].display = true, true
	}
	return segs
}
