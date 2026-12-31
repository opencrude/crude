package settingspages

import (
	"encoding/json"
	"slices"

	"crude/tui/ui"
	"crude/types/setting"
)

const (
	fieldUpdatesMode            = "updates-mode"
	fieldWorkspaceSwitchConfirm = "workspace-switch-confirm"
	fieldModelSwitchContext     = "model-switch-context"
	fieldAgentStopConfirm       = "agent-stop-confirm"
)

// General holds behavior that is not specific to one editor or tool.
// The form, field bindings and Save path remain the only owners of this draft.
func (m *Model) buildGeneralForm(uiSettings setting.UI, updates setting.Updates, sessions setting.History) *ui.FormModel {
	return formModel(slices.Concat([]*ui.FieldState{
		ui.SeparatorFieldState("updates", "Updates"),
		m.updatesModeField(updates),
		ui.SeparatorFieldState("workspace-navigation", "Workspace"),
		m.workspaceSwitchField(uiSettings),
		ui.SeparatorFieldState("model-switching", "Conversations"),
		m.modelSwitchContextField(uiSettings),
		m.agentStopField(uiSettings),
	}, m.otherSessionFields(sessions), []*ui.FieldState{
		ui.SeparatorFieldState("session-clear", "When you delete an agent"),
		m.applicationToggle("clear-keep-prompts", "Keep its prompts", uiSettings.SessionClear.KeepPrompts, "They stay in Prompts and in the history of the prompt field."),
		m.applicationToggle("clear-keep-memory", "Keep what it learned", uiSettings.SessionClear.KeepMemory, "Its memories stay for the other agents."),
		m.applicationToggle("clear-keep-board", "Keep its Board messages", uiSettings.SessionClear.KeepBoard, "What it and its sub-agents wrote on the Board."),
		ui.SeparatorFieldState("attachments", "Attachments"),
		ui.SegmentedFieldState("attachment-open", "Open attachments in", []ui.FormOption{
			{ID: setting.AttachmentOpenCrude, Label: "Crude"},
			{ID: setting.AttachmentOpenSystem, Label: "System app"},
			{ID: setting.AttachmentOpenFileManager, Label: "File manager"},
		}, uiSettings.AttachmentOpenOrDefault(), "Without pictures in your terminal, Crude shows a low-resolution preview."),
	})...)
}

func (m *Model) agentStopField(current setting.UI) *ui.FieldState {
	return m.applicationToggle(fieldAgentStopConfirm, "Ask before stopping", !current.SkipAgentStopConfirmation,
		"Ask when Esc or Stop would end the work of an agent.")
}

// applicationOnly stands in a workspace for a choice that only the application
// has. It is text, because there is nothing to change here.
func applicationOnly(id, label string) *ui.FieldState {
	return setElsewhere(id, label, "Application only", "Change this in Application settings.")
}

// setElsewhere is a row without a choice here: value names the scope that has it.
func setElsewhere(id, label, value, description string) *ui.FieldState {
	field := ui.ReadOnlyFieldState(id, label, value, description)
	field.Quiet = true
	return field
}

func (m *Model) applicationToggle(id, label string, value bool, description string) *ui.FieldState {
	if m.Scope() != setting.ScopeApplication {
		return applicationOnly(id, label)
	}
	return ui.BoolFieldState(id, label, value, description)
}

func (m *Model) workspaceSwitchField(current setting.UI) *ui.FieldState {
	const label = "Ask before switching"
	if m.Scope() != setting.ScopeApplication {
		return applicationOnly(fieldWorkspaceSwitchConfirm, label)
	}
	return ui.BoolFieldState(fieldWorkspaceSwitchConfirm, label, !current.SkipWorkspaceSwitchConfirmation,
		"Crude always asks about unsaved work.")
}

func (m *Model) modelSwitchContextField(current setting.UI) *ui.FieldState {
	const label = "When you change the model"
	if m.Scope() != setting.ScopeApplication {
		return applicationOnly(fieldModelSwitchContext, label)
	}
	return ui.SegmentedFieldState(fieldModelSwitchContext, label, []ui.FormOption{
		{ID: string(setting.ModelSwitchAsk), Label: "Ask first"},
		{ID: string(setting.ModelSwitchCompact), Label: "Send a summary"},
		{ID: string(setting.ModelSwitchKeep), Label: "Send the whole chat"},
	}, string(current.ModelSwitchContext.OrDefault()), "What the new model gets to read of the chat. A summary uses fewer tokens.")
}

func (m *Model) updatesModeField(current setting.Updates) *ui.FieldState {
	if m.Scope() != setting.ScopeApplication {
		return applicationOnly(fieldUpdatesMode, "Install updates")
	}
	return ui.SegmentedFieldState(fieldUpdatesMode, "Install updates", []ui.FormOption{
		{ID: setting.UpdatesAutomatic, Label: "Automatically"},
		{ID: setting.UpdatesNotify, Label: "Ask first"},
		{ID: setting.UpdatesOff, Label: "Off"},
	}, current.ModeOrDefault(), "You choose when to restart. Off stops the checks.")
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
	if lf := m.fieldAt(catGit, fieldLFSConfirm); lf != nil {
		*lf = *m.lfsConfirmField(m.layerBase.UI)
	}
	if field := m.fieldAt(catUI, fieldModelSwitchContext); field != nil {
		*field = *m.modelSwitchContextField(m.layerBase.UI)
	}
	if field := m.fieldAt(catUI, fieldAgentStopConfirm); field != nil {
		*field = *m.agentStopField(m.layerBase.UI)
	}
	if field := m.fieldAt(catAppearance, fieldAgentRail); field != nil {
		*field = *m.agentRailField(m.layerBase.UI)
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
	for _, fresh := range m.otherSessionFields(m.layerBase.History) {
		if row := m.fieldAt(catUI, fresh.ID); row != nil {
			*row = *fresh
		}
	}
	m.collectOtherSessions(&m.collectedBase.History)
	var updates setting.Updates
	m.collectUpdates(&updates)
	m.collectedBase.Updates = updates
	var baseline setting.App
	if json.Unmarshal(m.preferencesBase, &baseline) == nil {
		baseline.Updates = updates
		baseline.History = m.collectedBase.History
		baseline.UI.ModelSwitchContext = m.layerBase.UI.ModelSwitchContext
		baseline.UI.SkipAgentStopConfirmation = m.layerBase.UI.SkipAgentStopConfirmation
		baseline.UI.ShowUsageRing = m.layerBase.UI.ShowUsageRing
		baseline.UI.ShowAgentRail = m.layerBase.UI.ShowAgentRail
		baseline.UI.SkipLFSTrackConfirmation = m.layerBase.UI.SkipLFSTrackConfirmation
		baseline.UI.SkipWorkspaceSwitchConfirmation = m.layerBase.UI.SkipWorkspaceSwitchConfirmation
		m.preferencesBase, _ = json.Marshal(baseline)
	}
}
