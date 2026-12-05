package langserver

import (
	"crude/insight/governor"
	"crude/lsp/lspclient"
	"crude/types/insight"
	"crude/types/setting"
)

// AssemblyFence names the project setup that a tool review described. A tool
// decision may take effect only while the manager still holds exactly this setup.
type AssemblyFence struct {
	// Root is the project folder.
	Root string
	// RootIdentity is the verified identity of that folder.
	RootIdentity string
	// Generation is the assembly generation that the review described.
	Generation uint64
}

// reviewedLocked reports whether the manager still holds the reviewed setup.
func (m *Manager) reviewedLocked(f AssemblyFence) bool {
	return !m.closed && m.workspaceRoot == f.Root && m.analysisTrustedLocked() &&
		m.analysisRootIdentity == f.RootIdentity && m.assemblyRequested == f.Generation &&
		m.assembly.Generation == f.Generation
}

// ReviewedAssembly returns a copy of the assembly plan when the manager still
// holds the setup that the review described.
func (m *Manager) ReviewedAssembly(f AssemblyFence) (insight.AssemblyPlan, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if !m.reviewedLocked(f) {
		return insight.AssemblyPlan{}, false
	}
	return insight.CloneAssemblyPlan(m.assembly), true
}

// AssemblySnapshot returns a copy of the current assembly plan and the
// settings generation it was made under.
func (m *Manager) AssemblySnapshot() (plan insight.AssemblyPlan, policyGeneration uint64) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return insight.CloneAssemblyPlan(m.assembly), m.settingsGeneration
}

// HoldReviewedAssembly reports whether the manager still holds the reviewed
// setup under the settings generation the review saw. With refresh set, it also
// discards the discovered project listing and plans the assembly again, in the
// same step as the check.
func (m *Manager) HoldReviewedAssembly(f AssemblyFence, policyGeneration uint64, refresh bool) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	if !m.reviewedLocked(f) || m.settingsGeneration != policyGeneration {
		return false
	}
	if refresh {
		m.discovery = nil
		m.assemblyActive = true
		m.requestAssemblyLocked()
	}
	return true
}

// ToolCheck is what a project tool check needs to start a server the way the
// manager would start it.
type ToolCheck struct {
	// Settings is a private copy of the language settings.
	Settings setting.LSP
	// lspclient.Runtime creates the transport client for the check.
	Runtime lspclient.Runtime
	// Governor admits the check against the analysis budget.
	Governor *governor.Governor
	// Owner names the workspace generation; the caller sets Producer.
	Owner governor.Owner
	// MaxServers is the server limit that the check must respect.
	MaxServers int
}

// BeginToolCheck captures the launch context for one tool check and keeps the
// analysis retained while the check runs.
func (m *Manager) BeginToolCheck() ToolCheck {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.analysisRetained = true
	return ToolCheck{
		Settings:   setting.CloneLSP(m.settings),
		Runtime:    m.runtime,
		Governor:   m.analysisGovernor,
		Owner:      governor.Owner{Workspace: m.analysisWorkspace, Generation: m.analysisGeneration},
		MaxServers: m.settings.MaxServers,
	}
}

// LeaseClient wraps client so that release runs once, after a verified Stop.
// An unverified stop keeps the lease held.
func LeaseClient(client lspclient.Client, release func()) lspclient.Client {
	return &leasedClient{Client: client, release: release}
}
