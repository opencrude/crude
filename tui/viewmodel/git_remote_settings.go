package viewmodel

import (
	"context"
	"errors"
	"slices"
	"strings"

	"crude/workspace/gitrepo"

	tea "charm.land/bubbletea/v2"

	"crude/core/shellport"
	"crude/tui/ui"
)

type gitNewRemoteURLMsg struct {
	owner      uint64
	root, name string
}

func (m *App) openGitRemoteSettings(msg gitPushRemotesMsg) {
	root := msg.snapshot.RepositoryRoot
	items := []ui.ContextMenuItem{{Label: "Add remote…", Action: func() {
		m.openActionPrompt(ui.TextPromptGeneric, "Continue", "Add remote", "Remote name", "", func(value string) error {
			name := strings.TrimSpace(value)
			if name == "" {
				return errors.New("enter a remote name")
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
			m.openGitMenu("Remote: "+remote.Name, []ui.ContextMenuItem{
				{Label: "Fetch URL", Detail: remote.FetchURL, Disabled: true},
				{Label: "Push URL", Detail: remote.PushURL, Disabled: true},
				{Label: "Edit fetch URL…", Action: func() { m.promptGitRemoteURL(msg.owner, root, remote.Name, false) }},
				{Label: "Edit push URL…", Action: func() { m.promptGitPushURL(msg.owner, root, remote.Name) }},
				{Label: "Remove remote…", Danger: true, Action: func() { m.promptGitRemoteRemoval(msg.owner, root, remote) }},
			})
		}})
	}
	m.openGitMenu("Remotes", items)
}

func (m *App) promptGitRemoteURL(owner uint64, root, name string, add bool) {
	if !m.gitPushCurrent(owner, root) {
		return
	}
	title := "Edit fetch URL: " + name
	if add {
		title = "Add remote: " + name
	}
	m.openActionPrompt(ui.TextPromptGeneric, "Save", title, "Enter the Git URL or path.", "", func(value string) error {
		address := strings.TrimSpace(value)
		if address == "" {
			return errors.New("enter a Git URL or path")
		}
		return m.runGitRemoteSettings(owner, root, "Saved remote "+name, func(ctx context.Context, service shellport.GitRemoteSelection) error {
			if add {
				return service.AddRemote(ctx, name, address)
			}
			return service.EditRemote(ctx, name, address)
		})
	})
}

func (m *App) promptGitRemoteRemoval(owner uint64, root string, remote gitrepo.Remote) {
	if !m.gitPushCurrent(owner, root) {
		return
	}
	m.askGit(gitQuestion{
		title: "Remove remote", question: "Remove the remote " + remote.Name + "?", facts: []string{remote.FetchURL},
		note: "Its fetched branches leave this repository. Nothing changes on the server.", danger: true,
		current: func() bool { return m.gitPushCurrent(owner, root) },
		answers: []gitAnswer{{label: "Remove remote", danger: true, run: func() tea.Cmd {
			err := m.runGitRemoteSettings(owner, root, "Removed remote "+remote.Name, func(ctx context.Context, service shellport.GitRemoteSelection) error {
				current, err := service.Remotes(ctx)
				if err != nil {
					return err
				}
				if slices.Contains(current, remote) {
					return service.RemoveRemote(ctx, remote.Name)
				}
				return errors.New("the remote changed. Open Remotes and try again")
			})
			if err != nil {
				m.gitRefused("Could not remove the remote", err)
			}
			return nil
		}}},
	})
}

func (m *App) runGitRemoteSettings(owner uint64, root, notice string, run func(context.Context, shellport.GitRemoteSelection) error) error {
	if !m.gitPushCurrent(owner, root) {
		return errors.New("the repository changed. Open Remotes and try again")
	}
	if _, ok := m.gitPanelService().(shellport.GitRemoteSelection); !ok {
		return errors.New("remote settings are unavailable")
	}
	m.runDetachedAsyncCmd(m.sourceControlMutation(notice, nil, func(ctx context.Context, service shellport.GitService) error {
		return run(ctx, service.(shellport.GitRemoteSelection))
	}))
	return nil
}
