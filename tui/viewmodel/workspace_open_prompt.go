package viewmodel

import (
	"path/filepath"

	tea "charm.land/bubbletea/v2"
)

func (m *App) requestWorkspaceOpen(root, resumeID string) tea.Cmd {
	if root == "" || m.asyncIOStopped.Load() || m.workspaces.attachPending || m.settings.preferencePrompt != nil {
		return nil
	}
	if m.workspaceRootMatches(root) {
		if resumeID == "" && m.fileOnly() {
			return m.openEntryFolder()
		}
		if resumeID != "" {
			return m.remoteSessionCommand(resumeID)
		}
		return nil
	}
	if m.overlayHost == nil || m.windowManager == nil {
		return nil
	}
	for _, entry := range m.overlayHost.All() {
		if entry.Policy.Modal {
			return nil
		}
	}
	if m.ws.AppDefaults().UI.SkipWorkspaceSwitchConfirmation {
		return m.openWorkspaceConfirmed(root, resumeID)
	}
	p := &preferencePrompt{root: root, resumeID: resumeID, preference: "skip_workspace_switch_confirmation", approve: func() tea.Cmd { return m.openWorkspaceConfirmed(root, resumeID) }}
	return m.openPreferencePrompt(p, "Switch workspace", "Open "+filepath.Base(root)+"?", root+"\nAgents and terminals keep running in the current workspace. Crude checks for unsaved files and saves composer drafts before switching.", "Open workspace")
}
