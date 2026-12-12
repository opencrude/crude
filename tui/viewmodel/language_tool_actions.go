package viewmodel

import (
	tea "charm.land/bubbletea/v2"

	settingsui "crude/tui/screens/settingspages"
	"crude/tui/ui"
)

func (m *App) settingsMenuAt(host *ui.Host, x, y int) *ui.ContextMenuState {
	if host == nil {
		return nil
	}
	body := m.settingsControlOwner(host, host.HitTest(x, y))
	if body == nil {
		return nil
	}
	if msg, found := body.RowAt(host, x, y); found {
		return body.RowMenu(msg, m.settingsMenuResult(body), m.clipboardCopyCommand)
	}
	return body.FieldMenu(host, x, y, m.openSettingsFieldHelp, m.settingsMenuResult(body))
}

func (m *App) openSettingsRowMenu(msg settingsui.RowMenuMsg) tea.Cmd {
	body := m.settingsOwner(msg.Target)
	if body == nil {
		return nil
	}
	host := m.hostFor(body.ID())
	rect, ok := body.RowAnchor(host, msg)
	if !ok {
		return nil
	}
	local, ok := host.ScreenRect(body.ID())
	screen, visible := m.screenRectOf(body.ID())
	if !ok || !visible {
		return nil
	}
	menu := body.RowMenu(msg, m.settingsMenuResult(body), m.clipboardCopyCommand)
	if menu == nil {
		return nil
	}
	return m.openContextMenuState(tea.Mouse{X: screen.X - local.X + rect.X + rect.W - 2, Y: screen.Y - local.Y + rect.Y}, menu)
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
	return body.LanguageToolActions(msg, m.settingsMenuResult(body))
}

func (m *App) settingsMenuResult(body *settingsui.WorkspaceSettingsSurface) func(ui.EventResult) {
	target := body.Model()
	return func(result ui.EventResult) {
		if m.settingsOwner(target) != body {
			return
		}
		m.markSettingsChanged(body)
		if a := result.Action; a != nil && a.ID == "ui.focus" {
			if id, ok := a.Payload.(ui.ComponentID); ok {
				host := m.hostFor(body.ID())
				if host != nil {
					host.MarkLayout()
					host.Layout()
					host.Focus(id)
				}
			}
		}
		if result.Cmd != nil {
			m.settings.surfaceCommands = append(m.settings.surfaceCommands, result.Cmd)
		}
	}
}
