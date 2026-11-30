package viewmodel

import (
	"context"
	"fmt"

	tea "charm.land/bubbletea/v2"

	"crude/core/shellport"
	"crude/tui/ui"
	"crude/workspace"
)

type gitBranchComparisonMsg struct {
	owner, selection uint64
	root, head       string
	comparison       workspace.GitBranchComparison
	err              error
}

func (m *App) compareGitBranches(snapshot workspace.GitSnapshot, branch workspace.GitBranchSummary) tea.Cmd {
	service, ok := m.gitPanelService().(shellport.GitHistory)
	if !ok || snapshot.Head == "" {
		return nil
	}
	query := workspace.GitBranchCompareQuery{Base: snapshot.Head, Target: "refs/heads/" + branch.Name}
	if branch.Remote {
		query.Target = "refs/remotes/" + branch.Name
	}
	base := gitBranchComparisonMsg{owner: m.workspaceSwitchGen.Load(), selection: m.gitRepositoryGen, root: snapshot.RepositoryRoot, head: snapshot.Head}
	return m.clientIOCommand(context.Background(), func(ctx context.Context) tea.Msg {
		ctx, cancel := context.WithTimeout(ctx, defaultSourceControlTimeout)
		defer cancel()
		msg := base
		msg.comparison, msg.err = service.CompareBranches(ctx, query)
		return msg
	})
}

func (m *App) applyGitBranchComparison(msg gitBranchComparisonMsg) {
	if !m.gitPushCurrent(msg.owner, msg.root) || msg.selection != m.gitRepositoryGen || msg.head != m.gitPanel.Snapshot().Head {
		return
	}
	if msg.err != nil {
		m.gitPanel.SetError(msg.err)
		return
	}
	comparison := msg.comparison
	items := []ui.ContextMenuItem{{Label: fmt.Sprintf("%d ahead, %d behind", comparison.Ahead, comparison.Behind), Disabled: true}}
	for _, change := range comparison.Changes {
		items = append(items, ui.ContextMenuItem{Label: change.Path, Detail: change.Code, Disabled: true})
	}
	m.openGitPushMenu("Branch comparison", items)
}
