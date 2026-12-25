package viewmodel

import (
	"crude/tui/viewstate"
)

// savedViewsFeature is the shell's saved view memory and its save queue.
type savedViewsFeature struct {
	version       uint64
	saveQueued    bool
	saving        bool
	savedVersion  uint64
	opened        map[string]bool // files that were open here since the start
	unreported    bool            // the core did not get the last report; send it when the link is back
	failedVersion uint64          // retry at the next change, switch or teardown, not on every tick
	// viewMemory persists this client's own presentation choices for the
	// current workspace; viewMemoryMarked is the last observation of them.
	store             *viewstate.Store
	marked            viewMemoryMarks
	loadErr           error
	launchFile        string
	launchFileMissing bool
	sidebarHidden     *bool // A launch collapse does not replace this client's explicit choice.
	incoming          *viewMemoryArrival
	agent             string // agent this client last had selected here
	agentShown        bool   // its chat was on the screen
	returnToChat      bool   // open that chat again when this shell starts
}
