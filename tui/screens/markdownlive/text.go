package markdownlive

import (
	"crude/tui/editor"
	"crude/tui/textsource"
)

// windowMargin is how near the edge of a window the view comes before it
// asks for the next part.
const windowMargin = textsource.WindowBytes / 8

// Bind shows ed. A different editor starts over.
func (v *View) Bind(ed *editor.Editor) {
	if ed == nil {
		v.BindText(nil)
		return
	}
	v.BindText(ed)
}

// BindText shows t. A different text starts over.
func (v *View) BindText(t textsource.Text) {
	if v.ed == t {
		return
	}
	if v.ed != nil {
		v.pics.close()
	}
	v.ed = t
	v.editing = false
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

// SelectionForCopy lets a paged file use the host's selection menu. A
// regular file already has the source editor's complete context menu.
func (v *View) SelectionForCopy(_, _ int) string {
	if w, ok := v.window(); ok {
		if text, ready := w.Selection(); ready {
			return text
		}
	}
	return ""
}

// ClearCopySelection collapses the same window selection after menu copy.
func (v *View) ClearCopySelection() {
	if w, ok := v.window(); ok {
		_, caret := w.Caret()
		w.Jump(caret)
	}
}

// window is the bound text as a window, when it is one.
func (v *View) window() (textsource.Window, bool) {
	w, ok := v.ed.(textsource.Window)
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
func (v *View) rebased(w textsource.Window) {
	start, _ := w.Span()
	v.winStart, v.wantTop = start, false
	if v.topAbs < 0 {
		return
	}
	top := int(max(0, min(v.topAbs-start, int64(len(v.src)))))
	v.top, _ = v.caretPos(top)
	if start+int64(len(v.src)) == v.docLen() {
		// A deferred scrollbar jump can land on the empty line at EOF.
		// Fill the viewport just as for a jump within the loaded window.
		v.clampBottom()
	}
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
	at := v.base(p.block)
	if rows := v.rows(p.block); p.row < len(rows) && rows[p.row].stops {
		at += int(rows[p.row].start)
	}
	return int64(at)
}

// jumpDoc puts the caret at a document offset, also outside the window.
func (v *View) jumpDoc(offset int64, extend bool) bool {
	w, ok := v.window()
	if !ok {
		return false
	}
	start, _ := w.Span()
	if offset >= start && offset <= start+int64(len(v.src)) {
		return false
	}
	if extend {
		anchor, _ := w.Caret()
		w.JumpSelect(anchor, offset)
	} else {
		w.Jump(offset)
	}
	return true
}
