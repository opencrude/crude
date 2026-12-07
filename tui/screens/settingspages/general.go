package settingspages

import (
	"encoding/json"

	"crude/tui/fileicons"
	"crude/tui/ui"
	"crude/types/setting"
)

const (
	fieldUpdatesMode            = "updates-mode"
	fieldLFSConfirm             = "lfs-track-confirm"
	fieldWorkspaceSwitchConfirm = "workspace-switch-confirm"
	fieldModelSwitchContext     = "model-switch-context"
)

// General combines application behavior and the existing interface preferences.
// The form, field bindings and Save path remain the only owners of this draft.
func (m *Model) buildGeneralForm(uiSettings setting.UI, updates setting.Updates) *ui.FormModel {
	return formModel(
		ui.SeparatorFieldState("updates", "Updates"),
		m.updatesModeField(updates),
		ui.SeparatorFieldState("workspace-chrome", "Layout"),
		ui.SegmentedFieldState("context-help", "Shortcut hints", []ui.FormOption{{ID: "compact", Label: "Compact"}, {ID: "expanded", Label: "Expanded"}, {ID: "off", Label: "Off"}}, defaultString(uiSettings.ContextHelp, "compact"), "Shortcuts for the focused area, shown at the top of the window. Full Help (F1) is always available."),
		ui.NumberFieldState("sidebar-width", "Sidebar width", uiSettings.SidebarWidth, "columns", "Width of the file and workspace navigation sidebar."),
		ui.SeparatorFieldState("workspace-navigation", "Workspace"),
		m.workspaceSwitchField(uiSettings),
		m.lfsConfirmField(uiSettings),
		ui.SeparatorFieldState("model-switching", "Conversations"),
		m.modelSwitchContextField(uiSettings),
		ui.SeparatorFieldState("session-clear", "Clear session"),
		m.sessionClearField("clear-keep-prompts", "Keep prompts", uiSettings.SessionClear.KeepPrompts, "Keep this session’s prompts in the Prompts tab and composer history."),
		m.sessionClearField("clear-keep-memory", "Keep learning", uiSettings.SessionClear.KeepMemory, "Keep memories, episodes and search entries from this session."),
		m.sessionClearField("clear-keep-board", "Keep Board log", uiSettings.SessionClear.KeepBoard, "Keep messages and reports sent by this session’s agents on the Board."),
		ui.SeparatorFieldState("attachments", "Attachments"),
		ui.SegmentedFieldState("attachment-open", "Open attachments in", []ui.FormOption{
			{ID: setting.AttachmentOpenSystem, Label: "System app"},
			{ID: setting.AttachmentOpenFileManager, Label: "File manager"},
			{ID: setting.AttachmentOpenCrude, Label: "Crude"},
		}, uiSettings.AttachmentOpenOrDefault(), "Crude uses terminal graphics when supported; otherwise a low-resolution preview."),
		ui.SeparatorFieldState("right-to-left-text", "Right-to-left text"),
		ui.SegmentedFieldState("right-to-left", "Arrange", []ui.FormOption{
			{ID: setting.RightToLeftAuto, Label: "Automatic"},
			{ID: setting.RightToLeftArrange, Label: "Join letters"},
			{ID: setting.RightToLeftUnjoined, Label: "Separate letters"},
			{ID: setting.RightToLeftTerminal, Label: "Terminal"},
		}, uiSettings.RightToLeftOrDefault(), "Crude puts right-to-left text in reading order. Automatic lets Konsole do this itself. Use Separate letters if your font shows boxes. Use Terminal only if your terminal puts this text in order itself."),
		ui.SegmentedFieldState("caret-movement", "Arrow keys", []ui.FormOption{
			{ID: setting.CaretMovementVisual, Label: "Move on screen"},
			{ID: setting.CaretMovementLogical, Label: "Follow text order"},
		}, uiSettings.CaretMovementOrDefault(), "In right-to-left text, Left and Right move the caret to the next cell on that side, or to the next character in the text."),
		ui.SeparatorFieldState("workspace-tree", "File tree"),
		ui.BoolFieldState("show-hidden", "Hidden files", uiSettings.ShowHiddenFilesOrDefault(), "Include dotfiles in the workspace tree."),
		ui.BoolFieldState("show-icons", "File icons", uiSettings.ShowIconsOrDefault(), "Show file-type icons beside names."),
		ui.BoolFieldState("nerd-font", "Nerd Font icons", fileicons.NerdFont(uiSettings.UseNerdFont), "Use extended icon glyphs. Turn on only if your terminal font is a Nerd Font."),
		ui.BoolFieldState("git-status", "Git status", uiSettings.ShowGitStatusOrDefault(), "Mark changed files in the tree."),
		ui.BoolFieldState("diagnostics", "Problems", uiSettings.ShowDiagnosticsOrDefault(), "Mark files that have language diagnostics."),
	)
}

func (m *Model) collectFileTree(cfg *setting.UI) {
	cfg.ShowHiddenFiles = m.fileTreeChoice("show-hidden", cfg.ShowHiddenFiles, cfg.ShowHiddenFilesOrDefault())
	cfg.ShowIcons = m.fileTreeChoice("show-icons", cfg.ShowIcons, cfg.ShowIconsOrDefault())
	cfg.UseNerdFont = m.fileTreeChoice("nerd-font", cfg.UseNerdFont, fileicons.NerdFont(cfg.UseNerdFont))
	cfg.ShowGitStatus = m.fileTreeChoice("git-status", cfg.ShowGitStatus, cfg.ShowGitStatusOrDefault())
	cfg.ShowDiagnostics = m.fileTreeChoice("diagnostics", cfg.ShowDiagnostics, cfg.ShowDiagnosticsOrDefault())
}

func (m *Model) fileTreeChoice(field string, stored *bool, initial bool) *bool {
	if value := m.value(catUI, field) == "on"; value != initial {
		return &value
	}
	return stored
}

func (m *Model) sessionClearField(id, label string, value bool, description string) *ui.FieldState {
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
	for _, item := range []struct {
		id    string
		value bool
	}{
		{"clear-keep-prompts", m.layerBase.UI.SessionClear.KeepPrompts},
		{"clear-keep-memory", m.layerBase.UI.SessionClear.KeepMemory},
		{"clear-keep-board", m.layerBase.UI.SessionClear.KeepBoard},
	} {
		if row := m.fieldAt(catUI, item.id); row != nil {
			*row = *m.sessionClearField(item.id, row.Label, item.value, row.Description)
		}
	}
	var updates setting.Updates
	m.collectUpdates(&updates)
	m.collectedBase.Updates = updates
	var baseline setting.App
	if json.Unmarshal(m.preferencesBase, &baseline) == nil {
		baseline.Updates = updates
		baseline.UI.ModelSwitchContext = m.layerBase.UI.ModelSwitchContext
		baseline.UI.SkipLFSTrackConfirmation = m.layerBase.UI.SkipLFSTrackConfirmation
		baseline.UI.SkipWorkspaceSwitchConfirmation = m.layerBase.UI.SkipWorkspaceSwitchConfirmation
		m.preferencesBase, _ = json.Marshal(baseline)
	}
}
