package langserver

import (
	"context"
	"path/filepath"

	"crude/internal/fileuri"
	"crude/types/insight"
	"crude/types/setting"
	"crude/types/usertext"
)

func configuredCommand(spec setting.LSPServerSpec) string {
	if spec.ConfiguredCommand != "" {
		return spec.ConfiguredCommand
	}
	return spec.Command
}

func (m *Manager) serverExecutableLocked(state *lspClientState) string {
	if state.executable != "" {
		return state.executable
	}
	if filepath.IsAbs(state.cmd) {
		return state.cmd
	}
	if state.spec.Executable != "" {
		return state.spec.Executable
	}
	return m.toolExecutables[assemblyToolKey{state.spec.ServerID, configuredCommand(state.spec)}]
}

func (m *Manager) serverPriorityLocked(state *lspClientState) int {
	return m.settings.ServerPriority(configuredCommand(state.spec), m.serverExecutableLocked(state))
}

func (m *Manager) ensureServerLocked(key, rootURI string, spec setting.LSPServerSpec) *lspClientState {
	if state := m.states[key]; state != nil {
		return state
	}
	state := newServerState(rootURI, spec)
	state.epoch = m.settingsGeneration
	state.stopped = m.stoppedServers[key]
	m.states[key] = state
	return state
}

// ControlServers applies a workspace-wide action, or an action against exact
// observed server lifetimes. A stale selection never acts on a replacement.
func (m *Manager) ControlServers(ctx context.Context, request insight.LSPServerControl) error {
	switch request.Action {
	case "start", "stop", "restart":
	default:
		return usertext.InputError("Unknown language server action.")
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return err
	}
	if m.closed || request.WorkspaceRoot != m.workspaceRoot {
		return usertext.InputError("This workspace has changed. Open Language Tools again.")
	}
	if request.Action != "stop" && (!m.settings.Enabled || m.analysisErrorLocked() != nil) {
		return usertext.InputError("Language servers cannot start. Check Code Intelligence and workspace trust.")
	}
	if request.All {
		if len(request.Targets) != 0 || request.Tool != "" {
			return usertext.InputError("Select a tool or all servers, not both.")
		}
		switch request.Action {
		case "stop":
			m.stopLocked()
		case "start":
			m.startForWorkspaceLocked(m.workspaceRoot)
		case "restart":
			m.restartAllLocked(m.workspaceRoot)
		}
		return nil
	}
	if request.Tool != "" {
		if request.Action != "start" || len(request.Targets) != 0 || request.AssemblyGeneration == 0 || request.AssemblyGeneration != m.assembly.Generation || m.assemblyRequested != request.AssemblyGeneration {
			return usertext.InputError("The project's tools have changed. Refresh Language Tools.")
		}
		return m.startToolLocked(request.Tool)
	}
	if len(request.Targets) == 0 {
		return usertext.InputError("No language servers are selected.")
	}
	for _, target := range request.Targets {
		state := m.states[target.ID]
		if state != nil && !state.closing && state.epoch == m.settingsGeneration &&
			m.serverInstanceLocked(state) == target.InstanceID && state.teardownErr != nil {
			return usertext.InputError("Crude could not confirm that the previous server stopped. Open Workspace for details.")
		}
		if state == nil || state.closing || state.teardownErr != nil || state.epoch != m.settingsGeneration || m.serverInstanceLocked(state) != target.InstanceID || !canControlServer(state, request.Action) {
			return usertext.InputError("A selected server has changed. Check its current state in Language Tools.")
		}
	}
	for _, target := range request.Targets {
		if request.Action == "stop" {
			m.stopServerLocked(target.ID)
		} else {
			m.startServerLocked(target.ID, request.Action == "restart")
		}
	}
	return nil
}

func canControlServer(state *lspClientState, action string) bool {
	switch action {
	case "start":
		return state.stopped || state.status == insight.LSPIdle && !state.waiting
	case "restart":
		return !state.stopped && (state.status != insight.LSPIdle || state.waiting)
	case "stop":
		return !state.stopped && (state.status != insight.LSPIdle || state.waiting || state.manual)
	}
	return false
}

func (m *Manager) serverInstanceLocked(state *lspClientState) string {
	if !state.closing && !state.stopped && state.teardownErr == nil && (state.status == insight.LSPConnected || state.status == insight.LSPStarting || state.waiting) {
		return state.instance
	}
	return ""
}

func (m *Manager) startToolLocked(tool string) error {
	if m.inventory != nil {
		for _, group := range m.inventory.groups {
			spec := group.spec
			match := spec.Executable == tool || !filepath.IsAbs(tool) && configuredCommand(spec) == tool
			if !match || tool == "" {
				continue
			}
			state := m.ensureServerLocked(group.key, group.rootURI, spec)
			if canControlServer(state, "start") && !state.closing && state.teardownErr == nil {
				m.startServerLocked(group.key, false)
				return nil
			}
		}
	}
	return usertext.InputError("No project needs this server. Open a file that uses it, then try again.")
}

func (m *Manager) startServerLocked(key string, restart bool) {
	state := m.states[key]
	delete(m.stoppedServers, key)
	delete(m.crashes, key)
	if restart {
		root, _ := fileuri.ToPath(state.rootURI)
		m.invalidateCheckedResultsLocked(func(path, command, id string) bool {
			return id == key || id == "" && command == state.cmd && pathWithin(root, path)
		}, "The server was restarted. Crude will check this file again.")
		m.retireLocked(state)
		state.restarting = true
	} else {
		state.status, state.err = insight.LSPIdle, ""
	}
	state.stopped, state.manual = false, true
	m.requestProjectCheckLocked()
	m.recomputeActiveStatusLocked()
	m.bumpVersionLocked()
	m.signalLocked()
}

func (m *Manager) stopServerLocked(key string) {
	state := m.states[key]
	if m.stoppedServers == nil {
		m.stoppedServers = make(map[string]bool)
	}
	m.stoppedServers[key] = true
	state.stopped, state.manual = true, false
	m.retireLocked(state)
	m.clearServerDiagnosticsLocked(key)
	m.recomputeActiveStatusLocked()
	m.bumpVersionLocked()
	m.signalLocked()
}

func (m *Manager) rankQueuedServersLocked() {
	if m.analysisGovernor == nil {
		return
	}
	var ranks map[string]int
	for _, state := range m.states {
		if state.ticket != nil && state.lease == nil && state.instance != "" {
			if ranks == nil {
				ranks = make(map[string]int)
			}
			ranks[state.instance] = m.serverPriorityLocked(state)
		}
	}
	if len(ranks) != 0 {
		m.analysisGovernor.SetPriorities(m.analysisWorkspace, m.analysisGeneration, ranks)
	}
}
