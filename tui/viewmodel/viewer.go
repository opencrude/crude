package viewmodel

import (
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

// phoneChrome reports a finger on a phone-width screen. Its shell has no
// margins, an adaptive header and a touch dock.
func (m *App) phoneChrome() bool {
	return m.viewer.touch && m.width > 0 && ui.CompactWidth(m.width)
}

// syncViewer reads the device of a viewer that changed it before this
// program started; later changes arrive as hostterm.ViewerMsg.
func (m *App) syncViewer() {
	if hosted := m.viewer.hosted; hosted != nil {
		m.setTouch(hosted.Touch())
	}
}

// setTouch switches press handling, hint rows and the phone chrome between
// a finger and a mouse.
func (m *App) setTouch(touch bool) {
	if m.viewer.touch == touch {
		return
	}
	m.viewer.touch = touch
	m.viewer.keyboard = false
	if m.rootHost != nil {
		m.rootHost.SetCoarsePointer(touch)
		m.rootHost.MarkLayout()
	}
	if m.windowManager != nil {
		for _, fw := range m.windowManager.Windows() {
			fw.MarkContentDirty()
		}
	}
	m.forceFrame()
}

// handleGesture gives a horizontal swipe its phone meaning: a swipe to the
// right opens the navigation drawer, a swipe to the left closes it.
func (m *App) handleGesture(name string) tea.Cmd {
	switch name {
	case termstream.GestureSwipeRight:
		if m.compactShell() && !m.drawerOpen() && m.focusedPopup() == nil {
			m.openNavigationDrawer()
		}
	case termstream.GestureSwipeLeft:
		if m.drawerOpen() {
			m.closeNavigationDrawer()
		}
	}
	return nil
}

// syncSoftKeyboard runs after every message on a touch viewer. It asks for
// the on-screen keyboard when the focus moves into text and puts it away
// when the focus leaves text. A tap into text asks again, so a keyboard the
// person closed comes back with the next tap in the field; a tap on the
// header or footer bars does not.
func (m *App) syncSoftKeyboard(msg tea.Msg) {
	hosted := m.viewer.hosted
	if hosted == nil || !m.viewer.touch {
		return
	}
	want := m.softKeyboardWanted()
	tapped := false
	if release, ok := msg.(tea.MouseReleaseMsg); ok && release.Button == tea.MouseLeft {
		top, bottom := m.shellTopRow(), m.height-m.chromeBottomRows()
		tapped = release.Y >= top && release.Y < bottom || m.focusedPopup() != nil
	}
	if want == m.viewer.keyboard && (!want || !tapped) {
		return
	}
	m.viewer.keyboard = want
	hosted.ShowKeyboard(want)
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
	if projection := m.activeSessionDeck(); projection != nil && projection.deckFocused {
		if panel := projection.deck.Active(); panel != nil && panel.ID == sessionSettingsPanelID {
			return projection.deckHost.FocusAcceptsText()
		}
	}
	switch m.focusTarget() {
	case FocusEditor:
		if m.markdownPreviewOwnsKeys() {
			return false // a rendered document takes no text
		}
		if tab := m.EditorState.Tabs[m.EditorState.ActiveView]; tab != nil && tab.Editor != nil {
			return !tab.Editor.ReadOnly()
		}
	case FocusInput:
		if m.activeAgentTabID() != "" && m.activeSettingsPage() == nil {
			return true
		}
	}
	return m.rootHost != nil && m.rootHost.FocusAcceptsText()
}
