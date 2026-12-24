package nbformat

import (
	"slices"
	"strings"
	"unicode/utf8"
)

// style is the formatting of a notebook file, detected when it is parsed
// and reproduced when it is written.
type style struct {
	pretty      bool   // one value per line
	indent      string // one nesting level when pretty
	newline     string // "\n" or "\r\n"
	trail       string // after a comma (before the newline when pretty)
	keySep      string // between a key and its value
	sorted      bool   // write object keys in sorted order
	ascii       bool   // escape non-ASCII characters (Python ensure_ascii)
	upperHex    bool   // upper-case hex digits in \u escapes
	escapeHTML  bool   // escape <, > and & (Go encoding/json)
	escapeSlash bool   // escape / as \/
	lineLists   bool   // write multiline text as a list of lines
	prefix      string // bytes before the value (byte order mark, whitespace)
	suffix      string // bytes after the value (usually the final newline)
}

// pythonStyle is the output of Python nbformat.writes, used by Jupyter.
func pythonStyle() style {
	return style{
		pretty:    true,
		indent:    " ",
		newline:   "\n",
		keySep:    ": ",
		sorted:    true,
		lineLists: true,
		suffix:    "\n",
	}
}

// compactStyle writes JSON values returned by accessors.
var compactStyle = style{keySep: ":"}

// detectedStyle turns parser evidence into a style.
func (d *detection) style() style {
	st := pythonStyle()
	if i := strings.LastIndexByte(d.openWS, '\n'); i >= 0 {
		st.indent = d.openWS[i+1:]
		if i > 0 && d.openWS[i-1] == '\r' {
			st.newline = "\r\n"
		}
	} else if d.haveOpen {
		st.pretty, st.indent = false, ""
	}
	if d.haveKeySep {
		st.keySep = d.keySep
	}
	switch {
	case d.haveComma && st.pretty:
		trail := d.commaWS
		if i := strings.IndexByte(trail, '\n'); i >= 0 {
			trail = trail[:i]
		}
		st.trail = strings.TrimSuffix(trail, "\r")
	case d.haveComma:
		st.trail = d.commaWS
	case !st.pretty && st.keySep != ":":
		st.trail = " "
	}
	st.sorted = !d.unsorted
	st.ascii = d.escNonASCII && !d.rawNonASCII
	st.upperHex = d.upperHex && !d.lowerHex
	st.escapeHTML = d.escHTML && !d.rawHTML
	st.escapeSlash = d.escSlash && !d.rawSlash
	return st
}

// writer serializes node trees in a style.
type writer struct {
	b      []byte
	st     *style
	breaks []string // newline plus indentation, by depth
	// Only a preview limits lines. File and compact writers always use zero.
	lineLimit, hidden int
}

func (w *writer) lineBreak(depth int) bool {
	if w.lineLimit > 0 {
		if w.lineLimit == 1 {
			w.hidden++
			return false
		}
		w.lineLimit--
	}
	for len(w.breaks) <= depth {
		if len(w.breaks) == 0 {
			w.breaks = append(w.breaks, w.st.newline)
			continue
		}
		w.breaks = append(w.breaks, w.breaks[len(w.breaks)-1]+w.st.indent)
	}
	w.b = append(w.b, w.breaks[depth]...)
	return true
}

// Each non-empty container adds a line for every child and one for the
// closing delimiter. Count hidden lines without writing keys, values or
// indentation, even for wide arrays deep in a document.
func prettyBreaks(n *node) int {
	count := len(n.items) + len(n.pairs)
	if count == 0 {
		return 0
	}
	for _, item := range n.items {
		count += prettyBreaks(item)
	}
	for _, p := range n.pairs {
		count += prettyBreaks(p.val)
	}
	return count + 1
}

func (w *writer) value(n *node, depth int) {
	switch n.kind {
	case kindNull:
		w.b = append(w.b, "null"...)
	case kindTrue:
		w.b = append(w.b, "true"...)
	case kindFalse:
		w.b = append(w.b, "false"...)
	case kindNumber:
		w.b = append(w.b, n.raw...)
	case kindString:
		if n.raw != "" {
			w.b = append(w.b, n.raw...)
		} else {
			w.quote(n.str)
		}
	case kindArray:
		if len(n.items) == 0 {
			w.b = append(w.b, "[]"...)
			return
		}
		w.b = append(w.b, '[')
		for i, it := range n.items {
			if i > 0 && w.hidden == 0 {
				w.b = append(w.b, ',')
				w.b = append(w.b, w.st.trail...)
			}
			if w.st.pretty && !w.lineBreak(depth+1) {
				w.hidden += prettyBreaks(it)
				continue
			}
			w.value(it, depth+1)
		}
		if w.st.pretty && !w.lineBreak(depth) {
			return
		}
		w.b = append(w.b, ']')
	case kindObject:
		if len(n.pairs) == 0 {
			w.b = append(w.b, "{}"...)
			return
		}
		pairs := n.pairs
		if w.st.sorted && !pairsSorted(pairs) {
			pairs = slices.Clone(pairs)
			slices.SortStableFunc(pairs, func(a, b pair) int { return strings.Compare(a.key, b.key) })
		}
		w.b = append(w.b, '{')
		for i, p := range pairs {
			if i > 0 && w.hidden == 0 {
				w.b = append(w.b, ',')
				w.b = append(w.b, w.st.trail...)
			}
			if w.st.pretty && !w.lineBreak(depth+1) {
				w.hidden += prettyBreaks(p.val)
				continue
			}
			if p.keyRaw != "" {
				w.b = append(w.b, p.keyRaw...)
			} else {
				w.quote(p.key)
			}
			w.b = append(w.b, w.st.keySep...)
			w.value(p.val, depth+1)
		}
		if w.st.pretty && !w.lineBreak(depth) {
			return
		}
		w.b = append(w.b, '}')
	}
}

func pairsSorted(pairs []pair) bool {
	for i := 1; i < len(pairs); i++ {
		if pairs[i-1].key > pairs[i].key {
			return false
		}
	}
	return true
}

// quote writes s as a JSON string with the escapes Python's json module uses,
// adjusted by the style's escape options.
func (w *writer) quote(s string) {
	w.b = append(w.b, '"')
	start := 0
	for i := 0; i < len(s); {
		c := s[i]
		if c < utf8.RuneSelf {
			if c >= 0x20 && c != '"' && c != '\\' && c != 0x7f && c != '<' && c != '>' && c != '&' && c != '/' {
				i++
				continue
			}
			var esc string
			switch {
			case c == '"':
				esc = `\"`
			case c == '\\':
				esc = `\\`
			case c == '\n':
				esc = `\n`
			case c == '\r':
				esc = `\r`
			case c == '\t':
				esc = `\t`
			case c == '\b':
				esc = `\b`
			case c == '\f':
				esc = `\f`
			case c < 0x20:
			case c == 0x7f:
				if !w.st.ascii {
					i++
					continue
				}
			case c == '/':
				if !w.st.escapeSlash {
					i++
					continue
				}
				esc = `\/`
			default: // < > &
				if !w.st.escapeHTML {
					i++
					continue
				}
			}
			w.b = append(w.b, s[start:i]...)
			if esc != "" {
				w.b = append(w.b, esc...)
			} else {
				w.unicodeEscape(rune(c))
			}
			i++
			start = i
			continue
		}
		r, size := utf8.DecodeRuneInString(s[i:])
		if !w.st.ascii && (!w.st.escapeHTML || (r != '\u2028' && r != '\u2029')) {
			i += size
			continue
		}
		w.b = append(w.b, s[start:i]...)
		if r >= 0x10000 {
			r -= 0x10000
			w.unicodeEscape(0xd800 + (r>>10)&0x3ff)
			w.unicodeEscape(0xdc00 + r&0x3ff)
		} else {
			w.unicodeEscape(r)
		}
		i += size
		start = i
	}
	w.b = append(w.b, s[start:]...)
	w.b = append(w.b, '"')
}

func (w *writer) unicodeEscape(r rune) {
	digits := "0123456789abcdef"
	if w.st.upperHex {
		digits = "0123456789ABCDEF"
	}
	w.b = append(w.b, '\\', 'u',
		digits[r>>12&0xf], digits[r>>8&0xf], digits[r>>4&0xf], digits[r&0xf])
}

// compactJSON returns n as compact JSON.
func compactJSON(n *node) []byte {
	w := writer{st: &compactStyle}
	w.value(n, 0)
	return w.b
}

// splitLines splits s into lines that keep their line endings, like Python's
// str.splitlines(True), which nbformat uses to write multiline text.
func splitLines(s string) []string {
	var lines []string
	start := 0
	for i := 0; i < len(s); {
		c := s[i]
		end := 0
		switch {
		case c == '\r':
			end = i + 1
			if end < len(s) && s[end] == '\n' {
				end++
			}
		case c == '\n' || c == '\v' || c == '\f' || (c >= 0x1c && c <= 0x1e):
			end = i + 1
		case c == 0xc2 && i+1 < len(s) && s[i+1] == 0x85: // U+0085
			end = i + 2
		case c == 0xe2 && i+2 < len(s) && s[i+1] == 0x80 && (s[i+2] == 0xa8 || s[i+2] == 0xa9): // U+2028, U+2029
			end = i + 3
		default:
			i++
			continue
		}
		lines = append(lines, s[start:end])
		start, i = end, end
	}
	if start < len(s) {
		lines = append(lines, s[start:])
	}
	return lines
}
