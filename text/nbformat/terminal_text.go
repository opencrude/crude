package nbformat

import (
	"strings"
	"unicode/utf8"
)

// ansiLen returns the length of the escape sequence that starts with ESC at
// s[i]: CSI, OSC, DCS/SOS/PM/APC strings, nF sequences and two-byte escapes.
// An unterminated sequence runs to the end of s.
func ansiLen(s string, i int) int {
	j := i + 1
	if j >= len(s) {
		return 1
	}
	switch c := s[j]; {
	case c == '[':
		j++
		for j < len(s) && s[j] >= 0x20 && s[j] <= 0x3f {
			j++
		}
		if j < len(s) && s[j] >= 0x40 && s[j] <= 0x7e {
			j++
		}
		return j - i
	case c == ']' || c == 'P' || c == 'X' || c == '^' || c == '_':
		j++
		for j < len(s) {
			if c == ']' && s[j] == 0x07 {
				return j + 1 - i
			}
			if s[j] == 0x1b && j+1 < len(s) && s[j+1] == '\\' {
				return j + 2 - i
			}
			j++
		}
		return j - i
	case c >= 0x20 && c <= 0x2f:
		for j < len(s) && s[j] >= 0x20 && s[j] <= 0x2f {
			j++
		}
		if j < len(s) {
			j++
		}
		return j - i
	default:
		_, size := utf8.DecodeRuneInString(s[j:])
		return j + size - i
	}
}

// StripANSI removes ANSI escape sequences, such as the colors in a Python
// traceback.
func StripANSI(text string) string {
	i := strings.IndexByte(text, 0x1b)
	if i < 0 {
		return text
	}
	var b strings.Builder
	b.Grow(len(text))
	for i >= 0 {
		b.WriteString(text[:i])
		text = text[i+ansiLen(text, i):]
		i = strings.IndexByte(text, 0x1b)
	}
	b.WriteString(text)
	return b.String()
}

// segment is one unit of a line being resolved: a visible character, or an
// escape sequence that takes no column.
type segment struct {
	s       string
	visible bool
}

// ResolveCarriageReturns applies carriage returns and backspaces like
// JupyterLab does for stream output, so a progress bar shows its final
// state: "\r\n" is a newline; "\r" moves to the start of the line, where
// later characters overwrite earlier ones and the rest of the longer line
// stays; "\b" removes the character before it. ANSI escape sequences stay
// intact and take no column. A trailing "\r" is kept, so text that arrives
// later still overwrites the line.
func ResolveCarriageReturns(text string) string {
	if !strings.ContainsAny(text, "\r\b") {
		return text
	}
	var b strings.Builder
	b.Grow(len(text))
	var line []segment
	// col is the cursor column; k is the index in line of the visible
	// segment at the cursor, or len(line) when the cursor is at the end.
	col, k := 0, 0
	flush := func() {
		for _, sg := range line {
			b.WriteString(sg.s)
		}
		line = line[:0]
		col, k = 0, 0
	}
	// nextVisible returns the index of the first visible segment at or
	// after i, or len(line).
	nextVisible := func(i int) int {
		for i < len(line) && !line[i].visible {
			i++
		}
		return i
	}
	trailingCR := false
	for i := 0; i < len(text); {
		c := text[i]
		trailingCR = false
		switch c {
		case '\n':
			flush()
			b.WriteByte('\n')
			i++
		case '\r':
			i++
			if i < len(text) && text[i] == '\n' {
				continue
			}
			col, k = 0, nextVisible(0)
			trailingCR = i == len(text)
		case '\b':
			if col > 0 {
				j := k - 1
				for !line[j].visible {
					j--
				}
				line = append(line[:j], line[j+1:]...)
				col--
				k--
			}
			i++
		case 0x1b:
			n := ansiLen(text, i)
			line = append(line, segment{})
			copy(line[k+1:], line[k:])
			line[k] = segment{s: text[i : i+n]}
			k++
			i += n
		default:
			_, size := utf8.DecodeRuneInString(text[i:])
			sg := segment{s: text[i : i+size], visible: true}
			if k < len(line) {
				line[k] = sg
				k = nextVisible(k + 1)
			} else {
				line = append(line, sg)
				k = len(line)
			}
			col++
			i += size
		}
	}
	flush()
	if trailingCR {
		b.WriteByte('\r')
	}
	return b.String()
}
