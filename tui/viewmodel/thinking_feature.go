package viewmodel

import (
	"sync/atomic"

	"crude/workspace/subpane"
)

// thinkingFeature is the shell state of thinking panes and their background
// rendering.
type thinkingFeature struct {
	paneSequence  uint64
	renderAsync   bool
	renderBusy    atomic.Bool
	presentations map[thinkingPresentationKey]*subpane.SubPane
}
