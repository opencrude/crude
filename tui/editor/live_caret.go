package editor

import (
	"crude/workspace/document"
)

// Offset access for views that draw the text another way, such as the live
// Markdown view. Those views own no text: the editor stays the owner of the
// text, the carets, the history and the file.

// SourceBytes returns the whole text. The slice is shared: do not change it.
// An edit makes a new slice, so a caller can keep an old slice and compare it
// with a new one.
func (e *Editor) SourceBytes() []byte {
	if e.buf == nil {
		return nil
	}
	e.buf.ensureCache()
	return e.buf.cachedBytes
}

// CaretOffsets returns the primary selection as byte offsets: the anchor
// that stays fixed and the caret that moves. With no selection they are equal.
func (e *Editor) CaretOffsets() (anchor, caret int) {
	if e.buf == nil {
		return 0, 0
	}
	r := e.primaryRange()
	return r.Anchor, r.Cursor
}

// PlaceCaret moves the primary caret to a byte offset. With extend the
// selection grows from its anchor (or from the old caret when there was no
// selection); without it the selection goes away. Other carets go away. The
// offset snaps to the start of the character that holds it.
func (e *Editor) PlaceCaret(offset int, extend bool) {
	if e.buf == nil {
		return
	}
	before, revision := e.captureViewState(), e.Revision()
	defer e.recordCursorChange(before, revision)
	e.clearSecondary()
	e.expansion = nil
	e.wrapBefore = false
	e.DismissGhostText()
	e.BreakUndoGroup()
	e.clearGoal()
	e.stopPointerSelection()
	pos := e.buf.positionAtOffset(offset)
	if extend {
		e.startSelection()
		e.cursor = pos
		e.selEnd = pos
	} else {
		e.ClearSelection()
		e.cursor = pos
	}
	e.unfoldSource(e.cursor.Line, false)
	e.cursorBlink.MarkActivity()
}

// SelectOffsets selects the bytes from anchor to caret (in either order). The
// caret is at caret.
func (e *Editor) SelectOffsets(anchor, caret int) {
	if anchor == caret {
		e.PlaceCaret(caret, false)
		return
	}
	e.PlaceCaret(anchor, false)
	e.PlaceCaret(caret, true)
}

// ReplaceSource replaces the bytes from start to end with text as one undo
// step, then puts the caret at the byte offset caret of the new text. A
// negative caret keeps the carets where the edit moves them.
func (e *Editor) ReplaceSource(start, end int, text string, caret int) error {
	return e.ReplaceSources([]document.Edit{{Start: start, End: end, Text: text}}, caret)
}

// ReplaceSources is ReplaceSource for several sorted edits that do not overlap.
func (e *Editor) ReplaceSources(edits []document.Edit, caret int) error {
	if e.buf == nil {
		return document.ErrRevision
	}
	if err := e.ApplySourceEdits(e.Revision(), edits); err != nil {
		return err
	}
	if caret >= 0 {
		e.PlaceCaret(caret, false)
	}
	return nil
}

// LineOffset returns the byte offset where a zero-based line starts. A line
// past the end gives the length of the text.
func (e *Editor) LineOffset(line int) int {
	if e.buf == nil {
		return 0
	}
	e.buf.ensureCache()
	offsets := e.buf.lineOffsets
	switch {
	case len(offsets) == 0 || line <= 0:
		return 0
	case line >= len(offsets):
		return len(e.buf.cachedBytes)
	}
	return offsets[line]
}

// OffsetLine returns the zero-based line that holds a byte offset.
func (e *Editor) OffsetLine(offset int) int {
	if e.buf == nil {
		return 0
	}
	e.buf.ensureCache()
	return max(0, e.buf.lineAtOffset(min(len(e.buf.cachedBytes), max(0, offset))))
}
