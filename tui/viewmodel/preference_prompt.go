package viewmodel

import (
	"encoding/json"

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

// rememberedChoiceSavedMsg is independent of where the decision is displayed.
// Each caller binds its continuation to the exact dialog or agent request.
type rememberedChoiceSavedMsg struct {
	owner      shellport.Workspace
	generation uint64
	current    func() bool
	apply      func() tea.Cmd
	failed     func()
	result     workspace.PreferencesSaveResult
}

func (m *App) saveRememberedChoice(field string, value json.RawMessage, current func() bool, apply func() tea.Cmd, failed func()) tea.Cmd {
	owner, generation := m.ws, m.workspaces.switchGen.Load()
	run := owner.PreparePreferencesSave(setting.ScopeApplication, []setting.Edit{{Path: []string{"ui", field}, After: value}})
	return func() tea.Msg {
		return rememberedChoiceSavedMsg{owner: owner, generation: generation, current: current, apply: apply, failed: failed, result: run()}
	}
}

func (m *App) applyRememberedChoice(msg rememberedChoiceSavedMsg) tea.Cmd {
	if msg.owner != m.ws || msg.generation != m.workspaces.switchGen.Load() || !msg.current() {
		return nil
	}
	if msg.result.Err != nil {
		msg.failed()
		m.showOperationError("Could not save the confirmation preference", msg.result.Err)
		return nil
	}
	msg.owner.ApplyPreferencesSave(msg.result)
	return msg.apply()
}

func (m *App) openPreferencePrompt(p *preferencePrompt, title, question, detail, verb string) tea.Cmd {
	if m.settings.preferencePrompt != nil || m.overlayHost == nil || m.windowManager == nil || m.asyncIOStopped.Load() {
		return nil
	}
	for _, entry := range m.overlayHost.All() {
		if entry.Policy.Modal {
			return nil
		}
	}
	p.owner, p.generation = m.ws, m.workspaces.switchGen.Load()
	p.option = ui.NewRememberChoiceToggle(ui.ConfirmButtonID(preferenceOption), "confirmation.remember", nil)
	frame := ui.BuildConfirmFrame(m.Theme, ui.ConfirmFrameSpec{Title: title, Question: question, Detail: detail, Severity: ui.ConfirmPromptQuestion, Width: min(72, max(36, m.width-4)), FocusedIndex: 1, Option: p.option, Buttons: []ui.ConfirmButtonSpec{{Label: verb, ActionID: ui.ConfirmActionYes}, {Label: "Cancel", ActionID: ui.ConfirmActionCancel}}})
	w, h := frame.Measure(m.width, m.height)
	w, h = min(w, max(1, m.width)), min(h, max(1, m.height))
	fw := wm.NewFloatingWindow(string(ui.OverlayPreferenceConfirm), "", frame, w, h,
		wm.WithMovable(true), wm.WithResizable(false), wm.WithClosable(false), wm.WithModal(true), wm.WithFocusable(true), wm.WithClickOutside(wm.ClickOutsideIgnore))
	wm.CenterOnScreen(fw, m.width, m.height)
	m.rootHost.CancelPointerCapture()
	m.settings.preferencePrompt = p
	policy := ui.ModalDialogPolicy()
	policy.Movable = true
	m.overlayHost.Open(ui.OverlayPreferenceConfirm, fw, policy, func() {
		if m.settings.preferencePrompt == p {
			m.settings.preferencePrompt = nil
		}
	})
	m.forceFrame()
	return nil
}

func (m *App) currentPreferencePrompt(p *preferencePrompt) bool {
	top := m.overlayHost.Top()
	return p != nil && m.settings.preferencePrompt == p && p.owner == m.ws && p.generation == m.workspaces.switchGen.Load() &&
		top != nil && top.ID == ui.OverlayPreferenceConfirm && !m.asyncIOStopped.Load()
}

func (m *App) resolvePreferencePrompt(approve bool) tea.Cmd {
	p := m.settings.preferencePrompt
	if p == nil || p.saving {
		return nil
	}
	if !m.currentPreferencePrompt(p) {
		if p.owner != m.ws || p.generation != m.workspaces.switchGen.Load() {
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
		return m.saveRememberedChoice(p.preference, json.RawMessage("true"), func() bool {
			return m.settings.preferencePrompt == p && p.saving
		}, func() tea.Cmd {
			p.saving = false
			if !m.currentPreferencePrompt(p) {
				m.overlayHost.Close(ui.OverlayPreferenceConfirm)
				return nil
			}
			return m.finishPreferencePrompt(p)
		}, func() {
			p.saving = false
			p.option.SetChecked(false)
		})
	}

	return m.finishPreferencePrompt(p)
}

func (m *App) finishPreferencePrompt(p *preferencePrompt) tea.Cmd {
	m.overlayHost.Close(ui.OverlayPreferenceConfirm)
	return p.approve()
}

func (m *App) togglePreferenceOption() {
	p := m.settings.preferencePrompt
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
	if m.settings.preferencePrompt == nil {
		return false, nil
	}
	fw := m.overlayHost.Window(ui.OverlayPreferenceConfirm)
	if fw == nil {
		m.settings.preferencePrompt = nil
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
		if m.settings.preferencePrompt.saving {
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
