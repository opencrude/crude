package viewmodel

import (
	"fmt"
	"math/rand/v2"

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
	textSizing bool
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
	lastUsedID  string
	// suppressCloseID keeps a PTY alive when the shell removes its old window
	// to move the terminal or detach the shell.
	suppressCloseID string
}

func (t *terminalsFeature) controller() terminalruntime.Controller {
	if t.clientID == "" {
		t.clientID = fmt.Sprintf("shell-%016x", rand.Uint64())
	}
	return terminalruntime.Controller{ClientID: t.clientID, Epoch: 1}
}

func (t *terminalsFeature) placement(id string) terminalruntime.Placement {
	return t.placements[id]
}

func (t *terminalsFeature) setPlacement(id string, value terminalruntime.Placement) {
	if t.placements == nil {
		t.placements = make(map[string]terminalruntime.Placement)
	}
	t.placements[id] = value
}

// enqueueCommand admits local commands on Update, before Bubble Tea runs
// any worker. Only one command can run at a time; the rest wait in order.
func (t *terminalsFeature) enqueueCommand(run tea.Cmd) (tea.Cmd, bool) {
	if len(t.queue) >= 256 {
		return nil, false
	}
	t.queue = append(t.queue, run)
	return t.nextCommand(), true
}

func (t *terminalsFeature) completeCommand() tea.Cmd {
	t.busy = false
	return t.nextCommand()
}

func (t *terminalsFeature) nextCommand() tea.Cmd {
	if t.busy || len(t.queue) == 0 {
		return nil
	}
	run := t.queue[0]
	t.queue[0] = nil
	t.queue = t.queue[1:]
	t.busy = true
	return run
}

func (t *terminalsFeature) dropScreen(id string) {
	if t.dock != nil {
		t.dock.Unmount(id)
	}
	if s := t.screens[id]; s != nil {
		s.Close()
		delete(t.screens, id)
	}
	if t.dock != nil && t.dock.Empty() {
		t.dockFocused = false
	}
}

// discardViews clears this workspace's terminal views without stopping PTYs.
// The shell detaches the service and closes floating windows first.
func (t *terminalsFeature) discardViews() {
	if t.dock != nil {
		for _, id := range t.dock.IDs() {
			t.dock.Unmount(id)
		}
	}
	for id, s := range t.screens {
		if t.dock != nil {
			t.dock.RemovePanel("terminal/" + id)
		}
		if s != nil {
			s.Close()
		}
		delete(t.screens, id)
	}
	t.screens = make(map[string]*shellterm.Screen)
	t.leases = nil
	t.reads = nil
	t.dirty = nil
	t.placements = nil
	t.lastUsedID = ""
	t.queue = nil
	t.busy = false
	t.clipboard = nil
	t.closed = nil
	t.claims = nil
	t.dockFocused = false
}
