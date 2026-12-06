package viewmodel

import (
	"crude/core/shellport"
	settingsui "crude/tui/screens/settingspages"
	"crude/tui/ui"
)

// Inventory requests use the same drained off-Update command lane as native
// remote administration. The exact retained Settings model owns its generations.
func (m *App) bindCodeToolsSettings(body *settingsui.WorkspaceSettingsSurface) {
	service, _ := m.ws.(shellport.CodeTools)
	if cmd := body.SetCodeTools(service); cmd != nil {
		m.settings.surfaceCommands = append(m.settings.surfaceCommands, cmd)
	}
}

func (m *App) cancelCodeToolsSettings() {
	if m.overlayHost != nil {
		if body := m.settingsSurface(m.overlayHost.Window(ui.OverlayWorkspaceSettings)); body != nil {
			body.CancelCodeTools()
		}
	}
}
