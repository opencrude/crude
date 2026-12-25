package jsonrepair

import (
	"bytes"
	"unicode/utf8"
)

// maxNesting is the most values that contain one another. encoding/json
// refuses deeper JSON too. The parser calls itself for each level, and a
// million "[" overflowed the stack, which ends the program.
const maxNesting = 10000

// outputBuffer is the repaired JSON so far. Most repairs change its end, so
// they happen in place: a copy of the buffer for each comma made the work grow
// with the square of the input.
type outputBuffer struct {
	b     []byte
	depth int // values around the one that the parser reads
}

func (o *outputBuffer) writeRune(r rune)     { o.b = utf8.AppendRune(o.b, r) }
func (o *outputBuffer) writeByte(c byte)     { o.b = append(o.b, c) }
func (o *outputBuffer) writeString(s string) { o.b = append(o.b, s...) }
func (o *outputBuffer) Len() int             { return len(o.b) }
func (o *outputBuffer) Reset()               { o.b = o.b[:0] }
func (o *outputBuffer) String() string       { return string(o.b) }

// truncate drops what was written after the buffer had length n.
func (o *outputBuffer) truncate(n int) { o.b = o.b[:n] }

// insertBeforeLastWhitespace inserts text before the trailing whitespace.
func (o *outputBuffer) insertBeforeLastWhitespace(text string) {
	end := len(o.b)
	for end > 0 && isWhitespace(rune(o.b[end-1])) {
		end--
	}
	o.insert(end, text)
}

func (o *outputBuffer) insert(at int, text string) {
	o.b = append(o.b, text...)
	copy(o.b[at+len(text):], o.b[at:])
	copy(o.b[at:], text)
}

// stripLast removes the last c.
func (o *outputBuffer) stripLast(c byte) {
	if at := bytes.LastIndexByte(o.b, c); at >= 0 {
		o.remove(at)
	}
}

// remove removes the byte at index at.
func (o *outputBuffer) remove(at int) { o.b = append(o.b[:at], o.b[at+1:]...) }

// truncateLast drops the last c and what follows it.
func (o *outputBuffer) truncateLast(c byte) {
	if at := bytes.LastIndexByte(o.b, c); at >= 0 {
		o.truncate(at)
	}
}

// trimBlankLine drops the spaces and tabs of a line that has nothing else.
func (o *outputBuffer) trimBlankLine() {
	end := len(o.b)
	for end > 0 && (o.b[end-1] == ' ' || o.b[end-1] == '\t') {
		end--
	}
	if end > 0 && o.b[end-1] == '\n' {
		o.truncate(end)
	}
}
