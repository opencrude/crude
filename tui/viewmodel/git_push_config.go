package viewmodel

import (
	"context"
	"errors"
	"strings"

	"crude/workspace/gitrepo"

	tea "charm.land/bubbletea/v2"

	"crude/core/shellport"
	"crude/tui/ui"
)

type gitPushConfigMsg struct {
	target  gitRefTarget
	tag     gitrepo.Tag
	remotes []gitrepo.Remote
	push    *gitrepo.TagPushPreview
	err     error
}

func (m *App) promptGitPushURL(owner uint64, root, remote string) {
	port, ok := m.ws.(shellport.GitRepositories)
	if !ok || !m.gitPushCurrent(owner, root) {
		return
	}
	target := gitRefTarget{owner: owner, root: root, repositoryGen: m.git.repositoryGen, port: port}
	m.openTextPrompt(ui.TextPromptGeneric, "Push URL of "+remote, "Where Crude pushes to, without a password in it. Fetch and pull keep their own URL.", "", func(value string) error {
		if !m.gitRefTargetCurrent(target) {
			return gitrepo.ErrReviewStale
		}
		value = strings.TrimSpace(value)
		if value == "" {
			return errors.New("enter a push URL or path")
		}
		m.runDetachedAsyncCmd(m.sourceControlMutation("Saved the push URL of "+remote, nil, func(ctx context.Context, _ shellport.GitService) error {
			service, err := target.port.ResolveGitRepository(target.root)
			if err != nil {
				return err
			}
			config, ok := service.(shellport.GitPushConfig)
			if !ok {
				return errors.New("Push URL editing is unavailable")
			}
			preview, err := config.PreviewPushURL(ctx, remote, value)
			if err != nil {
				return err
			}
			return config.SetPushURLReviewed(ctx, preview)
		}))
		return nil
	})
}

func (m *App) readGitPushConfig(target gitRefTarget, run func(context.Context, shellport.GitService, *gitPushConfigMsg) error) tea.Cmd {
	if !m.gitRefTargetCurrent(target) {
		return nil
	}
	return m.clientIOCommand(context.Background(), func(ctx context.Context) tea.Msg {
		ctx, cancel := context.WithTimeout(ctx, defaultSourceControlTimeout)
		defer cancel()
		msg := gitPushConfigMsg{target: target}
		service, err := target.port.ResolveGitRepository(target.root)
		if err == nil {
			err = run(ctx, service, &msg)
		}
		msg.err = err
		return msg
	})
}

func (m *App) readGitTagRemotes(target gitRefTarget, tag gitrepo.Tag) tea.Cmd {
	return m.readGitPushConfig(target, func(ctx context.Context, service shellport.GitService, msg *gitPushConfigMsg) error {
		remotes, ok := service.(shellport.GitRemoteSelection)
		if !ok {
			return errors.New("tag push is unavailable")
		}
		msg.tag = tag
		var err error
		msg.remotes, err = remotes.Remotes(ctx)
		return err
	})
}

func (m *App) applyGitPushConfig(msg gitPushConfigMsg) {
	if !m.gitRefTargetCurrent(msg.target) || m.overlayHost.Top() != nil {
		return
	}
	if msg.err != nil {
		m.reportGitRefError(msg.err)
		return
	}
	if msg.push != nil {
		preview := *msg.push
		m.askGit(gitQuestion{
			title: "Push tag", question: "Push the tag " + preview.Tag + " to " + preview.Remote + "?",
			facts: []string{gitRefCommitDetail(preview.Hash) + " to " + preview.PushURL}, current: func() bool { return m.gitRefTargetCurrent(msg.target) },
			answers: []gitAnswer{{label: "Push tag", run: func() tea.Cmd {
				return m.runGitRemote("Push tag", "Pushed tag "+preview.Tag, func(ctx context.Context, _ shellport.GitService) (gitrepo.SyncResult, error) {
					service, err := msg.target.port.ResolveGitRepository(msg.target.root)
					if err != nil {
						return gitrepo.SyncResult{}, err
					}
					config, ok := service.(shellport.GitPushConfig)
					if !ok {
						return gitrepo.SyncResult{}, errors.New("tag push is unavailable")
					}
					return gitrepo.SyncResult{}, config.PushTagReviewed(ctx, preview)
				})
			}}},
		})
		return
	}
	read := func(remote string) {
		m.runDetachedAsyncCmd(m.readGitPushConfig(msg.target, func(ctx context.Context, service shellport.GitService, out *gitPushConfigMsg) error {
			config, ok := service.(shellport.GitPushConfig)
			if !ok {
				return errors.New("tag push is unavailable")
			}
			preview, err := config.PreviewTagPush(ctx, remote, msg.tag.Name)
			if err == nil && preview.Hash != msg.tag.Hash {
				return gitrepo.ErrReviewStale
			}
			out.push = &preview
			return err
		}))
	}
	if len(msg.remotes) == 1 {
		read(msg.remotes[0].Name)
		return
	}
	items := make([]ui.ContextMenuItem, 0, len(msg.remotes))
	for _, remote := range msg.remotes {
		items = append(items, ui.ContextMenuItem{Label: remote.Name, Detail: remote.PushURL, Action: func() { read(remote.Name) }})
	}
	if len(items) == 0 {
		items = append(items, ui.ContextMenuItem{Label: "No remotes", Disabled: true})
	}
	m.openGitMenu("Push "+msg.tag.Name+" to", items)
}
