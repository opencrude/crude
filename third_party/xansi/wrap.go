package ansi

import (
	"bytes"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/charmbracelet/x/ansi/parser"
)

// nbsp is a non-breaking space.
const nbsp = 0xA0

// Hardwrap wraps a string or a block of text to a given line length, breaking
// word boundaries. This will preserve ANSI escape codes and will account for
// wide-characters in the string.
// When preserveSpace is true, spaces at the beginning of a line will be
// preserved.
// This treats the text as a sequence of graphemes.
func Hardwrap(s string, limit int, preserveSpace bool) string {
	return hardwrap(GraphemeWidth, s, limit, preserveSpace)
}

// HardwrapWc wraps a string or a block of text to a given line length, breaking
// word boundaries. This will preserve ANSI escape codes and will account for
// wide-characters in the string.
// When preserveSpace is true, spaces at the beginning of a line will be
// preserved.
// This treats the text as a sequence of wide characters and runes.
func HardwrapWc(s string, limit int, preserveSpace bool) string {
	return hardwrap(WcWidth, s, limit, preserveSpace)
}

func hardwrap(m Method, s string, limit int, preserveSpace bool) string {
	if limit < 1 {
		return s
	}

	var (
		cluster      []byte
		buf          bytes.Buffer
		curWidth     int
		forceNewline bool
		pstate       = parser.GroundState // initial state
		b            = []byte(s)
	)

	addNewline := func() {
		buf.WriteByte('\n')
		curWidth = 0
	}

	i := 0
	for i < len(b) {
		state, action := parser.Table.Transition(pstate, b[i])
		if state == parser.Utf8State {
			var width int
			cluster, width = FirstGraphemeCluster(b[i:], m)
			i += len(cluster)

			if curWidth+width > limit {
				addNewline()
			}
			if !preserveSpace && curWidth == 0 && len(cluster) <= 4 {
				// Skip spaces at the beginning of a line
				if r, _ := utf8.DecodeRune(cluster); r != utf8.RuneError && unicode.IsSpace(r) {
					pstate = parser.GroundState
					continue
				}
			}

			buf.Write(cluster)
			curWidth += width
			pstate = parser.GroundState
			continue
		}

		switch action {
		case parser.PrintAction, parser.ExecuteAction:
			if b[i] == '\n' {
				addNewline()
				forceNewline = false
				break
			}

			if curWidth+1 > limit {
				addNewline()
				forceNewline = true
			}

			// Skip spaces at the beginning of a line
			if curWidth == 0 {
				if !preserveSpace && forceNewline && unicode.IsSpace(rune(b[i])) {
					break
				}
				forceNewline = false
			}

			buf.WriteByte(b[i])
			if action == parser.PrintAction {
				curWidth++
			}
		default:
			buf.WriteByte(b[i])
		}

		// We manage the UTF8 state separately manually above.
		if pstate != parser.Utf8State {
			pstate = state
		}
		i++
	}

	return buf.String()
}

// Wordwrap wraps a string or a block of text to a given line length, not
// breaking word boundaries. This will preserve ANSI escape codes and will
// account for wide-characters in the string.
// The breakpoints string is a list of characters that are considered
// breakpoints for word wrapping. A hyphen (-) is always considered a
// breakpoint.
//
// Note: breakpoints must be a string of 1-cell wide rune characters.
//
// This treats the text as a sequence of graphemes.
func Wordwrap(s string, limit int, breakpoints string) string {
	return wordwrap(GraphemeWidth, s, limit, breakpoints)
}

// WordwrapWc wraps a string or a block of text to a given line length, not
// breaking word boundaries. This will preserve ANSI escape codes and will
// account for wide-characters in the string.
// The breakpoints string is a list of characters that are considered
// breakpoints for word wrapping. A hyphen (-) is always considered a
// breakpoint.
//
// Note: breakpoints must be a string of 1-cell wide rune characters.
//
// This treats the text as a sequence of wide characters and runes.
func WordwrapWc(s string, limit int, breakpoints string) string {
	return wordwrap(WcWidth, s, limit, breakpoints)
}

func wordwrap(m Method, s string, limit int, breakpoints string) string {
	if limit < 1 {
		return s
	}

	var (
		cluster  []byte
		buf      bytes.Buffer
		word     bytes.Buffer
		space    bytes.Buffer
		curWidth int
		wordLen  int
		pstate   = parser.GroundState // initial state
		b        = []byte(s)
	)

	addSpace := func() {
		curWidth += space.Len()
		buf.Write(space.Bytes())
		space.Reset()
	}

	addWord := func() {
		if word.Len() == 0 {
			return
		}

		addSpace()
		curWidth += wordLen
		buf.Write(word.Bytes())
		word.Reset()
		wordLen = 0
	}

	addNewline := func() {
		buf.WriteByte('\n')
		curWidth = 0
		space.Reset()
	}

	i := 0
	for i < len(b) {
		state, action := parser.Table.Transition(pstate, b[i])
		if state == parser.Utf8State { //nolint:nestif
			var width int
			cluster, width = FirstGraphemeCluster(b[i:], m)
			i += len(cluster)

			r, _ := utf8.DecodeRune(cluster)
			if r != utf8.RuneError && unicode.IsSpace(r) && r != nbsp {
				addWord()
				space.WriteRune(r)
			} else if bytes.ContainsAny(cluster, breakpoints) {
				addSpace()
				addWord()
				buf.Write(cluster)
				curWidth++
			} else {
				word.Write(cluster)
				wordLen += width
				if curWidth+space.Len()+wordLen > limit &&
					wordLen < limit {
					addNewline()
				}
			}

			pstate = parser.GroundState
			continue
		}

		switch action {
		case parser.PrintAction, parser.ExecuteAction:
			r := rune(b[i])
			switch {
			case r == '\n':
				if wordLen == 0 {
					if curWidth+space.Len() > limit {
						curWidth = 0
					} else {
						buf.Write(space.Bytes())
					}
					space.Reset()
				}

				addWord()
				addNewline()
			case unicode.IsSpace(r):
				addWord()
				space.WriteByte(b[i])
			case r == '-':
				fallthrough
			case runeContainsAny(r, breakpoints):
				addSpace()
				addWord()
				buf.WriteByte(b[i])
				curWidth++
			default:
				word.WriteByte(b[i])
				wordLen++
				if curWidth+space.Len()+wordLen > limit &&
					wordLen < limit {
					addNewline()
				}
			}

		default:
			word.WriteByte(b[i])
		}

		// We manage the UTF8 state separately manually above.
		if pstate != parser.Utf8State {
			pstate = state
		}
		i++
	}

	addWord()

	return buf.String()
}

// Wrap wraps a string or a block of text to a given line length, breaking word
// boundaries if necessary. This will preserve ANSI escape codes and will
// account for wide-characters in the string. The breakpoints string is a list
// of characters that are considered breakpoints for word wrapping. A hyphen
// (-) is always considered a breakpoint.
//
// Note: breakpoints must be a string of 1-cell wide rune characters.
//
// This treats the text as a sequence of graphemes.
func Wrap(s string, limit int, breakpoints string) string {
	return wrap(GraphemeWidth, s, limit, breakpoints)
}

// WrapWc wraps a string or a block of text to a given line length, breaking word
// boundaries if necessary. This will preserve ANSI escape codes and will
// account for wide-characters in the string. The breakpoints string is a list
// of characters that are considered breakpoints for word wrapping. A hyphen
// (-) is always considered a breakpoint.
//
// Note: breakpoints must be a string of 1-cell wide rune characters.
//
// This treats the text as a sequence of wide characters and runes.
func WrapWc(s string, limit int, breakpoints string) string {
	return wrap(WcWidth, s, limit, breakpoints)
}

func wrap(m Method, s string, limit int, breakpoints string) string {
	if limit < 1 {
		return s
	}
	var out wrapLines
	wrapInto(m, s, limit, breakpoints, &out)
	return out.buf.String()
}

// WrapLineRange is a line's byte interval in the visible text of an ANSI
// string. Boundary spaces discarded by wrapping are not in either line.
type WrapLineRange struct{ Start, End int }

// AppendWrapLineRanges uses the same wrap as Wrap but returns byte intervals
// instead of copying styled strings. The result addresses the input with its
// ANSI controls removed. Text that the wrapper cannot represent as intervals
// (e.g. a whitespace grapheme that it normalizes) reports ok=false.
func AppendWrapLineRanges(dst []WrapLineRange, s string, limit int, breakpoints string) (ranges []WrapLineRange, ok bool) {
	if limit < 1 {
		return dst, false
	}
	out := wrapLines{offsets: true, ranges: dst}
	wrapInto(GraphemeWidth, s, limit, breakpoints, &out)
	out.finish()
	return out.ranges, !out.invalid
}

type wrapFragment struct {
	buf        bytes.Buffer
	start, end int
	present    bool
}

func (f *wrapFragment) append(text string, start, end int, offsets bool) {
	f.present = true
	if offsets {
		if end > start {
			if f.start == f.end {
				f.start = start
			}
			f.end = end
		}
	} else {
		f.buf.WriteString(text)
	}
}

func (f *wrapFragment) reset() {
	f.buf.Reset()
	f.present = false
	f.start, f.end = 0, 0
}

type wrapLines struct {
	buf              bytes.Buffer
	offsets, invalid bool
	ranges           []WrapLineRange
	line             WrapLineRange
}

func (out *wrapLines) add(f *wrapFragment) {
	if !out.offsets {
		out.buf.Write(f.buf.Bytes())
	} else if f.start != f.end {
		if out.line.Start == out.line.End {
			out.line.Start = f.start
		} else if out.line.End != f.start {
			out.invalid = true
		}
		out.line.End = f.end
	}
}

func (out *wrapLines) finish() {
	if out.offsets {
		out.ranges = append(out.ranges, out.line)
		out.line.Start = out.line.End
	} else {
		out.buf.WriteByte('\n')
	}
}

func (out *wrapLines) addToken(text string, start, end int) {
	if !out.offsets {
		out.buf.WriteString(text)
		return
	}
	out.add(&wrapFragment{start: start, end: end})
}

func wrapInto(m Method, s string, limit int, breakpoints string, out *wrapLines) {
	var (
		cluster    string
		word       wrapFragment
		space      wrapFragment
		offset     int
		spaceWidth int                  // width of the space buffer
		curWidth   int                  // written width of the line
		wordLen    int                  // word buffer len without ANSI escape codes
		pstate     = parser.GroundState // initial state
	)

	addSpace := func() {
		if spaceWidth == 0 && !space.present {
			return
		}
		curWidth += spaceWidth
		out.add(&space)
		space.reset()
		spaceWidth = 0
	}

	addNewline := func() {
		out.finish()
		curWidth = 0
		space.reset()
		spaceWidth = 0
	}

	addWord := func() {
		if !word.present {
			return
		}

		// Style/link records between two blanks are not a visible word.
		// Keep the records, but do not flush overflowing pending blanks.
		if wordLen == 0 && curWidth+spaceWidth > limit {
			space.reset()
			spaceWidth = 0
		}
		addSpace()
		curWidth += wordLen
		out.add(&word)
		word.reset()
		wordLen = 0
	}

	// Hold the current word until it fits. Check the line before flushing an
	// exactly full word; an ASCII letter can finish a word that began with
	// a wide grapheme or followed a breakpoint on the same line.
	addWordPart := func(token string, start, end, width int) {
		if wordLen+width > limit {
			addWord()
		}
		if curWidth+wordLen+spaceWidth+width > limit && (curWidth > 0 || spaceWidth > 0) {
			addNewline()
		}
		word.append(token, start, end, out.offsets)
		wordLen += width
		if wordLen >= limit {
			addWord()
		}
	}

	// A break after punctuation is optional, but the punctuation itself
	// occupies cells. Move its pending word before flushing the spaces;
	// otherwise a breakpoint at a full right edge overflows at EOF/newline.
	addBreakpoint := func(token string, start, end, width int) {
		if curWidth+spaceWidth+wordLen+width > limit {
			addWordPart(token, start, end, width)
			return
		}
		addSpace()
		addWord()
		out.addToken(token, start, end)
		curWidth += width
	}

	i := 0
	for i < len(s) {
		state, action := parser.Table.Transition(pstate, s[i])
		// A printable ASCII base can start a multi-byte grapheme (e.g. é or
		// a keycap). Do not flush the base at the right edge before reading
		// its combining suffix. Keep single-byte spaces/breakpoints on their
		// normal path when the next codepoint starts a separate cluster.
		asciiCluster := false
		var width int
		if action == parser.PrintAction && pstate == parser.GroundState && i+1 < len(s) && s[i+1] >= utf8.RuneSelf {
			cluster, width = FirstGraphemeCluster(s[i:], m)
			asciiCluster = len(cluster) > 1
		}
		if state == parser.Utf8State || asciiCluster { //nolint:nestif
			if !asciiCluster {
				cluster, width = FirstGraphemeCluster(s[i:], m)
			}
			i += len(cluster)
			start := offset
			offset += len(cluster)
			if out.offsets && width == 0 {
				out.invalid = true
			}

			r, runeLen := utf8.DecodeRuneInString(cluster)
			switch {
			case r != utf8.RuneError && unicode.IsSpace(r) && r != nbsp: // nbsp is a non-breaking space
				addWord()
				if out.offsets && runeLen != len(cluster) {
					out.invalid = true
				}
				space.append(cluster[:runeLen], start, offset, out.offsets)
				spaceWidth += width
			case strings.ContainsAny(cluster, breakpoints):
				addBreakpoint(cluster, start, offset, width)
			default:
				addWordPart(cluster, start, offset, width)
			}

			pstate = parser.GroundState
			continue
		}

		switch action {
		case parser.PrintAction, parser.ExecuteAction:
			start := offset
			offset++
			r := rune(s[i])
			token := s[i : i+1]
			if r >= utf8.RuneSelf {
				// Preserve the renderer's WriteRune behavior for a single
				// byte that the parser has not classified as UTF-8.
				token = string(r)
			}
			if out.offsets && (len(token) != 1 || (action == parser.ExecuteAction && r != '\n')) {
				out.invalid = true
			}
			switch {
			case r == '\n':
				if wordLen == 0 {
					if curWidth+spaceWidth > limit {
						curWidth = 0
					} else {
						// preserve whitespaces
						out.add(&space)
					}
					space.reset()
					spaceWidth = 0
				}

				addWord()
				addNewline()
			case unicode.IsSpace(r):
				addWord()
				space.append(token, start, offset, out.offsets)
				spaceWidth++
			case r == '-' || runeContainsAny(r, breakpoints):
				addBreakpoint(token, start, offset, 1)
			default:
				addWordPart(token, start, offset, 1)
			}

		default:
			word.append(s[i:i+1], offset, offset, out.offsets)
		}

		// We manage the UTF8 state separately manually above.
		if pstate != parser.Utf8State {
			pstate = state
		}
		i++
	}

	if wordLen == 0 {
		if curWidth+spaceWidth > limit {
			curWidth = 0
		} else {
			// preserve whitespaces
			out.add(&space)
		}
		space.reset()
		spaceWidth = 0
	}

	addWord()

}

func runeContainsAny(r rune, s string) bool {
	for _, c := range s {
		if c == r {
			return true
		}
	}
	return false
}
