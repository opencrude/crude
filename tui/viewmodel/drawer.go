package viewmodel

import (
	"math"
	"path/filepath"
	"time"

	tea "charm.land/bubbletea/v2"

	"crude/tui/screens/gitdiff"
	"crude/tui/screens/navdrawer"
	"crude/tui/screens/panelchrome"
	"crude/tui/ui"
	"crude/tui/wm"
)

// drawerOpen reports a drawer that is open or opening, not one sliding out.
func (m *App) drawerOpen() bool {
	return m.drawer.window != nil && !m.drawer.closing && m.overlayHost != nil && m.overlayHost.IsOpen(navDrawerOverlay)
}

// openNavigationDrawer slides the drawer in from the left edge.
func (m *App) openNavigationDrawer() {
	if m.overlayHost == nil || m.width <= 0 || m.height <= 0 {
		return
	}
	if m.drawer.window != nil {
		// Reopen a drawer that is sliding out from where it is now.
		if m.drawer.closing {
			m.drawer.closing = false
			m.drawer.startedAt = time.Now().Add(-time.Duration(m.drawer.progress * float64(drawerSlide)))
			m.forceFrame()
		}
		return
	}
	screen := navdrawer.New(m.Theme)
	// Make the sheet visible on the input frame, even on an idle shell.
	m.drawer = drawerFeature{screen: screen, startedAt: time.Now().Add(-interactiveFrameInterval), progress: float64(interactiveFrameInterval) / float64(drawerSlide)}
	m.refreshDrawer()
	if !m.touchViewer() {
		// The keyboard starts on the place on screen, or on the first row.
		active := ""
		for _, item := range screen.Projection().Sections[0].Items {
			if item.Active {
				active = item.ID
			}
		}
		screen.Select(active)
	}
	w := m.drawerWidth()
	frame := ui.NewWindowFrameWidget(m.Theme, "nav-drawer/frame", ui.FrameSheet, "", screen, nil, false, w, m.height)
	frame.Host().Focus(navdrawer.ScreenID)
	fw := wm.NewFloatingWindow(string(navDrawerOverlay), "", frame, w, m.height,
		wm.WithFocusable(true), wm.WithModal(true), wm.WithMinSize(1, 1))
	m.drawer.window = fw
	m.placeDrawer()
	policy := ui.OverlayPolicy{Modal: true, Focusable: true, Outside: ui.OutsideCloseAndConsume}
	m.overlayHost.Open(navDrawerOverlay, fw, policy, func() {
		m.drawer = drawerFeature{}
		m.forceFrame()
	})
	m.forceFrame()
}

// closeNavigationDrawer slides the drawer out; it closes when the slide ends.
func (m *App) closeNavigationDrawer() {
	if !m.drawerOpen() {
		return
	}
	m.drawer.closing = true
	m.drawer.startedAt = time.Now().Add(-time.Duration((1 - m.drawer.progress) * float64(drawerSlide)))
	m.forceFrame()
}

// closeDrawerNow removes the drawer at once, for a choice that opens
// something else in its place.
func (m *App) closeDrawerNow() {
	if m.drawer.window != nil && m.overlayHost != nil {
		m.overlayHost.Close(navDrawerOverlay)
	}
	m.drawer = drawerFeature{}
}

// runDrawerChoice closes the drawer and goes to the chosen row. The active
// place only closes the drawer: the person is already there.
func (m *App) runDrawerChoice(msg navdrawer.ActionMsg) tea.Cmd {
	if msg.Target != m.drawer.screen || m.drawer.closing {
		return nil
	}
	d, ok := m.drawer.destinations[msg.ID]
	if !ok {
		return nil
	}
	if d.active {
		m.closeNavigationDrawer()
		return nil
	}
	m.closeDrawerNow()
	return d.run()
}

// refreshDrawer rebuilds the rows from the current shell state.
func (m *App) refreshDrawer() {
	if m.drawer.screen == nil {
		return
	}
	destinations := m.navigationDestinations()
	m.drawer.destinations = make(map[string]navDestination, len(destinations))
	var places, work []navdrawer.Item
	var pinned []navdrawer.Item
	for _, d := range destinations {
		m.drawer.destinations[d.id] = d
		item := navdrawer.Item{ID: d.id, Icon: d.icon, Label: d.label, Badge: d.badge, Active: d.active, Danger: d.danger}
		switch d.group {
		case navPlaces:
			places = append(places, item)
		case navWork:
			work = append(work, item)
		case navPinned:
			pinned = append(pinned, item)
		}
	}
	nerdFont := panelchrome.NerdFont(m.Theme)
	title := filepath.Base(filepath.Clean(m.ws.RootPath()))
	subtitle := shortWorkspacePath(m.ws.RootPath())
	if m.git.panel != nil {
		if snapshot := m.git.panel.Snapshot(); snapshot.Branch != "" {
			subtitle = gitdiff.BranchIcon(nerdFont) + " " + snapshot.Branch
		}
	}
	m.drawer.screen.SetTokens(m.rootHost.Tokens())
	m.drawer.screen.SetProjection(navdrawer.Projection{
		Title: title, Subtitle: subtitle,
		Sections: []navdrawer.Section{{Items: places}, {Items: work}},
		Pinned:   pinned,
		Touch:    m.touchViewer(),
		Icons:    nerdFont,
	})
}

// drawerWidth leaves a strip of the darkened workspace visible to tap.
func (m *App) drawerWidth() int {
	return max(1, min(40, max(22, m.width*4/5), m.width-4))
}

// A slide is shorter than one idle shell tick. Only request presentation
// while the sheet moves; never start a second chain of maintenance ticks.
type drawerFrameMsg struct{ screen *navdrawer.Screen }

func (d *drawerFeature) nextFrame() tea.Cmd {
	if !d.animating() || d.framePending {
		return nil
	}
	d.framePending = true
	frame := drawerFrameMsg{d.screen}
	return tea.Tick(interactiveFrameInterval, func(time.Time) tea.Msg { return frame })
}

// advanceDrawer moves the slide to now. It closes a drawer that finished
// sliding out.
func (m *App) advanceDrawer(now time.Time) {
	d := &m.drawer
	if !d.animating() {
		return
	}
	t := min(1, max(0, float64(now.Sub(d.startedAt))/float64(drawerSlide)))
	if d.closing {
		d.progress = 1 - t
		if d.progress <= 0 {
			m.closeDrawerNow()
			m.forceFrame()
			return
		}
	} else {
		d.progress = t
	}
	m.placeDrawer()
}

// syncDrawer keeps an open drawer on a phone-size screen at the screen's
// height. A screen that grows past phone width closes it.
func (m *App) syncDrawer() {
	if m.drawer.window == nil {
		return
	}
	if !m.compactShell() {
		m.closeDrawerNow()
		return
	}
	m.placeDrawer()
}

// placeDrawer applies the slide: an ease-out position and a scrim that
// darkens the workspace beside the sheet.
func (m *App) placeDrawer() {
	fw := m.drawer.window
	if fw == nil {
		return
	}
	w := m.drawerWidth()
	if fwidth, fheight := fw.Size(); fwidth != w || fheight != m.height {
		fw.SetSize(w, m.height)
	}
	remaining := 1 - m.drawer.progress
	eased := 1 - remaining*remaining*remaining
	x := -w + int(math.Round(float64(w)*eased))
	if fx, fy := fw.Position(); fx != x || fy != 0 {
		fw.SetPosition(x, 0)
		fw.MarkContentDirty()
	}
	edge := max(0, x+w)
	fw.SetScrim(edge, 0, m.width-edge, m.height, m.rootHost.Tokens().Color(ui.ColorBg), float32(drawerScrim*eased))
}
