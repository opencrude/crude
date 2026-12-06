package viewmodel

import (
	"crude/core/shellport"
	"crude/tui/ui"
	"crude/workspace"
	"crude/workspace/promptrefs"
)

// ActivateSessionByAgent selects a view owner only in this shell. Resource
// creation, execution and persistence never consult this selection.
func (m *App) ActivateSessionByAgent(agentID string) {
	if m.ws == nil {
		return
	}
	if owner := m.ws.SessionForAgent(agentID); owner != nil {
		if owner != m.ActiveSession {
			if screen := m.sessionTextOverlay(); screen != nil && screen.RefID() == "session-info" {
				m.overlayHost.Close(ui.OverlayTextOverlay)
			}
		}
		if m.composer.referenceOverlay != nil && (owner != m.composer.referenceOverlay.session || agentID != m.composer.referenceOverlay.agentID) {
			m.overlayHost.Close(ui.OverlayTextOverlay)
		}
		if m.composer.attachmentOpen != nil && (owner != m.composer.attachmentOpen.session || agentID != m.composer.attachmentOpen.agentID) {
			m.composer.cancelAttachmentOpen()
		}
		m.ActiveSession = owner
		if owner.Settings != nil {
			m.sessions.modelName = owner.Settings.Effective.Model
			m.sessions.settings = owner.Settings.Effective
		}
	}
}

// RefStore returns the selected session’s attachment store, if any.
func (m *App) RefStore() promptrefs.SessionStore {
	if m.ActiveSession == nil {
		return nil
	}
	return m.ActiveSession.RefStore
}

func (m *App) ActiveSessionConnectionIssue() error {
	if m.ws == nil || m.ActiveSession == nil {
		return nil
	}
	return m.ws.SessionConnectionIssue(m.ActiveSession.SessionID)
}

type selectedSessionSettingsResult struct {
	workspace  shellport.Workspace
	generation uint64
	owner      *workspace.Session
	result     workspace.SessionSettingsResult
	label      string
}

func (m *App) applySelectedSessionSettings(result selectedSessionSettingsResult) {
	if result.workspace != m.ws || result.generation != m.workspaces.switchGen.Load() ||
		result.owner == nil || m.ws.SessionsByID()[result.owner.SessionID] != result.owner {
		return
	}
	if result.result.Err != nil {
		m.Feedback.NotifyFailure("Could not open the session", result.result.Err)
		return
	}
	if !m.ws.ApplySessionSettingsResult(result.result) {
		return
	}
	m.refreshSessionSettingsProjection(result.owner)
	if m.ActiveSession == result.owner {
		m.sessions.modelName = result.result.Snapshot.Effective.Model
		m.sessions.settings = result.result.Snapshot.Effective
	} else {
		// A completed save belongs to its captured session, not the tab that
		// happened to become active while the operation was in flight.
		return
	}
	label := result.label
	if label == "" {
		label = "Session settings saved"
	}
	m.Feedback.NotifyInfo(label)
}
