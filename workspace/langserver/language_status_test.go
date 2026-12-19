package langserver

import (
	"errors"
	"path/filepath"
	"strings"
	"testing"

	"crude/types/insight"
	"crude/types/setting"
)

// A retained failed process takes precedence over a connected server. Its
// name must come from the same state as the failure, even with an active file.
func TestLanguageStatusNamesTheRetainedFailedServer(t *testing.T) {
	for _, mode := range []string{"no active file", "connected active file", "waiting active file"} {
		t.Run(mode, func(t *testing.T) {
			m, _, root := lifecycleManager(t)
			m.mu.Lock()
			m.states["failed"] = &lspClientState{cmd: "failed-server", status: insight.LSPFailed, teardownErr: errors.New("shutdown timed out")}
			m.states["healthy"] = &lspClientState{cmd: "healthy-server", status: insight.LSPConnected}
			if mode != "no active file" {
				m.activeFilePath = filepath.Join(root, "active.py")
				m.documents[m.activeFilePath] = &lspDocument{key: "healthy"}
			}
			if mode == "waiting active file" {
				m.states["healthy"].waiting = true
			}
			m.recomputeActiveStatusLocked()
			got := m.language
			m.mu.Unlock()
			if !strings.Contains(got.Message, "failed-server") || strings.Contains(got.Message, "healthy-server") {
				t.Fatalf("failure named the wrong server: %+v", got)
			}
		})
	}
}

func TestStoppedServerActionUsesShortName(t *testing.T) {
	m, r, root := lifecycleManager(t)
	path := filepath.Join(root, "main.go")
	editorSource(t, m, path, "package main")
	m.SetActiveFile(path)
	awaitLSP(t, func() bool {
		clients := r.Snapshot()
		return len(clients) == 1 && len(clients[0].Snapshot()) == 1
	})
	id := m.ServerHealthSnapshots()[0].ID
	if !m.StopServer(id) {
		t.Fatal("stop was not admitted")
	}
	awaitLSP(t, func() bool {
		health := m.ServerHealthSnapshots()
		return len(health) == 1 && health[0].Status == "Stopped"
	})
	m.mu.Lock()
	m.states[id].cmd = filepath.Join(root, "long", "path", "server.exe")
	m.recomputeActiveStatusLocked()
	got := m.language
	m.mu.Unlock()
	if got.ServerID != id || got.ActionLabel != "Start server.exe" || strings.Contains(got.Message, root) {
		t.Fatalf("the start action did not keep its identity and short name: %+v", got)
	}
}

func TestLanguageStatusOwnerStates(t *testing.T) {
	for _, tc := range []struct {
		name   string
		setup  func(*Manager, string)
		state  insight.LanguageServiceState
		label  string
		action insight.LanguageServiceAction
	}{
		{"restricted", func(m *Manager, _ string) { m.analysisSettings = setting.WorkspaceAnalysis{} }, insight.LanguageRestricted, "Restricted mode", insight.LanguageActionTrustFolder},
		{"blocked", func(m *Manager, _ string) {
			m.analysisBlocked = "Language servers could not start. This folder changed. Trust this folder again."
		}, insight.LanguageFailed, "Language server failed", insight.LanguageActionTrustFolder},
		{"governor", func(m *Manager, _ string) { m.analysisGovernor = nil }, insight.LanguageFailed, "Language server failed", insight.LanguageActionNone},
		{"disabled", func(m *Manager, _ string) { m.settings.Enabled = false }, insight.LanguageOff, "Language servers off", insight.LanguageActionOpenSettings},
		{"stopped", func(m *Manager, _ string) { m.paused = true }, insight.LanguageOff, "Language servers stopped", insight.LanguageActionStartServers},
		{"idle", func(m *Manager, _ string) {}, insight.LanguageIdle, "", insight.LanguageActionNone},
		{"no server", func(m *Manager, root string) {
			m.activeFilePath = filepath.Join(root, "notes.unknownext")
			m.documents[m.activeFilePath] = &lspDocument{}
		}, insight.LanguageNoServer, "", insight.LanguageActionOpenSettings},
		{"starting", func(m *Manager, _ string) { m.activeStatus = insight.LSPStarting }, insight.LanguageStarting, "Checking…", insight.LanguageActionNone},
		{"ready", func(m *Manager, _ string) { m.activeStatus = insight.LSPConnected }, insight.LanguageReady, "", insight.LanguageActionNone},
		{"failed", func(m *Manager, _ string) { m.activeStatus = insight.LSPFailed; m.activeError = "not found" }, insight.LanguageFailed, "Language server failed", insight.LanguageActionRestartServer},
		{"large", func(m *Manager, _ string) {
			m.activeStatus = insight.LSPIdle
			m.activeError = "Document exceeds the configured LSP size limit."
			m.activeFilePath = "large-source"
			m.settings.MaxDocumentBytes = 4
			m.documents[m.activeFilePath] = &lspDocument{text: "12345"}
		}, insight.LanguageFailed, "Language server failed", insight.LanguageActionOpenSettings},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m, _, root := lifecycleManager(t)
			m.mu.Lock()
			tc.setup(m, root)
			m.recomputeLanguageStatusLocked()
			got := m.language
			m.mu.Unlock()
			if got.State != tc.state || got.Label != tc.label || got.Action != tc.action || got.Message == "" {
				t.Fatalf("status = %+v", got)
			}
			for _, banned := range []string{"pending", "unverified", "partial", "grant", "admission", "publication", "generation", "hidden", "Static only", "Project execution", "Syntax shared"} {
				if strings.Contains(got.Label+" "+got.Message+" "+got.ActionLabel, banned) {
					t.Fatalf("internal wording %q: %+v", banned, got)
				}
			}
		})
	}
}

func TestWaitingLanguageServerIsNotReportedAsLargeOrFailed(t *testing.T) {
	m, r, root := lifecycleManager(t)
	settings := m.Settings()
	settings.MaxServers = 1
	m.SetSettings(settings)
	first := filepath.Join(root, "first.go")
	second := filepath.Join(root, "second.py")
	editorSource(t, m, first, "first")
	awaitLSP(t, func() bool {
		clients := r.Snapshot()
		return len(clients) == 1 && len(clients[0].Snapshot()) == 1
	})
	editorSource(t, m, second, "second")
	m.SetActiveFile(second)
	awaitLSP(t, func() bool {
		for _, server := range m.ServerHealthSnapshots() {
			if server.Status == "Waiting for slot" {
				return true
			}
		}
		return false
	})
	view := m.ProjectInsights()
	if view.ServerFailed || view.Language.State != insight.LanguageWaiting ||
		view.Language.Label != "Waiting to start" || !strings.Contains(view.Language.Message, "limit") ||
		strings.Contains(view.Language.Message, "too large") {
		t.Fatalf("process capacity was misreported as a file or server failure: %+v", view)
	}
	// The message names the limit that is in the way and the control that changes it.
	if !strings.Contains(view.Language.Message, "limit of 1 language server.") || !strings.Contains(view.Language.Message, "Server limit") ||
		view.Language.Action != insight.LanguageActionOpenSettings {
		t.Fatalf("the workspace limit is not named with its setting: %+v", view.Language)
	}
	for _, server := range m.ServerHealthSnapshots() {
		if server.Status == "Waiting for slot" && server.Error != "" {
			t.Fatalf("a queued server carries a failure into Problems: %+v", server)
		}
	}
	closeEditor(t, m, first)
	awaitLSP(t, func() bool { return m.ServerReady() })
	if view := m.ProjectInsights(); view.ServerFailed || view.Language.State != insight.LanguageReady {
		t.Fatalf("released capacity did not clear the waiting explanation: %+v", view)
	}
}

// The reported case: with the default settings, the second or third language
// of an ordinary project stayed at "Waiting to start" for as long as the first
// language's files were open.
func TestDefaultLimitsRunOneServerForEachOpenLanguage(t *testing.T) {
	m, r, root := lifecycleManager(t)
	names := []string{"index.tsx", "app.json", "main.go", "tool.py"}
	for _, name := range names {
		editorSource(t, m, filepath.Join(root, name), name)
	}
	m.SetActiveFile(filepath.Join(root, "app.json"))
	awaitLSP(t, func() bool { return len(r.Snapshot()) == len(names) && m.ServerReady() })
	for _, server := range m.ServerHealthSnapshots() {
		if server.Status == "Waiting for slot" {
			t.Fatalf("a language of an ordinary project waits for a server: %+v", server)
		}
	}
	if view := m.ProjectInsights(); view.Language.State != insight.LanguageReady {
		t.Fatalf("the active file has no running language server: %+v", view.Language)
	}
}

// A server that waits behind the ceiling shared by all workspaces must not send
// the user to a workspace setting that cannot help.
func TestWaitingBehindOtherWorkspacesDoesNotBlameThisWorkspaceLimit(t *testing.T) {
	g := analysisGovernor(t, 1)
	m, _, root := analysisManager(t, g, "status-workspace", "status-generation")
	lease := blockAnalysisCapacity(t, g)
	path := filepath.Join(root, "main.go")
	editorSource(t, m, path, "package main")
	m.SetActiveFile(path)
	awaitLSP(t, func() bool { return m.ProjectInsights().Language.Label == "Waiting to start" })
	status := m.ProjectInsights().Language
	if !strings.Contains(status.Message, "across workspaces") || strings.Contains(status.Message, "Server limit") ||
		status.Action != "" || status.ActionLabel != "" {
		t.Fatalf("the shared ceiling is reported as this workspace's limit: %+v", status)
	}
	lease.Release()
	awaitLSP(t, func() bool { return m.ServerReady() })
	if status := m.ProjectInsights().Language; status.State != insight.LanguageReady {
		t.Fatalf("released capacity did not start the server: %+v", status)
	}
}

// With one server stopped, the file's status starts only that server. Start
// all would undo the user's explicit Stop of every other server.
func TestStoppedFileServerOffersItsOwnStart(t *testing.T) {
	m, r, root := lifecycleManager(t)
	goFile, pyFile := filepath.Join(root, "main.go"), filepath.Join(root, "tool.py")
	editorSource(t, m, goFile, "package main\n")
	editorSource(t, m, pyFile, "print(1)\n")
	awaitLSP(t, func() bool { return len(r.Snapshot()) == 2 && len(m.ServerHealthSnapshots()) == 2 })
	stop := insight.LSPServerControl{WorkspaceRoot: root, Action: "stop"}
	for _, health := range m.ServerHealthSnapshots() {
		awaitLSP(t, func() bool {
			for _, now := range m.ServerHealthSnapshots() {
				if now.ID == health.ID && now.InstanceID != "" {
					stop.Targets = append(stop.Targets, insight.LSPServerTarget{ID: now.ID, InstanceID: now.InstanceID})
					return true
				}
			}
			return false
		})
	}
	if err := m.ControlServers(t.Context(), stop); err != nil {
		t.Fatal(err)
	}
	m.SetActiveFile(goFile)
	// While the old instance closes there is nothing to start yet.
	var language insight.LanguageServiceStatus
	awaitLSP(t, func() bool {
		language = m.ProjectInsights().Language
		if language.Label == "Language server stopping" && language.Action != insight.LanguageActionNone {
			t.Fatalf("a closing server offered an action: %+v", language)
		}
		return language.Label == "Language server stopped"
	})
	if language.Action != insight.LanguageActionStartServer || language.ServerID == "" ||
		!strings.HasPrefix(language.ActionLabel, "Start ") || language.ActionLabel == "Start Language Servers" {
		t.Fatalf("a stopped file server offered a workspace action: %+v", language)
	}
	start := insight.LSPServerControl{WorkspaceRoot: root, Action: "start", Targets: []insight.LSPServerTarget{{ID: language.ServerID}}}
	if err := m.ControlServers(t.Context(), start); err != nil {
		t.Fatal(err)
	}
	awaitLSP(t, func() bool {
		started, stopped := false, false
		for _, health := range m.ServerHealthSnapshots() {
			started = started || health.ID == language.ServerID && health.InstanceID != ""
			stopped = stopped || health.ID != language.ServerID && health.Status == "Stopped" && health.InstanceID == ""
		}
		return started && stopped
	})
}
