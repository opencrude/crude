package viewmodel

import (
	"context"
	"errors"
	"path/filepath"
	"strings"

	tea "charm.land/bubbletea/v2"

	"crude/core/shellport"
	"crude/tui/screens/gitpanel"
	"crude/tui/ui"
	"crude/tui/window"
	"crude/workspace"
)

type gitBranchComparisonMsg struct {
	owner, selection                 uint64
	root, head, baseName, targetName string
	comparison                       workspace.GitBranchComparison
	err                              error
}

func (m *App) compareGitBranches(snapshot workspace.GitSnapshot, branch workspace.GitBranchSummary) tea.Cmd {
	query := workspace.GitBranchCompareQuery{Base: snapshot.Head, Target: "refs/heads/" + branch.Name}
	if branch.Remote {
		query.Target = "refs/remotes/" + branch.Name
	}
	return m.readGitComparison(snapshot, query, snapshot.Branch, branch.Name)
}

func (m *App) promptGitCommitComparison(target gitRefTarget, snapshot workspace.GitSnapshot, base string) {
	first := gitRefCommitDetail(base)
	m.openTextPrompt(ui.TextPromptGeneric, "Compare with "+first, "Enter the second revision: a branch, tag or commit.", "HEAD", func(value string) error {
		ref := strings.TrimSpace(value)
		if ref == "" {
			return errors.New("enter a branch, tag or commit")
		}
		if !m.gitRefTargetCurrent(target) || snapshot.Head != m.gitPanel.Snapshot().Head {
			return workspace.ErrGitReviewStale
		}
		query := workspace.GitBranchCompareQuery{Base: base, Target: ref}
		m.runDetachedAsyncCmd(m.readGitComparison(snapshot, query, first, ref))
		return nil
	})
}

func (m *App) readGitComparison(snapshot workspace.GitSnapshot, query workspace.GitBranchCompareQuery, first, second string) tea.Cmd {
	service, ok := m.gitPanelService().(shellport.GitHistory)
	if !ok || query.Base == "" {
		return nil
	}
	base := gitBranchComparisonMsg{owner: m.workspaceSwitchGen.Load(), selection: m.gitRepositoryGen, root: snapshot.RepositoryRoot, head: snapshot.Head, baseName: first, targetName: second}
	return m.clientIOCommand(context.Background(), func(ctx context.Context) tea.Msg {
		ctx, cancel := context.WithTimeout(ctx, defaultSourceControlTimeout)
		defer cancel()
		msg := base
		msg.comparison, msg.err = service.CompareBranches(ctx, query)
		return msg
	})
}

func (m *App) applyGitBranchComparison(msg gitBranchComparisonMsg) {
	if !m.gitPushCurrent(msg.owner, msg.root) || msg.selection != m.gitRepositoryGen || msg.head != m.gitPanel.Snapshot().Head || m.overlayHost.Top() != nil {
		return
	}
	if msg.err != nil {
		m.gitPanel.SetError(msg.err)
		return
	}
	comparison := msg.comparison
	if comparison.RepositoryRoot != msg.root {
		m.gitPanel.SetError(workspace.ErrGitReviewStale)
		return
	}
	if msg.targetName == comparison.TargetHash {
		msg.targetName = gitRefCommitDetail(comparison.TargetHash)
	}
	versions := gitRefStashSubject(msg.baseName + " → " + msg.targetName)
	history := []ui.ContextMenuItem{m.gitLogRangeItem("Only on "+msg.baseName, msg.owner, msg.selection, msg.root, comparison.BaseHash, comparison.TargetHash), m.gitLogRangeItem("Only on "+msg.targetName, msg.owner, msg.selection, msg.root, comparison.TargetHash, comparison.BaseHash)}
	history[0].Disabled = comparison.Behind == 0
	history[1].Disabled = comparison.Ahead == 0
	history[0].Detail = gitCountNoun(comparison.Behind, "commit")
	history[1].Detail = gitCountNoun(comparison.Ahead, "commit")
	var items []ui.ContextMenuItem
	for _, change := range comparison.Changes {
		label := gitRefStashSubject(change.Path)
		detail := map[string]string{"A": "Added", "D": "Deleted", "M": "Modified", "R": "Renamed", "C": "Copied", "T": "Type changed"}[change.Code]
		if change.OriginalPath != "" {
			detail += " · " + gitRefStashSubject(change.OriginalPath)
		}
		file := workspace.GitRevisionFile{Base: comparison.BaseHash, Target: comparison.TargetHash, Change: change}
		items = append(items, ui.ContextMenuItem{Label: label, Detail: detail, Action: func() {
			if !m.gitPushCurrent(msg.owner, msg.root) || msg.selection != m.gitRepositoryGen {
				return
			}
			m.runDetachedAsyncCmd(m.openGitRevisionFile(msg.root, versions, file))
		}})
	}
	if len(items) == 0 {
		items = append(items, ui.ContextMenuItem{Label: "No file differences", Disabled: true})
	}
	m.openContextMenuState(tea.Mouse{X: max(0, m.width/2-26), Y: m.shellTopRow()}, &ui.ContextMenuState{Title: "Compare revisions: " + gitRefStashSubject(filepath.Base(msg.root)), SearchPlaceholder: "Find a changed file", Sections: []ui.ContextMenuSection{{SectionLabel: gitRefStashSubject(filepath.Base(msg.root)) + " · " + versions, Searchable: true, Items: items}, {SectionLabel: "Commit history", Items: history}, {Items: []ui.ContextMenuItem{{Label: "Close"}}}}})
}

func (m *App) openGitRevisionFile(root, versions string, file workspace.GitRevisionFile) tea.Cmd {
	resource := window.Resource{Kind: window.ResourceGitReview, ID: strings.Join([]string{"revisions", root, file.Base, file.Target, file.Change.OriginalPath, file.Change.Path}, "\x00")}
	view := m.openGitReviewTab(resource, gitRefStashSubject(filepath.Base(file.Change.Path))+" (revision diff)")
	view.revisionNames = versions
	view.revisions = &file
	view.root = root
	view.service = m.gitPanelService()
	view.screen.ShowRevisionFile(view.revisionLabel(), nil)
	view.screen.SetLoading(true)
	m.activateGitReviewTab(view)
	return m.inspectGitCommitInto(workspace.GitCommitSummary{}, view)
}

func (v *gitReviewView) revisionLabel() string {
	return gitRefStashSubject(filepath.Base(v.root)) + " · " + v.revisionNames
}

func (m *App) gitLogRangeItem(label string, owner, seq uint64, root, include, exclude string) ui.ContextMenuItem {
	return ui.ContextMenuItem{Label: label, Detail: gitRefCommitDetail(exclude) + ".." + gitRefCommitDetail(include), Action: func() {
		if !m.gitPushCurrent(owner, root) || seq != m.gitRepositoryGen || !m.gitPanelOpen() {
			return
		}
		m.cancelGitLog()
		m.cancelGitLogPreview()
		m.gitPanel.SetMode(gitpanel.ModeHistory)
		m.gitPanel.TakePendingFocus()
		m.focusGitPanelControl(m.gitPanel.PreferredFocus())
		m.gitLog = gitLogState{owner: m.currentGitLogOwner(), sequence: m.gitLog.sequence + 1, query: workspace.GitLogQuery{Ref: include, ExcludeCommit: exclude}}
		m.runDetachedAsyncCmd(m.readGitLog(false))
	}}
}

func (m *App) gitTrackingLogItems(msg gitRepositoriesMsg) []ui.ContextMenuItem {
	s := m.gitPanel.Snapshot()
	for _, b := range s.Branches {
		if b.Remote && b.Name == s.Upstream && b.Tip != "" && s.Head != "" {
			return []ui.ContextMenuItem{m.gitLogRangeItem("Incoming commits", msg.owner, msg.sequence, s.RepositoryRoot, b.Tip, s.Head),
				m.gitLogRangeItem("Outgoing commits", msg.owner, msg.sequence, s.RepositoryRoot, s.Head, b.Tip)}
		}
	}
	return nil
}
