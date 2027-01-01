package viewmodel

import (
	"context"
	"errors"
	"path/filepath"
	"strings"

	"crude/workspace/gitrepo"

	tea "charm.land/bubbletea/v2"

	"crude/core/shellport"
	"crude/tui/screens/gitpanel"
	"crude/tui/ui"
	"crude/tui/window"
)

type gitBranchComparisonMsg struct {
	owner, selection                 uint64
	root, head, baseName, targetName string
	comparison                       gitrepo.BranchComparison
	err                              error
}

func (m *App) compareGitBranches(snapshot gitrepo.Snapshot, branch gitrepo.BranchSummary) tea.Cmd {
	query := gitrepo.BranchCompareQuery{Base: snapshot.Head, Target: "refs/heads/" + branch.Name}
	if branch.Remote {
		query.Target = "refs/remotes/" + branch.Name
	}
	return m.readGitComparison(snapshot, query, snapshot.Branch, branch.Name)
}

func (m *App) promptGitCommitComparison(target gitRefTarget, snapshot gitrepo.Snapshot, base string) {
	first := gitRefCommitDetail(base)
	m.openActionPrompt(ui.TextPromptGeneric, "Compare", "Compare with "+first, "Enter the second revision: a branch, tag or commit.", "HEAD", func(value string) error {
		ref := strings.TrimSpace(value)
		if ref == "" {
			return errors.New("enter a branch, tag or commit")
		}
		if !m.gitRefTargetCurrent(target) || snapshot.Head != m.git.panel.Snapshot().Head {
			return gitrepo.ErrReviewStale
		}
		query := gitrepo.BranchCompareQuery{Base: base, Target: ref}
		m.runDetachedAsyncCmd(m.readGitComparison(snapshot, query, first, ref))
		return nil
	})
}

func (m *App) readGitComparison(snapshot gitrepo.Snapshot, query gitrepo.BranchCompareQuery, first, second string) tea.Cmd {
	service, ok := m.gitPanelService().(shellport.GitHistory)
	if !ok || query.Base == "" {
		return nil
	}
	return m.readGitVersions(snapshot, first, second, func(ctx context.Context) (gitrepo.BranchComparison, error) {
		return service.CompareBranches(ctx, query)
	})
}

func (m *App) readGitVersions(snapshot gitrepo.Snapshot, first, second string, compare func(context.Context) (gitrepo.BranchComparison, error)) tea.Cmd {
	base := gitBranchComparisonMsg{owner: m.workspaces.switchGen.Load(), selection: m.git.repositoryGen, root: snapshot.RepositoryRoot, head: snapshot.Head, baseName: first, targetName: second}
	return m.clientIOCommand(context.Background(), func(ctx context.Context) tea.Msg {
		ctx, cancel := context.WithTimeout(ctx, defaultSourceControlTimeout)
		defer cancel()
		msg := base
		msg.comparison, msg.err = compare(ctx)
		return msg
	})
}

func (m *App) applyGitBranchComparison(msg gitBranchComparisonMsg) {
	comparison, err := msg.comparison, msg.err
	if err == nil && (comparison.RepositoryRoot != msg.root || msg.head != m.git.panel.Snapshot().Head) {
		err = gitrepo.ErrReviewStale
	}
	if !m.gitAnswer(m.gitPushCurrent(msg.owner, msg.root) && msg.selection == m.git.repositoryGen, "Could not compare the versions", err) {
		return
	}
	if msg.targetName == comparison.TargetHash {
		msg.targetName = gitRefCommitDetail(comparison.TargetHash)
	}
	versions := gitRefStashSubject(msg.baseName + " → " + msg.targetName)
	menu := &ui.ContextMenuState{Title: "Compare revisions: " + gitRefStashSubject(filepath.Base(msg.root)), SearchPlaceholder: "Find a changed file"}
	disk := comparison.TargetHash == ""
	only := func(name, include, exclude string, commits int) ui.ContextMenuItem {
		label := "Only on " + name
		item := m.gitLogRangeItem(label, msg.owner, msg.selection, msg.root, include, exclude)
		if item.Disabled = commits == 0; commits > 0 && len(comparison.MergeBases) == 1 {
			// From the place where the two parted, the files are only the
			// ones that this side changed.
			pull := gitrepo.Pull{Base: comparison.MergeBases[0], Tip: include, Commits: commits}
			item.Action = func() {
				if m.gitPushCurrent(msg.owner, msg.root) && msg.selection == m.git.repositoryGen && m.gitPanelOpen() {
					m.runDetachedAsyncCmd(m.showGitRange(pull, label))
				}
			}
		}
		return item
	}
	history := []ui.ContextMenuItem{only(msg.baseName, comparison.BaseHash, comparison.TargetHash, comparison.Behind), only(msg.targetName, comparison.TargetHash, comparison.BaseHash, comparison.Ahead)}
	history[0].Detail = gitCountNoun(comparison.Behind, "commit")
	history[1].Detail = gitCountNoun(comparison.Ahead, "commit")
	var items []ui.ContextMenuItem
	for _, change := range comparison.Changes {
		label := gitRefStashSubject(change.Path)
		detail := map[string]string{"A": "Added", "D": "Deleted", "M": "Modified", "R": "Renamed", "C": "Copied", "T": "Type changed"}[change.Code]
		if change.OriginalPath != "" {
			detail += " · " + gitRefStashSubject(change.OriginalPath)
		}
		file := gitrepo.RevisionFile{Base: comparison.BaseHash, Target: comparison.TargetHash, WorkingTree: disk, Change: change}
		items = append(items, ui.ContextMenuItem{Label: label, FilePath: change.Path, Detail: detail, Action: func() {
			if !m.gitPushCurrent(msg.owner, msg.root) || msg.selection != m.git.repositoryGen {
				return
			}
			m.runDetachedAsyncCmd(m.openGitRevisionFile(msg.root, versions, file))
		}})
	}
	if len(items) == 0 {
		items = append(items, ui.ContextMenuItem{Label: "No file differences", Disabled: true})
	}
	menu.Sections = []ui.ContextMenuSection{{SectionLabel: gitRefStashSubject(filepath.Base(msg.root)) + " · " + versions, Searchable: true, Items: items}}
	if !disk {
		menu.Sections = append(menu.Sections, ui.ContextMenuSection{SectionLabel: "Commits and their files", Items: history})
	}
	m.openMenuFor(ui.Rect{}, menu)
}

func (m *App) openGitRevisionFile(root, versions string, file gitrepo.RevisionFile) tea.Cmd {
	view := m.gitRevisionTab(root, versions, file)
	view.screen.ShowRevisionFile(view.revisionLabel(), nil)
	view.screen.SetLoading(true)
	m.activateGitReviewTab(view)
	return m.inspectGitCommitInto(gitrepo.CommitSummary{}, view)
}

// gitRevisionTab gives a committed pair and a working-file comparison the
// same read-only review owner. A working comparison has no target hash.
func (m *App) gitRevisionTab(root, versions string, file gitrepo.RevisionFile) *gitReviewView {
	resource := window.Resource{Kind: window.ResourceGitReview, ID: strings.Join([]string{"revisions", root, file.Base, file.Target, file.Change.OriginalPath, file.Change.Path}, "\x00")}
	view := m.openGitReviewTab(resource, gitRefStashSubject(filepath.Base(file.Change.Path))+" "+gitRefCommitDetail(file.Base))
	view.revisionNames = versions
	view.revisions = &file
	view.root = root
	view.service = m.gitPanelService()
	return view
}

func (v *gitReviewView) revisionLabel() string {
	return gitRefStashSubject(filepath.Base(v.root)) + " · " + v.revisionNames
}

func (m *App) gitLogRangeItem(label string, owner, seq uint64, root, include, exclude string) ui.ContextMenuItem {
	return ui.ContextMenuItem{Label: label, Detail: gitRefCommitDetail(exclude) + ".." + gitRefCommitDetail(include), Action: func() {
		if !m.gitPushCurrent(owner, root) || seq != m.git.repositoryGen || !m.gitPanelOpen() {
			return
		}
		m.git.cancelLog()
		m.git.panel.SetMode(gitpanel.ModeHistory)
		m.git.panel.TakePendingFocus()
		m.focusGitPanelControl(m.git.panel.PreferredFocus())
		m.git.log = gitLogState{owner: m.currentGitLogOwner(), sequence: m.git.log.sequence + 1, query: gitrepo.LogQuery{Ref: include, ExcludeCommit: exclude}}
		m.runDetachedAsyncCmd(m.readGitLog(false))
	}}
}

func (m *App) gitTrackingLogItems(msg gitRepositoriesMsg) []ui.ContextMenuItem {
	s := m.git.panel.Snapshot()
	if tip := s.TrackingTip(); tip != "" {
		return []ui.ContextMenuItem{m.gitLogRangeItem("Incoming commits", msg.owner, msg.sequence, s.RepositoryRoot, tip, s.Head),
			m.gitLogRangeItem("Outgoing commits", msg.owner, msg.sequence, s.RepositoryRoot, s.Head, tip)}
	}
	return nil
}
