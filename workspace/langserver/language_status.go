package langserver

import (
	"fmt"
	"path/filepath"
	"strings"

	"crude/insight/catalog"
	"crude/types/insight"
	"crude/types/setting"
)

// recomputeLanguageStatusLocked is the sole owner of the visible language state.
func (m *Manager) recomputeLanguageStatusLocked() {
	var s insight.LanguageServiceStatus
	active := m.documents[m.activeFilePath]
	switch {
	case m.activeFileWaitingLocked() && !m.activeTeardown:
		// Name the limit that is in the way, so the next step can work.
		servers := "language servers"
		if m.settings.MaxServers == 1 {
			servers = "language server"
		}
		s = insight.LanguageServiceStatus{State: insight.LanguageWaiting, Label: "Waiting to start", Message: fmt.Sprintf("The language server is waiting to start. This workspace reached its limit of %d %s. Stop an unused server or raise Server limit in Code Intelligence settings.", m.settings.MaxServers, servers), Action: insight.LanguageActionOpenSettings, ActionLabel: "Open settings"}
		if !m.workspaceAtServerLimitLocked() || m.settings.MaxServers >= setting.MaxLanguageServers {
			s.Message = "The language server is waiting to start. Crude reached its language-server limit across workspaces. Stop unused language servers in a workspace to free capacity."
			s.Action, s.ActionLabel = "", ""
		}
	case m.activeStatus == insight.LSPIdle && active != nil && len(active.text) > m.settings.MaxDocumentBytes:
		s = insight.LanguageServiceStatus{State: insight.LanguageFailed, Label: "Language server failed", Message: "Language server could not check this file. The file is too large. Change the file size limit in Language servers settings.", Action: insight.LanguageActionOpenSettings, ActionLabel: "Open settings"}
	case m.isFailedLocked():
		name := m.activeServerNameLocked()
		if name == "" {
			name = "Language server"
		} else {
			name = filepath.Base(name)
		}
		message := fmt.Sprintf("%s failed. The server reported an error. Check its installation and restart it.", name)
		if m.activeTeardown {
			message = fmt.Sprintf("Crude could not confirm that %s stopped. Open Workspace for details.", name)
		}
		s = insight.LanguageServiceStatus{State: insight.LanguageFailed, Label: "Language server failed", Message: message, Action: insight.LanguageActionRestartServer, ActionLabel: "Restart " + name}
	case m.analysisBlocked == analysisIdentityUnavailable:
		s = insight.LanguageServiceStatus{State: insight.LanguageFailed, Label: "Folder check failed", Message: analysisIdentityUnavailable, Action: insight.LanguageActionStartServers, ActionLabel: "Retry"}
	case m.analysisBlocked != "":
		s = insight.LanguageServiceStatus{State: insight.LanguageFailed, Label: "Language server failed", Message: "Language servers could not start. This folder changed or cannot be verified. Trust this folder again in Workspace settings.", Action: insight.LanguageActionTrustFolder, ActionLabel: "Trust folder"}
	case !m.analysisSettings.Trusted():
		s = insight.LanguageServiceStatus{State: insight.LanguageRestricted, Label: "Restricted mode", Message: "Language servers do not run in restricted mode.", Action: insight.LanguageActionTrustFolder, ActionLabel: "Trust folder"}
	case m.analysisGovernor == nil || m.analysisGovernorError != "":
		s = insight.LanguageServiceStatus{State: insight.LanguageFailed, Label: "Language server failed", Message: "Language servers could not start. The process service is unavailable. Reopen this workspace and try again."}
	case !m.settings.Enabled:
		s = insight.LanguageServiceStatus{State: insight.LanguageOff, Label: "Language servers off", Message: "Language servers are off. Turn them on in Language servers settings.", Action: insight.LanguageActionOpenSettings, ActionLabel: "Open settings"}
	case m.paused || m.closed:
		s = insight.LanguageServiceStatus{State: insight.LanguageOff, Label: "Language servers stopped", Message: "Language servers are stopped. Start language servers to check files.", Action: insight.LanguageActionStartServers, ActionLabel: "Start Language Servers"}
	case m.documents[m.activeFilePath] != nil && !m.languageServerMatchesActiveLocked():
		name := strings.TrimPrefix(filepath.Ext(m.activeFilePath), ".")
		if language, ok := catalog.Current().LanguageForPath(m.activeFilePath, nil); ok && language.Name != "" {
			name = language.Name
		}
		message := "No language server for this file. Set one up in Language servers settings."
		if name != "" {
			message = fmt.Sprintf("No language server for %s. Set one up in Language servers settings.", name)
		}
		if reason, missing := m.assemblyStatusLocked(m.activeFilePath); missing {
			message = reason
		}
		s = insight.LanguageServiceStatus{State: insight.LanguageNoServer, Message: message, Action: insight.LanguageActionOpenSettings, ActionLabel: "Open settings"}
	case m.activeStatus == insight.LSPStarting || m.syncing:
		name := m.activeServerNameLocked()
		if name == "" {
			name = "language server"
		}
		s = insight.LanguageServiceStatus{State: insight.LanguageStarting, Label: "Checking…", Message: fmt.Sprintf("Starting %s.", name)}
	case m.activeStatus == insight.LSPConnected:
		s = insight.LanguageServiceStatus{State: insight.LanguageReady, Message: "Language server is running."}
	case m.documents[m.activeFilePath] != nil:
		// Start only this file's server: Start all would undo the user's
		// explicit Stop of every other server in the workspace.
		key := m.documents[m.activeFilePath].key
		if state := m.states[key]; state != nil && state.stopped {
			name := "language server"
			if state.cmd != "" {
				name = filepath.Base(state.cmd)
			}
			if state.closing {
				// Start acts on a stopped server, not one that is still closing.
				s = insight.LanguageServiceStatus{State: insight.LanguageOff, Label: "Language server stopping", Message: fmt.Sprintf("%s is stopping.", name)}
			} else {
				s = insight.LanguageServiceStatus{State: insight.LanguageOff, Label: "Language server stopped", Message: fmt.Sprintf("%s is stopped. Start it to check this file.", name),
					Action: insight.LanguageActionStartServer, ActionLabel: "Start " + name, ServerID: key}
			}
		} else {
			s = insight.LanguageServiceStatus{State: insight.LanguageIdle, Message: "No results yet. Start language servers to check files.", Action: insight.LanguageActionStartServers, ActionLabel: "Start Language Servers"}
		}
	default:
		s = insight.LanguageServiceStatus{State: insight.LanguageIdle, Message: "No results yet. Open a source file to check it."}
	}
	m.language = s
}

func (m *Manager) activeFileWaitingLocked() bool {
	doc := m.documents[m.activeFilePath]
	if doc == nil {
		return false
	}
	state := m.states[doc.key]
	return state != nil && state.waiting && !state.closing && !state.stopped
}

// workspaceAtServerLimitLocked reports whether this workspace's own quota,
// not the ceiling shared by all workspaces, keeps a server waiting. The
// governor owns both counts.
func (m *Manager) workspaceAtServerLimitLocked() bool {
	if m.analysisGovernor == nil {
		return true
	}
	for _, ws := range m.analysisGovernor.Snapshot().Workspaces {
		if ws.Workspace == m.analysisWorkspace {
			return ws.Counts.Reserved() >= ws.Limit
		}
	}
	return false
}

func (m *Manager) languageServerMatchesActiveLocked() bool {
	_, ok := m.resolveServerLocked(m.activeFilePath)
	return ok
}
