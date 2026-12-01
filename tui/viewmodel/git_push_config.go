package viewmodel

import (
	"context"
	"errors"
	"strings"

	tea "charm.land/bubbletea/v2"

	"crude/core/shellport"
	"crude/tui/ui"
	"crude/workspace"
)

type gitPushConfigMsg struct {
	target  gitRefTarget
	tag     workspace.GitTag
	remotes []workspace.GitRemote
	url     *workspace.GitPushURLPreview
	push    *workspace.GitTagPushPreview
	err     error
}

func (m *App) promptGitPushURL(owner uint64, root, remote string) {
	port, ok := m.ws.(shellport.GitRepositories)
	if !ok || !m.gitPushCurrent(owner, root) {
		return
	}
	target := gitRefTarget{owner: owner, root: root, repositoryGen: m.gitRepositoryGen, port: port}
	m.openTextPrompt(ui.TextPromptGeneric, "Edit push URL: "+remote, "Enter the new push URL without credentials. The fetch URL stays the same.", "", func(value string) error {
		if !m.gitRefTargetCurrent(target) {
			return workspace.ErrGitReviewStale
		}
		value = strings.TrimSpace(value)
		if value == "" {
			return errors.New("Enter a push URL or path.")
		}
		m.runDetachedAsyncCmd(m.readGitPushConfig(target, func(ctx context.Context, service shellport.GitService, msg *gitPushConfigMsg) error {
			config, ok := service.(shellport.GitPushConfig)
			if !ok {
				return errors.New("Push URL editing is unavailable.")
			}
			preview, err := config.PreviewPushURL(ctx, remote, value)
			msg.url = &preview
			return err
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

func (m *App) readGitTagRemotes(target gitRefTarget, tag workspace.GitTag) tea.Cmd {
	return m.readGitPushConfig(target, func(ctx context.Context, service shellport.GitService, msg *gitPushConfigMsg) error {
		remotes, ok := service.(shellport.GitRemoteSelection)
		if !ok {
			return errors.New("Tag push is unavailable.")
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
	if msg.url != nil {
		preview := *msg.url
		m.openGitPushMenu("Review push URL: "+preview.Remote, []ui.ContextMenuItem{
			{Label: "Fetch URL (unchanged)", Detail: preview.FetchURL, Disabled: true},
			{Label: "Current push URL", Detail: preview.OldPushURL, Disabled: true},
			{Label: "New push URL", Detail: preview.EffectivePushURL, Disabled: true},
			{Label: "Save push URL", Action: func() {
				if !m.gitRefTargetCurrent(msg.target) {
					return
				}
				m.runDetachedAsyncCmd(m.sourceControlMutation("Saved push URL for "+preview.Remote, nil, func(ctx context.Context, _ shellport.GitService) error {
					service, err := msg.target.port.ResolveGitRepository(msg.target.root)
					if err != nil {
						return err
					}
					config, ok := service.(shellport.GitPushConfig)
					if !ok {
						return errors.New("Push URL editing is unavailable.")
					}
					return config.SetPushURLReviewed(ctx, preview)
				}))
			}},
		})
		return
	}
	if msg.push != nil {
		preview := *msg.push
		m.openGitPushMenu("Review tag push", []ui.ContextMenuItem{
			{Label: msg.target.root, Detail: preview.Hash, Disabled: true},
			{Label: preview.Remote, Detail: preview.PushURL, Disabled: true},
			{Label: "Push tag " + preview.Tag, Action: func() {
				if !m.gitRefTargetCurrent(msg.target) {
					return
				}
				m.runDetachedAsyncCmd(m.runGitRemote("Push tag", "Pushed tag "+preview.Tag, func(ctx context.Context, _ shellport.GitService) (workspace.GitSyncResult, error) {
					service, err := msg.target.port.ResolveGitRepository(msg.target.root)
					if err != nil {
						return workspace.GitSyncResult{}, err
					}
					config, ok := service.(shellport.GitPushConfig)
					if !ok {
						return workspace.GitSyncResult{}, errors.New("Tag push is unavailable.")
					}
					return workspace.GitSyncResult{}, config.PushTagReviewed(ctx, preview)
				}))
			}},
		})
		return
	}
	items := make([]ui.ContextMenuItem, 0, len(msg.remotes))
	for _, remote := range msg.remotes {
		items = append(items, ui.ContextMenuItem{Label: remote.Name, Detail: remote.PushURL, Action: func() {
			m.runDetachedAsyncCmd(m.readGitPushConfig(msg.target, func(ctx context.Context, service shellport.GitService, out *gitPushConfigMsg) error {
				config, ok := service.(shellport.GitPushConfig)
				if !ok {
					return errors.New("Tag push is unavailable.")
				}
				preview, err := config.PreviewTagPush(ctx, remote.Name, msg.tag.Name)
				if err == nil && preview.Hash != msg.tag.Hash {
					return workspace.ErrGitReviewStale
				}
				out.push = &preview
				return err
			}))
		}})
	}
	if len(items) == 0 {
		items = append(items, ui.ContextMenuItem{Label: "No remotes", Disabled: true})
	}
	m.openGitPushMenu("Push "+msg.tag.Name+" to", items)
}
