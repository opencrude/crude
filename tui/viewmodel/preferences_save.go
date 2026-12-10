package viewmodel

import (
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"

	"crude/core/shellport"
	settingsui "crude/tui/screens/settingspages"
	"crude/tui/ui"
	"crude/tui/wm"
	"crude/types/setting"
	"crude/types/usertext"
	"crude/workspace"
)

type preferencesSavedMsg struct {
	target     *settingsui.Model
	generation uint64
	owner      shellport.Workspace
	result     workspace.PreferencesSaveResult
	started    time.Time
}

// errSettingsSaveNotStarted releases a draft that began saving but whose
// write could not start, so the page never stays at "Saving…".
var errSettingsSaveNotStarted = usertext.InputError("The settings changed before Crude could save them. Review your changes, then select Save again.")

func (m *App) savePreferences(request settingsui.SaveMsg) tea.Cmd {
	body := (*settingsui.WorkspaceSettingsSurface)(nil)
	if m.ws != nil && m.overlayHost != nil {
		body = m.settingsSurface(m.overlayHost.Window(ui.OverlayWorkspaceSettings))
	}
	if body == nil || request.Target == nil || body.Model() != request.Target || !request.Target.Saving() {
		// Whatever froze this draft for a save, no write follows: release it.
		if request.Target != nil && request.Target.Saving() {
			request.Target.FinishSave(errSettingsSaveNotStarted)
		}
		m.shellLog("WARN", "CONFIG", "settings_save_not_started", "scope", string(request.Scope))
		return nil
	}
	owner, generation := m.ws, m.workspaces.switchGen.Load()
	m.shellLog("INFO", "CONFIG", "settings_save", "scope", string(request.Scope), "fields", editPaths(request.Edits))
	started := time.Now()
	m.settings.saveGeneration++
	run := owner.PreparePreferencesSave(request.Scope, request.Edits, m.settings.saveGeneration)
	return func() tea.Msg {
		return preferencesSavedMsg{target: request.Target, generation: generation, owner: owner, result: run(), started: started}
	}
}

// applyPreferencesSaveProgress shows what a running save waits for.
func (m *App) applyPreferencesSaveProgress(message shellport.PreferencesSaveProgressMsg) {
	if message.Owner != m.ws || message.SaveID != m.settings.saveGeneration || m.overlayHost == nil {
		return
	}
	window := m.overlayHost.Window(ui.OverlayWorkspaceSettings)
	if body := m.settingsSurface(window); body != nil && body.Model() != nil && body.Model().Saving() && body.Model().SaveProgress() != message.Text {
		body.Model().SetSaveProgress(message.Text)
		markPreferencesWindowChanged(window)
	}
}

func (m *App) applyPreferencesSaved(message preferencesSavedMsg) {
	elapsed := time.Since(message.started).Round(time.Millisecond)
	if message.result.Err != nil {
		m.shellLog("WARN", "CONFIG", "settings_save_failed", "scope", string(message.result.Scope), "elapsed", elapsed, "error", message.result.Err.Error())
	} else {
		m.shellLog("INFO", "CONFIG", "settings_saved", "scope", string(message.result.Scope), "elapsed", elapsed)
	}
	if message.owner != m.ws || message.generation != m.workspaces.switchGen.Load() || m.overlayHost == nil {
		return
	}
	window := m.overlayHost.Window(ui.OverlayWorkspaceSettings)
	body := m.settingsSurface(window)
	if body == nil || !body.FinishSave(message.target, message.result.Err) {
		return
	}
	defer markPreferencesWindowChanged(window)
	if message.result.Err != nil {
		if m.Feedback != nil {
			m.Feedback.NotifyFailure("Could not save the settings", message.result.Err)
		}
		return
	}
	m.ws.ApplyPreferencesSave(message.result)
	// Connected saves await the applied settings topic. Read that authority,
	// not the unsequenced receipt, which may precede a newer peer publication.
	effective := m.ws.LoadAppSettings()
	m.applyGitRepositoryMappings(effective.Git.Excluded)
	m.clearFramePreview()
	m.applyThemePreset(themePresetFromSettings(effective))
	m.applyEditorSettings(effective.Editor)
	m.applySuggestionSettings(effective.Prediction)
	m.applyTextDirectionSettings(effective)
	m.runDetachedAsyncCmd(m.applyTreeHiddenSetting())
	m.refreshAllSessionSettingsProjections()
	if m.Feedback != nil {
		label := "Application settings saved"
		if message.result.Scope == setting.ScopeWorkspace {
			label = "Workspace settings saved"
		}
		if message.result.RefreshErr != nil {
			label += ". This shell could not refresh its settings."
		}
		m.Feedback.NotifyInfo(label)
	}
	// Save keeps Settings open on the saved values; Close is the way out.
	application, effective, overrides := m.savedSettingsLayers(message.result)
	body.CancelRemoteAccess()
	body.SetModel(message.target.SavedModel(application, effective, overrides))
	m.bindRemoteSettings(body)
	m.continueOnboardingErrand(message.target, body)
}

// savedSettingsLayers uses the settings topic when it is available. If a
// confirmed write could not be observed yet, only the draft may use the
// committed response. Other shell projections stay on the settings topic.
func (m *App) savedSettingsLayers(result workspace.PreferencesSaveResult) (setting.App, setting.App, setting.WorkspaceOverrides) {
	application, effective, overrides := m.settingsLayers()
	if result.RefreshErr == nil {
		return application, effective, overrides
	}
	m.shellLog("WARN", "CONFIG", "settings_saved_refresh_failed", "scope", string(result.Scope), "error", result.RefreshErr.Error())
	if result.Scope == setting.ScopeApplication {
		return savedPreferenceLayer(result.AppSettings, application), effective, result.Overrides
	}
	return application, savedPreferenceLayer(result.Effective, effective), result.Overrides
}

func savedPreferenceLayer(saved, observed setting.App) setting.App {
	// Authored entities and runtime inventories have independent owners;
	// a public preference receipt omits accounts and secret-presence facts.
	saved.Accounts = observed.Accounts
	acquisition := saved.Capabilities.Acquisition
	saved.Capabilities = observed.Capabilities
	saved.Capabilities.Acquisition = acquisition
	saved.Entry = observed.Entry
	saved.CompactionChecks = observed.CompactionChecks
	saved.TerminalShells, saved.AgentShells = observed.TerminalShells, observed.AgentShells
	return saved
}

// editPaths names the changed settings, never their values.
func editPaths(edits []setting.Edit) string {
	paths := make([]string, 0, len(edits))
	for _, edit := range edits {
		paths = append(paths, strings.Join(edit.Path, "."))
	}
	return strings.Join(paths, ",")
}

// A changed settings footer needs both Host layout and its floating window's
// cached-surface invalidation. Root-shell paint alone cannot update this window.
func markPreferencesWindowChanged(window *wm.FloatingWindow) {
	if frame, ok := window.Content.(*ui.WindowFrameWidget); ok {
		frame.Host().MarkLayout()
	}
	window.MarkContentDirty()
}
