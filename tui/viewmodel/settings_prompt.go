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
	parent  *wm.FloatingWindow
}

func (m *App) settingsPromptOnTop() bool {
	if m.settings.prompt == nil || m.overlayHost == nil {
		return false
	}
	top := m.overlayHost.Top()
	return top != nil && top.ID == ui.OverlaySettingsPrompt
}

func (m *App) settingsSurface(fw *wm.FloatingWindow) *settingsui.WorkspaceSettingsSurface {
	if fw == nil {
		return nil
	}
	frame, ok := fw.Content.(*ui.WindowFrameWidget)
	if !ok {
		return nil
	}
	body, _ := frame.Body().(*settingsui.WorkspaceSettingsSurface)
	return body
}

func (m *App) settingsPromptOwner(state *settingsPromptState) *settingsui.WorkspaceSettingsSurface {
	if state == nil || m.overlayHost == nil || m.windowManager == nil ||
		m.overlayHost.Window(ui.OverlayWorkspaceSettings) != state.parent ||
		m.windowManager.Window(string(ui.OverlayWorkspaceSettings)) != state.parent {
		return nil
	}
	body := m.settingsSurface(state.parent)
	if body == nil || body.Model() != state.request.Target {
		return nil
	}
	return body
}

func (m *App) showSettingsPrompt(msg settingsui.PromptMsg) {
	if m.overlayHost == nil || m.windowManager == nil || m.overlayHost.IsOpen(ui.OverlaySettingsPrompt) {
		return
	}
	parent := m.overlayHost.Window(ui.OverlayWorkspaceSettings)
	state := &settingsPromptState{request: msg, parent: parent}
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
	case settingsui.PromptPendingSettings:
		spec.Title, spec.Question = "Unsaved changes", "These changes are not saved."
		spec.Detail = msg.Label
		spec.DetailMaxLines = maxInt(1, m.height-10)
		spec.FocusedIndex = 0
		spec.Buttons = []ui.ConfirmButtonSpec{{Label: "Close", ActionID: ui.ConfirmActionCancel}}
	case settingsui.PromptRemoveAccount:
		spec.Title, spec.Question = "Remove account", "Remove this account?"
		spec.Detail = removeAccountDetail(msg.Label, msg.AccountUses)
		spec.DetailMaxLines = maxInt(1, m.height-10)
		spec.Severity = ui.ConfirmPromptDanger
		spec.Buttons = []ui.ConfirmButtonSpec{{Label: "Remove account", ActionID: ui.ConfirmActionYes}, {Label: "Keep account", ActionID: ui.ConfirmActionCancel}}
	case settingsui.PromptPlanReset:
		if msg.PlanReset == nil {
			return
		}
		spec.Title, spec.Question = "Use usage reset", "Use one usage reset now?"
		spec.Detail = planResetDetail(msg.Label, *msg.PlanReset, time.Now())
		spec.Buttons = []ui.ConfirmButtonSpec{{Label: "Use usage reset", ActionID: ui.ConfirmActionYes}, {Label: "Keep it", ActionID: ui.ConfirmActionCancel}}
	case settingsui.PromptDiscardEditor:
		spec.Title, spec.Question = "Discard changes", "Discard unsaved account changes?"
		spec.Detail = "The current editor draft will be lost. Saved settings are unchanged."
		spec.Severity = ui.ConfirmPromptDanger
		spec.Buttons = []ui.ConfirmButtonSpec{{Label: "Discard changes", ActionID: ui.ConfirmActionDiscard}, {Label: "Keep editing", ActionID: ui.ConfirmActionCancel}}
	case settingsui.PromptDiscardSettings:
		spec.Title, spec.Question = "Discard drafts", "Discard unsaved settings drafts?"
		spec.Detail = "Unsaved preferences and editor drafts will be lost. Saved settings are unchanged."
		if msg.Label != "" {
			spec.Detail = msg.Label + "\n\nSaved settings are unchanged."
		}
		spec.Buttons = []ui.ConfirmButtonSpec{{Label: "Discard drafts", ActionID: ui.ConfirmActionDiscard}, {Label: "Keep settings open", ActionID: ui.ConfirmActionCancel}}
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
	px, py := parent.Position()
	pw, ph := parent.Size()
	x, y := clampPopupPosition(px+(pw-w)/2, py+(ph-h)/2, w, h, m.width, m.height)
	fw.SetPosition(x, y)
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
	if body == nil {
		return nil
	}
	if choice != 0 {
		if state.request.Kind == settingsui.PromptDiscardEditor || state.request.Kind == settingsui.PromptDiscardSettings {
			body.HandleAction(ui.EventContext{}, ui.Action{ID: "settings.discard.stay"})
		}
		return nil
	}
	if !body.PromptRelevant(state.request) {
		m.Feedback.NotifyError("The settings changed. Open the confirmation again.")
		return nil
	}
	var result ui.EventResult
	switch state.request.Kind {
	case settingsui.PromptRemoveAccount:
		result = body.HandleAction(ui.EventContext{}, ui.Action{ID: "settings.account.confirm-remove", Payload: state.request.ID})
	case settingsui.PromptPlanReset:
		if state.request.PlanReset != nil {
			result = body.HandleAction(ui.EventContext{}, ui.Action{ID: "settings.plan.confirm-reset", Payload: *state.request.PlanReset})
		}
	case settingsui.PromptDiscardEditor, settingsui.PromptDiscardSettings:
		result = body.HandleAction(ui.EventContext{}, ui.Action{ID: "settings.discard.confirm", Payload: state.request.Kind})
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
	if frame, ok := state.parent.Content.(*ui.WindowFrameWidget); ok {
		frame.Host().MarkLayout()
	}
	state.parent.MarkContentDirty()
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
	if m.settings.prompt.request.Kind == settingsui.PromptPendingSettings {
		buttons = 1
	}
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
	detail := "The used limits of " + account + " are free again now. You cannot undo this."
	if reset.Available == 1 {
		detail += " This is the last usage reset of the account."
	} else {
		detail += fmt.Sprintf(" The account has %d usage resets.", reset.Available)
	}
	if !reset.ExpiresAt.IsZero() {
		detail += " Crude uses the one that expires first. It expires " + accounting.WhenText(reset.ExpiresAt, now) + "."
	}
	return detail
}
