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

const gitFetchAllOverlay ui.OverlayID = "git-fetch-all"

func (m *App) confirmGitFetchAll(msg gitRepositoriesMsg) {
	port, ok := m.ws.(shellport.GitRepositories)
	if !ok || msg.owner != m.workspaceSwitchGen.Load() || m.overlayHost == nil {
		return
	}
	frame := ui.BuildConfirmFrame(m.Theme, ui.ConfirmFrameSpec{
		Title: "Fetch all repositories", Question: fmt.Sprintf("Fetch from %d repositories?", len(msg.roots)),
		Detail: "Fetch does not change working files.", Width: min(72, max(36, m.width-4)), FocusedIndex: 1,
		Buttons: []ui.ConfirmButtonSpec{{Label: "Fetch", ActionID: ui.ConfirmActionYes}, {Label: "Cancel", ActionID: ui.ConfirmActionCancel}},
	})
	m.gitFetchAll = func(index int) tea.Cmd {
		if index < 0 {
			return nil
		}
		m.overlayHost.Close(gitFetchAllOverlay)
		if index != 0 || msg.owner != m.workspaceSwitchGen.Load() {
			return nil
		}
		return m.runGitRemote("Fetch all repositories", "Fetched all repositories", func(ctx context.Context, _ shellport.GitService) (workspace.GitSyncResult, error) {
			var failures []string
			for _, root := range msg.roots {
				if err := ctx.Err(); err != nil {
					return workspace.GitSyncResult{}, err
				}
				service, err := port.ResolveGitRepository(root)
				if err == nil {
					err = service.Fetch(ctx)
				}
				if err != nil {
					failures = append(failures, root+": "+err.Error())
				}
			}
			if len(failures) != 0 {
				return workspace.GitSyncResult{}, errors.New(strings.Join(failures, "\n"))
			}
			return workspace.GitSyncResult{}, nil
		})
	}
	m.openConfirmModal(gitFetchAllOverlay, frame, m.gitFetchAll, func() { m.gitFetchAll = nil })
}
