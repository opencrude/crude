package viewmodel

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"

	"crude/core/coreclient"
	"crude/core/coreprotocol"
	"crude/core/shellport"
	settingsui "crude/tui/screens/settingspages"
	"crude/types/insight"
	"crude/types/statuscenter"
	"crude/types/usertext"
)

type statusHydrateErrMsg struct{ Err error }

func (m *App) notifyStatus(severity statuscenter.Severity, source, summary, detail string, owner statuscenter.ResourceRef) string {
	if m.ws == nil || m.ws.Status() == nil {
		return ""
	}
	return m.ws.Status().Notify(statuscenter.NotificationRecord{
		DedupKey: source + ":" + owner.ID + ":" + summary,
		Owner:    owner, Severity: severity, Source: source, Summary: summary, Detail: detail,
		Transient: severity == statuscenter.SeverityInfo,
	})
}

// syncLanguageServerSettings gives an open Settings page the latest
// language-server state. Issues for failed servers belong to the core
// (workspace.SyncLSPIssues); the shell only presents them.
func (m *App) syncLanguageServerSettings() {
	if m.ws == nil || m.ws.LSPMgr() == nil {
		return
	}
	m.syncSettingsLanguageServers(m.ws.LSPMgr().ServerHealthSnapshots())
}

func (m *App) syncAgentStatusInventory() {
	m.ws.SyncAgentStatusInventory()
}

// syncSettingsLanguageServers gives an open Settings window the latest
// language-server runtime snapshot, only when it changed.
func (m *App) syncSettingsLanguageServers(snapshots []statuscenter.LSPServerHealth) {
	if reflect.DeepEqual(m.settings.lspHealth, snapshots) {
		return
	}
	m.settings.lspHealth = snapshots
	for _, body := range m.settings.pages {
		if body.Model().Page() != settingsui.PageLanguageTools {
			continue
		}
		m.applyRemoteSettingsMessage(body.Model(), settingsui.LanguageServerHealthMsg{Target: body.Model(), Servers: snapshots, Root: m.ws.RootPath()})
	}
}

// languageServerControlResult settles one control request. target is the
// Settings page that asked, or nil for Problems and the editor status.
type languageServerControlResult struct {
	target     *settingsui.Model
	owner      shellport.Workspace
	generation uint64
	action     string
	// subject is the Settings tool name that the result feedback names.
	subject string
	err     error
}

func (m *App) controlLanguageServers(msg settingsui.LanguageServerControlMsg) tea.Cmd {
	if m.settingsOwner(msg.Target) == nil {
		return nil
	}
	return m.sendLanguageServerControlFor(msg.Target, msg.Subject, msg.Requests...)
}

// languageServerControlAccepted is the feedback after the core accepts a
// Settings request. The row then shows the live state.
func languageServerControlAccepted(action, subject string) string {
	verb := map[string]string{"start": "starting", "stop": "stopping", "restart": "restarting"}[action]
	if verb == "" || subject == "" {
		return "Crude accepted the language server request."
	}
	return "Crude is " + verb + " " + subject + "."
}

// startLanguageServer starts only the open file's server, through the same
// owner as Language Tools, so other explicitly stopped servers stay stopped.
func (m *App) startLanguageServer(id string) tea.Cmd {
	if id == "" {
		return nil
	}
	return m.sendLanguageServerControl(nil, insight.LSPServerControl{Action: "start", Targets: []insight.LSPServerTarget{{ID: id}}})
}

func (m *App) sendLanguageServerControl(target *settingsui.Model, request insight.LSPServerControl) tea.Cmd {
	return m.sendLanguageServerControlFor(target, "", request)
}

// sendLanguageServerControlFor runs the requests in order off Update. A
// joint Settings action sends one request per tool and gets one result.
func (m *App) sendLanguageServerControlFor(target *settingsui.Model, subject string, requests ...insight.LSPServerControl) tea.Cmd {
	if m.ws == nil || m.ws.LSPMgr() == nil || len(requests) == 0 {
		return nil
	}
	owner, generation := m.ws, m.workspaces.switchGen.Load()
	manager := owner.LSPMgr()
	root := m.ws.RootPath()
	requests = slices.Clone(requests)
	for i := range requests {
		requests[i].WorkspaceRoot = root
	}
	action := requests[0].Action
	if target == nil && action == "restart" {
		m.Feedback.NotifyInfo("Requesting a language server restart.")
	}
	return m.clientIOCommand(context.Background(), func(parent context.Context) tea.Msg {
		ctx, cancel := context.WithTimeout(parent, 10*time.Second)
		defer cancel()
		var failures []error
		for _, request := range requests {
			if err := manager.ControlServers(ctx, request); err != nil {
				failures = append(failures, err)
			}
		}
		return languageServerControlResult{target: target, owner: owner, generation: generation, action: action, subject: subject, err: errors.Join(failures...)}
	})
}

type failedServerRestartResult struct {
	owner      shellport.Workspace
	generation uint64
	accepted   int
	failures   []error
	details    []string
}

// restartFailedServers observes each exact target and obtains the core's
// response. One refused server must not prevent another failed server's retry.
func (m *App) restartFailedServers() tea.Cmd {
	if m.ws == nil || m.ws.LSPMgr() == nil {
		return nil
	}
	owner, generation := m.ws, m.workspaces.switchGen.Load()
	manager := owner.LSPMgr()
	var failed []statuscenter.LSPServerHealth
	for _, server := range manager.ServerHealthSnapshots() {
		if failedServerNeedsRestart(server) {
			failed = append(failed, server)
		}
	}
	if len(failed) == 0 {
		m.Feedback.NotifyInfo("No language servers need a restart.")
		return nil
	}
	m.Feedback.NotifyInfo("Requesting language server restarts.")
	root := owner.RootPath()
	return m.clientIOCommand(context.Background(), func(parent context.Context) tea.Msg {
		ctx, cancel := context.WithTimeout(parent, 10*time.Second)
		defer cancel()
		result := failedServerRestartResult{owner: owner, generation: generation}
		for _, server := range failed {
			if err := ctx.Err(); err != nil {
				result.failures = append(result.failures, err)
				break
			}
			request := insight.LSPServerControl{WorkspaceRoot: root, Action: "restart",
				Targets: []insight.LSPServerTarget{{ID: server.ID, InstanceID: server.InstanceID}}}
			if err := manager.ControlServers(ctx, request); err != nil {
				result.failures = append(result.failures, err)
				result.details = append(result.details, fmt.Sprintf("%s: %s", server.Name, err))
			} else {
				result.accepted++
			}
		}
		return result
	})
}

func failedServerNeedsRestart(server statuscenter.LSPServerHealth) bool {
	return server.Error != "" && !server.Connected && !server.Starting && !server.Restarting
}

// restartRefused distinguishes an explicit rejection from an unknown result.
func restartRefused(err error) bool {
	if err == nil {
		return false
	}
	if _, uncertain := err.(*coreclient.UncertainError); uncertain {
		return false
	}
	if _, refused := err.(usertext.InputError); refused {
		return true
	}
	if fault, ok := err.(*coreprotocol.Fault); ok {
		return fault.Code == coreprotocol.FaultLanguageServerControlRefused
	}
	if joined, ok := err.(interface{ Unwrap() []error }); ok {
		causes := joined.Unwrap()
		if len(causes) == 0 {
			return false
		}
		for _, cause := range causes {
			if !restartRefused(cause) {
				return false
			}
		}
		return true
	}
	if wrapped, ok := err.(interface{ Unwrap() error }); ok {
		return restartRefused(wrapped.Unwrap())
	}
	return false
}

func (m *App) applyFailedServerRestart(result failedServerRestartResult) {
	if result.owner != m.ws || result.generation != m.workspaces.switchGen.Load() {
		return
	}
	if len(result.failures) > 0 {
		headline := "Could not confirm the language server restart"
		if result.accepted > 0 {
			headline = "Could not confirm every language server restart"
		}
		summary := usertext.Join(headline, usertext.Reason(result.failures[0]))
		m.Feedback.NotifyErrorDetail(summary, strings.Join(result.details, "\n"))
		refused := true
		for _, err := range result.failures {
			refused = refused && restartRefused(err)
		}
		if refused {
			m.Feedback.NotifyInfo("Restart blocked. See Workspace.")
		} else {
			m.Feedback.NotifyInfo("Check restart in Workspace.")
		}
	} else if result.accepted > 0 {
		m.Feedback.NotifyInfo("Restart requested for the failed language servers.")
	}
}
