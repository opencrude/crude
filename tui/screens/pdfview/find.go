package pdfview

import (
	"fmt"
	"strconv"
	"strings"

	"crude/tui/pdfdoc"
	"crude/tui/ui"
	"crude/types/usertext"
)

var _ ui.FindTarget = (*Screen)(nil)

// openFind asks the shell for the Find window.
func openFind() ui.EventResult {
	return ui.EventResult{Handled: true, Action: &ui.Action{ID: ui.ActionOpenFind}}
}

// FindTitle names the file.
func (s *Screen) FindTitle() string { return s.name }

// FindQuery is the last search in this file.
func (s *Screen) FindQuery() ui.FindQuery {
	return ui.FindQuery{Text: s.query.Text, CaseSensitive: s.query.CaseSensitive, WholeWord: s.query.WholeWord, Regex: s.query.Regex}
}

// SelectedText starts a search with the selected words. A longer selection is
// for reading, not for searching.
func (s *Screen) SelectedText() string {
	if text := s.selectedText(); !strings.Contains(text, "\n") && len(text) < 200 {
		return text
	}
	return ""
}

// SetFind searches the whole file. A file that still opens is searched as soon
// as it is there.
func (s *Screen) SetFind(q ui.FindQuery) {
	query := pdfdoc.Query{Text: q.Text, CaseSensitive: q.CaseSensitive, WholeWord: q.WholeWord, Regex: q.Regex}
	if s.findOpen && query == s.query {
		return
	}
	s.findOpen, s.query = true, query
	s.reading.area.ClearSelection()
	s.runSearch()
}

// CloseFind removes the marks. The text of the search stays for the next one.
func (s *Screen) CloseFind() {
	if !s.findOpen {
		return
	}
	s.findOpen = false
	s.runSearch()
}

// runSearch starts the search of an open Find window, or clears its marks.
func (s *Screen) runSearch() {
	s.startSearch()
	s.refreshMarks()
	s.request()
	s.refreshStatus()
}

// StepFind shows the next or the previous match.
func (s *Screen) StepFind(forward bool) { s.stepMatch(forward) }

// FindState is the count, or why there is none.
func (s *Screen) FindState() ui.FindState {
	state := ui.FindState{Count: len(s.matches), Current: s.current}
	switch {
	case s.query.Text == "" || !s.findOpen:
	case s.searchErr != nil && len(s.matches) == 0:
		state.Status = usertext.ReasonOr(s.searchErr, "Cannot search this file.")
	case s.opening:
		state.Status = "Opening…"
	case s.searchDone && !s.searchHasText && s.searchErr == nil:
		state.Status = "This file has no text to search."
	case !s.searchDone && len(s.matches) == 0:
		state.Status = "Searching…"
	case s.searchCapped || !s.searchDone:
		more := "+"
		if !s.searchDone {
			more = "…"
		}
		state.Status = fmt.Sprintf("%d of %s", s.current+1, strconv.Itoa(len(s.matches))+more)
	}
	return state
}
