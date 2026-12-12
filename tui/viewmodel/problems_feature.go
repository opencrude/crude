package viewmodel

import (
	"crude/tui/screens/problems"
)

// problemsFeature holds the Problems pane and its diagnostic popovers.
type problemsFeature struct {
	detail *diagnosticPopover
	hover  *diagnosticPopover
	// screen is the Problems pane; syncProblemsPanel feeds it.
	screen                 *problems.Screen
	errors, warnings, info int
	presented              bool
	presentedVersion       uint64
	// rows caches each file's rows. A changed result or an edit in the
	// file's editor marks only that file for rebuilding.
	rows  map[string][]problems.Problem
	dirty map[string]bool
	// edited is the focused editor's file and revision when Problems last
	// looked at it; typing there marks its rows as being rechecked at once.
	editedPath     string
	editedRevision uint64
	// footer keeps short-lived labels out of the bottom-left status.
	footer problemFooterLabel
}

// changed marks one file's rows for rebuilding.
func (p *problemsFeature) changed(path string) {
	if p.rows == nil {
		return // next open builds rows from the live diagnostic replica
	}
	if p.dirty == nil {
		p.dirty = make(map[string]bool)
	}
	p.dirty[path] = true
}

// reset forgets every cached row; the next model rebuilds them.
func (p *problemsFeature) reset() {
	p.rows, p.dirty = nil, nil
	p.presented = false
}
