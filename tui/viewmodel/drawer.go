package viewmodel

import (
	"math"
	"slices"
	"time"

	tea "charm.land/bubbletea/v2"

	"crude/tui/screens/gitdiff"
	"crude/tui/screens/navdrawer"
	"crude/tui/screens/panelchrome"
	"crude/tui/ui"
	"crude/tui/window"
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
		m.slideDrawer(true) // it may be sliding out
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
	m.slideDrawer(false)
}

// slideDrawer slides the drawer in or out from where it is now.
func (m *App) slideDrawer(open bool) {
	d := &m.drawer
	done := d.progress
	if !open {
		done = 1 - d.progress
	}
	d.dragging, d.closing = false, !open
	d.startedAt = time.Now().Add(-time.Duration(done * float64(drawerSlide)))
	m.forceFrame()
}

// drawerCanOpen reports whether a finger may pull the drawer in: a phone
// with no sheet or menu open.
func (m *App) drawerCanOpen() bool {
	return m.compactShell() && m.focusedPopup() == nil
}

// dragDrawer keeps the drawer under a finger that is columns away from
// where it started. A drag to the right pulls a closed drawer in.
func (m *App) dragDrawer(columns int) {
	if m.drawer.window == nil {
		if columns <= 0 || !m.drawerCanOpen() {
			return
		}
		m.openNavigationDrawer()
		if m.drawer.window == nil {
			return
		}
		m.drawer.progress = 0
	}
	d := &m.drawer
	if !d.dragging {
		d.dragging, d.closing, d.dragFrom = true, false, d.shown()
	}
	d.setShown(d.dragFrom + float64(columns)/float64(m.drawerWidth()))
	m.placeDrawer()
	m.forceFrame()
}

// releaseDrawer settles a drawer that the finger left without a flick: it
// goes on when the finger moved it far enough, else back.
func (m *App) releaseDrawer() {
	d := &m.drawer
	if d.window == nil || !d.dragging {
		return
	}
	need := drawerSettle
	if d.dragFrom >= 0.5 {
		need = 1 - drawerSettle
	}
	m.slideDrawer(d.shown() >= need)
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
	if msg.Close {
		// The drawer stays open: the person may close several files.
		// syncDrawer drops the row when its tab is gone.
		if d.close == nil {
			return nil
		}
		return d.close()
	}
	if d.stay {
		return d.run()
	}
	if d.active && !d.inside {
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
	var tabs, places, work, session []navdrawer.Item
	var pinned []navdrawer.Item
	for _, d := range destinations {
		m.drawer.destinations[d.id] = d
		item := navdrawer.Item{ID: d.id, Icon: d.icon, Label: d.label, Badge: d.badge, Active: d.active, Danger: d.danger, Alert: d.alert, Closable: d.close != nil}
		switch d.group {
		case navPlaces:
			places = append(places, item)
		case navWork:
			work = append(work, item)
		case navSession:
			session = append(session, item)
		case navPinned:
			pinned = append(pinned, item)
		case navTabs:
			tabs = append(tabs, item)
		}
	}
	nerdFont := panelchrome.NerdFont(m.Theme)
	title := m.workspaceName()
	subtitle, counts := shortWorkspacePath(m.ws.RootPath()), ""
	if m.git.panel != nil {
		if snapshot := m.git.panel.Snapshot(); snapshot.Branch != "" {
			subtitle = gitdiff.BranchIcon(nerdFont) + " " + snapshot.Branch
			if m.phoneChrome() { // else the Git row has them
				counts, _ = gitChanges(nerdFont, snapshot)
			}
		}
	}
	projection := navdrawer.Projection{
		Title: title, Subtitle: subtitle, Counts: counts,
		Sections: []navdrawer.Section{{Items: places}, {Items: append(work, session...)}},
		Pinned:   pinned,
		Touch:    m.touchViewer(),
		Icons:    nerdFont,
	}
	if m.phoneChrome() {
		projection.Sections = []navdrawer.Section{{Title: "Open", Items: tabs}, {Title: "Session", Items: session}, {Title: "Tools", Items: append(work, places...)}}
		// The workspace name opens the workspaces, as the account or team
		// name at the top of a phone app's drawer does.
		header := navDestination{id: "workspaces", run: func() tea.Cmd { return m.toggleActivity(activityWorkspaces) }}
		m.drawer.destinations[header.id] = header
		projection.Header = navdrawer.Item{ID: header.id, Label: "Switch workspace", Icon: ui.ActionIcon{Text: "▾", Nerd: "\U000f054f"}.ForFont(nerdFont)}
	}
	m.drawer.tabs = m.openTabIDs()
	m.drawer.screen.SetTokens(m.rootHost.Tokens())
	m.drawer.screen.SetProjection(projection)
	if m.drawer.window != nil {
		m.drawer.window.MarkContentDirty()
	}
}

// openTabIDs lists the open tabs in order.
func (m *App) openTabIDs() []window.TabID {
	if m.Win == nil {
		return nil
	}
	tabs := m.Win.Tabs()
	ids := make([]window.TabID, len(tabs))
	for i, tab := range tabs {
		ids[i] = tab.ID
	}
	return ids
}

// drawerRowMenu is the menu of a long press on an open tab in the drawer:
// the same commands as a right-click on the tab in the tab strip.
func (m *App) drawerRowMenu(x, y int) *ui.ContextMenuState {
	if m.drawer.screen == nil || m.drawer.closing {
		return nil
	}
	pressed := m.drawer.screen.ItemAt(x, y)
	for _, tab := range m.Win.Tabs() {
		if drawerTabID(tab.ID) == pressed {
			menu := m.tabContextMenu(tab)
			if menu != nil {
				menu.Title = m.drawer.destinations[pressed].label // what the finger pressed
			}
			return menu
		}
	}
	return nil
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
	alertChanged := m.phoneChrome() && m.drawer.destinations["footer:performance"].alert != m.performanceDrawerAlert()
	if !m.drawer.closing && (alertChanged || !slices.Equal(m.drawer.tabs, m.openTabIDs())) {
		m.refreshDrawer()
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
	shown := m.drawer.shown()
	x := -w + int(math.Round(float64(w)*shown))
	if fx, fy := fw.Position(); fx != x || fy != 0 {
		fw.SetPosition(x, 0)
		fw.MarkContentDirty()
	}
	edge := max(0, x+w)
	fw.SetScrim(edge, 0, m.width-edge, m.height, m.rootHost.Tokens().Color(ui.ColorBg), float32(drawerScrim*shown))
}
