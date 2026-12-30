package viewmodel

import (
	"context"
	"errors"
	"slices"

	tea "charm.land/bubbletea/v2"

	"crude/workspace/gitrepo"

	"crude/core/shellport"
	"crude/tui/ui"
)

type gitIntegrationChoice struct {
	label string
	value gitrepo.PullStrategy
}

func gitIntegrationChoices(pull bool) []gitIntegrationChoice {
	choices := []gitIntegrationChoice{
		{"Merge", gitrepo.PullMerge}, {"Fast-forward only", gitrepo.PullFastForward},
		{"Always create a merge commit", gitrepo.MergeAlways}, {"Squash into staged changes", gitrepo.MergeSquash},
		{"Stop before the merge commit", gitrepo.MergeReview},
	}
	if pull {
		choices = append(choices, gitIntegrationChoice{"Rebase", gitrepo.PullRebase}, gitIntegrationChoice{"Merge and restore local edits", gitrepo.PullMergeStash}, gitIntegrationChoice{"Rebase and restore local edits", gitrepo.PullRebaseStash})
	}
	return choices
}

func (m *App) openGitMergeOptions(snapshot gitrepo.Snapshot, branch gitrepo.BranchSummary) {
	owner, seq := m.workspaces.switchGen.Load(), m.git.repositoryGen
	var items []ui.ContextMenuItem
	for _, choice := range gitIntegrationChoices(false) {
		items = append(items, ui.ContextMenuItem{Label: choice.label, Action: func() {
			if m.gitPushCurrent(owner, snapshot.RepositoryRoot) && seq == m.git.repositoryGen {
				m.runDetachedAsyncCmd(m.integrateGitBranch("Merge", "Finished merge step for "+branch.Name, snapshot, branch, choice.value))
			}
		}})
	}
	m.openGitMenu("Merge "+branch.Name+" into "+snapshot.Branch, items)
}

// integrateGitBranch merges or rebases with the exact branch tip that the
// person saw, and only while the current branch is still the same.
func (m *App) integrateGitBranch(label, done string, snapshot gitrepo.Snapshot, branch gitrepo.BranchSummary, strategy gitrepo.PullStrategy) tea.Cmd {
	return m.runGitRemote(label, done, func(ctx context.Context, s shellport.GitService) (gitrepo.SyncResult, error) {
		service, ok := s.(shellport.GitMergeOptions)
		if !ok {
			return gitrepo.SyncResult{}, errors.New("merge options are unavailable")
		}
		current, err := s.Snapshot(ctx)
		if err != nil {
			return gitrepo.SyncResult{}, err
		}
		if current.RepositoryRoot != snapshot.RepositoryRoot || current.Head != snapshot.Head || current.Branch != snapshot.Branch || current.Operation != "" || branch.Tip == "" || !slices.Contains(current.Branches, branch) {
			return gitrepo.SyncResult{}, gitrepo.ErrReviewStale
		}
		return service.MergeWithStrategy(ctx, branch.Tip, strategy)
	})
}
