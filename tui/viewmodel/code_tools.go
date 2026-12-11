package viewmodel

import (
	"crude/core/shellport"
	settingsui "crude/tui/screens/settingspages"
)

// Inventory requests use the same drained off-Update command lane as native
// remote administration. The exact retained Settings model owns its generations.
func (m *App) bindCodeToolsSettings(body *settingsui.WorkspaceSettingsSurface) {
	if manager := m.ws.LSPMgr(); manager != nil {
		target := body.Model()
		target.Update(settingsui.LanguageServerHealthMsg{Target: target, Servers: manager.ServerHealthSnapshots(), Root: m.ws.RootPath()})
	}
	service, _ := m.ws.(shellport.CodeTools)
	if cmd := body.SetCodeTools(service); cmd != nil {
		m.settings.surfaceCommands = append(m.settings.surfaceCommands, cmd)
	}
}
