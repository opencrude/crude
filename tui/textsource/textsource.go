// Package textsource is the one way the editors and viewers of Crude read
// and edit a text: the code editor's document for a file the core holds
// whole, and largetext for a file of any size, which shows one part at a
// time. A view written against these interfaces works on both.
package textsource

import (
	"crude/text/fileindex"
	"crude/workspace/document"
)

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

// Searched is a Text that shows the matches of a search.
type Searched interface {
	// ShownMatches returns a test for the bytes from start up to end:
	// whether a match covers any of them, and whether it is the current
	// match. It is nil when no matches show.
	ShownMatches() func(start, end int) (found, current bool)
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
	// CancelReach retires a pending navigation without dropping an edit.
	CancelReach()
	// Loading reports an uncommitted window change.
	Loading() bool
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
	// Definitions are the reference links or setup rules of the indexed document.
	Definitions() []fileindex.Definition
}

// Place locates a displayed window within one disk revision. It never stores text.
type Place struct {
	Prefix  string `json:"prefix,omitempty"`
	Length  int64  `json:"length,omitempty"`
	Version string `json:"version"`
	Top     int64  `json:"top"`
	Caret   int64  `json:"caret"`
}
