package markdownlive

import "strings"

// lineMark is the spacing of the counts that lineIndex keeps.
const lineMark = 64 << 10

// lineIndex counts the lines of the view's text, so the line of an offset
// costs at most one count of lineMark bytes. The view drops it when the
// text changes.
type lineIndex struct {
	// marks[i] is the number of newlines before offset i*lineMark.
	marks []int
	total int
	built bool
}

func (li *lineIndex) build(src string) {
	li.marks = li.marks[:0]
	n := 0
	for at := 0; at <= len(src); at += lineMark {
		li.marks = append(li.marks, n)
		n += strings.Count(src[at:min(len(src), at+lineMark)], "\n")
	}
	li.total, li.built = n, true
}

// of returns the zero-based line of offset in src.
func (li *lineIndex) of(src string, offset int) int {
	if !li.built {
		li.build(src)
	}
	offset = max(0, min(offset, len(src)))
	i := offset / lineMark
	return li.marks[i] + strings.Count(src[i*lineMark:offset], "\n")
}

// lineNumber returns the one-based number of the line at offset and the
// width of the widest number in the text, or two zeros when the line is
// not known: a window whose start line is not counted yet.
func (v *View) lineNumber(offset int) (line, width int) {
	first := int64(0)
	if w, ok := v.window(); ok {
		start, known := w.StartLine()
		if !known {
			return 0, 0
		}
		first = start
	}
	line = int(first) + v.lines.of(v.src, offset) + 1
	last := int(first) + v.lines.total + 1
	width = 2
	for n := last; n >= 100; n /= 10 {
		width++
	}
	return line, width
}
