package viewmodel

import (
	"context"

	"crude/workspace/gitrepo"

	tea "charm.land/bubbletea/v2"

	"crude/core/shellport"
	"crude/tui/ui"
)

const gitWorktreeManageOverlay ui.OverlayID = "git-worktree-review"

type gitWorktreeManageReviewMsg struct {
	target    gitRefTarget
	port      shellport.GitWorktreeManagement
	selection gitrepo.WorktreeSelection
	review    gitrepo.WorktreeReview
	err       error
}

func (m *App) gitWorktreeManageRow(target gitRefTarget, tree gitrepo.Worktree, label string) ui.ContextMenuItem {
	row := ui.ContextMenuItem{Label: label, Detail: gitRefStashSubject(ui.ShortPath(tree.Path)), Disabled: true}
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

func (m *App) openGitWorktreeRowActions(target gitRefTarget, port shellport.GitWorktreeManagement, tree gitrepo.Worktree) {
	item := func(action gitrepo.WorktreeAction) ui.ContextMenuItem {
		copy, _ := gitWorktreeActionText(action)
		return ui.ContextMenuItem{Label: copy + "…", Action: func() {
			msg := gitWorktreeManageReviewMsg{target: target, port: port, selection: gitrepo.WorktreeSelection{Action: action, Path: tree.Path}}
			if action == gitrepo.WorktreeMove {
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
		items = append(items, item(gitrepo.WorktreePrune))
	case tree.Locked:
		items = append(items, item(gitrepo.WorktreeUnlock))
	default:
		items = append(items, item(gitrepo.WorktreeMove), item(gitrepo.WorktreeLock))
		if !tree.Detached && tree.Branch != "" {
			items = append(items, item(gitrepo.WorktreeRemove))
		}
	}
	if !tree.Prunable {
		items = append(items, m.placeItems(tree.Path, true)...)
	}
	m.openGitMenu(gitRefStashSubject(tree.Path), items)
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
	if !m.gitAnswer(m.gitRefTargetCurrent(msg.target), "Could not check the worktree", msg.err) {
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
	if msg.selection.Action == gitrepo.WorktreeRemove || msg.selection.Action == gitrepo.WorktreePrune {
		severity = ui.ConfirmPromptWarning
		actionID = ui.ConfirmActionDiscard
	}
	frame := ui.BuildConfirmFrame(m.Theme, ui.ConfirmFrameSpec{
		Title: label, Question: label + "?", Detail: detail + "\n" + summary, Severity: severity,
		Width: min(72, max(36, m.width-4)), FocusedIndex: 1,
		Buttons: []ui.ConfirmButtonSpec{{Label: label, ActionID: actionID}, {Label: "Cancel", ActionID: ui.ConfirmActionCancel}},
	})
	m.openOneShotConfirm(gitWorktreeManageOverlay, frame, func(index int) tea.Cmd {
		if index == 0 {
			err := m.runGitWorktreeMutation(msg.target, gitWorktreeActionNotice(msg.selection.Action), func(ctx context.Context, _ shellport.GitWorktreeActions) error {
				return msg.port.ApplyGitWorktreeAction(ctx, msg.target.root, msg.selection, msg.review.Token)
			})
			if err != nil {
				m.gitRefused("Could not change the worktree", err)
			}
		}
		return nil
	})
}

func gitWorktreeActionText(action gitrepo.WorktreeAction) (label, summary string) {
	switch action {
	case gitrepo.WorktreeMove:
		return "Move worktree", "The worktree and its files move to the new folder."
	case gitrepo.WorktreeRemove:
		return "Remove worktree", "This removes the clean checkout. Git keeps the branch and its commits."
	case gitrepo.WorktreeLock:
		return "Lock worktree", "Git will not move, remove, or prune this checkout while it is locked."
	case gitrepo.WorktreeUnlock:
		return "Unlock worktree", "Git can move or remove this checkout again."
	case gitrepo.WorktreePrune:
		return "Prune registration", "Git stops listing this missing checkout. No working files or branches are removed."
	}
	return "", ""
}

func gitWorktreeActionNotice(action gitrepo.WorktreeAction) string {
	switch action {
	case gitrepo.WorktreeMove:
		return "Moved worktree"
	case gitrepo.WorktreeRemove:
		return "Removed worktree"
	case gitrepo.WorktreeLock:
		return "Locked worktree"
	case gitrepo.WorktreeUnlock:
		return "Unlocked worktree"
	case gitrepo.WorktreePrune:
		return "Pruned worktree registration"
	}
	return "Updated worktree"
}
