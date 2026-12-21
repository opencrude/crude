package markdownlive

import (
	"strings"
	"unicode/utf8"

	"crude/text/mdsyntax"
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
	v.atFileEnd, v.centerPending, v.restoreCaret = false, false, nil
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
	v.winStart = start
	if v.wantTop && v.requestedTop >= start && v.requestedTop-start <= int64(len(v.src)) {
		v.topAbs, v.wantTop = v.requestedTop, false
		v.forceReveal = false
		if at := v.restoreCaret; at != nil {
			if *at >= start && *at-start <= int64(len(v.src)) {
				w.Jump(*at)
			}
			v.restoreCaret = nil
		}
		_, v.caret = w.Caret()
	}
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
		// Scrollbar coordinates are bytes, not necessarily caret stops.
		for top > 0 && top < len(v.src) && !utf8.RuneStart(v.src[top]) {
			top--
		}
		w.PlaceCaret(top, false)
		v.caret = start + int64(top)
	}
}

// WindowTop is the last displayed source anchor, not a pending thumb target.
func (v *View) WindowTop() int64 {
	if v.atFileEnd {
		return v.docLen()
	}
	return max(0, v.topAbs)
}

// CancelLanding lets a new gesture or command supersede a pending jump.
func (v *View) CancelLanding() {
	if w, ok := v.window(); ok {
		w.CancelReach()
	}
	v.wantTop, v.centerPending, v.restoreCaret = false, false, nil
}

// CenterLanding reveals the next resolved target with context on both sides.
func (v *View) CenterLanding() { v.centerPending = true }

// RestoreWindow restores a revision-checked source anchor at the new width.
func (v *View) RestoreWindow(top, caret int64) {
	v.ScrollDocument(top)
	if v.wantTop {
		v.restoreCaret = &caret
		return
	}
	if w, ok := v.window(); ok && caret >= v.winStart && caret-v.winStart <= int64(len(v.src)) {
		w.Jump(caret)
		_, v.caret = w.Caret()
	}
}

// ScrollDocument places a source byte on the first row. Keep the old frame
// until all bytes of the requested window are available.
func (v *View) ScrollDocument(abs int64) {
	w, ok := v.window()
	if !ok {
		return
	}
	v.CancelLanding()
	start, total := w.Span()
	abs = max(0, min(abs, total))
	if v.tree != nil && v.rev == v.ed.Revision() && abs >= start && abs <= start+int64(len(v.src)) {
		v.ScrollToOffset(int(abs - start))
		v.topAbs = start + int64(v.TopOffset())
		return
	}
	v.requestedTop, v.wantTop = abs, true
	w.Reach(abs)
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
	margin := min(int64(windowMargin), max(1, n/8))
	top := int64(v.TopOffset())
	v.topAbs = start + top
	switch {
	case start > 0 && top < margin:
		w.Reach(start + top)
	case start+n < total && n-v.bottomOffset() < margin:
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

// windowSetup supplies only context outside the current parse. The rendered
// text and all hit targets stay relative to the visible source window.
func (v *View) windowSetup() {
	v.windowRules, v.setupCount = "", 0
	w, ok := v.window()
	if !ok {
		return
	}
	start, _ := w.Span()
	defs := w.Definitions()
	v.setupCount = len(defs)
	var rules strings.Builder
	refs := v.tree.Refs()
	for _, d := range defs {
		if d.Rule != "" {
			if d.Offset < start {
				rules.WriteString(d.Rule)
				rules.WriteByte('\n')
			}
			continue
		}
		if refs == nil || d.Offset >= start && d.Offset < start+int64(len(v.src)) {
			continue
		}
		if old := refs[d.Label]; old != nil && (old.Kind != mdsyntax.LinkDefinition || d.Offset >= start) {
			continue
		}
		refs[d.Label] = &mdsyntax.Node{Link: &mdsyntax.LinkInfo{Destination: d.Destination, TitleText: d.Title}}
	}
	v.windowRules = rules.String()
}
