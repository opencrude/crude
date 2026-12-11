package viewmodel

import (
	tea "charm.land/bubbletea/v2"

	settingsui "crude/tui/screens/settingspages"
	"crude/tui/ui"
)

func (m *App) languageToolMenuAt(host *ui.Host, x, y int) *ui.ContextMenuState {
	if host == nil {
		return nil
	}
	body := m.settingsControlOwner(host, host.HitTest(x, y))
	if body == nil {
		return nil
	}
	if msg, found := body.LanguageToolAt(host, x, y); found {
		return m.languageToolActions(body, msg)
	}
	return nil
}

func (m *App) openLanguageToolActions(msg settingsui.LanguageToolActionsMsg) tea.Cmd {
	body := m.settingsOwner(msg.Target)
	if body == nil {
		return nil
	}
	host := m.hostFor(body.ID())
	local, ok := host.ScreenRect(body.ID())
	rect, mounted := body.LanguageToolsTableBounds(host)
	if msg.ToolID == "" {
		rect, mounted = body.LanguageWorkspaceActionsBounds(host)
	}
	screen, visible := m.screenRectOf(body.ID())
	if !ok || !mounted || !visible {
		return nil
	}
	return m.openContextMenuState(tea.Mouse{X: screen.X - local.X + rect.X + 1, Y: screen.Y - local.Y + rect.Y + 1}, m.languageToolActions(body, msg))
}

func (m *App) languageToolActions(body *settingsui.WorkspaceSettingsSurface, msg settingsui.LanguageToolActionsMsg) *ui.ContextMenuState {
	return body.LanguageToolActions(msg, func(result ui.EventResult) {
		if m.settingsOwner(msg.Target) != body {
			return
		}
		m.markSettingsChanged(body)
		if result.Cmd != nil {
			m.settings.surfaceCommands = append(m.settings.surfaceCommands, result.Cmd)
		}
	})
}
