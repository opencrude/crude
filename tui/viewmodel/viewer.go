package viewmodel

import (
	"os"
	"time"

	tea "charm.land/bubbletea/v2"

	"crude/internal/termstream"
	"crude/tui/hostterm"
	"crude/tui/screens/panelchrome"
	"crude/tui/ui"
)

// ConfigureHostedTerminal binds the browser terminal that shows this shell
// before the first frame. Its page ships a font with Nerd Font icons, so the
// shell uses them whatever the console preference says.
func (m *App) ConfigureHostedTerminal(terminal *hostterm.Terminal) {
	m.viewer.hosted = terminal
	m.viewer.computer, _ = os.Hostname()
	if m.viewerNerdFont() && m.Theme != nil && !panelchrome.NerdFont(m.Theme) && m.ws != nil {
		m.ApplyThemePreset(themePresetFromSettings(m.ws.LoadAppSettings()))
	}
}

// viewerNerdFont reports that the viewer's own font has Nerd Font icons.
func (m *App) viewerNerdFont() bool {
	return m.viewer.hosted != nil && m.viewer.hosted.NerdFont
}

// touchViewer reports whether the person points with a finger now.
func (m *App) touchViewer() bool { return m.viewer.touch }

// phoneChrome reports a finger on a phone, upright or on its side. Its shell
// has no margins, an app bar and a tab bar or a navigation rail, and shows
// one surface at a time.
func (m *App) phoneChrome() bool {
	return m.viewer.touch && m.width > 0 && (ui.CompactWidth(m.width) || m.viewer.screen.Sideways())
}

// phoneSideways reports a phone on its side. Rows are scarce there, so its
// tab bar stands at the left edge as a navigation rail.
func (m *App) phoneSideways() bool { return m.phoneChrome() && !ui.CompactWidth(m.width) }

// syncViewer reads the device of a viewer that changed it before this
// program started; later changes arrive as hostterm.ViewerMsg.
func (m *App) syncViewer() {
	if hosted := m.viewer.hosted; hosted != nil {
		m.setTouch(hosted.Touch())
		m.viewer.keyboard.SetShown(hosted.KeyboardShown())
		if m.rootHost != nil {
			m.rootHost.SetCaretHidden(m.caretHidden())
		}
	}
}

// caretHidden reports a phone or tablet where the person cannot type now: no
// text field shows a caret then (ui.Host.SetCaretHidden).
func (m *App) caretHidden() bool { return m.touchViewer() && !m.viewer.keyboard.Typing() }

// setTouch switches press handling, hint rows and the phone chrome between
// a finger and a mouse.
func (m *App) setTouch(touch bool) {
	if m.viewer.touch == touch {
		return
	}
	m.viewer.touch = touch
	m.viewer.keyboard.Reset()
	if m.rootHost != nil {
		m.rootHost.SetCoarsePointer(touch)
		m.rootHost.SetViewer(touch && m.viewer.hosted != nil)
		m.rootHost.SetCaretHidden(m.caretHidden())
		m.rootHost.MarkLayout()
	}
	if m.windowManager != nil {
		for _, fw := range m.windowManager.Windows() {
			fw.MarkContentDirty()
		}
	}
	m.dockPhoneWindows()
	m.presentPhoneSheets()
	m.forceFrame()
}

// dockPhoneWindows turns windows into full pages when a phone takes over the
// shell: Settings that the person opens in a window on a desktop, and tabs
// that they moved into one. A phone shows one surface at a time, and a page
// keeps its edits.
func (m *App) dockPhoneWindows() {
	if m.Win == nil || !m.phoneChrome() {
		return
	}
	m.settings.window = settingsWindow{}
	for _, group := range m.Win.FloatingGroupIDs() {
		m.moveWindowToMainTabs(group)
	}
}

// pickDeviceFiles asks the viewer to let the person choose files on the
// device: files, photos or a camera picture. They arrive as a browser drop
// in the composer that asked (its component ID), which reviews and attaches
// them like any other drop. Choosing files never sends the draft.
func (m *App) pickDeviceFiles(composer ui.ComponentID) {
	hosted := m.viewer.hosted
	if hosted == nil || !hosted.CanPickFiles() {
		return
	}
	r, ok := m.screenRectOf(composer)
	if !ok || r.Empty() {
		return
	}
	hosted.RequestFiles(r.X+r.W/2, r.Y+r.H/2)
	m.viewer.picked = time.Now()
}

// notePress records, before the press changes anything, whether a finger
// pressed in text: a field, the composer, an editable file or a terminal.
// A tap that navigates must not summon the keyboard for whatever text the
// new screen focuses, so the check uses the layout the person saw.
func (m *App) notePress(msg tea.Msg) {
	press, ok := msg.(tea.MouseClickMsg)
	if !ok || press.Button != tea.MouseLeft || m.viewer.hosted == nil || !m.viewer.touch {
		return
	}
	m.viewer.onBar = m.barAt(press.X, press.Y)
	m.viewer.keyboard.Press(m.textAt(press.X, press.Y))
}

// barAt reports a bar over the screen that takes presses but no focus: the
// commands of selected text, or a notice. A tap on it is no tap beside the
// text, so the keyboard stays as it is.
func (m *App) barAt(x, y int) bool {
	if m.windowManager == nil {
		return false
	}
	fw := m.windowManager.WindowAt(x, y)
	return fw != nil && !fw.Focusable()
}

// textAt reports whether the screen cell takes typed text in the surface
// that receives presses there: the focused popup or the shell.
func (m *App) textAt(x, y int) bool {
	if m.drawerOpen() {
		return false
	}
	host, x, y := m.hostAt(x, y)
	return host.TextAt(x, y)
}

// syncSoftKeyboard runs after every message on a touch viewer and applies
// the shared keyboard policy (hostterm.KeyboardPolicy) to this shell.
func (m *App) syncSoftKeyboard(msg tea.Msg) {
	hosted := m.viewer.hosted
	if hosted == nil || !m.viewer.touch {
		return
	}
	popup := ""
	if fw := m.focusedPopup(); fw != nil {
		popup = fw.ID
	}
	opened := popup != m.viewer.popup
	m.viewer.popup = popup
	release, tapped := msg.(tea.MouseReleaseMsg)
	tapped = tapped && release.Button == tea.MouseLeft && !m.viewer.onBar
	if tapped {
		m.adoptPick(release.X, release.Y)
	}
	nb := m.activeNotebook()
	editing := nb != nil && nb.Mode() == "edit"
	typing := opened && typingPopup(popup) || editing && !m.viewer.editing
	m.viewer.editing = editing
	if mode, send := m.viewer.keyboard.Next(m.softKeyboardMode(), tapped, typing); send {
		hosted.ShowKeyboard(mode)
		m.syncCaret()
	}
}

// typingPopup names popups that exist to take typed text. Opening one asks
// for the keyboard at once; every other popup waits for a tap in a field.
func typingPopup(id string) bool {
	switch id {
	case string(ui.OverlayCommandPalette), "find-replace", "find-in-files", "replace-in-files",
		"text-prompt", string(ui.OverlaySettingsPrompt):
		return true
	}
	return false
}

// setViewerKeyboard records the viewer's own report. The phone chrome gives
// its dock rows to the content while the keyboard is up, as native apps do.
func (m *App) setViewerKeyboard(shown bool) {
	if !m.viewer.keyboard.SetShown(shown) {
		return
	}
	if m.rootHost != nil {
		m.rootHost.MarkLayout()
	}
	m.syncCaret()
}

// syncCaret shows or hides every caret after the keyboard changed.
func (m *App) syncCaret() {
	if m.rootHost != nil {
		m.rootHost.SetCaretHidden(m.caretHidden())
	}
	if m.windowManager != nil {
		for _, fw := range m.windowManager.Windows() {
			fw.MarkContentDirty() // its caret follows the keyboard
		}
	}
	m.presentPhoneSheets()
	m.forceFrame()
}

// softKeyboardModes are the viewer's names for the keyboards.
var softKeyboardModes = [...]byte{ui.KeyboardProse: termstream.KeyboardText, ui.KeyboardCode: termstream.KeyboardKeys, ui.KeyboardNumber: termstream.KeyboardNumber}

// softKeyboardMode is the keyboard the focus needs, or none.
func (m *App) softKeyboardMode() byte {
	if !m.softKeyboardWanted() {
		return termstream.KeyboardHidden
	}
	if fw := m.focusedPopup(); fw != nil {
		if ui.IsTerminalOverlay(ui.OverlayID(fw.ID)) {
			return termstream.KeyboardKeys
		}
		if content, ok := fw.Content.(interface{ Host() *ui.Host }); ok {
			return softKeyboardModes[content.Host().FocusKeyboard()]
		}
		return termstream.KeyboardText
	}
	if m.termDockOwnsKeys() || m.focusTarget() == FocusEditor {
		return termstream.KeyboardKeys
	}
	return softKeyboardModes[m.rootHost.FocusKeyboard()]
}

// softKeyboardWanted reports whether the focus is on something that takes
// typed text: an editable file, the composer, a terminal or a text field.
func (m *App) softKeyboardWanted() bool {
	if m.drawerOpen() {
		return false
	}
	if fw := m.focusedPopup(); fw != nil {
		if content, ok := fw.Content.(interface{ Host() *ui.Host }); ok && content.Host().FocusAcceptsText() {
			return true
		}
		switch fw.ID {
		case string(ui.OverlayCommandPalette), "find-replace", "find-in-files", "replace-in-files",
			"text-prompt", "agent-prompt", "composer", string(ui.OverlaySettingsPrompt):
			return true
		}
		return ui.IsTerminalOverlay(ui.OverlayID(fw.ID))
	}
	if m.termDockOwnsKeys() {
		return true
	}
	switch m.focusTarget() {
	case FocusEditor:
		if m.markdownPreviewOwnsKeys() {
			return false // a rendered document takes no text
		}
		if nb := m.activeNotebook(); nb != nil {
			return m.rootHost.FocusAcceptsText() // an open cell, or an answer to the kernel
		}
		if tab := m.EditorState.Tabs[m.EditorState.ActiveView]; tab != nil && tab.Editor != nil {
			return !tab.Editor.ReadOnly()
		}
	case FocusInput:
		if m.sessionDeckFocused() {
			return m.activeSessionDeck().deckHost.FocusAcceptsText()
		}
		if m.activeAgentTabID() != "" && m.activeSettingsPage() == nil {
			return true
		}
	}
	return m.rootHost != nil && m.rootHost.FocusAcceptsText()
}
