package markdownlive

import (
	"crude/tui/editor"
	"crude/workspace/document"
)

// Text is the text that the view shows and edits. An editor is a Text. All
// offsets are bytes from the start of SourceBytes.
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
	// Caret is the caret in document offsets.
	Caret() (anchor, caret int64)
}

// windowMargin is how near the edge of a window the view comes before it
// asks for the next part.
const windowMargin = 256 << 10

// Bind shows ed. A different editor starts over.
func (v *View) Bind(ed *editor.Editor) {
	if ed == nil {
		v.BindText(nil)
		return
	}
	v.BindText(ed)
}

// BindText shows t. A different text starts over.
func (v *View) BindText(t Text) {
	if v.ed == t {
		return
	}
	v.ed = t
	v.tree, v.src, v.srcBytes, v.layouts, v.cached = nil, "", nil, nil, 0
	v.top, v.caret, v.goal = viewPos{}, -1, -1
	v.winStart, v.topAbs, v.wantTop = 0, -1, false
	v.pointer = pointerState{}
}

// Editor is the bound editor, or nil when the view shows another text.
func (v *View) Editor() *editor.Editor {
	ed, _ := v.ed.(*editor.Editor)
	return ed
}

// window is the bound text as a window, when it is one.
func (v *View) window() (Window, bool) {
	w, ok := v.ed.(Window)
	return w, ok
}

// docLen is the length of the whole document.
func (v *View) docLen() int64 {
	if w, ok := v.window(); ok {
		_, total := w.Span()
		return total
	}
	return int64(len(v.src))
}

// rebased places a window again after it moved. The row that was at the
// top stays at the top, and a caret that the window left behind moves to
// that row.
func (v *View) rebased(w Window) {
	start, _ := w.Span()
	v.winStart, v.wantTop = start, false
	if v.topAbs < 0 {
		return
	}
	top := int(max(0, min(v.topAbs-start, int64(len(v.src)))))
	v.top, _ = v.caretPos(top)
	// v.caret holds the caret in document offsets, so a caret that did
	// not move stays out of the way, and one that jumped is shown.
	_, caret := w.Caret()
	if caret < start || caret > start+int64(len(v.src)) {
		w.PlaceCaret(top, false)
		v.caret = int(start) + top
	}
}

// keepWindow asks for the next part of a window when the view nears an
// edge of the part it has.
func (v *View) keepWindow() {
	w, ok := v.window()
	if !ok || v.tree == nil || v.height <= 0 {
		return
	}
	start, total := w.Span()
	if v.wantTop {
		// A jump of the scrollbar waits for its part.
		return
	}
	n := int64(len(v.src))
	top := int64(v.TopOffset())
	v.topAbs = start + top
	switch {
	case start > 0 && top < windowMargin:
		w.Reach(start + top)
	case start+n < total && n-v.bottomOffset() < windowMargin:
		w.Reach(start + v.bottomOffset())
	}
}

// bottomOffset is where the last row in view starts.
func (v *View) bottomOffset() int64 {
	p := v.normalize(v.top)
	for range v.height - 1 {
		q, ok := v.next(p)
		if !ok {
			break
		}
		p = q
	}
	return int64(v.base(p.block))
}

// jumpDoc puts the caret at a document offset, also outside the window.
func (v *View) jumpDoc(offset int64, extend bool) bool {
	w, ok := v.window()
	if !ok || extend {
		return false
	}
	start, _ := w.Span()
	if offset >= start && offset <= start+int64(len(v.src)) {
		return false
	}
	w.Jump(offset)
	return true
}
