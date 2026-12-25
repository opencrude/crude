package gitreview

import "crude/tui/ui"

var _ ui.FindTarget = (*Screen)(nil)

// openFind asks the shell for the Find window, which searches every shown line
// of the review.
func openFind() ui.EventResult {
	return ui.EventResult{Handled: true, Action: &ui.Action{ID: ui.ActionOpenFind}}
}

// FindTitle names what the review shows.
func (screen *Screen) FindTitle() string {
	switch {
	case screen.source == SourceCommit:
		return screen.commit.ShortHash
	case screen.source == SourceChanges && screen.scope != "":
		return screen.scope
	}
	return "Changes"
}

// FindQuery is the last search of the review.
func (screen *Screen) FindQuery() ui.FindQuery { return screen.query }

// SetFind marks the matches and shows the first.
func (screen *Screen) SetFind(q ui.FindQuery) {
	if q != screen.document.FindQuery() {
		screen.document.SetFind(q)
	}
	screen.query = q
}

// StepFind shows the next or the previous match.
func (screen *Screen) StepFind(forward bool) { screen.document.NextMatch(!forward) }

// FindState is the count of the matches.
func (screen *Screen) FindState() ui.FindState { return screen.document.FindState() }

// CloseFind removes the marks and gives the keys back to the review. The text
// of the search stays for the next one.
func (screen *Screen) CloseFind() {
	screen.document.SetFind(ui.FindQuery{})
	screen.focusID(screen.DocumentID())
}

func (screen *Screen) focusID(id ui.ComponentID) {
	if screen.focus != nil {
		screen.focus(id)
	}
}
