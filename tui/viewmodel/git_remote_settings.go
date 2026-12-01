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

type gitNewRemoteURLMsg struct {
	owner      uint64
	root, name string
}

func (m *App) openGitRemoteSettings(msg gitPushRemotesMsg) {
	root := msg.snapshot.RepositoryRoot
	items := []ui.ContextMenuItem{{Label: "Add remote…", Action: func() {
		m.openTextPrompt(ui.TextPromptGeneric, "Add remote", "Remote name", "", func(value string) error {
			name := strings.TrimSpace(value)
			if name == "" {
				return errors.New("Enter a remote name.")
			}
			m.runDetachedAsyncCmd(func() tea.Msg { return gitNewRemoteURLMsg{owner: msg.owner, root: root, name: name} })
			return nil
		})
	}}}
	for _, remote := range msg.remotes {
		items = append(items, ui.ContextMenuItem{Label: remote.Name, Detail: remote.FetchURL, Action: func() {
			if !m.gitPushCurrent(msg.owner, root) {
				return
			}
			m.openGitPushMenu("Remote: "+remote.Name, []ui.ContextMenuItem{
				{Label: "Fetch URL", Detail: remote.FetchURL, Disabled: true},
				{Label: "Push URL", Detail: remote.PushURL, Disabled: true},
				{Label: "Edit fetch URL…", Action: func() { m.promptGitRemoteURL(msg.owner, root, remote.Name, false) }},
				{Label: "Edit push URL…", Action: func() { m.promptGitPushURL(msg.owner, root, remote.Name) }},
				{Label: "Remove remote…", Action: func() { m.promptGitRemoteRemoval(msg.owner, root, remote) }},
			})
		}})
	}
	m.openGitPushMenu("Remotes", items)
}

func (m *App) promptGitRemoteURL(owner uint64, root, name string, add bool) {
	if !m.gitPushCurrent(owner, root) {
		return
	}
	title := "Edit fetch URL: " + name
	if add {
		title = "Add remote: " + name
	}
	m.openTextPrompt(ui.TextPromptGeneric, title, "Enter the Git URL or path.", "", func(value string) error {
		address := strings.TrimSpace(value)
		if address == "" {
			return errors.New("Enter a Git URL or path.")
		}
		return m.runGitRemoteSettings(owner, root, "Saved remote "+name, func(ctx context.Context, service shellport.GitRemoteSelection) error {
			if add {
				return service.AddRemote(ctx, name, address)
			}
			return service.EditRemote(ctx, name, address)
		})
	})
}

func (m *App) promptGitRemoteRemoval(owner uint64, root string, remote workspace.GitRemote) {
	if !m.gitPushCurrent(owner, root) {
		return
	}
	m.openTextPrompt(ui.TextPromptGeneric, "Remove remote: "+remote.Name, "Enter the remote name to remove it.", "", func(value string) error {
		if value != remote.Name {
			return errors.New("Enter the exact remote name.")
		}
		return m.runGitRemoteSettings(owner, root, "Removed remote "+remote.Name, func(ctx context.Context, service shellport.GitRemoteSelection) error {
			current, err := service.Remotes(ctx)
			if err != nil {
				return err
			}
			for _, candidate := range current {
				if candidate == remote {
					return service.RemoveRemote(ctx, remote.Name)
				}
			}
			return errors.New("The remote changed. Open Remotes and try again.")
		})
	})
}

func (m *App) runGitRemoteSettings(owner uint64, root, notice string, run func(context.Context, shellport.GitRemoteSelection) error) error {
	if !m.gitPushCurrent(owner, root) {
		return errors.New("The repository changed. Open Remotes and try again.")
	}
	if _, ok := m.gitPanelService().(shellport.GitRemoteSelection); !ok {
		return errors.New("Remote settings are unavailable.")
	}
	m.runDetachedAsyncCmd(m.sourceControlMutation(notice, nil, func(ctx context.Context, service shellport.GitService) error {
		return run(ctx, service.(shellport.GitRemoteSelection))
	}))
	return nil
}
