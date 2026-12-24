package settingspages

import (
	"strconv"
	"strings"

	"crude/tui/ui"
	"crude/types/setting"
)

// The Notifications page edits ui.desktop_notifications. The policy that
// uses these choices is in docs/reference/desktop-notifications.md.
const (
	fieldNotifyEnabled  = "notify-enabled"
	fieldNotifyInput    = "notify-input"
	fieldNotifyStopped  = "notify-stopped"
	fieldNotifyFinished = "notify-finished"
	fieldNotifySound    = "notify-sound"
	fieldNotifyAway     = "notify-away"
)

// notifyDependents are the choices that the master switch turns off.
var notifyDependents = []string{fieldNotifyInput, fieldNotifyStopped, fieldNotifyFinished, fieldNotifySound, fieldNotifyAway}

func (m *Model) buildNotificationsForm(current setting.DesktopNotifications) *ui.FormModel {
	away := ui.NumberFieldState(fieldNotifyAway, "You are away after", current.AwayMinutesOrDefault(), "minutes",
		"After this time without a key or a click, notifications start.")
	away.Validator = func(value ui.FieldValue) []string {
		minutes, err := strconv.Atoi(strings.TrimSpace(value.String()))
		if err != nil || minutes < setting.DesktopNotificationAwayMin || minutes > setting.DesktopNotificationAwayMax {
			return []string{"Enter a time from 1 to 60 minutes"}
		}
		return nil
	}
	form := formModel(
		ui.BoolFieldState(fieldNotifyEnabled, "Desktop notifications", current.EnabledOrDefault(),
			"A message from your system when an agent needs you and you are away."),
		ui.SeparatorFieldState("notify-about", "Tell me about"),
		ui.BoolFieldState(fieldNotifyInput, "Questions and approvals", current.InputOrDefault(),
			"An agent asks a question or needs your approval."),
		ui.BoolFieldState(fieldNotifyStopped, "Work that stopped", current.StoppedOrDefault(),
			"An error, a limit or an interruption stopped an agent."),
		ui.BoolFieldState(fieldNotifyFinished, "Finished work", current.FinishedOrDefault(),
			"An agent that you started finishes its turn."),
		ui.SeparatorFieldState("notify-delivery", "Sound and timing"),
		ui.BoolFieldState(fieldNotifySound, "Sound", current.SoundOrDefault(),
			"Play the system notification sound with each new message."),
		away,
	)
	syncNotificationsForm(form)
	return form
}

// syncNotificationsForm dims the choices that have no effect while desktop
// notifications are off. Their values stay as the user set them.
func syncNotificationsForm(form *ui.FormModel) {
	if form == nil || form.Field(fieldNotifyEnabled) == nil {
		return
	}
	off := form.Field(fieldNotifyEnabled).Value.String() != "on"
	for _, id := range notifyDependents {
		if field := form.Field(id); field != nil {
			field.Disabled = off
		}
	}
}

func (m *Model) collectDesktopNotifications(cfg *setting.DesktopNotifications) {
	choose := func(target **bool, fieldID string, current bool) {
		value := m.value(catNotifications, fieldID) == "on"
		if value != current {
			*target = &value
		}
	}
	choose(&cfg.Enabled, fieldNotifyEnabled, cfg.EnabledOrDefault())
	choose(&cfg.Input, fieldNotifyInput, cfg.InputOrDefault())
	choose(&cfg.Stopped, fieldNotifyStopped, cfg.StoppedOrDefault())
	choose(&cfg.Finished, fieldNotifyFinished, cfg.FinishedOrDefault())
	choose(&cfg.Sound, fieldNotifySound, cfg.SoundOrDefault())
	cfg.AwayMinutes = parseOpt(m.value(catNotifications, fieldNotifyAway), setting.DesktopNotificationAwayDefault)
}
