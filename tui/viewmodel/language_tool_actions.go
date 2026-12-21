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
	// Open below the control that asked: the row's first cell or the
	// "Actions for N" link. The menu stays over the page.
	rect.X, rect.Y = screen.X-local.X+rect.X, screen.Y-local.Y+rect.Y
	return m.openMenuFor(rect, menu)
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
