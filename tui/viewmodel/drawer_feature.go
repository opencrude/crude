package viewmodel

import (
	"time"

	"crude/tui/screens/navdrawer"
	"crude/tui/ui"
	"crude/tui/wm"
)

// navDrawerOverlay is the phone navigation drawer.
const navDrawerOverlay ui.OverlayID = "nav-drawer"

// drawerSlide is how long the drawer takes to slide in or out.
const drawerSlide = 180 * time.Millisecond

// drawerScrim is how much the workspace darkens behind an open drawer.
const drawerScrim = 0.55

// drawerFeature is the phone navigation drawer: a sheet that slides in from
// the left over a darkened workspace. It shows navigationDestinations.
type drawerFeature struct {
	screen *navdrawer.Screen
	window *wm.FloatingWindow
	// destinations are the rows on screen, by ID, so a stale choice runs
	// nothing.
	destinations map[string]navDestination
	// startedAt is when the current slide began; progress is how far the
	// drawer is open, 0 to 1, after the last tick.
	startedAt    time.Time
	progress     float64
	closing      bool
	framePending bool
}

// animating reports a slide in progress.
func (d *drawerFeature) animating() bool {
	return d.window != nil && (d.closing || d.progress < 1)
}
