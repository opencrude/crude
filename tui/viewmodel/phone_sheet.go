package viewmodel

import (
	"crude/tui/cell"
	"crude/tui/ui"
	"crude/tui/wm"
)

// phoneSheetMax is the widest sheet of a phone on its side.
const phoneSheetMax = 60

// phoneSheetContent is window content that a phone can show as a sheet.
type phoneSheetContent interface {
	MeasureTouch(w, maxH int) (int, int)
	Root() ui.Component
}

// phoneSheetFrame returns the content and frame of a window that can be a
// phone sheet: a dialog, or a menu the shell placed as one.
func phoneSheetFrame(fw *wm.FloatingWindow) (phoneSheetContent, *ui.WindowFrame) {
	if fw == nil {
		return nil, nil
	}
	content, ok := fw.Content.(phoneSheetContent)
	if !ok {
		return nil, nil
	}
	frame, ok := content.Root().(*ui.WindowFrame)
	if !ok {
		return nil, nil
	}
	return content, frame
}

// windowRole is the frame of a window that a desktop can move and resize. A
// phone shows it as a sheet, as it shows every dialog (presentPhoneSheet).
func (m *App) windowRole() ui.FrameRole {
	if m.phoneChrome() {
		return ui.FrameDialog
	}
	return ui.FrameWindow
}

// presentPhoneSheet shows a dialog on a phone as a bottom sheet: as wide as
// the screen, as tall as its content and anchored to the bottom edge over
// a dimmed workspace, where the thumb reaches its actions. A wider screen
// gets the centred dialog back. Menus the shell placed as sheets follow
// the screen the same way.
func (m *App) presentPhoneSheet(fw *wm.FloatingWindow) {
	content, frame := phoneSheetFrame(fw)
	if frame == nil || frame.Role() != ui.FrameDialog && !frame.IsSheet() {
		return
	}
	m.placePhoneSheet(fw, content, frame)
}

// placePhoneSheet is the one placement of phone sheets. The frame lays out
// its own sheet chrome (ui.WindowFrame.SetSheet); this places the window.
func (m *App) placePhoneSheet(fw *wm.FloatingWindow, content phoneSheetContent, frame *ui.WindowFrame) {
	if body, ok := frame.Content().(ui.PhoneContent); ok {
		body.SetPhone(m.phoneChrome()) // a request looks the same here and above its chat
	}
	if !m.phoneChrome() {
		if frame.IsSheet() {
			// The screen grew past phone width: a window again.
			frame.SetSheet(false)
			fw.Unpin(m.width, m.height)
			fw.SetScrim(0, 0, 0, 0, cell.NoColor, 0)
		}
		return
	}
	frame.SetSheet(true)
	// A sheet spans an upright phone. On its side a phone is short: the sheet
	// stays readable in the middle and may use every row but one, which shows
	// that it lies over the screen.
	width, top := m.width, m.headerRows()
	if m.phoneSideways() {
		width, top = min(width, phoneSheetMax), 1
	}
	w, h := content.MeasureTouch(width, max(1, m.height-top))
	fw.Pin((m.width-w)/2, m.height-h, w, h, m.width, m.height)
	if m.rootHost != nil {
		// The scrim lies behind the sheet, so it also darkens both sides.
		fw.SetScrim(0, 0, m.width, m.height, m.rootHost.Tokens().Color(ui.ColorBg), drawerScrim)
	}
}

// placeMenuSheet places a menu that a phone shows as a sheet: when it opens,
// and again when its rows change. The sheet is as tall as all of its rows,
// so a search does not move it under the finger. It reports false for a
// popover, whose owner places it.
func (m *App) placeMenuSheet(st *ui.ContextMenuState, fw *wm.FloatingWindow, content *ui.ComponentWidget) bool {
	if st == nil || !st.Sheet || fw == nil || content == nil {
		return false
	}
	frame, ok := content.Root().(*ui.WindowFrame)
	if !ok {
		return false
	}
	frame.SetTitle(st.Title)
	m.placePhoneSheet(fw, content, frame)
	return true
}

// presentPhoneSheets places every open dialog again after the screen or
// the pointing device changed.
func (m *App) presentPhoneSheets() {
	if m.overlayHost == nil {
		return
	}
	for _, entry := range m.overlayHost.All() {
		if fw := m.overlayHost.Window(entry.ID); fw != nil {
			m.presentPhoneSheet(fw)
		}
	}
}
