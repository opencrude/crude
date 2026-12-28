package viewmodel

import (
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"

	"crude/core/shellport"
	settingsui "crude/tui/screens/settingspages"
	"crude/types/setting"
	"crude/types/usertext"
	"crude/workspace"
)

type preferencesSavedMsg struct {
	target     *settingsui.Model
	generation uint64
	saveID     uint64
	owner      shellport.Workspace
	result     workspace.PreferencesSaveResult
	started    time.Time
}

// savePreferences starts one automatic save of a page. The page has already
// claimed it (PrepareSave); the result settles that exact page.
func (m *App) savePreferences(request settingsui.SaveMsg) tea.Cmd {
	if request.Target == nil || !request.Target.Saving() {
		return nil
	}
	if m.settingsOwner(request.Target) == nil {
		request.Target.FinishSave(usertext.InputError("The page is no longer open."))
		return nil
	}
	owner, generation := m.ws, m.workspaces.switchGen.Load()
	m.shellLog("INFO", "CONFIG", "settings_save", "scope", string(request.Scope), "fields", editPaths(request.Edits))
	started := time.Now()
	m.settings.saveGeneration++
	saveID := m.settings.saveGeneration
	if m.settings.saves == nil {
		m.settings.saves = make(map[uint64]*settingsui.Model)
	}
	m.settings.saves[saveID] = request.Target
	run := owner.PreparePreferencesSave(request.Scope, request.Edits, saveID)
	return func() tea.Msg {
		return preferencesSavedMsg{target: request.Target, generation: generation, owner: owner, result: run(), started: started, saveID: saveID}
	}
}

// applyPreferencesSaveProgress shows what a running save waits for.
func (m *App) applyPreferencesSaveProgress(message shellport.PreferencesSaveProgressMsg) {
	if message.Owner != m.ws {
		return
	}
	if body := m.settingsOwner(m.settings.saves[message.SaveID]); body != nil && body.Model().Saving() && body.Model().SaveProgress() != message.Text {
		body.Model().SetSaveProgress(message.Text)
		m.markSettingsChanged(body)
	}
}

// applyPreferencesSaved applies the exact save and settles its page without
// rebuilding it: focus, caret
// and scroll stay where the user left them. There is no success message;
// the values on screen are the saved values.
func (m *App) applyPreferencesSaved(message preferencesSavedMsg) tea.Cmd {
	elapsed := time.Since(message.started).Round(time.Millisecond)
	if message.result.Err != nil {
		m.shellLog("WARN", "CONFIG", "settings_save_failed", "scope", string(message.result.Scope), "elapsed", elapsed, "error", message.result.Err.Error())
	} else {
		m.shellLog("INFO", "CONFIG", "settings_saved", "scope", string(message.result.Scope), "elapsed", elapsed)
	}
	if message.owner != m.ws || message.generation != m.workspaces.switchGen.Load() ||
		m.settings.saves[message.saveID] != message.target || message.target == nil {
		return nil
	}
	delete(m.settings.saves, message.saveID)
	body := m.settingsOwner(message.target)
	if message.result.Err != nil {
		m.settings.scopeAfterWrite = ""
		delete(m.settings.closeAfterWrite, message.target)
		if m.Feedback != nil {
			m.Feedback.NotifyFailure("Could not save the settings", message.result.Err)
		}
		var again bool
		if body != nil {
			again, _ = body.SettleSave(message.target, message.result.Err)
			m.markSettingsChanged(body)
		}
		// A preview that could not be saved returns to the stored look.
		m.applySettingsPalette(m.ws.LoadAppSettings())
		if again {
			return m.startSettingsSave(message.target)
		}
		return nil
	}
	m.ws.ApplyPreferencesSave(message.result)
	m.syncHeaderUsage()
	// Connected saves await the applied settings topic. Read that authority,
	// not the unsequenced receipt, which may precede a newer peer publication.
	effective := m.ws.LoadAppSettings()
	m.applyGitRepositoryMappings(effective.Git.Excluded)
	m.applyEditorSettings(effective.Editor)
	m.applySuggestionSettings(effective.Prediction)
	m.applyReadingSettings(effective)
	m.runDetachedAsyncCmd(m.applyTreeHiddenSetting())
	m.refreshAllSessionSettingsProjections()
	if message.result.RefreshErr != nil && m.Feedback != nil {
		m.Feedback.NotifyInfo("Settings saved. This shell could not refresh its settings.")
	}
	var next tea.Cmd
	if body != nil {
		if again, ok := body.SettleSave(message.target, nil); ok {
			application, _, overrides := m.savedSettingsLayers(message.result)
			message.target.AcceptLayers(application, overrides)
			m.markSettingsChanged(body)
			if again {
				next = m.startSettingsSave(message.target)
			}
			// A saved language change reaches the project plan a moment
			// later; This project follows it without a manual Refresh.
			next = tea.Batch(next, body.RefreshProjectAfterSave())
		}
	}
	m.applySettingsPalette(effective)
	m.refreshCleanSettings(body)
	m.continueOnboardingErrand(message.target, body)
	if scope := m.settings.scopeAfterWrite; scope != "" && len(m.settings.saves) == 0 {
		m.changeSettingsScope(scope, true)
	}
	if m.settings.closeAfterWrite[message.target] && !message.target.Saving() {
		m.closeSettingsPage(message.target)
	}
	return next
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
