package viewmodel

import (
	"context"

	tea "charm.land/bubbletea/v2"

	"crude/core/shellport"
	"crude/tui/ui"
	"crude/workspace"
)

const gitWorktreeManageOverlay ui.OverlayID = "git-worktree-review"

type gitWorktreeManageReviewMsg struct {
	target    gitRefTarget
	port      shellport.GitWorktreeManagement
	selection workspace.GitWorktreeSelection
	review    workspace.GitWorktreeReview
	err       error
}

func (m *App) gitWorktreeManageRow(target gitRefTarget, tree workspace.GitWorktree, label string) ui.ContextMenuItem {
	row := ui.ContextMenuItem{Label: label, Detail: gitRefStashSubject(tree.Path), Disabled: true}
	port, ok := m.ws.(shellport.GitWorktreeManagement)
	if !ok || tree.Bare || tree.Path == target.root || tree.Prunable && (tree.Locked || tree.Detached || tree.Branch == "") {
		return row
	}
	row.Disabled = false
	row.Action = func() {
		if m.gitRefTargetCurrent(target) {
			m.openGitWorktreeRowActions(target, port, tree)
		}
	}
	return row
}

func (m *App) openGitWorktreeRowActions(target gitRefTarget, port shellport.GitWorktreeManagement, tree workspace.GitWorktree) {
	item := func(action workspace.GitWorktreeAction) ui.ContextMenuItem {
		copy, _ := gitWorktreeActionText(action)
		return ui.ContextMenuItem{Label: copy + "…", Action: func() {
			msg := gitWorktreeManageReviewMsg{target: target, port: port, selection: workspace.GitWorktreeSelection{Action: action, Path: tree.Path}}
			if action == workspace.GitWorktreeMove {
				m.promptGitHostPath(target, copy, "Enter a new folder path relative to the workspace.", "", func(path string) error {
					msg.selection.Destination = path
					m.readGitWorktreeManageReview(msg)
					return nil
				})
				return
			}
			m.readGitWorktreeManageReview(msg)
		}}
	}
	var items []ui.ContextMenuItem
	switch {
	case tree.Prunable:
		items = append(items, item(workspace.GitWorktreePrune))
	case tree.Locked:
		items = append(items, item(workspace.GitWorktreeUnlock))
	default:
		items = append(items, item(workspace.GitWorktreeMove), item(workspace.GitWorktreeLock))
		if !tree.Detached && tree.Branch != "" {
			items = append(items, item(workspace.GitWorktreeRemove))
		}
	}
	m.openGitPushMenu(gitRefStashSubject(tree.Path), items)
}

func (m *App) readGitWorktreeManageReview(msg gitWorktreeManageReviewMsg) {
	if !m.gitRefTargetCurrent(msg.target) {
		return
	}
	m.runDetachedAsyncCmd(m.clientIOCommand(context.Background(), func(ctx context.Context) tea.Msg {
		ctx, cancel := context.WithTimeout(ctx, defaultSourceControlTimeout)
		defer cancel()
		msg.review, msg.err = msg.port.ReviewGitWorktreeAction(ctx, msg.target.root, msg.selection)
		return msg
	}))
}

func (m *App) applyGitWorktreeManageReview(msg gitWorktreeManageReviewMsg) {
	if !m.gitRefTargetCurrent(msg.target) || m.overlayHost == nil || m.overlayHost.Top() != nil {
		return
	}
	if msg.err != nil {
		m.reportGitRefError(msg.err)
		return
	}
	if msg.review.Token == "" {
		return
	}
	label, summary := gitWorktreeActionText(msg.selection.Action)
	path := gitRefStashSubject(msg.review.Worktree.Path)
	detail := path
	if msg.review.Destination != "" {
		detail += "\nTo: " + gitRefStashSubject(msg.review.Destination)
	}
	severity := ui.ConfirmPromptQuestion
	actionID := ui.ConfirmActionYes
	if msg.selection.Action == workspace.GitWorktreeRemove || msg.selection.Action == workspace.GitWorktreePrune {
		severity = ui.ConfirmPromptWarning
		actionID = ui.ConfirmActionDiscard
	}
	frame := ui.BuildConfirmFrame(m.Theme, ui.ConfirmFrameSpec{
		Title: label, Question: label + "?", Detail: detail + "\n" + summary, Severity: severity,
		Width: min(72, max(36, m.width-4)), FocusedIndex: 1,
		Buttons: []ui.ConfirmButtonSpec{{Label: label, ActionID: actionID}, {Label: "Cancel", ActionID: ui.ConfirmActionCancel}},
	})
	m.gitWorktreeConfirm = func(index int) tea.Cmd {
		if index < 0 {
			return nil
		}
		m.overlayHost.Close(gitWorktreeManageOverlay)
		if index == 0 {
			err := m.runGitWorktreeMutation(msg.target, gitWorktreeActionNotice(msg.selection.Action), func(ctx context.Context, _ shellport.GitWorktreeActions) error {
				return msg.port.ApplyGitWorktreeAction(ctx, msg.target.root, msg.selection, msg.review.Token)
			})
			if err != nil {
				m.reportGitRefError(err)
			}
		}
		return nil
	}
	m.openConfirmModal(gitWorktreeManageOverlay, frame, m.gitWorktreeConfirm, func() { m.gitWorktreeConfirm = nil })
}

func gitWorktreeActionText(action workspace.GitWorktreeAction) (label, summary string) {
	switch action {
	case workspace.GitWorktreeMove:
		return "Move worktree", "The worktree and its files move to the new folder."
	case workspace.GitWorktreeRemove:
		return "Remove worktree", "This removes the clean checkout. Git keeps the branch and its commits."
	case workspace.GitWorktreeLock:
		return "Lock worktree", "Git will not move, remove, or prune this checkout while it is locked."
	case workspace.GitWorktreeUnlock:
		return "Unlock worktree", "Git can move or remove this checkout again."
	case workspace.GitWorktreePrune:
		return "Prune registration", "Git stops listing this missing checkout. No working files or branches are removed."
	}
	return "", ""
}

func gitWorktreeActionNotice(action workspace.GitWorktreeAction) string {
	switch action {
	case workspace.GitWorktreeMove:
		return "Moved worktree"
	case workspace.GitWorktreeRemove:
		return "Removed worktree"
	case workspace.GitWorktreeLock:
		return "Locked worktree"
	case workspace.GitWorktreeUnlock:
		return "Unlocked worktree"
	case workspace.GitWorktreePrune:
		return "Pruned worktree registration"
	}
	return "Updated worktree"
}
