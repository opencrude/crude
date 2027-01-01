package viewmodel

import (
	"context"
	"time"

	tea "charm.land/bubbletea/v2"

	"crude/core/shellport"
	settingsui "crude/tui/screens/settingspages"
	"crude/tui/ui"
	"crude/types/setting"
	"crude/types/usertext"
	"crude/workspace"
)

const aiSetupReminderOverlay = ui.OverlayAISetup

type onboardingState struct {
	sequence   uint64
	loaded     bool
	shown      bool // shell lifetime, deliberately not reset on workspace switches
	settings   setting.App
	owner      shellport.Workspace
	generation uint64
	prompt     *aiSetupReminder
	setupModel *settingsui.Model
	setupGen   uint64
	// errandModel is the Settings model of a setup route that has reached
	// Main Agent. Its first successful save with a Main Agent model moves the
	// route on to Errand's model.
	errandModel *settingsui.Model
	errandGen   uint64
	checking    bool
	trust       workspaceTrustState
}

type aiSetupReminder struct {
	owner      shellport.Workspace
	generation uint64
	busy       bool
	err        string
}

type onboardingLoadedMsg struct {
	owner      shellport.Workspace
	generation uint64
	sequence   uint64
	settings   setting.App
	err        error
	explicit   bool
	verified   bool
}

type onboardingSavedMsg struct {
	prompt *aiSetupReminder
	result workspace.PreferencesSaveResult
}

// onboardingCmd reads committed application choices, not a Settings draft.
// Connected shells refresh their redacted replica off the Update goroutine.
func (m *App) onboardingCmd() tea.Cmd {
	if m.ws == nil || m.onboarding.shown {
		return nil
	}
	m.onboarding.sequence++
	m.onboarding.loaded = false
	owner, generation, sequence := m.ws, m.workspaces.switchGen.Load(), m.onboarding.sequence
	return func() tea.Msg {
		var settings setting.App
		var err error
		if reader, ok := owner.(interface {
			RefreshOnboarding(context.Context) (setting.App, error)
		}); ok {
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			settings, err = reader.RefreshOnboarding(ctx)
		} else {
			settings = owner.AppDefaults()
		}
		return onboardingLoadedMsg{owner: owner, generation: generation, sequence: sequence, settings: settings, err: err}
	}
}

func (m *App) handleOnboardingMessage(msg tea.Msg) (bool, tea.Cmd) {
	switch msg := msg.(type) {
	case onboardingLoadedMsg:
		if msg.owner == m.ws && msg.generation == m.workspaces.switchGen.Load() && msg.sequence == m.onboarding.sequence {
			m.onboarding.checking = false
			m.onboarding.settings, m.onboarding.loaded = msg.settings, msg.err == nil
			m.onboarding.owner, m.onboarding.generation = msg.owner, msg.generation
			if msg.err != nil && m.Feedback != nil {
				m.Feedback.NotifyFailure("Could not read the AI setup", msg.err)
			}
			if msg.err == nil {
				if installer, ok := m.ws.(interface{ ApplyOnboarding(setting.App) }); ok {
					installer.ApplyOnboarding(msg.settings)
				}
				if msg.explicit {
					main := msg.settings.Agents.Categories["default"]
					if _, exists := msg.settings.Accounts[main.AccountID]; exists && main.Model != "" {
						m.Feedback.NotifyInfo("AI setup is configured.")
						return true, nil
					}
					return true, m.showAISetup(msg.settings)
				}
				if msg.verified {
					m.maybeShowAISetupReminder()
				}
			}
		}
		return true, nil
	case onboardingSavedMsg:
		prompt := msg.prompt
		if prompt == nil || prompt != m.onboarding.prompt || prompt.owner != m.ws || prompt.generation != m.workspaces.switchGen.Load() {
			return true, nil
		}
		prompt.busy = false
		if msg.result.Err != nil {
			m.shellLog("WARN", "CONFIG", "onboarding_save_failed", "error", msg.result.Err.Error())
			prompt.err = usertext.Failure("Could not save this choice", msg.result.Err)
			m.refreshAISetupReminder()
			return true, nil
		}
		m.ws.ApplyPreferencesSave(msg.result)
		m.overlayHost.Close(aiSetupReminderOverlay)
		return true, nil
	case TickMsg:
		if m.canShowAISetupReminder() && !m.onboarding.checking {
			if reader, ok := m.ws.(interface {
				RefreshOnboarding(context.Context) (setting.App, error)
			}); ok {
				m.onboarding.checking = true
				m.onboarding.sequence++
				owner, generation, sequence := m.ws, m.workspaces.switchGen.Load(), m.onboarding.sequence
				return false, func() tea.Msg {
					ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
					defer cancel()
					settings, err := reader.RefreshOnboarding(ctx)
					return onboardingLoadedMsg{owner: owner, generation: generation, sequence: sequence, settings: settings, err: err, verified: true}
				}
			}
		}
		m.maybeShowAISetupReminder()
	case tea.KeyPressMsg:
		if !m.aiSetupReminderOnTop() {
			break
		}
		return m.confirmModalInput(aiSetupReminderOverlay, msg, m.onboarding.prompt.busy, m.activateAISetupReminder)
	}
	return false, nil
}

func (m *App) aiSetupReminderOnTop() bool {
	if m.onboarding.prompt == nil || m.overlayHost == nil {
		return false
	}
	top := m.overlayHost.Top()
	return top != nil && top.ID == aiSetupReminderOverlay
}

func (m *App) canShowAISetupReminder() bool {
	if m.activeSettingsPage() != nil || m.activeSettingsDeck() != nil {
		return false
	}
	state := &m.onboarding
	if !state.loaded || state.owner != m.ws || state.generation != m.workspaces.switchGen.Load() || state.shown || state.settings.Onboarding.AISetupReminderHidden || len(state.settings.Accounts) != 0 ||
		m.ws == nil || m.width <= 0 || m.height <= 0 || m.overlayHost == nil || len(m.overlayHost.All()) != 0 ||
		len(m.issues.pending) != 0 || m.sessions.lifecyclePending || m.workspaces.attachPending || m.ActiveSession != nil {
		return false
	}
	// A newer replica/account commit must also suppress an obsolete read.
	current := m.ws.AppDefaults()
	if current.Onboarding.AISetupReminderHidden || len(current.Accounts) != 0 {
		return false
	}
	return true
}

func (m *App) maybeShowAISetupReminder() {
	if !m.canShowAISetupReminder() || m.onboarding.checking {
		return
	}
	state := &m.onboarding
	state.shown = true
	prompt := &aiSetupReminder{owner: m.ws, generation: m.workspaces.switchGen.Load()}
	state.prompt = prompt
	m.openConfirmModal(aiSetupReminderOverlay, m.aiSetupReminderFrame(), m.activateAISetupReminder, func() {
		if state.prompt == prompt {
			state.prompt = nil
		}
	})
}

// aiSetupDetail asks for the two models that most Crude features use. Errand
// does background work for every session, so a fast, low-cost model there
// keeps that work quick and cheap.
// The whole text always shows; the frame grows instead of cutting it.
const aiSetupDetail = "Add an account, then select models for Main Agent and Errand.\n" +
	"Errand does the background work. A fast, low-cost model is a good choice for it. Without one, it uses the Main Agent model.\n" +
	"You can edit files without AI."

func (m *App) aiSetupReminderFrame() *ui.ComponentWidget {
	detail := aiSetupDetail
	if prompt := m.onboarding.prompt; prompt != nil {
		if prompt.busy {
			detail = "Saving your choice…"
		} else if prompt.err != "" {
			detail = prompt.err
		}
	}
	frame := ui.BuildConfirmFrame(m.Theme, ui.ConfirmFrameSpec{
		Title: "Set up AI", Question: "No AI account is configured.", Detail: detail,
		Severity: ui.ConfirmPromptInfo, Width: min(70, max(36, m.width-4)), FocusedIndex: 1,
		Buttons: []ui.ConfirmButtonSpec{
			{Label: "Do not show this again", ActionID: ui.ConfirmActionNo},
			{Label: "Add account", ActionID: ui.ConfirmActionYes},
		},
	})
	if m.onboarding.prompt != nil && m.onboarding.prompt.busy {
		disableConfirmButtons(frame)
	}
	return frame
}

func (m *App) refreshAISetupReminder() {
	m.refreshConfirmModal(aiSetupReminderOverlay, m.aiSetupReminderFrame())
}

func (m *App) activateAISetupReminder(choice int) tea.Cmd {
	prompt := m.onboarding.prompt
	if !m.aiSetupReminderOnTop() || prompt.busy || choice < 0 || choice > 1 || prompt.owner != m.ws || prompt.generation != m.workspaces.switchGen.Load() {
		return nil
	}
	if choice == 1 {
		m.overlayHost.Close(aiSetupReminderOverlay)
		return m.openAISetup()
	}
	if frame, ok := m.overlayHost.Window(aiSetupReminderOverlay).Content.(*ui.ComponentWidget); ok {
		ui.SetConfirmFocus(frame, choice)
	}
	prompt.busy, prompt.err = true, ""
	m.refreshAISetupReminder()
	run := m.ws.PreparePreferencesSave(setting.ScopeApplication, []setting.Edit{{
		Path: []string{"onboarding", "ai_setup_reminder_hidden"}, After: []byte("true"),
	}})
	return func() tea.Msg { return onboardingSavedMsg{prompt: prompt, result: run()} }
}

// openAISetup is an explicit action, so the hidden-reminder preference never
// blocks it. Do not replace a retained Settings window and discard its drafts.
func (m *App) openAISetup() tea.Cmd {
	if m.ws == nil || m.overlayHost == nil || m.windowManager == nil {
		return nil
	}
	m.onboarding.shown = true
	if reader, ok := m.ws.(interface {
		RefreshOnboarding(context.Context) (setting.App, error)
	}); ok {
		m.onboarding.sequence++
		owner, generation, sequence := m.ws, m.workspaces.switchGen.Load(), m.onboarding.sequence
		return func() tea.Msg {
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			settings, err := reader.RefreshOnboarding(ctx)
			return onboardingLoadedMsg{owner: owner, generation: generation, sequence: sequence, settings: settings, err: err, explicit: true}
		}
	}
	return m.showAISetup(m.ws.AppDefaults())
}

func (m *App) showAISetup(settings setting.App) tea.Cmd {
	if len(settings.Accounts) != 0 {
		cmd := m.openApplicationMainAgent()
		if body := m.settings.last; body != nil {
			m.onboarding.errandModel, m.onboarding.errandGen = body.Model(), m.workspaces.switchGen.Load()
		}
		return cmd
	}
	m.openApplicationAccounts()
	if body := m.settings.last; body != nil {
		m.onboarding.setupModel, m.onboarding.setupGen = body.Model(), m.workspaces.switchGen.Load()
	}
	return nil
}

// continueOnboardingAccount runs after ordinary account-result forwarding has
// installed the newly saved account in this exact Settings model.
func (m *App) continueOnboardingAccount(result settingsui.AccountChangeResultMsg) tea.Cmd {
	if result.Err != nil || result.Change.Before != nil || result.Change.After == nil ||
		result.Target == nil || result.Target != m.onboarding.setupModel || result.WorkspaceGeneration != m.onboarding.setupGen ||
		result.WorkspaceGeneration != m.workspaces.switchGen.Load() || m.overlayHost == nil {
		return nil
	}
	body := m.settingsOwner(result.Target)
	if body == nil {
		return nil
	}
	m.onboarding.setupModel = nil
	if m.activeSettingsPage() != body && m.activeSettingsDeck() != body {
		return nil
	}
	// First setup continues on the Agents page: Main Agent with the new
	// account. The Agents page already has the saved account roster.
	agents, _ := m.openSettingsAt(setting.ScopeApplication, settingsui.PageAgents, "")
	if agents == nil || agents.Unfinished() {
		return nil
	}
	if result.RefreshError != nil {
		// The receipt acknowledges the new account even if refreshing the
		// shell's account roster failed.
		agents.Model().AdoptAccounts(result.Settings.Accounts)
	}
	cmd := agents.ShowMainAgentForAccount(result.Change.ID)
	m.onboarding.errandModel, m.onboarding.errandGen = agents.Model(), result.WorkspaceGeneration
	m.markSettingsChanged(agents)
	return cmd
}

// continueOnboardingErrand runs after a setup route's Settings save has
// installed the saved model in body. Once Main Agent has a saved model, the
// route opens Errand's model, unless the user already chose one or Errand
// uses the ChatGPT account's background model. Opening the editor neither
// applies nor saves a role.
func (m *App) continueOnboardingErrand(saved *settingsui.Model, body *settingsui.WorkspaceSettingsSurface) {
	state := &m.onboarding
	if saved == nil || saved != state.errandModel || state.errandGen != m.workspaces.switchGen.Load() || body == nil {
		return
	}
	app := m.ws.LoadAppSettings()
	if app.Agents.Categories["default"].Model == "" {
		// Another page was saved first; keep waiting for the Main Agent model.
		state.errandModel = body.Model()
		return
	}
	state.errandModel = nil
	if !errandNeedsModel(app) {
		return
	}
	if m.activeSettingsPage() != body && m.activeSettingsDeck() != body {
		return
	}
	if next, _ := m.openSettingsAt(setting.ScopeApplication, settingsui.PageAgents, ""); next != nil && !next.Unfinished() {
		m.runDetachedAsyncCmd(next.ShowErrandSetup())
		m.markSettingsChanged(next)
	}
}

// errandNeedsModel reports whether first setup asks for Errand's model:
// Errand has no model of its own, and its account is not a ChatGPT account,
// which already has a background model for it.
func errandNeedsModel(app setting.App) bool {
	errand := app.Agents.Categories[setting.ErrandRoleID]
	if errand.Model != "" {
		return false
	}
	account := errand.AccountID
	if account == "" {
		account = app.Agents.Categories["default"].AccountID
	}
	return setting.CodexRoleModel(setting.ErrandRoleID, app.Accounts[account]) == ""
}
