package viewmodel

import (
	"crude/tui/viewstate"
)

// savedViewsFeature is the shell's saved view memory and its save queue.
type savedViewsFeature struct {
	version      uint64
	saveQueued   bool
	saving       bool
	savedVersion uint64
	// viewMemory persists this client's own presentation choices for the
	// current workspace; viewMemoryMarked is the last observation of them.
	store   *viewstate.Store
	marked  viewMemoryMarks
	loadErr error
}
