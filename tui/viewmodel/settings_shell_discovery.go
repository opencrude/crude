package viewmodel

import (
	"crude/types/setting"
)

// Opening Settings asks the existing connected topic to observe the host.
// The subscription owns asynchronous work and installation; opening a form
// does not perform I/O or launch discovery on the shell machine.
func (m *App) requestSettingsShellInventory() {
	if observer, ok := m.ws.(interface{ RequestSettingsShellDiscovery() }); ok {
		observer.RequestSettingsShellDiscovery()
	}
}

func (m *App) applySettingsShellInventory(effective setting.App) {
	for _, body := range m.settings.pages {
		changed := body.UpdateCompactionChecks(effective.CompactionChecks)
		if body.UpdateShellInventory(effective.TerminalShells, effective.AgentShells) || changed {
			m.markSettingsChanged(body)
		}
	}
}
