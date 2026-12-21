package viewmodel

import (
	"fmt"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"

	settingsui "crude/tui/screens/settingspages"
	"crude/tui/ui"
	"crude/tui/wm"
	"crude/types/accounting"
)

type settingsPromptState struct {
	request settingsui.PromptMsg
}

func (m *App) settingsPromptOnTop() bool {
	if m.settings.prompt == nil || m.overlayHost == nil {
		return false
	}
	top := m.overlayHost.Top()
	return top != nil && top.ID == ui.OverlaySettingsPrompt
}

func (m *App) settingsPromptOwner(state *settingsPromptState) *settingsui.WorkspaceSettingsSurface {
	if state == nil {
		return nil
	}
	return m.settingsOwner(state.request.Target)
}

func (m *App) showSettingsPrompt(msg settingsui.PromptMsg) {
	if m.overlayHost == nil || m.windowManager == nil || m.overlayHost.IsOpen(ui.OverlaySettingsPrompt) {
		return
	}
	state := &settingsPromptState{request: msg}
	body := m.settingsPromptOwner(state)
	if body == nil || !body.PromptRelevant(msg) {
		return
	}

	spec := ui.ConfirmFrameSpec{
		Severity: ui.ConfirmPromptWarning,
		Width:    minInt(64, maxInt(36, m.width-4)), DetailMaxLines: 5,
		FocusedIndex: 1,
	}
	switch msg.Kind {
	case settingsui.PromptRemoveAgent:
		spec.Title, spec.Question = "Remove agent", "Remove this agent?"
		spec.Detail = fmt.Sprintf("Crude will remove %q from Settings. Running agents will continue.", msg.ID)
		if len(msg.IDs) > 0 {
			spec.Title, spec.Question = "Remove agents", fmt.Sprintf("Remove %d agents?", len(msg.IDs))
			spec.Detail = "Crude will remove these agents from Settings. Running agents will continue.\n" + strings.Join(msg.IDs, "\n")
			spec.DetailMaxLines = maxInt(1, m.height-10)
			spec.Buttons = []ui.ConfirmButtonSpec{{Label: "Remove agents", ActionID: ui.ConfirmActionYes}, {Label: "Keep agents", ActionID: ui.ConfirmActionCancel}}
			break
		}
		spec.Severity = ui.ConfirmPromptDanger
		spec.Buttons = []ui.ConfirmButtonSpec{{Label: "Remove agent", ActionID: ui.ConfirmActionYes}, {Label: "Keep agent", ActionID: ui.ConfirmActionCancel}}
	case settingsui.PromptRemoveAccount:
		spec.Title, spec.Question = "Remove account", "Remove this account?"
		spec.Detail = removeAccountDetail(msg.Label, msg.AccountUses)
		spec.DetailMaxLines = maxInt(1, m.height-10)
		spec.Severity = ui.ConfirmPromptDanger
		spec.Buttons = []ui.ConfirmButtonSpec{{Label: "Remove account", ActionID: ui.ConfirmActionYes}, {Label: "Keep account", ActionID: ui.ConfirmActionCancel}}
		if len(msg.IDs) > 0 {
			spec.Title, spec.Question = "Remove accounts", fmt.Sprintf("Remove %d accounts?", len(msg.IDs))
			spec.Detail = strings.Join(append([]string{"Crude will remove these accounts. Workspace or session overrides may need a new account.", ""}, msg.AccountUses...), "\n")
			spec.Buttons = []ui.ConfirmButtonSpec{{Label: "Remove accounts", ActionID: ui.ConfirmActionYes}, {Label: "Keep accounts", ActionID: ui.ConfirmActionCancel}}
		}
	case settingsui.PromptPlanReset:
		if msg.PlanReset == nil {
			return
		}
		spec.Title, spec.Question = "Use usage reset", "Use one usage reset now?"
		spec.Detail = planResetDetail(msg.Label, *msg.PlanReset, time.Now())
		spec.Buttons = []ui.ConfirmButtonSpec{{Label: "Use usage reset", ActionID: ui.ConfirmActionYes}, {Label: "Keep it", ActionID: ui.ConfirmActionCancel}}
	case settingsui.PromptDiscardEditor:
		spec.Title, spec.Question = "Discard changes", "Discard unsaved changes?"
		spec.Detail = strings.TrimSpace(msg.Label + " Saved settings will not change.")
		spec.Severity = ui.ConfirmPromptDanger
		spec.Buttons = []ui.ConfirmButtonSpec{{Label: "Discard changes", ActionID: ui.ConfirmActionDiscard}, {Label: "Keep editing", ActionID: ui.ConfirmActionCancel}}
	case settingsui.PromptDiscardSettings:
		spec.Title, spec.Question = "Close page", "Close this page and lose the open editor?"
		if tab := m.settingsTabOf(body); tab != nil && m.isSettingsWindow(tab.Group) {
			spec.Title, spec.Question = "Close Settings", "Discard this editor and close Settings?"
		}
		spec.Detail = msg.Label + " Your other settings are already saved."
		spec.Buttons = []ui.ConfirmButtonSpec{{Label: spec.Title, ActionID: ui.ConfirmActionDiscard}, {Label: "Keep editing", ActionID: ui.ConfirmActionCancel}}
	case settingsui.PromptRemoveCapability:
		spec.Title, spec.Question = "Remove capability", "Remove this registration or selected binding?"
		spec.Detail = "Authored files, other workspaces and completed effects are not deleted. " + msg.Label
		spec.Severity = ui.ConfirmPromptDanger
		spec.Buttons = []ui.ConfirmButtonSpec{{Label: "Remove", ActionID: ui.ConfirmActionYes}, {Label: "Keep", ActionID: ui.ConfirmActionCancel}}
	case settingsui.PromptRemoveSearchMethod:
		spec.Title, spec.Question = "Remove search method", "Remove this search method?"
		spec.Detail = fmt.Sprintf("Crude stops sending web searches to %s. The account does not change.", msg.Label)
		spec.Severity = ui.ConfirmPromptDanger
		spec.Buttons = []ui.ConfirmButtonSpec{{Label: "Remove method", ActionID: ui.ConfirmActionYes}, {Label: "Keep method", ActionID: ui.ConfirmActionCancel}}
	case settingsui.PromptRevokeRemoteDevice:
		spec.Title, spec.Question = "Revoke remote device", "Revoke this device's access?"
		spec.Detail = fmt.Sprintf("Device %q will be disconnected and cannot reconnect without pairing again.", msg.Label)
		spec.Severity = ui.ConfirmPromptDanger
		spec.Buttons = []ui.ConfirmButtonSpec{{Label: "Revoke device", ActionID: ui.ConfirmActionYes}, {Label: "Keep device", ActionID: ui.ConfirmActionCancel}}
		if msg.RelatedCount > 1 {
			spec.Title = fmt.Sprintf("Remove device %d of %d", msg.DeviceIndex, msg.RelatedCount)
			spec.Question = fmt.Sprintf("Remove access for %q?", msg.Label)
			spec.Detail = "Crude disconnects the devices after the last confirmation. Cancel to keep all devices."
			spec.Buttons[0].Label = "Continue"
			if msg.DeviceIndex == msg.RelatedCount {
				spec.Buttons[0].Label = "Remove all"
			}
			spec.Buttons[1].Label = "Cancel"
		}
	case settingsui.PromptRemoveCodeTools:
		if msg.CodeToolPreview == nil || len(msg.CodeToolPreview.Tools) == 0 {
			return
		}
		spec.Title, spec.Question = "Remove code intelligence tools", "Remove the reviewed tools?"
		spec.Detail = fmt.Sprintf("Crude will remove %d tool folders (%d bytes).\n%s\nTools installed outside Crude are not removed.",
			len(msg.CodeToolPreview.Tools), msg.CodeToolPreview.Bytes, strings.Join(msg.CodeToolPreview.Paths, "\n"))
		spec.Severity = ui.ConfirmPromptDanger
		spec.Buttons = []ui.ConfirmButtonSpec{{Label: "Remove tools", ActionID: ui.ConfirmActionYes}, {Label: "Keep tools", ActionID: ui.ConfirmActionCancel}}
	default:
		return
	}
	frame := ui.BuildConfirmFrame(m.Theme, spec)
	w, h := frame.Measure(m.width, m.height)
	fw := wm.NewFloatingWindow(string(ui.OverlaySettingsPrompt), "", frame, w, h,
		wm.WithDecoration(false), wm.WithMovable(true), wm.WithResizable(false),
		wm.WithClosable(false), wm.WithModal(true), wm.WithFocusable(true),
		wm.WithClickOutside(wm.ClickOutsideIgnore))
	wm.CenterOnScreen(fw, m.width, m.height)
	if m.rootHost != nil {
		m.rootHost.CancelPointerCapture()
	}
	m.settings.prompt = state
	m.overlayHost.Open(ui.OverlaySettingsPrompt, fw, ui.ModalDialogPolicy(), func() {
		if m.settings.prompt == state {
			m.settings.prompt = nil
		}
	})
}

func (m *App) activateSettingsPrompt(choice int) tea.Cmd {
	state := m.settings.prompt
	if state == nil || m.overlayHost == nil || !m.overlayHost.IsOpen(ui.OverlaySettingsPrompt) {
		return nil
	}
	body := m.settingsPromptOwner(state)
	m.overlayHost.Close(ui.OverlaySettingsPrompt)
	if body != nil && choice != 0 && state.request.Kind == settingsui.PromptRevokeRemoteDevice {
		body.CancelDeviceReview(state.request)
	}
	if body == nil || choice != 0 {
		return nil
	}
	if !body.PromptRelevant(state.request) {
		m.Feedback.NotifyError("The settings changed. Open the confirmation again.")
		return nil
	}
	var result ui.EventResult
	switch state.request.Kind {
	case settingsui.PromptRemoveAgent:
		id := "settings.agent.confirm-remove"
		if len(state.request.IDs) > 0 {
			id = "settings.agent.confirm-remove-group"
		}
		result = body.HandleAction(ui.EventContext{}, ui.Action{ID: id, Payload: state.request})
	case settingsui.PromptRemoveAccount:
		if len(state.request.IDs) > 0 {
			result = body.HandleAction(ui.EventContext{}, ui.Action{ID: "settings.account.confirm-remove-group", Payload: state.request.IDs})
			break
		}
		result = body.HandleAction(ui.EventContext{}, ui.Action{ID: "settings.account.confirm-remove", Payload: state.request.ID})
	case settingsui.PromptPlanReset:
		if state.request.PlanReset != nil {
			result = body.HandleAction(ui.EventContext{}, ui.Action{ID: "settings.plan.confirm-reset", Payload: *state.request.PlanReset})
		}
	case settingsui.PromptDiscardEditor, settingsui.PromptDiscardSettings:
		if tab := m.settingsTabOf(body); state.request.Kind == settingsui.PromptDiscardSettings && tab != nil && m.isSettingsWindow(tab.Group) {
			group := tab.Group
			m.closeSettingsPage(body.Model())
			if m.isSettingsWindow(group) && m.settingsTabOf(body) == nil {
				return m.closeSettingsWindow(group)
			}
			return nil
		}
		result = body.HandleAction(ui.EventContext{}, ui.Action{ID: "settings.discard.confirm", Payload: state.request})
	case settingsui.PromptRemoveCapability:
		if state.request.CapabilityAction != nil {
			result = body.HandleAction(ui.EventContext{}, ui.Action{ID: "settings.capability.confirm-remove", Payload: *state.request.CapabilityAction})
		}
	case settingsui.PromptRemoveSearchMethod:
		if state.request.CapabilityAction != nil {
			result = body.HandleAction(ui.EventContext{}, ui.Action{ID: "settings.capability.confirm-remove-route", Payload: *state.request.CapabilityAction})
		}
	case settingsui.PromptRevokeRemoteDevice:
		result = body.HandleAction(ui.EventContext{}, ui.Action{ID: "settings.remote.confirm-revoke", Payload: state.request.ID})
	case settingsui.PromptRemoveCodeTools:
		result = body.HandleAction(ui.EventContext{}, ui.Action{ID: "settings.code-tools.confirm-remove"})
	}
	m.markSettingsChanged(body)
	return result.Cmd
}

func (m *App) handleSettingsPromptKey(msg tea.KeyPressMsg) tea.Cmd {
	if m.settings.prompt == nil || m.windowManager == nil {
		return nil
	}
	fw := m.windowManager.Window(string(ui.OverlaySettingsPrompt))
	if fw == nil {
		return nil
	}
	cw, ok := fw.Content.(*ui.ComponentWidget)
	if !ok {
		return nil
	}
	buttons := 2
	switch msg.Code {
	case tea.KeyEsc:
		return m.activateSettingsPrompt(1)
	case tea.KeyEnter:
		return m.activateSettingsPrompt(ui.ConfirmButtonIndexFromID(cw.Host().Focused()))
	case tea.KeyLeft, tea.KeyUp:
		ui.MoveConfirmFocus(cw, -1, buttons)
	case tea.KeyRight, tea.KeyDown, tea.KeyTab:
		delta := 1
		if msg.Code == tea.KeyTab && msg.Mod.Contains(tea.ModShift) {
			delta = -1
		}
		ui.MoveConfirmFocus(cw, delta, buttons)
	}
	return nil
}

// removeAccountDetail tells people, before they confirm, every setting the
// removal changes. The same list drives the cleanup (types.AccountUses).
func removeAccountDetail(label string, uses []string) string {
	lines := []string{fmt.Sprintf("%q will be removed.", label), "Workspace or session overrides may need a new account."}
	if len(uses) > 0 {
		lines = append(lines, "", "Application settings:")
		lines = append(lines, uses...)
	}
	return strings.Join(lines, "\n")
}

// planResetDetail states what a usage reset does and what it costs.
func planResetDetail(account string, reset settingsui.PlanResetPrompt, now time.Time) string {
	detail := "This spends one reset for " + account + ". You cannot undo this."
	if reset.Title != "" {
		detail += "\nReset: " + reset.Title + "."
	}
	if reset.Available == 1 {
		detail += " This is the last usage reset of the account."
	} else {
		detail += fmt.Sprintf(" The account has %d usage resets.", reset.Available)
	}
	if !reset.ExpiresAt.IsZero() {
		if reset.First && reset.Available > 1 {
			detail += " This reset expires first."
		}
		detail += " It expires " + accounting.WhenText(reset.ExpiresAt, now) + "."
	}
	return detail
}
