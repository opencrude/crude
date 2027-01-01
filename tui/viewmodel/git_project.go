package viewmodel

import (
	"context"

	tea "charm.land/bubbletea/v2"

	"crude/core/shellport"
	"crude/tui/screens/gitpanel"
	"crude/workspace/gitrepo"
)

// gitProjectFolderMsg brings a part of one folder of the project at a commit.
type gitProjectFolderMsg struct {
	owner uint64
	root  string
	asked gitrepo.RevisionDirectory
	page  gitrepo.RevisionPage
	err   error
}

// drainGitProjectFolder reads the next folder that the right half of History
// waits for. A commit never changes, so an answer is good while the same
// repository shows.
func (m *App) drainGitProjectFolder() tea.Cmd {
	if m.git.panel == nil || !m.gitLogVisible() {
		return nil
	}
	asked, ok := m.git.panel.WantedProjectFolder()
	if !ok {
		return nil
	}
	msg := gitProjectFolderMsg{owner: m.workspaces.switchGen.Load(), root: m.git.panel.Snapshot().RepositoryRoot, asked: asked}
	service := m.gitPanelService()
	return m.clientIOCommand(context.Background(), func(ctx context.Context) tea.Msg {
		ctx, cancel := context.WithTimeout(ctx, defaultSourceControlTimeout)
		defer cancel()
		port, err := gitPort[shellport.GitRevisionTree](service)
		if err == nil {
			msg.page, err = port.ListRevisionDirectory(ctx, asked)
		}
		msg.err = err
		return msg
	})
}

func (m *App) applyGitProjectFolder(msg gitProjectFolderMsg) {
	if m.git.panel == nil || msg.owner != m.workspaces.switchGen.Load() || msg.root != m.git.panel.Snapshot().RepositoryRoot {
		return
	}
	problem := ""
	if msg.err != nil {
		problem = gitReason(msg.err)
	}
	m.git.panel.SetProjectFolder(msg.asked, msg.page, problem)
	m.hostFor(gitpanel.HistoryID).MarkLayout()
}
