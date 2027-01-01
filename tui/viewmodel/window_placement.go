package viewmodel

import (
	tea "charm.land/bubbletea/v2"

	"crude/tui/ui"
	"crude/tui/wm"
)

// placementFeature knows where the next window belongs. A person looks at the
// control that they use, so a menu, a prompt or a small dialog opens there. This
// file is the one place that decides it: a caller of placeWindow or openMenuFor
// never chooses a position.
type placementFeature struct {
	// origin is the screen rect of the control that the last press or key
	// used, or empty when that was no control on the screen, such as a
	// shortcut or a row of the palette.
	origin ui.Rect
	// A row menu belongs to the actual press, not the end of the row.
	press tea.Mouse
}

const (
	// A control is small enough to open a window beside it. In a larger one the
	// person points at a place inside it.
	originMaxW, originMaxH = 48, 2
	// A dialog up to this size opens at its control. A larger one needs the
	// middle of the screen.
	nearMaxW, nearMaxH = 82, 20
)

// noteOrigin remembers the control that msg uses. What a menu starts belongs to
// the control of the menu, so input to a menu keeps the origin.
func (m *App) noteOrigin(msg tea.Msg) {
	switch msg := msg.(type) {
	case tea.MouseClickMsg:
		m.placement.press = msg.Mouse()
		host, x, y := m.rootHost, 0, 0
		if m.windowManager != nil {
			if fw := m.windowManager.WindowAt(msg.X, msg.Y); fw != nil {
				if w, h := fw.Size(); isContextMenuWindow(fw.ID) || msg.Button != tea.MouseRight && fw.Modal() && w <= nearMaxW && h <= nearMaxH {
					return
				}
				host = windowContentHost(fw)
				x, y = fw.Position()
			}
		}
		m.placement.origin = ui.Rect{X: msg.X, Y: msg.Y, W: 1, H: 1}
		if host == nil || msg.Button == tea.MouseRight {
			return
		}
		if r, ok := host.ScreenRect(host.HitTest(msg.X-x, msg.Y-y)); ok && smallControl(r) {
			m.placement.origin = ui.Rect{X: r.X + x, Y: r.Y + y, W: r.W, H: r.H}
		}
	case tea.KeyPressMsg:
		m.placement.press = tea.Mouse{}
		host, x, y := m.rootHost, 0, 0
		if m.overlayHost != nil {
			if top := m.overlayHost.Top(); top != nil {
				if isContextMenuWindow(string(top.ID)) {
					return
				}
				if fw := m.overlayHost.Window(top.ID); fw != nil {
					// An answer to a dialog belongs to what opened the dialog.
					if w, h := fw.Size(); fw.Modal() && w <= nearMaxW && h <= nearMaxH {
						return
					}
					host = windowContentHost(fw)
					x, y = fw.Position()
				}
			}
		}
		m.placement.origin = ui.Rect{}
		if host == nil || msg.Mod.Contains(tea.ModCtrl) || msg.Mod.Contains(tea.ModAlt) {
			return
		}
		id := host.Focused()
		r, ok := host.ScreenRect(id)
		if !ok {
			return
		}
		if rows, list := host.Component(id).(ui.RowAnchor); list {
			row, shown := rows.RowAnchor()
			if !shown {
				return
			}
			r = ui.Rect{X: r.X + row.X, Y: r.Y + row.Y, W: 1, H: row.H}
		} else if !smallControl(r) || host.FocusAcceptsText() {
			return
		}
		m.placement.origin = ui.Rect{X: r.X + x, Y: r.Y + y, W: r.W, H: r.H}
	}
}

// openFormWindow shows a form as a dialog that is as tall as its fields, with
// its title as the first line of the body.
func (m *App) openFormWindow(id ui.OverlayID, title string, width int, form *ui.FormDialog, focus ui.ComponentID, body ui.Component, onClose func()) *ui.WindowFrameWidget {
	w, h := min(width, max(1, m.width-4)), max(1, m.height-2)
	frame := ui.NewWindowFrameWidget(m.Theme, ui.ComponentID(id)+"/frame", ui.FrameDialog, title, body, nil, false, w, h)
	frame.Frame().SetTitleInBody()
	h = frame.Frame().Measure(ui.LayoutContext{}, ui.Loose(w, h)).H
	form.SetFocusHandler(frame.Host().Focus)
	frame.Host().Focus(focus)
	window := wm.NewFloatingWindow(string(id), "", frame, w, h, wm.WithDecoration(false), wm.WithMovable(true), wm.WithResizable(true),
		wm.WithModal(true), wm.WithFocusable(true), wm.WithClosable(false), wm.WithClickOutside(wm.ClickOutsideIgnore))
	m.placeWindow(window)
	m.overlayHost.Open(id, window, ui.ModalDialogPolicy(), onClose)
	return frame
}

func smallControl(r ui.Rect) bool { return !r.Empty() && r.W <= originMaxW && r.H <= originMaxH }

// openMenuFor opens a menu at a control, given as its rect on the screen. An
// empty rect is the control that the person used last.
func (m *App) openMenuFor(anchor ui.Rect, st *ui.ContextMenuState) tea.Cmd {
	if anchor.Empty() {
		anchor = m.placement.origin
	}
	return m.openContextMenuPlaced(st, func(w, h int) (int, int) { return m.windowPlace(anchor, w, h) })
}

// placeWindow puts a new window on the screen: a small one at the control that
// asked for it, a large one in the middle.
func (m *App) placeWindow(fw *wm.FloatingWindow) {
	anchor := m.placement.origin
	w, h := fw.Size()
	if w > nearMaxW || h > nearMaxH {
		anchor = ui.Rect{}
	}
	fw.SetPosition(m.windowPlace(anchor, w, h))
}

// windowPlace is the place of a window of w by h for a control: below it, or
// above it when the frame has no room below. When the window would pass the
// right side of the frame, its right edge aligns with that of the control. The
// window of a rail stands beside it, so that its icons stay in sight. An
// empty anchor gives the middle, a little above it for a small window: there the
// eye rests, and the window stays in place when it grows.
func (m *App) windowPlace(anchor ui.Rect, w, h int) (int, int) {
	frame := m.frameInsets()
	if anchor.Empty() {
		y := (m.height - h) / 2
		if h <= nearMaxH {
			y = (m.height - h) * 2 / 5
		}
		return m.clampShellPopupPosition((m.width-w)/2, y, w, h)
	}
	if x, ok := m.besideRail(anchor, w); ok {
		return m.clampShellPopupPosition(x, anchor.Y, w, h)
	}
	x, y := anchor.X, anchor.Y+anchor.H
	if x+w > m.width-frame.Right {
		x = anchor.X + anchor.W - w
	}
	if y+h > m.height-frame.Bottom {
		switch {
		case anchor.Y-h >= frame.Top:
			y = anchor.Y - h
		case anchor.X+anchor.W+w <= m.width-frame.Right:
			// Neither side has the rows: beside the control it stays in sight.
			x = anchor.X + anchor.W
		}
	}
	return m.clampShellPopupPosition(x, y, w, h)
}
