// Package textsource is the one way the editors and viewers of Crude read
// and edit a text: the code editor's document for a file the core holds
// whole, and largetext for a file of any size, which shows one part at a
// time. A view written against these interfaces works on both.
package textsource

import "crude/workspace/document"

// Text is an editable text with a caret. Offsets are bytes.
type Text interface {
	IsOpen() bool
	ReadOnly() bool
	// Revision changes each time SourceBytes changes. SourceBytes returns
	// a new slice for each revision and never changes an old one.
	Revision() uint64
	SourceBytes() []byte
	CaretOffsets() (anchor, caret int)
	PlaceCaret(offset int, extend bool)
	SelectOffsets(anchor, caret int)
	ReplaceSources(edits []document.Edit, caret int) error
}

// WindowBytes bounds the normal working set parsed for a paged document.
// This is independent of the larger disk and network read size.
const WindowBytes = 128 << 10

// Window is a Text that holds one part of a longer document: the bytes
// from Span's start. The view asks for the part it needs next, and the
// window moves when that part is ready. Offsets of the Text methods are
// relative to the start of the part.
type Window interface {
	Text
	// Span is where the part starts in the document and the length of
	// the document.
	Span() (start, total int64)
	// Reach asks for a part that holds offset, far enough from the
	// part's edges for the view to scroll on. The part may move later.
	Reach(offset int64)
	// Jump puts the caret at offset in the document. The caret moves when
	// the part that holds offset is ready.
	Jump(offset int64)
	// JumpSelect preserves a selection that spans several windows.
	JumpSelect(anchor, caret int64)
	// Selection returns the source text if its pages are in memory.
	Selection() (string, bool)
	// Caret is the caret in document offsets.
	Caret() (anchor, caret int64)
	// StartLine is the zero-based number of the line where the part
	// starts, when it is known: an edit before the part, or a part that a
	// far jump placed before the file was read that far, leaves it unknown.
	StartLine() (line int64, ok bool)
}
