package viewmodel

import (
	remotesscreen "crude/tui/screens/remotes"
	"crude/tui/ui"
	"crude/tui/wm"
)

// remoteGuide is the window that leads through a pairing.
type remoteGuide struct {
	screen *remotesscreen.Guide
	frame  *ui.WindowFrameWidget
	window *wm.FloatingWindow
	// tall is the height that the window takes when there is a code to show, or 0
	// when it has it already.
	tall int
}

// openRemoteGuide shows a page of the Remote sidebar in a window with room for the
// scan code and the pictures.
func (m *App) openRemoteGuide(page string) {
	s := m.remotes
	if s.guide != nil {
		focus := s.focus
		m.overlayHost.Close(remoteGuideOverlay)
		s.open, s.focus = page, focus
	}
	title, body := "Add a computer", remotesscreen.GuideBody(s.add)
	width, height := remotesscreen.GuideWidth, remotesscreen.GuideHeight
	if page == remotePagePair {
		title, body = "Pair a device", s.host.body
		width, height = remotesscreen.GuideScanWidth, remotesscreen.GuideScanHeight
	}
	w, h := min(width, max(1, m.width-4)), min(height, max(1, m.height-2))
	guide := &remoteGuide{screen: remotesscreen.NewGuide("remote-guide", body, ui.NewTokenSet(m.Theme))}
	guide.frame = ui.NewWindowFrameWidget(m.Theme, "remote-guide/frame", ui.FrameDialog, title, guide.screen, nil, true, w, h)
	s.guide = guide
	window := wm.NewFloatingWindow(string(remoteGuideOverlay), "", guide.frame, w, h,
		wm.WithDecoration(true), wm.WithMovable(true), wm.WithResizable(true),
		wm.WithClosable(true), wm.WithFocusable(true), wm.WithModal(true),
		wm.WithClickOutside(wm.ClickOutsideIgnore))
	m.placeWindow(window)
	guide.window = window
	if ask := min(remotesscreen.GuideAskHeight, h); page == remotePagePair && ask < h {
		// The place is that of the whole window, so its top stays when it grows.
		guide.tall = h
		window.SetSize(w, ask)
		m.growRemoteGuide()
	}
	if m.rootHost != nil {
		m.rootHost.CancelPointerCapture()
	}
	m.overlayHost.Open(remoteGuideOverlay, window, ui.ModalDialogPolicy(), func() {
		if s.guide != guide {
			return
		}
		s.guide, s.open, s.focus = nil, "", ""
		m.leaveRemoteAdd()
		m.refreshActivityList()
		if m.activity.view == activityRemotes && m.sidebarContentVisible() {
			// The keyboard goes back to the row that opened the window.
			start := 0
			if page == remotePagePair {
				start = 1
			}
			m.setFocusTree()
			m.rootHost.Focus(m.activity.list.StartID(start))
		}
	})
	m.applyRemoteFocus()
	m.forceFrame()
}

// growRemoteGuide gives the window the room for a code once there is one.
func (m *App) growRemoteGuide() {
	guide := m.remotes.guide
	if guide.tall == 0 || m.remotes.host.body.Asks() {
		return
	}
	w, _ := guide.window.Size()
	guide.window.SetSize(w, guide.tall)
	guide.tall = 0
}

// markRemoteGuide draws the window again after its body changed.
func (m *App) markRemoteGuide() {
	if s := m.remotes; s != nil && s.guide != nil {
		m.growRemoteGuide()
		s.guide.frame.Host().MarkLayout()
		s.guide.frame.MarkContentDirty()
		m.applyRemoteFocus()
		m.forceFrame()
	}
}
