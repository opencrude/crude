package viewmodel

import (
	"time"

	tea "charm.land/bubbletea/v2"

	"crude/tui/ui"
	"crude/tui/window"
	"crude/types/setting"
	"crude/workspace"
)

// sessionsFeature is the shell state of sessions: lifecycle requests, the
// session deck and the per-session projections.
type sessionsFeature struct {
	lifecycleSequence uint64
	lifecyclePending  bool
	// The worker writes this private result. Only Update or post-join
	// shutdown can take it, even when the ready message is never delivered.
	localOpening *workspace.SessionLifecycleResult
	replacingTab window.TabID
	// sessionLifecycleAfterErrand is the user's latest session request made
	// while the automatic Errand open held the slot; it starts when that open
	// settles. A new attachment discards it with the Errand state.
	lifecycleAfterErrand func() tea.Cmd
	// restoreQueue holds sessions that an update restart reopens one after
	// another, for the attachment generation restoreGen.
	restoreQueue []string
	restoreGen   uint64
	// sessionRequestedAt is when the user asked for the session that is still
	// opening; sessionWaitNoticed is the request already told to wait.
	requestedAt time.Time
	waitNoticed bool
	// Rectangles computed by computeContentLayout each frame; they drive
	// shell slot geometry AND viewmodel policy (mouse region classification
	// for editor/divider/status and focus-stack updates).
	deckRect    ui.Rect
	projections *sessionProjectionRegistry
	modelName   string
	settings    setting.Settings
}
