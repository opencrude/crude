package viewmodel

import (
	"math"
	"time"

	"crude/tui/screens/navdrawer"
	"crude/tui/ui"
	"crude/tui/window"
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
	// tabs are the open tabs the rows show, so that closing one refreshes
	// them. allTabs unfolds a long list of open tabs.
	tabs    []window.TabID
	allTabs bool
	// startedAt is when the current slide began; progress is how far the
	// drawer is open, 0 to 1, after the last tick.
	startedAt    time.Time
	progress     float64
	closing      bool
	framePending bool
	// dragging is a finger that holds the sheet: the sheet stays under it.
	// dragFrom is how much of the sheet showed when the finger took it.
	dragging bool
	dragFrom float64
}

// drawerSettle is the share of the drawer that a slow drag must move to
// open or close it. A flick needs no distance.
const drawerSettle = 1.0 / 3

// animating reports a slide in progress.
func (d *drawerFeature) animating() bool {
	return d.window != nil && !d.dragging && (d.closing || d.progress < 1)
}

// shown is how much of the sheet is on screen, 0 to 1: progress, eased out.
func (d *drawerFeature) shown() float64 {
	rest := 1 - d.progress
	return 1 - rest*rest*rest
}

// setShown puts progress where shown is the wanted share, so that a slide
// continues from where a finger leaves the sheet.
func (d *drawerFeature) setShown(shown float64) {
	d.progress = 1 - math.Cbrt(1-min(1, max(0, shown)))
}
