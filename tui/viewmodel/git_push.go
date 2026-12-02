package viewmodel

import (
	"context"
	"errors"
	"fmt"
	"strings"

	tea "charm.land/bubbletea/v2"

	"crude/core/shellport"
	"crude/tui/ui"
	"crude/workspace"
)

type gitPushRemotesMsg struct {
	operation string
	owner     uint64
	snapshot  workspace.GitSnapshot
	remotes   []workspace.GitRemote
	err       error
}

type gitPushPreviewMsg struct {
	owner      uint64
	root       string
	preview    workspace.GitPushPreview
	comparison *workspace.GitBranchComparison
	err        error
}

func (m *App) openGitSyncRemotes(operation string) tea.Cmd {
	service, ok := m.gitPanelService().(shellport.GitRemoteSelection)
	if !ok {
		return nil
	}
	owner, snapshot := m.workspaceSwitchGen.Load(), m.gitPanel.Snapshot()
	return m.clientIOCommand(context.Background(), func(ctx context.Context) tea.Msg {
		ctx, cancel := context.WithTimeout(ctx, defaultSourceControlTimeout)
		defer cancel()
		remotes, err := service.Remotes(ctx)
		return gitPushRemotesMsg{operation: operation, owner: owner, snapshot: snapshot, remotes: remotes, err: err}
	})
}

func (m *App) applyGitPushRemotes(msg gitPushRemotesMsg) {
	if !m.gitPushCurrent(msg.owner, msg.snapshot.RepositoryRoot) || m.gitPanel.Snapshot().Head != msg.snapshot.Head || m.gitPanel.Snapshot().Branch != msg.snapshot.Branch {
		return
	}
	if msg.err != nil {
		m.gitPanel.SetError(msg.err)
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
		items = append(items, ui.ContextMenuItem{Label: remote.Name + "/" + branch, Detail: remote.PushURL, Action: func() {
			if m.gitPushCurrent(msg.owner, msg.snapshot.RepositoryRoot) && m.gitPanel.Snapshot().Branch == msg.snapshot.Branch {
				m.runDetachedAsyncCmd(m.readGitPushPreview(remote.Name, branch, msg.snapshot.Upstream == ""))
			}
		}})
		items = append(items, ui.ContextMenuItem{Label: "Choose branch on " + remote.Name + "…", Action: func() {
			if !m.gitPushCurrent(msg.owner, msg.snapshot.RepositoryRoot) {
				return
			}
			m.openTextPrompt(ui.TextPromptGeneric, "Push to "+remote.Name, "Destination branch", branch, func(value string) error {
				current := m.gitPanel.Snapshot()
				if !m.gitPushCurrent(msg.owner, msg.snapshot.RepositoryRoot) || current.Head != msg.snapshot.Head || current.Branch != msg.snapshot.Branch {
					return workspace.ErrGitReviewStale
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
	m.openGitPushMenu("Push to", items)
}

func (m *App) openGitFetchRemotes(msg gitPushRemotesMsg) {
	fetch := func(remote string) {
		if !m.gitPushCurrent(msg.owner, msg.snapshot.RepositoryRoot) {
			return
		}
		m.runDetachedAsyncCmd(m.runGitRemote("Fetch", "Fetched from remotes", func(ctx context.Context, service shellport.GitService) (workspace.GitSyncResult, error) {
			if remote == "" {
				return workspace.GitSyncResult{}, service.Fetch(ctx)
			}
			return workspace.GitSyncResult{}, service.(shellport.GitRemoteSelection).FetchRemote(ctx, remote)
		}))
	}
	items := []ui.ContextMenuItem{{Label: "All remotes in this repository", Action: func() { fetch("") }}}
	for _, remote := range msg.remotes {
		items = append(items, ui.ContextMenuItem{Label: remote.Name, Detail: remote.FetchURL, Action: func() { fetch(remote.Name) }})
	}
	m.openGitPushMenu("Fetch from", items)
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
						m.runDetachedAsyncCmd(m.runGitRemote("Pull", "Pulled from "+prefix+branch, func(ctx context.Context, service shellport.GitService) (workspace.GitSyncResult, error) {
							current, err := service.Snapshot(ctx)
							if err != nil {
								return workspace.GitSyncResult{}, err
							}
							if current.Head != msg.snapshot.Head || current.Branch != msg.snapshot.Branch {
								return workspace.GitSyncResult{}, workspace.ErrGitReviewStale
							}
							return service.(shellport.GitRemoteSelection).PullRemote(ctx, remote.Name, branch, strategy.value)
						}))
					}})
				}
				m.openGitPushMenu("Pull from "+prefix+branch, items)
			}})
		}
		if len(branches) > 0 {
			sections = append(sections, ui.ContextMenuSection{SectionLabel: remote.Name, Items: branches})
		}
	}
	if len(sections) == 0 {
		m.openGitPushMenu("Pull from", []ui.ContextMenuItem{{Label: "No remote branches found. Fetch and try again.", Disabled: true}})
		return
	}
	sections = append([]ui.ContextMenuSection{{Items: []ui.ContextMenuItem{{Label: "Cancel"}}}}, sections...)
	m.openContextMenuState(tea.Mouse{X: max(0, m.width/2-18), Y: max(m.shellTopRow(), m.height/2)}, &ui.ContextMenuState{Title: "Pull from", Sections: sections})
}

func (m *App) readGitPushPreview(remote, branch string, setUpstream bool) tea.Cmd {
	return m.readGitPushMode(remote, branch, setUpstream, false)
}
func (m *App) readGitPushMode(remote, branch string, setUpstream, lease bool) tea.Cmd {
	service, ok := m.gitPanelService().(shellport.GitRemoteSelection)
	if !ok {
		return nil
	}
	owner, root := m.workspaceSwitchGen.Load(), m.gitPanel.Snapshot().RepositoryRoot
	return m.clientIOCommand(context.Background(), func(ctx context.Context) tea.Msg {
		ctx, cancel := context.WithTimeout(ctx, defaultSourceControlTimeout)
		defer cancel()
		var preview workspace.GitPushPreview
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
			comparison, compareErr := history.CompareBranches(ctx, workspace.GitBranchCompareQuery{Base: base, Target: preview.Head, Limit: 20})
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
		m.gitPanel.SetError(msg.err)
		return
	}
	preview := msg.preview
	if preview.Lease != "" {
		m.openLeasePushReview(msg)
		return
	}
	label := "Push " + preview.LocalBranch + " to " + preview.Remote + "/" + preview.Branch
	items := []ui.ContextMenuItem{{Label: preview.PushURL, Detail: preview.Head, Disabled: true}, {Label: label, Action: func() {
		if !m.gitPushCurrent(msg.owner, msg.root) {
			return
		}
		m.runDetachedAsyncCmd(m.runGitRemote("Push", "Pushed "+preview.LocalBranch, func(ctx context.Context, service shellport.GitService) (workspace.GitSyncResult, error) {
			return workspace.GitSyncResult{}, service.(shellport.GitRemoteSelection).PushReviewed(ctx, preview)
		}))
	}}}
	if preview.SetUpstream {
		items = append(items, ui.ContextMenuItem{Label: "Push without setting upstream…", Action: func() {
			if m.gitPushCurrent(msg.owner, msg.root) {
				m.runDetachedAsyncCmd(m.readGitPushPreview(preview.Remote, preview.Branch, false))
			}
		}})
	}
	if comparison := msg.comparison; comparison != nil {
		if comparison.Behind != 0 && preview.Branch == preview.LocalBranch {
			items = append(items, ui.ContextMenuItem{Label: "Review force-with-lease…", Action: func() {
				if m.gitPushCurrent(msg.owner, msg.root) {
					m.runDetachedAsyncCmd(m.readGitPushMode(preview.Remote, preview.Branch, false, true))
				}
			}})
		}
		items = append(items, ui.ContextMenuItem{Label: "Changes since last fetch", Disabled: true})
		for _, commit := range comparison.TargetCommits {
			items = append(items, ui.ContextMenuItem{Label: commit.ShortHash + " " + commit.Subject, Disabled: true})
		}
		for _, change := range comparison.Changes {
			items = append(items, ui.ContextMenuItem{Label: change.Path, Detail: change.Code, Disabled: true})
		}
	} else {
		items = append(items, ui.ContextMenuItem{Label: "No local tracking history for this destination.", Disabled: true})
	}
	m.openGitPushMenu("Review Push", items)
}

func (m *App) gitPushCurrent(owner uint64, root string) bool {
	return owner == m.workspaceSwitchGen.Load() && m.gitPanel != nil && root == m.gitPanel.Snapshot().RepositoryRoot && root != ""
}

func (m *App) openGitPushMenu(title string, items []ui.ContextMenuItem) {
	items = append([]ui.ContextMenuItem{{Label: "Cancel"}}, items...)
	m.openContextMenuState(tea.Mouse{X: max(0, m.width/2-18), Y: max(m.shellTopRow(), m.height/2)}, &ui.ContextMenuState{
		Title: title, Sections: []ui.ContextMenuSection{{SectionLabel: title, Items: items}},
	})
}

func (m *App) openLeasePushReview(msg gitPushPreviewMsg) {
	p := msg.preview
	dest := p.Remote + "/" + p.Branch
	if len(p.Lease) < 12 || msg.comparison == nil || msg.comparison.BaseHash != p.Lease || msg.comparison.TargetHash != p.Head {
		m.reportGitRefError(errors.New("could not review both commits. Fetch and review the push again"))
		return
	}
	items := m.gitGroupTextSection(dest, p.PushURL, "Replace "+gitRefCommitDetail(p.Lease)+" with "+gitRefCommitDetail(p.Head),
		"Keep old tip on recovery/push-"+p.Lease[:12], gitCountNoun(msg.comparison.Behind, "remote-only commit")).Items
	if n := len(msg.comparison.BaseCommits); n < msg.comparison.Behind {
		items = append(items, ui.ContextMenuItem{Label: fmt.Sprintf("Showing %d of %d remote-only commits", n, msg.comparison.Behind), Disabled: true})
	}
	for _, commit := range msg.comparison.BaseCommits {
		items = append(items, ui.ContextMenuItem{Label: commit.ShortHash + " " + gitRefStashSubject(commit.Subject), Disabled: true})
	}
	items = append(items, ui.ContextMenuItem{Label: "Confirm force-with-lease…", Action: func() {
		if !m.gitPushCurrent(msg.owner, msg.root) {
			return
		}
		m.openTextPrompt(ui.TextPromptGeneric, "Replace "+dest, "Type the remote and branch name shown above.", "", func(input string) error {
			if input != dest {
				return errors.New("enter the exact remote and branch name")
			}
			if !m.gitPushCurrent(msg.owner, msg.root) {
				return workspace.ErrGitPushPreviewStale
			}
			m.runDetachedAsyncCmd(m.runGitRemote("Push", "Updated "+dest+" with lease", func(ctx context.Context, s shellport.GitService) (workspace.GitSyncResult, error) {
				return workspace.GitSyncResult{}, s.(shellport.GitRemoteSelection).PushReviewed(ctx, p)
			}))
			return nil
		})
	}})
	m.openGitPushMenu("Review force-with-lease", items)
}
