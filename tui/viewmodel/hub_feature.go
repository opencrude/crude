package viewmodel

import (
	"crude/tui/screens/statusoverview"
	"crude/tui/screens/workspacehub"
)

// hubFeature is the shell state of the Workspace panel: its pages, their reads,
// the cleanup prompt and the panel's size and visibility.
type hubFeature struct {
	lastVersion uint64
	lastSecond  int64
	visible     workspacePanelVisibility
	// The Workspace panel and its pages; hubReads fences their reads.
	screen   *workspacehub.Hub
	notices  *statusoverview.Surface
	tabs     *statusoverview.Surface
	sessions *statusoverview.Surface
	overview *workspacehub.Overview
	storage  *workspacehub.Storage
	reads    hubReads
	cleanup  *hubCleanupPrompt
	heights  map[string]int
}
