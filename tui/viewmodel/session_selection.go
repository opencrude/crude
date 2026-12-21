package viewmodel

import (
	"context"
	"maps"

	tea "charm.land/bubbletea/v2"

	"crude/core/shellport"
	"crude/tui/ui"
	"crude/types/setting"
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

// rootChoiceKey keeps a selected role's root-only changes separate from
// the same profile when delegated, and from the built-in Main Agent.
func rootChoiceKey(owner *workspace.Session) string {
	if role := owner.Settings.Effective.SessionMainAgent; role != "" {
		return "root/" + role
	}
	return "default"
}

// editRootChoice applies just the explicit fields chosen in this session.
// A catalog or peer refresh cannot turn an inherited value into an override.
func (m *App) editRootChoice(owner *workspace.Session, edit func(*setting.Category), notice func(setting.Settings) string) tea.Cmd {
	runtime, generation := m.ws, m.workspaces.switchGen.Load()
	settings := owner.Settings.Effective
	before := setting.SessionPreferencesOf(settings)
	before.Overrides = owner.Settings.Overrides
	overrides := make(map[string]setting.Category, len(before.Overrides)+1)
	maps.Copy(overrides, before.Overrides)
	key := rootChoiceKey(owner)
	current := overrides[key]
	edit(&current)
	overrides[key] = current
	settings.SessionOverrides = overrides
	settings.SessionEdits = setting.Edits(before, setting.SessionPreferencesOf(settings))
	if len(settings.SessionEdits) == 0 {
		return nil
	}
	operation, err := runtime.PrepareSessionSettingsSave(owner.SessionID, settings)
	if err != nil {
		m.Feedback.NotifyFailure("Could not save the session settings", err)
		return nil
	}
	return m.clientIOCommand(context.Background(), func(context.Context) tea.Msg {
		result := operation.Run()
		label := ""
		if result.Err == nil && notice != nil {
			label = notice(result.Snapshot.Effective)
		}
		return selectedSessionSettingsResult{workspace: runtime, generation: generation, owner: owner, result: result, label: label}
	})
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
		m.Feedback.NotifyFailure("Could not save the session settings", result.result.Err)
		return
	}
	if !m.ws.ApplySessionSettingsResult(result.result) {
		return
	}
	// Never rebuild an open form on top of a draft. Its own addressed edits
	// remain relative to its original baseline.
	if m.sessions.projections == nil || !m.sessions.projections.items[result.owner].editingSettings() {
		m.refreshSessionSettingsProjection(result.owner)
	}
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
