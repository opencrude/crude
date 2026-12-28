package gitdiff

import (
	"crude/tui/surface"
	"crude/tui/ui"
)

// Review is the body of a dialog that asks about a change: a few words, then
// the change itself in the shared document. Every dialog that shows changed
// lines uses it, so they all fold, scroll sideways, color and copy alike.
type Review struct {
	ui.Base
	text    *ui.TextArea
	changes *Document
	fresh   bool // Set, and not laid out yet
}

// NewReview creates an empty review on the surface of a dialog.
func NewReview(id ui.ComponentID, tokens *ui.TokenSet) *Review {
	review := &Review{Base: ui.NewBase(id), text: ui.NewTextArea(ui.NewID(id, "text"), tokens, true), changes: New(ui.NewID(id, "changes"), tokens)}
	review.text.SetReadOnly(true)
	review.changes.SetReviewOnly(ui.ColorPopupBg)
	review.SetTokens(tokens)
	return review
}

// Set replaces the words and the change. Without files the words fill the body.
func (review *Review) Set(text string, files []File) {
	review.text.SetValue(text)
	review.text.SetCursorFlat(0)
	review.changes.SetFiles(files)
	review.fresh = true
}

// Text is the reader of the words above the change.
func (review *Review) Text() *ui.TextArea { return review.text }

// Changes is the document below them.
func (review *Review) Changes() *Document { return review.changes }

// FocusID is the part to read with the keyboard.
func (review *Review) FocusID() ui.ComponentID {
	if review.changes.Bounds().Empty() {
		return review.text.ID()
	}
	return review.changes.ID()
}

// SetTokens applies a theme.
func (review *Review) SetTokens(tokens *ui.TokenSet) {
	review.text.SetTokens(tokens)
	review.text.SetBackgroundColor(tokens.Color(ui.ColorPopupBg))
	review.changes.SetTokens(tokens)
}

// Children are the words, and the change when there is one.
func (review *Review) Children() []ui.Component {
	children := []ui.Component{review.text}
	if !review.changes.Bounds().Empty() {
		children = append(children, review.changes)
	}
	return children
}

// Measure asks for every line of the change with every file open.
func (review *Review) Measure(_ ui.LayoutContext, cs ui.Constraints) ui.Size {
	h := review.text.VisualLineCount(max(1, cs.MaxW))
	if rows := review.changes.OpenRows(); rows > 0 {
		h += 1 + rows
	}
	return cs.ClampSize(ui.Size{W: cs.MaxW, H: h})
}

// Layout gives the words their lines, at most half of the body beside a change.
func (review *Review) Layout(ctx ui.LayoutContext, r ui.Rect) {
	review.SetBounds(r)
	textH, changes := r.H, ui.Rect{}
	if len(review.changes.Files()) > 0 {
		textH = min(review.text.VisualLineCount(max(1, r.W)), r.H/2)
		changes = ui.Rect{Y: textH + 1, W: r.W, H: max(0, r.H-textH-1)}
	}
	if review.fresh && !changes.Empty() {
		// More than one file starts folded, as in every review. A change that
		// fits needs no folding: the person sees what the dialog asks about.
		review.fresh = false
		if review.changes.OpenRows() <= changes.H {
			review.changes.SetAllCollapsed(false)
		}
	}
	review.text.Layout(ctx, ui.Rect{W: r.W, H: textH})
	review.changes.Layout(ctx, changes)
}

// Paint leaves everything to the children.
func (review *Review) Paint(*surface.CellBuffer, int, int, ui.PaintContext) {}

// Scroll moves the change, or the words when they are all there is, for a
// dialog that keeps the keyboard focus on its buttons.
func (review *Review) Scroll(ctx ui.EventContext, evt ui.Event) ui.EventResult {
	if len(review.changes.Files()) > 0 {
		return review.changes.Handle(ctx, evt)
	}
	return review.text.Handle(ctx, evt)
}
