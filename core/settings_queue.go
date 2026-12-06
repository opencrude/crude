package core

import (
	"time"

	"crude/core/coreprotocol"
	"crude/core/internal/rpccall"
)

// settingsHolder names the operation that holds the settings lane, so a
// settings change that waits behind it can say what it waits for.
type settingsHolder struct {
	method string
	since  time.Time
}

// holdSettings marks the settings lane busy for method. Actor goroutine only.
func (a *actor) holdSettings(method string) {
	a.settingsBusy = true
	a.settingsHolder = settingsHolder{method: method, since: time.Now()}
}

// queueSettings parks a settings command behind the running one. The waiting
// shell is told what it waits for, and core.log records it, so a change that
// waits is never a silent "Saving…". Actor goroutine only.
func (a *actor) queueSettings(command actorCommand) {
	a.settingsQueue = append(a.settingsQueue, command)
	holder := a.settingsHolder
	waited := time.Since(holder.since).Round(time.Second)
	if a.ws != nil && a.ws.Logger != nil {
		a.ws.Logger.Info("CONFIG", "settings_queued", "method", command.request.Method, "behind", holder.method,
			"running_for", waited, "queued", len(a.settingsQueue))
	}
	if command.client != nil {
		command.client.reportProgress(command.request.ID, "Waiting for "+settingsOperationName(holder.method)+" to finish")
	}
}

// cancelQueuedSettings removes a settings command that has not started. Its
// caller gets a definite answer: nothing was changed. Actor goroutine only.
func (a *actor) cancelQueuedSettings(key string) bool {
	for i, command := range a.settingsQueue {
		if command.request == nil || jobKey(*command.request) != key {
			continue
		}
		a.settingsQueue = append(a.settingsQueue[:i], a.settingsQueue[i+1:]...)
		if a.ws != nil && a.ws.Logger != nil {
			a.ws.Logger.Warn("CONFIG", "settings_cancelled_while_queued", "method", command.request.Method,
				"behind", a.settingsHolder.method, "running_for", time.Since(a.settingsHolder.since).Round(time.Second))
		}
		command.result <- rpccall.Fault(*command.request, "cancelled",
			"Nothing changed because "+settingsOperationName(a.settingsHolder.method)+" is still running. Try again when it finishes.")
		return true
	}
	return false
}

// settingsOperationName says in user words what holds the settings lane.
func settingsOperationName(method string) string {
	switch method {
	case coreprotocol.AccountChange:
		return "an account change"
	case coreprotocol.CapabilityAction, coreprotocol.CapabilityAcquisitionPreview, coreprotocol.SkillInput:
		return "a skill or MCP server operation"
	case coreprotocol.ApplicationPreferencesSave, coreprotocol.WorkspaceOverridesSet:
		return "another settings save"
	case coreprotocol.SessionSettingsSave, coreprotocol.SessionSettingsReset, coreprotocol.SessionMultiAgentToggle, coreprotocol.SessionCapabilityToggle:
		return "a session settings change"
	}
	return "another settings change"
}
