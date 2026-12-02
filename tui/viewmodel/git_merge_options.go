package viewmodel

import (
	"context"
	"errors"
	"slices"

	"crude/core/shellport"
	"crude/tui/ui"
	"crude/workspace"
)

type gitIntegrationChoice struct {
	label string
	value workspace.GitPullStrategy
}

func gitIntegrationChoices(pull bool) []gitIntegrationChoice {
	choices := []gitIntegrationChoice{
		{"Merge", workspace.GitPullMerge}, {"Fast-forward only", workspace.GitPullFastForward},
		{"Always create a merge commit", workspace.GitMergeAlways}, {"Squash into staged changes", workspace.GitMergeSquash},
		{"Stop before the merge commit", workspace.GitMergeReview},
	}
	if pull {
		choices = append(choices, gitIntegrationChoice{"Rebase", workspace.GitPullRebase}, gitIntegrationChoice{"Merge and restore local edits", workspace.GitPullMergeStash}, gitIntegrationChoice{"Rebase and restore local edits", workspace.GitPullRebaseStash})
	}
	return choices
}

func (m *App) openGitMergeOptions(snapshot workspace.GitSnapshot, branch workspace.GitBranchSummary) {
	owner, seq := m.workspaceSwitchGen.Load(), m.gitRepositoryGen
	var items []ui.ContextMenuItem
	for _, choice := range gitIntegrationChoices(false) {
		items = append(items, ui.ContextMenuItem{Label: choice.label, Action: func() {
			if !m.gitPushCurrent(owner, snapshot.RepositoryRoot) || seq != m.gitRepositoryGen {
				return
			}
			m.runDetachedAsyncCmd(m.runGitRemote("Merge", "Finished merge step for "+branch.Name, func(ctx context.Context, s shellport.GitService) (workspace.GitSyncResult, error) {
				service, ok := s.(shellport.GitMergeOptions)
				if !ok {
					return workspace.GitSyncResult{}, errors.New("merge options are unavailable")
				}
				current, err := s.Snapshot(ctx)
				if err != nil {
					return workspace.GitSyncResult{}, err
				}
				if current.RepositoryRoot != snapshot.RepositoryRoot || current.Head != snapshot.Head || current.Branch != snapshot.Branch || current.Operation != "" || branch.Tip == "" || !slices.Contains(current.Branches, branch) {
					return workspace.GitSyncResult{}, workspace.ErrGitReviewStale
				}
				return service.MergeWithStrategy(ctx, branch.Tip, choice.value)
			}))
		}})
	}
	m.openGitPushMenu("Merge "+branch.Name+" into "+snapshot.Branch, items)
}
