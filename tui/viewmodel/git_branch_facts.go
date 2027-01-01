package viewmodel

import (
	"context"
	"slices"

	tea "charm.land/bubbletea/v2"

	"crude/core/shellport"
	"crude/workspace/gitrepo"
)

// The Branches tab shows the last commit of each branch and its distance from
// the server. Git walks commits for that, so the shell reads it only while the
// tab is on show, and again only after a branch moved.

type gitBranchFactsState struct {
	workspace uint64
	root      string
	source    string
	status    uint64 // the status that branches came from
	branches  []gitrepo.BranchSummary
	read      bool // for these branches
	sequence  uint64
	cancel    context.CancelFunc
}

type gitBranchFactsMsg struct {
	sequence uint64
	facts    []gitrepo.BranchFact
	err      error
}

func (m *App) drainGitBranchFacts() tea.Cmd {
	if m.git.panel == nil || !m.gitPanelOpen() || !m.git.panel.BranchesVisible() {
		return nil
	}
	state, snapshot, workspace := &m.git.branchFacts, m.git.panel.Snapshot(), m.workspaces.switchGen.Load()
	same := state.workspace == workspace && state.root == snapshot.RepositoryRoot && state.source == snapshot.SourceID
	if same && state.read && (state.status == snapshot.Sequence || slices.Equal(state.branches, snapshot.Branches)) {
		state.status = snapshot.Sequence
		return nil
	}
	service, ok := m.gitPanelService().(shellport.GitBranchFacts)
	if !ok || snapshot.RepositoryRoot == "" {
		return nil
	}
	if state.cancel != nil {
		state.cancel()
	}
	if !same {
		m.git.panel.SetBranchFacts(nil)
	}
	ctx, cancel := context.WithTimeout(context.Background(), defaultSourceControlTimeout)
	*state = gitBranchFactsState{workspace: workspace, root: snapshot.RepositoryRoot, source: snapshot.SourceID, status: snapshot.Sequence,
		branches: snapshot.Branches, read: true, sequence: state.sequence + 1, cancel: cancel}
	sequence := state.sequence
	return m.clientIOCommand(ctx, func(ctx context.Context) tea.Msg {
		defer cancel()
		facts, err := service.BranchFacts(ctx)
		return gitBranchFactsMsg{sequence: sequence, facts: facts, err: err}
	})
}

// applyGitBranchFacts shows the facts. The names of the branches are on show
// without them, so a failure only goes to the log.
func (m *App) applyGitBranchFacts(msg gitBranchFactsMsg) {
	state := &m.git.branchFacts
	if msg.sequence != state.sequence || state.workspace != m.workspaces.switchGen.Load() || m.git.panel == nil || m.git.panel.Snapshot().RepositoryRoot != state.root {
		return
	}
	state.cancel = nil
	if msg.err != nil {
		m.shellLog("WARN", "GIT", "branch_facts_failed", "error", msg.err.Error())
		return
	}
	m.git.panel.SetBranchFacts(msg.facts)
}
