package viewmodel

import (
	tea "charm.land/bubbletea/v2"

	settingsui "crude/tui/screens/settingspages"
	"crude/tui/ui"
	"crude/tui/wm"
)

func (m *App) languageToolMenuAt(win *wm.FloatingWindow, mouse tea.Mouse) *ui.ContextMenuState {
	body := m.settingsSurface(win)
	frame, ok := win.Content.(*ui.WindowFrameWidget)
	if body == nil || !ok {
		return nil
	}
	x, y := win.Position()
	if msg, found := body.LanguageToolAt(frame.Host(), mouse.X-x, mouse.Y-y); found {
		return m.languageToolActions(win, frame, body, msg)
	}
	return nil
}

func (m *App) openLanguageToolActions(msg settingsui.LanguageToolActionsMsg) tea.Cmd {
	if m.overlayHost == nil {
		return nil
	}
	win := m.overlayHost.Window(ui.OverlayWorkspaceSettings)
	body := m.settingsSurface(win)
	if body == nil {
		return nil
	}
	frame, ok := win.Content.(*ui.WindowFrameWidget)
	if !ok {
		return nil
	}
	rect, mounted := body.LanguageToolsTableBounds(frame.Host())
	if !mounted {
		return nil
	}
	x, y := win.Position()
	return m.openContextMenuState(tea.Mouse{X: x + rect.X + 1, Y: y + rect.Y + 1},
		m.languageToolActions(win, frame, body, msg))
}

func (m *App) languageToolActions(win *wm.FloatingWindow, frame *ui.WindowFrameWidget, body *settingsui.WorkspaceSettingsSurface, msg settingsui.LanguageToolActionsMsg) *ui.ContextMenuState {
	if m.overlayHost.Window(ui.OverlayWorkspaceSettings) != win {
		return nil
	}
	return body.LanguageToolActions(msg, func(result ui.EventResult) {
		frame.Host().MarkLayout()
		win.MarkContentDirty()
		if result.Cmd != nil {
			m.settings.surfaceCommands = append(m.settings.surfaceCommands, result.Cmd)
		}
	})
}
