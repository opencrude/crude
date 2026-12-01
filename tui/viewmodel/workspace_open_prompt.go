package viewmodel

import (
	"encoding/json"
	"path/filepath"

	tea "charm.land/bubbletea/v2"

	"crude/core/shellport"
	"crude/tui/ui"
	"crude/tui/wm"
	"crude/types/setting"
	"crude/workspace"
)

// A remembered confirmation binds a preview and its preference to the asking shell.
type preferencePrompt struct {
	owner          shellport.Workspace
	generation     uint64
	root, resumeID string
	preference     string
	approve        func() tea.Cmd
	option         *ui.ToggleButton
	saving         bool
}

const preferenceOption = 2

// confirmationPreferenceMsg joins the preference commit to its exact
// origin dialog. No attach starts until the preference result is observed.
type confirmationPreferenceMsg struct {
	prompt *preferencePrompt
	result workspace.PreferencesSaveResult
}

func (m *App) requestWorkspaceOpen(root, resumeID string) tea.Cmd {
	if root == "" || m.asyncIOStopped.Load() || m.workspaceAttachPending || m.preferencePrompt != nil {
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

func (m *App) openPreferencePrompt(p *preferencePrompt, title, question, detail, verb string) tea.Cmd {
	if m.preferencePrompt != nil || m.overlayHost == nil || m.windowManager == nil || m.asyncIOStopped.Load() {
		return nil
	}
	for _, entry := range m.overlayHost.All() {
		if entry.Policy.Modal {
			return nil
		}
	}
	p.owner, p.generation = m.ws, m.workspaceSwitchGen.Load()
	p.option = ui.NewToggleButton(ui.ConfirmButtonID(preferenceOption), "Do not ask again", "confirmation.remember", nil)
	p.option.SetCheckboxChrome(true)
	p.option.SetSwitchChrome(true)
	frame := ui.BuildConfirmFrame(m.Theme, ui.ConfirmFrameSpec{Title: title, Question: question, Detail: detail, Severity: ui.ConfirmPromptQuestion, Width: min(72, max(36, m.width-4)), FocusedIndex: 1, Option: p.option, Buttons: []ui.ConfirmButtonSpec{{Label: verb, ActionID: ui.ConfirmActionYes}, {Label: "Cancel", ActionID: ui.ConfirmActionCancel}}})
	w, h := frame.Measure(m.width, m.height)
	w, h = min(w, max(1, m.width)), min(h, max(1, m.height))
	fw := wm.NewFloatingWindow(string(ui.OverlayPreferenceConfirm), "", frame, w, h,
		wm.WithMovable(true), wm.WithResizable(false), wm.WithClosable(false), wm.WithModal(true), wm.WithFocusable(true), wm.WithClickOutside(wm.ClickOutsideIgnore))
	wm.CenterOnScreen(fw, m.width, m.height)
	m.rootHost.CancelPointerCapture()
	m.preferencePrompt = p
	policy := ui.ModalDialogPolicy()
	policy.Movable = true
	m.overlayHost.Open(ui.OverlayPreferenceConfirm, fw, policy, func() {
		if m.preferencePrompt == p {
			m.preferencePrompt = nil
		}
	})
	m.forceFrame()
	return nil
}

func (m *App) currentPreferencePrompt(p *preferencePrompt) bool {
	top := m.overlayHost.Top()
	return p != nil && m.preferencePrompt == p && p.owner == m.ws && p.generation == m.workspaceSwitchGen.Load() &&
		top != nil && top.ID == ui.OverlayPreferenceConfirm && !m.asyncIOStopped.Load()
}

func (m *App) resolvePreferencePrompt(approve bool) tea.Cmd {
	p := m.preferencePrompt
	if p == nil || p.saving {
		return nil
	}
	if !m.currentPreferencePrompt(p) {
		if p.owner != m.ws || p.generation != m.workspaceSwitchGen.Load() {
			m.overlayHost.Close(ui.OverlayPreferenceConfirm)
		}
		return nil
	}
	if !approve {
		m.overlayHost.Close(ui.OverlayPreferenceConfirm)
		return nil
	}
	if p.option.Checked() {
		p.saving = true
		run := p.owner.PreparePreferencesSave(setting.ScopeApplication, []setting.Edit{{
			Path: []string{"ui", p.preference}, After: json.RawMessage("true"),
		}})
		return func() tea.Msg { return confirmationPreferenceMsg{prompt: p, result: run()} }
	}
	return m.finishPreferencePrompt(p)
}

func (m *App) finishPreferencePrompt(p *preferencePrompt) tea.Cmd {
	m.overlayHost.Close(ui.OverlayPreferenceConfirm)
	return p.approve()
}

func (m *App) applyConfirmationPreference(msg confirmationPreferenceMsg) tea.Cmd {
	p := msg.prompt
	if p == nil || m.preferencePrompt != p || p.owner != m.ws || p.generation != m.workspaceSwitchGen.Load() || !p.saving {
		return nil
	}
	p.saving = false
	if msg.result.Err != nil {
		p.option.SetChecked(false)
		m.showOperationFailure("Could not save the confirmation preference", msg.result.Err.Error())
		return nil
	}
	p.owner.ApplyPreferencesSave(msg.result)
	if !m.currentPreferencePrompt(p) {
		m.overlayHost.Close(ui.OverlayPreferenceConfirm)
		return nil // another modal took focus while the preference was saved
	}
	return m.finishPreferencePrompt(p)
}

func (m *App) togglePreferenceOption() {
	p := m.preferencePrompt
	if !m.currentPreferencePrompt(p) || p.saving {
		return
	}
	p.option.SetChecked(!p.option.Checked())
	if fw := m.overlayHost.Window(ui.OverlayPreferenceConfirm); fw != nil {
		fw.MarkContentDirty()
	}
	m.forceFrame()
}

func (m *App) handlePreferencePromptInput(msg tea.Msg) (bool, tea.Cmd) {
	if m.preferencePrompt == nil {
		return false, nil
	}
	fw := m.overlayHost.Window(ui.OverlayPreferenceConfirm)
	if fw == nil {
		m.preferencePrompt = nil
		return false, nil
	}
	if top := m.overlayHost.Top(); top == nil || top.Window != fw {
		return false, nil // a later owner-correlated modal owns its own input
	}
	// This route precedes ordinary update dispatch, so deliberate input must
	// invalidate the presentation gate here as well as mutating the dialog.
	switch msg.(type) {
	case tea.KeyPressMsg, tea.MouseClickMsg:
		m.forceFrame()
	}
	switch event := msg.(type) {
	case tea.KeyPressMsg:
		if m.preferencePrompt.saving {
			return true, nil
		}
		cw, ok := fw.Content.(*ui.ComponentWidget)
		if !ok {
			return true, m.resolvePreferencePrompt(false)
		}
		switch event.Code {
		case tea.KeyEsc:
			return true, m.resolvePreferencePrompt(false)
		case tea.KeyEnter, tea.KeySpace:
			focused := ui.ConfirmButtonIndexFromID(cw.Host().Focused())
			if focused == preferenceOption {
				m.togglePreferenceOption()
				return true, nil
			}
			if event.Code == tea.KeyEnter {
				return true, m.resolvePreferencePrompt(focused == 0)
			}
		case tea.KeyLeft:
			ui.MoveConfirmFocus(cw, -1, preferenceOption)
		case tea.KeyRight:
			ui.MoveConfirmFocus(cw, 1, preferenceOption)
		case tea.KeyUp:
			ui.MoveConfirmFocus(cw, -1, preferenceOption+1)
		case tea.KeyDown, tea.KeyTab:
			delta := 1
			if event.Code == tea.KeyTab && event.Mod.Contains(tea.ModShift) {
				delta = -1
			}
			ui.MoveConfirmFocus(cw, delta, preferenceOption+1)
		}
		m.forceFrame()
		return true, nil
	case tea.PasteMsg, tea.MouseWheelMsg:
		return true, nil
	case tea.MouseClickMsg:
		if event.Button != tea.MouseLeft {
			return true, nil
		}
	}
	return false, nil
}
