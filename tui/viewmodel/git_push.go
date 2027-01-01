package viewmodel

import (
	"context"
	"errors"
	"strings"

	"crude/workspace/gitrepo"

	tea "charm.land/bubbletea/v2"

	"crude/core/shellport"
	"crude/tui/screens/gitpanel"
	"crude/tui/ui"
)

type gitPushRemotesMsg struct {
	operation string
	owner     uint64
	snapshot  gitrepo.Snapshot
	remotes   []gitrepo.Remote
	err       error
}

type gitPushPreviewMsg struct {
	owner      uint64
	root       string
	preview    gitrepo.PushPreview
	comparison *gitrepo.BranchComparison
	err        error
}

func (m *App) openGitSyncRemotes(operation string) tea.Cmd {
	service, ok := m.gitPanelService().(shellport.GitRemoteSelection)
	if !ok {
		return nil
	}
	owner, snapshot := m.workspaces.switchGen.Load(), m.git.panel.Snapshot()
	return m.clientIOCommand(context.Background(), func(ctx context.Context) tea.Msg {
		ctx, cancel := context.WithTimeout(ctx, defaultSourceControlTimeout)
		defer cancel()
		remotes, err := service.Remotes(ctx)
		return gitPushRemotesMsg{operation: operation, owner: owner, snapshot: snapshot, remotes: remotes, err: err}
	})
}

func (m *App) applyGitPushRemotes(msg gitPushRemotesMsg) {
	if !m.gitPushCurrent(msg.owner, msg.snapshot.RepositoryRoot) || m.git.panel.Snapshot().Head != msg.snapshot.Head || m.git.panel.Snapshot().Branch != msg.snapshot.Branch {
		return
	}
	if msg.err != nil {
		m.git.panel.SetErrorText(gitReason(msg.err))
		return
	}
	if msg.operation == "Pull" {
		m.openGitPullBranches(msg)
		return
	}
	if msg.operation == "Fetch" {
		m.openGitFetchRemotes(msg)
		return
	}
	if msg.operation == "Manage" {
		m.openGitRemoteSettings(msg)
		return
	}
	items := []ui.ContextMenuItem{}
	for _, remote := range msg.remotes {
		branch := msg.snapshot.Branch
		if tracked, ok := strings.CutPrefix(msg.snapshot.Upstream, remote.Name+"/"); ok {
			branch = tracked
		}
		items = append(items, ui.ContextMenuItem{Label: remote.Name + "/" + branch, Detail: ui.ShortPath(remote.PushURL), Action: func() {
			if m.gitPushCurrent(msg.owner, msg.snapshot.RepositoryRoot) && m.git.panel.Snapshot().Branch == msg.snapshot.Branch {
				m.runDetachedAsyncCmd(m.readGitPushPreview(remote.Name, branch, msg.snapshot.Upstream == ""))
			}
		}})
		items = append(items, ui.ContextMenuItem{Label: "Choose branch on " + remote.Name + "…", Action: func() {
			if !m.gitPushCurrent(msg.owner, msg.snapshot.RepositoryRoot) {
				return
			}
			m.openActionPrompt(ui.TextPromptGeneric, "Review", "Push to "+remote.Name, "Destination branch", branch, func(value string) error {
				current := m.git.panel.Snapshot()
				if !m.gitPushCurrent(msg.owner, msg.snapshot.RepositoryRoot) || current.Head != msg.snapshot.Head || current.Branch != msg.snapshot.Branch {
					return gitrepo.ErrReviewStale
				}
				value = strings.TrimSpace(value)
				if value == "" {
					return errors.New("enter a destination branch")
				}
				m.runDetachedAsyncCmd(m.readGitPushPreview(remote.Name, value, msg.snapshot.Upstream == ""))
				return nil
			})
		}})
	}
	m.openGitMenu("Push to", items)
}

func (m *App) openGitFetchRemotes(msg gitPushRemotesMsg) {
	fetch := func(remote string) {
		if !m.gitPushCurrent(msg.owner, msg.snapshot.RepositoryRoot) {
			return
		}
		m.runDetachedAsyncCmd(m.runGitRemote("Fetch", "Fetched from remotes", func(ctx context.Context, service shellport.GitService) (gitrepo.SyncResult, error) {
			if remote == "" {
				return gitrepo.SyncResult{}, service.Fetch(ctx)
			}
			return gitrepo.SyncResult{}, service.(shellport.GitRemoteSelection).FetchRemote(ctx, remote)
		}))
	}
	items := []ui.ContextMenuItem{{Label: "All remotes", Action: func() { fetch("") }}}
	for _, remote := range msg.remotes {
		items = append(items, ui.ContextMenuItem{Label: remote.Name, Detail: ui.ShortPath(remote.FetchURL), Action: func() { fetch(remote.Name) }})
	}
	m.openGitMenu("Fetch from", items)
}

func (m *App) openGitPullBranches(msg gitPushRemotesMsg) {
	var sections []ui.ContextMenuSection
	for _, remote := range msg.remotes {
		prefix := remote.Name + "/"
		var branches []ui.ContextMenuItem
		for _, ref := range msg.snapshot.Branches {
			branch, ok := strings.CutPrefix(ref.Name, prefix)
			if !ref.Remote || !ok || branch == "HEAD" {
				continue
			}
			branches = append(branches, ui.ContextMenuItem{Label: branch, Action: func() {
				if !m.gitPushCurrent(msg.owner, msg.snapshot.RepositoryRoot) {
					return
				}
				var items []ui.ContextMenuItem
				for _, strategy := range gitIntegrationChoices(true) {
					items = append(items, ui.ContextMenuItem{Label: strategy.label, Action: func() {
						if !m.gitPushCurrent(msg.owner, msg.snapshot.RepositoryRoot) {
							return
						}
						m.runDetachedAsyncCmd(m.runGitRemote(gitPullLabel, "Pulled from "+prefix+branch, func(ctx context.Context, service shellport.GitService) (gitrepo.SyncResult, error) {
							current, err := service.Snapshot(ctx)
							if err != nil {
								return gitrepo.SyncResult{}, err
							}
							if current.Head != msg.snapshot.Head || current.Branch != msg.snapshot.Branch {
								return gitrepo.SyncResult{}, gitrepo.ErrReviewStale
							}
							return service.(shellport.GitRemoteSelection).PullRemote(ctx, remote.Name, branch, strategy.value)
						}))
					}})
				}
				m.openGitMenu("Pull from "+prefix+branch, items)
			}})
		}
		if len(branches) > 0 {
			sections = append(sections, ui.ContextMenuSection{SectionLabel: remote.Name, Items: branches})
		}
	}
	if len(sections) == 0 {
		m.openGitMenu("Pull from", []ui.ContextMenuItem{{Label: "No remote branches found. Fetch and try again.", Disabled: true}})
		return
	}
	m.openMenuFor(ui.Rect{}, &ui.ContextMenuState{Title: "Pull from", Sections: sections})
}

func (m *App) readGitPushPreview(remote, branch string, setUpstream bool) tea.Cmd {
	return m.readGitPushMode(remote, branch, setUpstream, false)
}
func (m *App) readGitPushMode(remote, branch string, setUpstream, lease bool) tea.Cmd {
	service, ok := m.gitPanelService().(shellport.GitRemoteSelection)
	if !ok {
		return nil
	}
	owner, root := m.workspaces.switchGen.Load(), m.git.panel.Snapshot().RepositoryRoot
	return m.clientIOCommand(context.Background(), func(ctx context.Context) tea.Msg {
		ctx, cancel := context.WithTimeout(ctx, defaultSourceControlTimeout)
		defer cancel()
		var preview gitrepo.PushPreview
		var err error
		if lease {
			reader, ok := service.(shellport.GitLeasePush)
			if !ok {
				return gitPushPreviewMsg{owner: owner, root: root, err: errors.New("push with lease is unavailable")}
			}
			preview, err = reader.PreviewLeasePush(ctx, remote, branch)
		} else {
			preview, err = service.PreviewPush(ctx, remote, branch, setUpstream)
		}
		msg := gitPushPreviewMsg{owner: owner, root: root, preview: preview, err: err}
		if history, ok := service.(shellport.GitHistory); ok && err == nil {
			base := "refs/remotes/" + remote + "/" + branch
			if lease {
				base = preview.Lease
			}
			comparison, compareErr := history.CompareBranches(ctx, gitrepo.BranchCompareQuery{Base: base, Target: preview.Head, Limit: 20})
			if compareErr == nil {
				msg.comparison = &comparison
			}
		}
		return msg
	})
}

func (m *App) applyGitPushPreview(msg gitPushPreviewMsg) {
	if !m.gitPushCurrent(msg.owner, msg.root) {
		return
	}
	if msg.err != nil {
		m.git.panel.SetErrorText(gitReason(msg.err))
		return
	}
	preview := msg.preview
	if preview.Lease != "" {
		m.openLeasePushReview(msg)
		return
	}
	target := preview.Remote + "/" + preview.Branch
	push := func(setUpstream bool) func() tea.Cmd {
		return func() tea.Cmd {
			return m.runGitRemote("Push", "Pushed "+preview.LocalBranch+" to "+target, func(ctx context.Context, service shellport.GitService) (gitrepo.SyncResult, error) {
				remotes, reviewed := service.(shellport.GitRemoteSelection), preview
				if setUpstream != preview.SetUpstream {
					var err error
					if reviewed, err = remotes.PreviewPush(ctx, preview.Remote, preview.Branch, setUpstream); err != nil {
						return gitrepo.SyncResult{}, err
					}
					if reviewed.Head != preview.Head || reviewed.PushURL != preview.PushURL {
						return gitrepo.SyncResult{}, gitrepo.ErrPushPreviewStale
					}
				}
				return gitrepo.SyncResult{}, remotes.PushReviewed(ctx, reviewed)
			})
		}
	}
	q := gitQuestion{title: "Push to " + target, current: func() bool { return m.gitPushCurrent(msg.owner, msg.root) },
		answers: []gitAnswer{{label: "Push", run: push(preview.SetUpstream)}}}
	if preview.SetUpstream {
		q.answers = append(q.answers, gitAnswer{label: "Push without following", run: push(false)})
		q.note = "After this, Pull and Push of " + preview.LocalBranch + " use " + target + "."
	}
	comparison := msg.comparison
	switch {
	case comparison == nil:
		q.question = "Push " + preview.LocalBranch + " as a new branch?"
		q.facts = []string{preview.PushURL}
	case comparison.Behind > 0:
		m.askGitPushBehind(msg, q, target)
		return
	case comparison.Ahead == 0:
		if m.Feedback != nil {
			m.Feedback.NotifyInfo(target + " already has every commit of " + preview.LocalBranch)
		}
		return
	default:
		q.question = "Push " + gitCountNoun(comparison.Ahead, "commit") + " to " + target + "?"
		q.facts, q.total = gitCommitFacts(comparison.TargetCommits), comparison.Ahead
	}
	m.askGit(q)
}

// askGitPushBehind asks about a remote branch with commits that the local one
// does not have. Git refuses a normal push then.
func (m *App) askGitPushBehind(msg gitPushPreviewMsg, q gitQuestion, target string) {
	preview, behind := msg.preview, msg.comparison.Behind
	q.question = "Pull " + gitCountNoun(behind, "new commit") + " first?"
	q.facts, q.total = gitCommitFacts(msg.comparison.BaseCommits), behind
	q.note = target + " has commits that " + preview.LocalBranch + " does not have, so Git refuses the push."
	q.answers = nil
	if m.git.panel.Snapshot().Upstream == target {
		q.answers = append(q.answers, gitAnswer{label: "Pull", run: func() tea.Cmd {
			cmd, _ := m.handleGitSyncAction(ui.Action{ID: gitpanel.ActionPull})
			return cmd
		}})
	}
	if preview.Branch == preview.LocalBranch {
		q.answers = append(q.answers, gitAnswer{label: "Replace " + target + "…", danger: true, run: func() tea.Cmd {
			return m.readGitPushMode(preview.Remote, preview.Branch, false, true)
		}})
	}
	if len(q.answers) == 0 {
		m.gitRefused("Could not push", errors.New(target+" has commits that "+preview.LocalBranch+" does not have. Pull them first"))
		return
	}
	m.askGit(q)
}

func gitCommitFacts(commits []gitrepo.LogEntry) []string {
	facts := make([]string, len(commits))
	for i, commit := range commits {
		facts[i] = commit.ShortHash + " " + gitRefStashSubject(commit.Subject)
	}
	return facts
}

func (m *App) gitPushCurrent(owner uint64, root string) bool {
	return owner == m.workspaces.switchGen.Load() && m.git.panel != nil && root == m.git.panel.Snapshot().RepositoryRoot && root != ""
}

func (m *App) openLeasePushReview(msg gitPushPreviewMsg) {
	p := msg.preview
	dest := p.Remote + "/" + p.Branch
	if len(p.Lease) < 12 || msg.comparison == nil || msg.comparison.BaseHash != p.Lease || msg.comparison.TargetHash != p.Head {
		m.gitRefused("Could not push", errors.New("could not review both commits. Fetch and review the push again"))
		return
	}
	m.askGit(gitQuestion{
		title: "Replace " + dest, question: "Replace " + dest + " with your branch?",
		facts: gitCommitFacts(msg.comparison.BaseCommits), total: msg.comparison.Behind,
		note:   "These commits leave " + dest + ", also for other people. A copy stays on your branch recovery/push-" + p.Lease[:12] + ".",
		danger: true, current: func() bool { return m.gitPushCurrent(msg.owner, msg.root) },
		answers: []gitAnswer{{label: "Replace " + dest, danger: true, run: func() tea.Cmd {
			return m.runGitRemote("Push", "Replaced "+dest, func(ctx context.Context, s shellport.GitService) (gitrepo.SyncResult, error) {
				return gitrepo.SyncResult{}, s.(shellport.GitRemoteSelection).PushReviewed(ctx, p)
			})
		}}},
	})
}
