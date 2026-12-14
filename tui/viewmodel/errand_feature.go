package viewmodel

import (
	"time"

	"crude/agent/provider"
	"crude/tui/ui"
)

// errandFeature is the shell state of the workspace Errand: its header menu and
// the request that makes sure the Errand agent exists.
type errandFeature struct {
	usage           headerUsage
	prepared        map[string]bool // Errand agents already minimized in this shell
	menu            *ui.ContextMenuState
	menuHasEditor   bool
	ensureInFlight  bool                 // one workspace-Errand ensure request is running
	ensureScheduled bool                 // an ensure waits for its start time and a free lifecycle slot
	ensureEarliest  time.Time            // do not start the ensure before this time
	ensureFailed    bool                 // Errand could not start; wait for a settings change or new work
	orders          []provider.UserInput // work waiting until the workspace Errand is open
	ensureError     string               // the last open failure, shown when the user opens Errand
	openRequested   bool                 // the user opened Errand before the core returned it
	// suggest owns Errand's editor suggestions in this shell.
	suggest suggestionState
}
