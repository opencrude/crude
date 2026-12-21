package settingspages

import (
	"encoding/json"

	"crude/tui/ui"
	"crude/types/setting"
)

const (
	fieldUpdatesMode            = "updates-mode"
	fieldLFSConfirm             = "lfs-track-confirm"
	fieldWorkspaceSwitchConfirm = "workspace-switch-confirm"
	fieldModelSwitchContext     = "model-switch-context"
	fieldAgentStopConfirm       = "agent-stop-confirm"
)

// General holds behavior that is not specific to one editor or tool.
// The form, field bindings and Save path remain the only owners of this draft.
func (m *Model) buildGeneralForm(uiSettings setting.UI, updates setting.Updates) *ui.FormModel {
	return formModel(
		ui.SeparatorFieldState("updates", "Updates"),
		m.updatesModeField(updates),
		ui.SeparatorFieldState("workspace-navigation", "Workspace"),
		m.workspaceSwitchField(uiSettings),
		ui.SeparatorFieldState("git", "Git"),
		m.lfsConfirmField(uiSettings),
		ui.SeparatorFieldState("model-switching", "Conversations"),
		m.modelSwitchContextField(uiSettings),
		m.agentStopField(uiSettings),
		ui.SeparatorFieldState("session-clear", "Delete agent"),
		m.applicationToggle("clear-keep-prompts", "Keep prompts", uiSettings.SessionClear.KeepPrompts, "Keep the agent’s prompts in the Prompts tab and composer history."),
		m.applicationToggle("clear-keep-memory", "Keep learning", uiSettings.SessionClear.KeepMemory, "Keep memories, episodes and search entries from the agent."),
		m.applicationToggle("clear-keep-board", "Keep Board log", uiSettings.SessionClear.KeepBoard, "Keep messages and reports that the agent and its subagents sent on the Board."),
		ui.SeparatorFieldState("attachments", "Attachments"),
		ui.SegmentedFieldState("attachment-open", "Open attachments in", []ui.FormOption{
			{ID: setting.AttachmentOpenSystem, Label: "System app"},
			{ID: setting.AttachmentOpenFileManager, Label: "File manager"},
			{ID: setting.AttachmentOpenCrude, Label: "Crude"},
		}, uiSettings.AttachmentOpenOrDefault(), "Crude uses terminal graphics when supported; otherwise a low-resolution preview."),
	)
}

func (m *Model) agentStopField(current setting.UI) *ui.FieldState {
	return m.applicationToggle(fieldAgentStopConfirm, "Confirm stopping agents", !current.SkipAgentStopConfirmation,
		"Ask before stopping a run with Esc or Stop current run.")
}

func (m *Model) applicationToggle(id, label string, value bool, description string) *ui.FieldState {
	if m.Scope() != setting.ScopeApplication {
		return &ui.FieldState{ID: id, Label: label, Type: ui.FieldText, ReadOnly: true, Value: ui.StringValue("Application only"), Description: "Change this in Application settings."}
	}
	return ui.BoolFieldState(id, label, value, description)
}

func (m *Model) lfsConfirmField(current setting.UI) *ui.FieldState {
	const label = "Confirm Git LFS tracking"
	if m.Scope() != setting.ScopeApplication {
		return &ui.FieldState{ID: fieldLFSConfirm, Label: label, Type: ui.FieldText, ReadOnly: true, Value: ui.StringValue("Application only"), Description: "Change this in Application settings."}
	}
	return ui.BoolFieldState(fieldLFSConfirm, label, !current.SkipLFSTrackConfirmation, "Ask before adding a file to Git LFS.")
}

func (m *Model) workspaceSwitchField(current setting.UI) *ui.FieldState {
	const label = "Confirm switches"
	if m.Scope() != setting.ScopeApplication {
		return &ui.FieldState{ID: fieldWorkspaceSwitchConfirm, Label: label, Type: ui.FieldText, ReadOnly: true,
			Value: ui.StringValue("Application only"), Description: "Change this in Application settings."}
	}
	return ui.BoolFieldState(fieldWorkspaceSwitchConfirm, label, !current.SkipWorkspaceSwitchConfirmation,
		"Ask before opening another workspace. Crude still checks for unsaved work.")
}

func (m *Model) modelSwitchContextField(current setting.UI) *ui.FieldState {
	const label = "Context when switching models"
	if m.Scope() != setting.ScopeApplication {
		return &ui.FieldState{ID: fieldModelSwitchContext, Label: label, Type: ui.FieldText, ReadOnly: true,
			Value: ui.StringValue("Application only"), Description: "Change this in Application settings."}
	}
	return ui.SegmentedFieldState(fieldModelSwitchContext, label, []ui.FormOption{
		{ID: string(setting.ModelSwitchAsk), Label: "Ask first"},
		{ID: string(setting.ModelSwitchCompact), Label: "Compact"},
		{ID: string(setting.ModelSwitchKeep), Label: "Keep context"},
	}, string(current.ModelSwitchContext.OrDefault()), "Choose what context to send after a model or connection change.")
}

func (m *Model) updatesModeField(current setting.Updates) *ui.FieldState {
	if m.Scope() != setting.ScopeApplication {
		return &ui.FieldState{
			ID: fieldUpdatesMode, Label: "Install updates", Type: ui.FieldText, ReadOnly: true,
			Value:       ui.StringValue("Application only"),
			Description: "Choose update policy in Application settings.",
		}
	}
	return ui.SegmentedFieldState(fieldUpdatesMode, "Install updates", []ui.FormOption{
		{ID: setting.UpdatesAutomatic, Label: "Automatically"},
		{ID: setting.UpdatesNotify, Label: "Ask first"},
		{ID: setting.UpdatesOff, Label: "Off"},
	}, current.ModeOrDefault(), "Installed releases only. Off stops automatic checks. Restart when you choose.")
}

// collectUpdates stores only a choice other than the default. A workspace can
// inspect where policy is managed, but never edits the application choice.
func (m *Model) collectUpdates(cfg *setting.Updates) {
	if m.Scope() != setting.ScopeApplication {
		*cfg = m.layerBase.Updates
		return
	}
	cfg.Mode = explicitChoice(m.value(catUI, fieldUpdatesMode), setting.UpdatesAutomatic)
}

// As with Trust and prediction rows, direct scope changes replace the mounted
// row and its baseline together. Normal scope switching first resolves drafts.
func (m *Model) syncUpdatesScope() {
	field := m.fieldAt(catUI, fieldUpdatesMode)
	if field == nil {
		return
	}
	*field = *m.updatesModeField(m.layerBase.Updates)
	if confirm := m.fieldAt(catUI, fieldWorkspaceSwitchConfirm); confirm != nil {
		*confirm = *m.workspaceSwitchField(m.layerBase.UI)
	}
	if lf := m.fieldAt(catUI, fieldLFSConfirm); lf != nil {
		*lf = *m.lfsConfirmField(m.layerBase.UI)
	}
	if field := m.fieldAt(catUI, fieldModelSwitchContext); field != nil {
		*field = *m.modelSwitchContextField(m.layerBase.UI)
	}
	if field := m.fieldAt(catUI, fieldAgentStopConfirm); field != nil {
		*field = *m.agentStopField(m.layerBase.UI)
	}
	if field := m.fieldAt(catAppearance, fieldUsageRing); field != nil {
		*field = *m.usageRingField(m.layerBase.UI)
	}
	for _, item := range []struct {
		id    string
		value bool
	}{
		{"clear-keep-prompts", m.layerBase.UI.SessionClear.KeepPrompts},
		{"clear-keep-memory", m.layerBase.UI.SessionClear.KeepMemory},
		{"clear-keep-board", m.layerBase.UI.SessionClear.KeepBoard},
	} {
		if row := m.fieldAt(catUI, item.id); row != nil {
			*row = *m.applicationToggle(item.id, row.Label, item.value, row.Description)
		}
	}
	var updates setting.Updates
	m.collectUpdates(&updates)
	m.collectedBase.Updates = updates
	var baseline setting.App
	if json.Unmarshal(m.preferencesBase, &baseline) == nil {
		baseline.Updates = updates
		baseline.UI.ModelSwitchContext = m.layerBase.UI.ModelSwitchContext
		baseline.UI.SkipAgentStopConfirmation = m.layerBase.UI.SkipAgentStopConfirmation
		baseline.UI.ShowUsageRing = m.layerBase.UI.ShowUsageRing
		baseline.UI.SkipLFSTrackConfirmation = m.layerBase.UI.SkipLFSTrackConfirmation
		baseline.UI.SkipWorkspaceSwitchConfirmation = m.layerBase.UI.SkipWorkspaceSwitchConfirmation
		m.preferencesBase, _ = json.Marshal(baseline)
	}
}
