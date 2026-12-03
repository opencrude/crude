package workspace

import (
	"fmt"
	"unicode"
	"unicode/utf8"

	"crude/insight/governor"
	"crude/types/insight"
	"crude/types/setting"
)

const analysisIdentityUnavailable = "Language servers could not check this folder. Check access to the folder, then retry."

type analysisBindingObservation uint8

const (
	analysisBindingUnchanged analysisBindingObservation = iota
	analysisBindingUnreadable
	analysisBindingVerified
)

// SetAnalysisPolicy installs the human-owned root binding without filesystem I/O.
// Replaying the same persisted choice cannot repair a failed identity check.
func (m *LSPManager) SetAnalysisPolicy(settings setting.WorkspaceAnalysis, rootIdentity string) {
	m.setAnalysisPolicy(settings, rootIdentity, analysisBindingUnchanged)
}

func (m *LSPManager) setAnalysisPolicy(settings setting.WorkspaceAnalysis, rootIdentity string, observation analysisBindingObservation) {
	settings = setting.NormalizeWorkspaceAnalysis(settings)
	m.mu.Lock()
	defer m.mu.Unlock()
	// A repeated settings projection may still carry an earlier observation.
	// Keep the worker's newer result unless a human just verified the grant.
	if m.closed || m.analysisSettings == settings && m.analysisRootIdentity == rootIdentity &&
		(observation != analysisBindingVerified || m.analysisBlocked == "") {
		return
	}
	m.analysisSettings, m.analysisRootIdentity = settings, rootIdentity
	m.analysisBlocked = ""
	m.analysisRetry = false
	if settings.Trusted() && !validAnalysisIdentity(rootIdentity) {
		m.analysisBlocked = "language servers could not start; this folder cannot be verified; trust this folder again in Workspace settings"
	} else if settings.Trusted() && observation == analysisBindingUnreadable {
		m.analysisBlocked = analysisIdentityUnavailable
	}
	m.analysisBoundaryLocked("Workspace analysis execution policy changed.")
}

func validAnalysisIdentity(identity string) bool {
	if identity == "" || len(identity) > 512 || !utf8.ValidString(identity) {
		return false
	}
	for _, r := range identity {
		if unicode.IsControl(r) {
			return false
		}
	}
	return true
}

// AnalysisPolicy returns effective execution authority. An unreadable folder
// stays restricted without treating an existing choice as missing.
func (m *LSPManager) AnalysisPolicy() setting.WorkspaceAnalysis {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.analysisBlocked == analysisIdentityUnavailable {
		return setting.WorkspaceAnalysis{Trust: setting.AnalysisRestricted}
	}
	if !m.analysisTrustedLocked() {
		return setting.DefaultWorkspaceAnalysis()
	}
	return m.analysisSettings
}

func (m *LSPManager) analysisTrustedLocked() bool {
	return m.analysisSettings.Trusted() &&
		validAnalysisIdentity(m.analysisRootIdentity) && m.analysisBlocked == ""
}

func (m *LSPManager) analysisErrorLocked() error {
	if m.analysisBlocked != "" {
		return fmt.Errorf("%s", m.analysisBlocked)
	}
	if !m.analysisTrustedLocked() {
		return fmt.Errorf("language servers do not run in restricted mode; trust this folder to start them")
	}
	if m.analysisGovernor == nil {
		return fmt.Errorf("language servers could not start; the process service is unavailable; reopen this workspace and try again")
	}
	if m.analysisGovernorError != "" {
		return fmt.Errorf("language servers could not start; the process service reported an error; reopen this workspace and try again: %s", m.analysisGovernorError)
	}
	return nil
}

func (m *LSPManager) analysisBoundaryLocked(reason string) {
	m.settingsGeneration++
	// A new analysis boundary may answer closed files differently.
	m.invalidateCheckedResultsLocked(func(string, string, string) bool { return true }, reason)
	m.advanceContextLocked(reason)
	m.docSymbols = make(map[string][]insight.LSPSymbol)
	m.symbolCount, m.symbolsCached = 0, false
	m.cancelUpdatesLocked()
	for _, state := range m.states {
		m.retireLocked(state)
	}
	for _, doc := range m.documents {
		doc.key, doc.opened = "", false
	}
	m.recomputeActiveStatusLocked()
	if len(m.states) > 0 || len(m.documents) > 0 {
		m.signalLocked()
	}
	// This boundary also supersedes a watch-recovery debounce captured under
	// the previous policy. Own a new scan instead of leaving "scanning" with
	// no current worker after that old callback rejects its generation.
	m.requestAssemblyLocked()
}

// SetAnalysisGovernor binds the core's shared capacity authority. No fallback
// governor is created by a manager. A retained lifetime must never change owners.
func (m *LSPManager) SetAnalysisGovernor(g *governor.Governor, workspaceID, generation string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if g == nil || !validAnalysisOwnerID(workspaceID) || !validAnalysisOwnerID(generation) {
		return fmt.Errorf("analysis governor requires a core authority and valid workspace/generation identities")
	}
	if m.analysisGovernor == g && m.analysisWorkspace == workspaceID && m.analysisGeneration == generation {
		return nil
	}
	if m.closed || m.analysisRetained {
		return fmt.Errorf("analysis governor cannot be replaced after work is retained")
	}
	if err := g.ConfigureWorkspace(workspaceID, m.settings.MaxServers); err != nil {
		return err
	}
	m.analysisGovernor, m.analysisWorkspace, m.analysisGeneration = g, workspaceID, generation
	m.analysisGovernorError = ""
	m.recomputeActiveStatusLocked()
	return nil
}

func validAnalysisOwnerID(id string) bool {
	if len(id) == 0 || len(id) > governor.MaxIDBytes {
		return false
	}
	for _, c := range id {
		switch {
		case c >= 'a' && c <= 'z', c >= 'A' && c <= 'Z', c >= '0' && c <= '9',
			c == '.', c == '_', c == ':', c == '-':
		default:
			return false
		}
	}
	return true
}

// checkAnalysisRootLocked temporarily drops mu for native metadata I/O. Its
// caller must revalidate any document/state pointers after it returns. Identity
// metadata detects observed replacement; it is not a sandbox or TOCTOU immunity.
func (m *LSPManager) checkAnalysisRootLocked() bool {
	if m.closed || m.paused || (m.analysisErrorLocked() != nil && m.analysisBlocked != analysisIdentityUnavailable) {
		return false
	}
	root, binding, epoch := m.workspaceRoot, m.analysisRootIdentity, m.settingsGeneration
	identity := m.analysisIdentity
	// Even metadata work belongs to this governor binding; replacement must not
	// race its off-lock return and silently transfer the launch to a new owner.
	m.analysisRetained = true
	m.mu.Unlock()
	actual, err := identity(root)
	m.mu.Lock()
	if epoch != m.settingsGeneration || root != m.workspaceRoot || m.closed || m.paused {
		return false
	}
	if err != nil || actual != binding {
		m.analysisBlocked = "language servers could not start; this folder changed; trust this folder again in Workspace settings"
		if err != nil {
			m.analysisBlocked = analysisIdentityUnavailable
		}
		m.analysisBoundaryLocked(m.analysisBlocked)
		return false
	}
	if m.analysisBlocked == analysisIdentityUnavailable {
		m.analysisBlocked = ""
		m.analysisBoundaryLocked("The saved workspace identity was verified again.")
	}
	return m.analysisErrorLocked() == nil
}

// startAdmission is called immediately before native spawn. Only memory and
// exact owner/epoch checks run here; the worker already observed root metadata.
func (m *LSPManager) startAdmission(key string, state *lspClientState, epoch uint64) func() error {
	return func() error {
		m.mu.Lock()
		defer m.mu.Unlock()
		if err := m.analysisErrorLocked(); err != nil {
			return err
		}
		if m.closed || m.paused || epoch != m.settingsGeneration || m.states[key] != state ||
			state.closing || state.stopped || state.lease == nil || !m.keyWantedLocked(key) {
			return fmt.Errorf("language server could not start; workspace settings changed; start language servers again")
		}
		return nil
	}
}
