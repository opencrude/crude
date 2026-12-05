package viewmodel

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"crude/workspace/gitrepo"

	tea "charm.land/bubbletea/v2"

	"crude/core/shellport"
	"crude/tui/ui"
)

const gitFetchAllOverlay ui.OverlayID = "git-fetch-all"

func (m *App) confirmGitFetchAll(msg gitRepositoriesMsg) {
	m.confirmGitBatch(msg, false)
}

func (m *App) confirmGitBatch(msg gitRepositoriesMsg, update bool) {
	port, ok := m.ws.(shellport.GitRepositories)
	if !ok || msg.owner != m.workspaces.switchGen.Load() || m.overlayHost == nil {
		return
	}
	verb, title, detail := "Fetch", "Fetch all repositories", "Fetch does not change working files."
	if update {
		verb, title, detail = "Update", "Update all repositories", "Update clean branches from their upstream. Stop if a branch cannot fast-forward. Earlier updates remain."
	}
	frame := ui.BuildConfirmFrame(m.Theme, ui.ConfirmFrameSpec{
		Title: title, Question: fmt.Sprintf("%s %d repositories?", verb, len(msg.roots)),
		Detail: detail, Width: min(72, max(36, m.width-4)), FocusedIndex: 1,
		Buttons: []ui.ConfirmButtonSpec{{Label: verb, ActionID: ui.ConfirmActionYes}, {Label: "Cancel", ActionID: ui.ConfirmActionCancel}},
	})
	m.openOneShotConfirm(gitFetchAllOverlay, frame, func(index int) tea.Cmd {
		if index != 0 || msg.owner != m.workspaces.switchGen.Load() || msg.sequence != m.git.repositoryGen {
			return nil
		}
		if update && m.EditorState != nil {
			for _, tab := range m.EditorState.Tabs {
				if tab != nil && tab.Editor != nil && tab.Editor.Modified() {
					//nolint:staticcheck // The panel shows this sentence to the user.
					m.git.panel.SetError(errors.New("Save open files before updating repositories"))
					return nil
				}
			}
		}
		return m.runGitRemote(title, title+" complete", func(ctx context.Context, _ shellport.GitService) (gitrepo.SyncResult, error) {
			var failures []string
			var completed []string
			for _, root := range msg.roots {
				if err := ctx.Err(); err != nil {
					return gitrepo.SyncResult{}, err
				}
				service, err := port.ResolveGitRepository(root)
				if err == nil {
					if update {
						err = fastForwardGitRepository(ctx, service)
					} else {
						err = service.Fetch(ctx)
					}
				}
				if err != nil {
					if errors.Is(err, context.Canceled) && len(completed) == 0 {
						return gitrepo.SyncResult{}, err
					}
					failures = append(failures, root+": "+err.Error())
					if update {
						break
					}
				} else {
					completed = append(completed, root)
				}
			}
			if len(failures) != 0 {
				if len(completed) != 0 {
					failures = append(failures, "Completed: "+strings.Join(completed, ", "))
				}
				return gitrepo.SyncResult{}, errors.New(strings.Join(failures, "\n"))
			}
			return gitrepo.SyncResult{}, nil
		})
	})
}

func fastForwardGitRepository(ctx context.Context, service shellport.GitService) error {
	snapshot, err := service.Snapshot(ctx)
	if err != nil {
		return err
	}
	if len(snapshot.Changes) != 0 || snapshot.Operation != "" {
		return errors.New("finish Git operations and save or stash changes before updating")
	}
	remote, branch := "", ""
	for _, candidate := range snapshot.Remotes {
		if ref, ok := strings.CutPrefix(snapshot.Upstream, candidate+"/"); ok && len(candidate) > len(remote) {
			remote, branch = candidate, ref
		}
	}
	if remote == "" || branch == "" {
		return errors.New("Set an upstream branch before updating")
	}
	selected, ok := service.(shellport.GitRemoteSelection)
	if !ok {
		return errors.New("fast-forward update is unavailable")
	}
	result, err := selected.PullRemote(ctx, remote, branch, gitrepo.PullFastForward)
	if err == nil && len(result.Conflicts) != 0 {
		return errors.New("resolve Git conflicts before continuing")
	}
	return err
}
