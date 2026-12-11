package viewmodel

import (
	tea "charm.land/bubbletea/v2"
	"context"
	"reflect"
	"time"

	settingsui "crude/tui/screens/settingspages"
	"crude/types/insight"
	"crude/types/statuscenter"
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
	target *settingsui.Model
	err    error
}

func (m *App) controlLanguageServers(msg settingsui.LanguageServerControlMsg) tea.Cmd {
	if m.settingsOwner(msg.Target) == nil {
		return nil
	}
	return m.sendLanguageServerControl(msg.Target, msg.Request)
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
	if m.ws == nil || m.ws.LSPMgr() == nil {
		return nil
	}
	manager := m.ws.LSPMgr()
	request.WorkspaceRoot = m.ws.RootPath()
	return m.clientIOCommand(context.Background(), func(parent context.Context) tea.Msg {
		ctx, cancel := context.WithTimeout(parent, 10*time.Second)
		defer cancel()
		return languageServerControlResult{target: target, err: manager.ControlServers(ctx, request)}
	})
}
