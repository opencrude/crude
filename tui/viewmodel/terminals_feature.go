package viewmodel

import (
	tea "charm.land/bubbletea/v2"

	"crude/tui/screens/shellterm"
	"crude/tui/screens/termdock"
	"crude/tui/ui"
	"crude/workspace/terminalruntime"
)

// terminalsFeature is the shell state of in-app terminals: their screens, the
// dock, input leases, pending reads and window placements.
type terminalsFeature struct {
	images     terminalImageState
	blurred    bool
	dockRect   ui.Rect
	screens    map[string]*shellterm.Screen
	clientID   string
	leases     map[string]terminalruntime.Lease
	reads      map[string]bool
	dirty      map[string]bool
	placements map[string]terminalruntime.Placement
	queue      []tea.Cmd
	busy       bool
	clipboard  map[string]string
	closed     map[string]bool
	// terminalClaims records why this shell asked for a terminal's input
	// control, so the answer is reported (or kept quiet) for that reason.
	claims      map[string]terminalClaim
	dock        *termdock.Screen
	dockHeight  int
	dockFocused bool
}
