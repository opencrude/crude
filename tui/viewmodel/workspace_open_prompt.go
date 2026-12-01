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

// This immutable preview owns only consent to navigate, never an attachment.
// The switch lifecycle starts after approval and rechecks all live work.
type workspaceOpenPrompt struct {
	owner          shellport.Workspace
	generation     uint64
	root, resumeID string
	option         *ui.ToggleButton
	saving         bool
}

const workspaceSwitchOption = 2

// workspaceSwitchPreferenceMsg joins the preference commit to its exact
// origin dialog. No attach starts until the preference result is observed.
type workspaceSwitchPreferenceMsg struct {
	prompt *workspaceOpenPrompt
	result workspace.PreferencesSaveResult
}

func (m *App) requestWorkspaceOpen(root, resumeID string) tea.Cmd {
	if root == "" || m.asyncIOStopped.Load() || m.workspaceAttachPending || m.workspaceOpenPrompt != nil {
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
	option := ui.NewToggleButton(ui.ConfirmButtonID(workspaceSwitchOption), "Do not ask again", "workspace.switch.remember", nil)
	option.SetCheckboxChrome(true)
	option.SetSwitchChrome(true)
	p := &workspaceOpenPrompt{owner: m.ws, generation: m.workspaceSwitchGen.Load(), root: root, resumeID: resumeID, option: option}
	frame := ui.BuildConfirmFrame(m.Theme, ui.ConfirmFrameSpec{
		Title: "Switch workspace", Question: "Open " + filepath.Base(root) + "?",
		Detail:   root + "\nAgents and terminals keep running in the current workspace. Crude checks for unsaved files and saves composer drafts before switching.",
		Severity: ui.ConfirmPromptQuestion, Width: min(72, max(36, m.width-4)), FocusedIndex: 1,
		Option:  option,
		Buttons: []ui.ConfirmButtonSpec{{Label: "Open workspace", ActionID: ui.ConfirmActionYes}, {Label: "Cancel", ActionID: ui.ConfirmActionCancel}},
	})
	w, h := frame.Measure(m.width, m.height)
	w, h = min(w, max(1, m.width)), min(h, max(1, m.height))
	fw := wm.NewFloatingWindow(string(ui.OverlayWorkspaceSwitch), "", frame, w, h,
		wm.WithMovable(true), wm.WithResizable(false), wm.WithClosable(false), wm.WithModal(true), wm.WithFocusable(true), wm.WithClickOutside(wm.ClickOutsideIgnore))
	wm.CenterOnScreen(fw, m.width, m.height)
	m.rootHost.CancelPointerCapture()
	m.workspaceOpenPrompt = p
	policy := ui.ModalDialogPolicy()
	policy.Movable = true
	m.overlayHost.Open(ui.OverlayWorkspaceSwitch, fw, policy, func() {
		if m.workspaceOpenPrompt == p {
			m.workspaceOpenPrompt = nil
		}
	})
	m.forceFrame()
	return nil
}

func (m *App) currentWorkspaceOpenPrompt(p *workspaceOpenPrompt) bool {
	top := m.overlayHost.Top()
	return p != nil && m.workspaceOpenPrompt == p && p.owner == m.ws && p.generation == m.workspaceSwitchGen.Load() &&
		top != nil && top.ID == ui.OverlayWorkspaceSwitch && !m.asyncIOStopped.Load()
}

func (m *App) resolveWorkspaceOpenPrompt(approve bool) tea.Cmd {
	p := m.workspaceOpenPrompt
	if p == nil || p.saving {
		return nil
	}
	if !m.currentWorkspaceOpenPrompt(p) {
		if p.owner != m.ws || p.generation != m.workspaceSwitchGen.Load() {
			m.overlayHost.Close(ui.OverlayWorkspaceSwitch)
		}
		return nil
	}
	if !approve {
		m.overlayHost.Close(ui.OverlayWorkspaceSwitch)
		return nil
	}
	if p.option.Checked() {
		p.saving = true
		run := p.owner.PreparePreferencesSave(setting.ScopeApplication, []setting.Edit{{
			Path: []string{"ui", "skip_workspace_switch_confirmation"}, After: json.RawMessage("true"),
		}})
		return func() tea.Msg { return workspaceSwitchPreferenceMsg{prompt: p, result: run()} }
	}
	return m.finishWorkspaceOpenPrompt(p)
}

func (m *App) finishWorkspaceOpenPrompt(p *workspaceOpenPrompt) tea.Cmd {
	m.overlayHost.Close(ui.OverlayWorkspaceSwitch)
	return m.openWorkspaceConfirmed(p.root, p.resumeID)
}

func (m *App) applyWorkspaceSwitchPreference(msg workspaceSwitchPreferenceMsg) tea.Cmd {
	p := msg.prompt
	if p == nil || m.workspaceOpenPrompt != p || p.owner != m.ws || p.generation != m.workspaceSwitchGen.Load() || !p.saving {
		return nil
	}
	p.saving = false
	if msg.result.Err != nil {
		p.option.SetChecked(false)
		m.showOperationFailure("Could not save the workspace switch preference", msg.result.Err.Error())
		return nil
	}
	p.owner.ApplyPreferencesSave(msg.result)
	if !m.currentWorkspaceOpenPrompt(p) {
		m.overlayHost.Close(ui.OverlayWorkspaceSwitch)
		return nil // another modal took focus while the preference was saved
	}
	return m.finishWorkspaceOpenPrompt(p)
}

func (m *App) toggleWorkspaceSwitchOption() {
	p := m.workspaceOpenPrompt
	if !m.currentWorkspaceOpenPrompt(p) || p.saving {
		return
	}
	p.option.SetChecked(!p.option.Checked())
	if fw := m.overlayHost.Window(ui.OverlayWorkspaceSwitch); fw != nil {
		fw.MarkContentDirty()
	}
	m.forceFrame()
}

func (m *App) handleWorkspaceOpenPromptInput(msg tea.Msg) (bool, tea.Cmd) {
	if m.workspaceOpenPrompt == nil {
		return false, nil
	}
	fw := m.overlayHost.Window(ui.OverlayWorkspaceSwitch)
	if fw == nil {
		m.workspaceOpenPrompt = nil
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
		if m.workspaceOpenPrompt.saving {
			return true, nil
		}
		cw, ok := fw.Content.(*ui.ComponentWidget)
		if !ok {
			return true, m.resolveWorkspaceOpenPrompt(false)
		}
		switch event.Code {
		case tea.KeyEsc:
			return true, m.resolveWorkspaceOpenPrompt(false)
		case tea.KeyEnter, tea.KeySpace:
			focused := ui.ConfirmButtonIndexFromID(cw.Host().Focused())
			if focused == workspaceSwitchOption {
				m.toggleWorkspaceSwitchOption()
				return true, nil
			}
			if event.Code == tea.KeyEnter {
				return true, m.resolveWorkspaceOpenPrompt(focused == 0)
			}
		case tea.KeyLeft:
			ui.MoveConfirmFocus(cw, -1, workspaceSwitchOption)
		case tea.KeyRight:
			ui.MoveConfirmFocus(cw, 1, workspaceSwitchOption)
		case tea.KeyUp:
			ui.MoveConfirmFocus(cw, -1, workspaceSwitchOption+1)
		case tea.KeyDown, tea.KeyTab:
			delta := 1
			if event.Code == tea.KeyTab && event.Mod.Contains(tea.ModShift) {
				delta = -1
			}
			ui.MoveConfirmFocus(cw, delta, workspaceSwitchOption+1)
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
