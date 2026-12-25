package viewmodel

import (
	"time"

	tea "charm.land/bubbletea/v2"

	"crude/internal/termstream"
	"crude/tui/hostterm"
	"crude/tui/ui"
)

// sideDrag is one finger that moves sideways, from its first step until what
// it held comes to rest. The first step decides who follows it: the control
// under the finger, such as a tab strip with more tabs than fit, or the
// navigation drawer.
type sideDrag struct {
	held    bool // the finger is down and someone follows it
	control ui.SideScroller
	host    *ui.Host // the control's
	columns int      // where the finger is, from where it pressed
	// thrown is how many columns the control still glides after a flick that
	// ended at startedAt. framePending is a frame of the glide on its way.
	thrown       int
	startedAt    time.Time
	framePending bool
}

// sideGlide is how long content glides after a flick.
const sideGlide = 420 * time.Millisecond

// sideDragFrameMsg moves a glide. It asks only for frames of its own, as the
// drawer's slide does.
type sideDragFrameMsg struct{ control ui.SideScroller }

// handleGesture gives fingers to what they are on.
func (m *App) handleGesture(msg hostterm.GestureMsg) tea.Cmd {
	switch msg.Name {
	case termstream.GesturePan, termstream.GestureZoom:
		m.moveTouched(msg)
		return nil
	case termstream.GestureLook:
		return m.lookTouched(msg)
	case termstream.GesturePanStop:
		if !m.viewer.move.held {
			m.viewer.move = touchMove{}
		}
		return nil
	case termstream.GesturePanEnd, termstream.GestureZoomEnd:
		return m.throwTouched(msg)
	case termstream.GestureScroll:
		m.viewer.ahead.renumber(&msg)
		return m.scrollTouched(msg)
	case termstream.GestureTap:
		m.viewer.ahead.renumber(&msg)
		return m.tapTouched(msg)
	case termstream.GestureDraw, termstream.GestureDrawEnd, termstream.GestureDrawCancel:
		m.drawTouched(msg)
		return nil
	case termstream.GesturePick:
		m.viewer.ahead.renumber(&msg)
		shown := m.showTouchedRow(&msg)
		return tea.Batch(shown, m.startPick(msg))
	case termstream.GesturePickGrab, termstream.GesturePickMove:
		return m.movePick(msg)
	case termstream.GesturePickEnd:
		m.releasePick()
		return nil
	}
	return m.handleSideways(msg)
}

// handleSideways gives a sideways finger to the control under it, else to the
// navigation drawer, which follows it and which a flick opens or closes.
func (m *App) handleSideways(msg hostterm.GestureMsg) tea.Cmd {
	d, columns := &m.viewer.side, int(msg.Columns)
	if msg.Name == termstream.GestureDrag {
		if !d.held {
			*d = sideDrag{held: true}
			host, x, y := m.hostAt(msg.X, msg.Y)
			if control := host.SideScrollerAt(x, y, columns); control != nil {
				d.control, d.host = control, host
			}
		}
		if d.control == nil {
			m.dragDrawer(columns)
			return nil
		}
		d.columns = columns
		m.moveSideDrag(d.columns)
		return nil
	}
	if d.held && d.control != nil {
		d.held, d.thrown, d.startedAt = false, columns, time.Now()
		return m.nextSideDragFrame()
	}
	*d = sideDrag{}
	switch msg.Name {
	case termstream.GestureDragEnd:
		m.releaseDrawer()
	case termstream.GestureSwipeRight:
		if m.drawer.window != nil {
			m.slideDrawer(true)
		} else if m.drawerCanOpen() {
			m.openNavigationDrawer()
		}
	case termstream.GestureSwipeLeft:
		m.closeNavigationDrawer()
	}
	return nil
}

// moveSideDrag shows the held control at columns from where the finger took it.
func (m *App) moveSideDrag(columns int) {
	d := &m.viewer.side
	if !d.control.DragSideways(columns) {
		return
	}
	d.host.MarkComponentPaint(d.control.ID())
	if d.host != m.rootHost && m.rootHost != nil {
		m.rootHost.MarkPaint() // the host stands inside a region of the shell
	}
	m.forceFrame()
}

// nextSideDragFrame asks for the next frame of a glide. The last one lets the
// control go.
func (m *App) nextSideDragFrame() tea.Cmd {
	d := &m.viewer.side
	if d.control == nil || d.framePending {
		return nil
	}
	if d.thrown == 0 || time.Since(d.startedAt) >= sideGlide {
		*d = sideDrag{}
		return nil
	}
	d.framePending = true
	frame := sideDragFrameMsg{d.control}
	return tea.Tick(interactiveFrameInterval, func(time.Time) tea.Msg { return frame })
}

// advanceSideDrag moves a glide to now. It slows down to its end.
func (m *App) advanceSideDrag(msg sideDragFrameMsg) tea.Cmd {
	d := &m.viewer.side
	if d.held || d.control != msg.control {
		return nil // a new finger stopped it
	}
	d.framePending = false
	left := 1 - min(1, float64(time.Since(d.startedAt))/float64(sideGlide))
	m.moveSideDrag(d.columns + int(float64(d.thrown)*(1-left*left*left)))
	m.presentImmediateFrame()
	return m.nextSideDragFrame()
}

// hostAt is the component host that receives a press at the screen cell, with
// the cell in the host's own columns and rows: the focused popup's, a session
// deck's or the shell's. It is nil outside the focused popup, and on a bar.
func (m *App) hostAt(x, y int) (host *ui.Host, localX, localY int) {
	if m.barAt(x, y) {
		return nil, 0, 0
	}
	if fw := m.focusedPopup(); fw != nil {
		content, ok := fw.Content.(interface{ Host() *ui.Host })
		if !ok || !fw.ContainsPoint(x, y) {
			return nil, 0, 0
		}
		fx, fy := fw.Position()
		return content.Host(), x - fx, y - fy
	}
	// A session deck, such as a question with a write-in, has its own host.
	if projection, r := m.activeSessionDeck(), m.sessions.deckRect; projection != nil && r.Contains(x, y) {
		return projection.deckHost, x - r.X, y - r.Y
	}
	return m.rootHost, x, y
}

// hostOrigin is the screen cell of a host's first cell, the inverse of hostAt.
func (m *App) hostOrigin(host *ui.Host) (x, y int) {
	if fw := m.windowOfHost(host); fw != nil {
		return fw.Position()
	}
	if deck := m.activeSessionDeck(); deck != nil && deck.deckHost == host {
		return m.sessions.deckRect.X, m.sessions.deckRect.Y
	}
	return 0, 0
}

// touchedRect is where a component of a host is on the screen.
func (m *App) touchedRect(host *ui.Host, id ui.ComponentID) (ui.Rect, bool) {
	r, ok := host.ScreenRect(id)
	dx, dy := m.hostOrigin(host)
	r.X, r.Y = r.X+dx, r.Y+dy
	return r, ok
}
