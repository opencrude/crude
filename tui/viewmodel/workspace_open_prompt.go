package viewmodel

import (
	"path/filepath"

	tea "charm.land/bubbletea/v2"
)

func (m *App) requestWorkspaceOpen(root, resumeID string) tea.Cmd {
	return m.requestWorkspaceDestination(root, resumeID, nil)
}

func (m *App) requestWorkspaceDestination(root, resumeID string, target *workspaceResourceTarget) tea.Cmd {
	if root == "" || m.asyncIOStopped.Load() || m.workspaces.attachPending || m.settings.preferencePrompt != nil {
		return nil
	}
	if m.workspaceRootMatches(root) {
		if target != nil {
			return m.revealWorkspaceResources(target)
		}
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
	approve := func() tea.Cmd {
		if target != nil {
			return m.attachWorkspaceDestination(root, resumeID, target)
		}
		return m.openWorkspaceConfirmed(root, resumeID)
	}
	if m.ws.AppDefaults().UI.SkipWorkspaceSwitchConfirmation {
		return approve()
	}
	p := &preferencePrompt{root: root, resumeID: resumeID, preference: "skip_workspace_switch_confirmation", approve: approve}
	return m.openPreferencePrompt(p, "Switch workspace", "Open "+filepath.Base(root)+"?", root+"\nAgents and terminals keep running in the current workspace. Crude checks for unsaved files and saves composer drafts before switching.", "Open workspace")
}
