package editor

import (
	"unicode"
	"unicode/utf8"

	"crude/tui/rendering"
)

// PointerTarget is the source text under the pointer: the grapheme it rests on
// and the identifier around it on that line, as visual columns [Start, End).
// Outside an identifier the range is the grapheme itself.
type PointerTarget struct {
	Pos        Position
	Start, End int
}

// PointerTarget returns the source text under the pointer after its last
// motion. ok is false over the gutter, whitespace, inlay hints, scrollbars,
// review rows and the space past the end of a line.
func (e *Editor) PointerTarget() (target PointerTarget, ok bool) {
	return e.pointer, e.pointerOK
}

// ClearPointerTarget forgets the pointer, for example when it leaves the editor.
func (e *Editor) ClearPointerTarget() { e.pointerOK = false }

// pointerTargetAt maps an editor-local pointer cell to source text.
func (e *Editor) pointerTargetAt(x, y int) (PointerTarget, bool) {
	gutter := e.gutterWidth()
	if e.buf == nil || y < 0 || y >= e.bodyHeight() || x < gutter || e.inlineInsertionAt(x, y) {
		return PointerTarget{}, false
	}
	if _, ok := e.mouseToPosition(x, y); !ok {
		return PointerTarget{}, false
	}
	row := e.scrollRow() + y
	if row >= e.visualRowCount() {
		return PointerTarget{}, false
	}
	pos, wrapEnd := e.positionOnRow(row, x-gutter)
	if wrapEnd || pos.Col >= e.lineVisualWidth(pos.Line) {
		return PointerTarget{}, false
	}
	line := e.LineText(pos.Line)
	offset := VisualColToByteOffset(line, pos.Col, e.TabWidth())
	if r, _ := utf8.DecodeRuneInString(line[offset:]); unicode.IsSpace(r) {
		return PointerTarget{}, false
	}
	if word, ok := e.wordAt(pos); ok {
		return PointerTarget{Pos: pos, Start: word.start, End: word.end}, true
	}
	cluster, _ := rendering.FirstGrapheme(line[offset:])
	return PointerTarget{Pos: pos, Start: pos.Col, End: ByteOffsetToVisualCol(line, offset+len(cluster), e.TabWidth())}, true
}
