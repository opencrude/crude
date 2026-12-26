package mdsyntax

import (
	"strconv"
	"strings"
)

// typstCounts are how many numbers of each counter a block of a Typst
// document uses, in the order of typstCounters.
type typstCounts [4]int

const (
	countImages = iota
	countTables
	countRaw
	countEquations
)

var typstCounters = [...]string{
	countImages:    "figure.where(kind: image)",
	countTables:    "figure.where(kind: table)",
	countRaw:       "figure.where(kind: raw)",
	countEquations: "math.equation",
}

// advance is the code that moves the counters that own uses past c.
func (c typstCounts) advance(own typstCounts) string {
	var b strings.Builder
	for kind, n := range c {
		if n > 0 && own[kind] > 0 {
			b.WriteString("#counter(")
			b.WriteString(typstCounters[kind])
			b.WriteString(").update(n => n + ")
			b.WriteString(strconv.Itoa(n))
			b.WriteString(")\n")
		}
	}
	return b.String()
}

// countTypst counts the figures and block equations of a top-level block. A
// rule, such as "#let plot(x) = figure(x)", places none.
func countTypst(src string, block *Node) (c typstCounts) {
	if IsRule(src, block) {
		return c
	}
	block.Walk(func(n *Node) bool {
		switch n.Kind {
		case MathBlock:
			c[countEquations]++
			return false
		case CodeExpr, Paragraph:
			countFigures(src, n.Start, n.End, n.Kind == CodeExpr, &c)
			return false
		}
		return n.Kind.IsBlock()
	})
	return c
}

// countFigures counts the calls of figure in src[from:to], which can be
// inside other calls and content. In plain text a call starts with #.
func countFigures(src string, from, to int, inCode bool, c *typstCounts) {
	const call = "figure("
	if !strings.Contains(src[from:to], call) {
		return
	}
	for i := from; i < to; {
		if end := typstOpaque(src, i, to); end > i {
			i = end
			continue
		}
		end := identEnd(src[:to], i)
		if end == i {
			i++
			continue
		}
		if strings.HasPrefix(src[i:to], call) && (inCode || i > from && src[i-1] == '#') {
			if stop := codeClose(src, end, to, 0); stop > 0 {
				if kind := figureKind(src, end, stop); kind >= 0 {
					c[kind]++
				}
			}
		}
		i = end
	}
}

// typstOpaque returns the end of the string, comment or raw text at i, whose
// text is not code, or i when there is none.
func typstOpaque(src string, i, to int) int {
	end := i
	switch rest := src[i:to]; {
	case rest[0] == '"':
		end = stringEnd(src, i, to)
	case strings.HasPrefix(rest, "//") && (i == 0 || src[i-1] != ':'):
		end = min(to, lineEndOf(src, i))
	case strings.HasPrefix(rest, "/*"):
		end = commentEnd(src, i, to)
	case rest[0] == '`':
		end = embeddedEnd(src, i, to)
	}
	return max(i, end)
}

// figureKind returns the counter of the figure whose arguments are
// src[from:to], or -1 for one that has no number or its own kind. Without an
// explicit kind, Typst looks for the first picture, table or code in the
// body, and otherwise counts the figure as a picture.
func figureKind(src string, from, to int) int {
	kind := -1
	kinds := map[string]int{"image": countImages, "table": countTables, "raw": countRaw}
	for i := from; i < to; {
		if src[i] == '`' && kind < 0 {
			kind = countRaw
		}
		if end := typstOpaque(src, i, to); end > i {
			i = end
			continue
		}
		end := identEnd(src[:to], i)
		if end == i {
			i++
			continue
		}
		word, rest := src[i:end], strings.TrimLeft(src[end:to], " \t\r\n")
		calls := end < to && (src[end] == '(' || src[end] == '[')
		if value, named := strings.CutPrefix(rest, ":"); named {
			value = strings.TrimLeft(value, " \t\r\n")
			switch word {
			case "numbering":
				if strings.HasPrefix(value, "none") {
					return -1
				}
			case "kind":
				if explicit, known := kinds[value[:identEnd(value, 0)]]; known {
					return explicit
				}
				if !strings.HasPrefix(value, "auto") {
					return -1
				}
			}
		} else if found, known := kinds[word]; known && kind < 0 && calls {
			kind = found
		}
		i = end
	}
	return max(kind, countImages)
}
