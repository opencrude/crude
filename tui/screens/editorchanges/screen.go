// Package editorchanges shows one change of the open file with the shared diff
// document, and steps through the others.
package editorchanges

import (
	tea "charm.land/bubbletea/v2"

	"crude/text/textdiff"
	"crude/tui/screens/gitdiff"
	"crude/tui/surface"
	"crude/tui/ui"
)

const (
	// ScreenID identifies the comparison of a draft with its file.
	ScreenID ui.ComponentID = "editor-changes"
	// DocumentID is the change itself: it takes the keyboard focus.
	DocumentID ui.ComponentID = "editor-changes/document"
)

// NavigateMsg asks the owner of Target for the next or the previous change.
type NavigateMsg struct {
	Target *Screen
	Delta  int
}

// RevertMsg asks the owner of Target to put the old lines back.
type RevertMsg struct{ Target *Screen }

// CopyMsg asks the owner of Target to copy the old lines.
type CopyMsg struct{ Target *Screen }

// Screen is the body of the window that shows the change.
type Screen struct {
	ui.Base
	name     string
	document *gitdiff.Document
	actions  *ui.ActionBar
}

// New shows one change of the file called name.
func New(tokens *ui.TokenSet, name string, hunk textdiff.Hunk) *Screen {
	s := &Screen{Base: ui.NewBase(ScreenID), name: name, document: gitdiff.New(DocumentID, tokens)}
	s.document.SetReviewOnly(ui.ColorPopupBg)
	s.actions = ui.NewActionBar("editor-changes/actions", tokens,
		ui.ActionBarButton{ID: "editor-changes/revert", Label: "Roll back", Action: "changes.revert", Enabled: true},
		ui.ActionBarButton{ID: "editor-changes/copy", Label: "Copy old text", Action: "changes.copy", Enabled: len(hunk.OldLines) > 0},
		ui.ActionBarButton{ID: "editor-changes/previous", Label: "Previous change", Action: "changes.previous", Enabled: true},
		ui.ActionBarButton{ID: "editor-changes/next", Label: "Next change", Action: "changes.next", Enabled: true})
	s.SetHunk(hunk)
	return s
}

// SetHunk shows another change of the same file.
func (s *Screen) SetHunk(hunk textdiff.Hunk) {
	s.document.SetFiles([]gitdiff.File{gitdiff.HunkFile(s.name, hunk)})
}

// ComparisonDocuments is the document of the change.
func (s *Screen) ComparisonDocuments() []*gitdiff.Document { return []*gitdiff.Document{s.document} }

// Children returns the comparison and its buttons.
func (s *Screen) Children() []ui.Component { return []ui.Component{s.document, s.actions} }
func (s *Screen) SetTokens(tokens *ui.TokenSet) {
	s.document.SetTokens(tokens)
	s.actions.SetTokens(tokens)
}
func (s *Screen) Measure(_ ui.LayoutContext, cs ui.Constraints) ui.Size {
	return cs.ClampSize(ui.Size{W: cs.MaxW, H: cs.MaxH})
}
func (s *Screen) Layout(ctx ui.LayoutContext, r ui.Rect) {
	s.SetBounds(r)
	s.document.Layout(ctx, ui.Rect{W: r.W, H: max(0, r.H-1)})
	s.actions.Layout(ctx, ui.Rect{Y: max(0, r.H-1), W: r.W, H: min(1, r.H)})
}
func (s *Screen) Paint(*surface.CellBuffer, int, int, ui.PaintContext) {}
func (s *Screen) Handle(_ ui.EventContext, _ ui.Event) ui.EventResult  { return ui.EventResult{} }
func (s *Screen) HandleAction(_ ui.EventContext, action ui.Action) ui.EventResult {
	delta := 0
	switch action.ID {
	case "changes.revert":
		return ui.EventResult{Handled: true, Cmd: func() tea.Msg { return RevertMsg{Target: s} }}
	case "changes.copy":
		return ui.EventResult{Handled: true, Cmd: func() tea.Msg { return CopyMsg{Target: s} }}
	case "changes.previous":
		delta = -1
	case "changes.next":
		delta = 1
	default:
		return ui.EventResult{}
	}
	return ui.EventResult{Handled: true, Cmd: func() tea.Msg { return NavigateMsg{Target: s, Delta: delta} }}
}
