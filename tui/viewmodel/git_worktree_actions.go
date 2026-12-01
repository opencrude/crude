package viewmodel

import (
	"context"
	"errors"
	"strings"
	"unicode"

	tea "charm.land/bubbletea/v2"

	"crude/core/shellport"
	"crude/tui/ui"
	"crude/workspace"
)

const gitPatchConfirmOverlay ui.OverlayID = "git-apply-patch"

type gitWorktreeActionKind uint8

const (
	gitWorktreeList gitWorktreeActionKind = iota
	gitWorktreeFolder
	gitPatchChecked
)

type gitWorktreeActionMsg struct {
	target    gitRefTarget
	kind      gitWorktreeActionKind
	worktrees []workspace.GitWorktree
	branch    string
	path      string
	digest    string
	err       error
}

func (m *App) gitWorktreeMenuItems() []ui.ContextMenuItem {
	port, ok := m.ws.(shellport.GitRepositories)
	if !ok || m.gitPanel == nil {
		return nil
	}
	if _, ok := m.gitPanelService().(shellport.GitWorktreeActions); !ok {
		return nil
	}
	root := m.gitPanel.Snapshot().RepositoryRoot
	if root == "" {
		return nil
	}
	target := gitRefTarget{owner: m.workspaceSwitchGen.Load(), repositoryGen: m.gitRepositoryGen, root: root, port: port}
	return []ui.ContextMenuItem{
		{Label: "Worktrees…", Action: func() {
			m.readGitWorktreeAction(gitWorktreeActionMsg{target: target, kind: gitWorktreeList})
		}},
		{Label: "Export patch…", Action: func() { m.openGitPatchExport(target) }},
		{Label: "Apply patch…", Action: func() {
			m.promptGitHostPath(target, "Check patch", "Enter the patch file path relative to the workspace.", "", func(path string) error {
				m.readGitWorktreeAction(gitWorktreeActionMsg{target: target, kind: gitPatchChecked, path: path})
				return nil
			})
		}},
	}
}

func resolveGitWorktreeActions(target gitRefTarget) (shellport.GitWorktreeActions, error) {
	service, err := target.port.ResolveGitRepository(target.root)
	if err != nil {
		return nil, err
	}
	actions, ok := service.(shellport.GitWorktreeActions)
	if !ok {
		return nil, errors.New("Worktree and patch actions are unavailable for this repository.")
	}
	return actions, nil
}

func (m *App) readGitWorktreeAction(msg gitWorktreeActionMsg) {
	if !m.gitRefTargetCurrent(msg.target) {
		return
	}
	m.runDetachedAsyncCmd(m.clientIOCommand(context.Background(), func(ctx context.Context) tea.Msg {
		ctx, cancel := context.WithTimeout(ctx, defaultSourceControlTimeout)
		defer cancel()
		service, err := resolveGitWorktreeActions(msg.target)
		if err != nil {
			msg.err = err
			return msg
		}
		switch msg.kind {
		case gitWorktreeList:
			msg.worktrees, msg.err = service.ListWorktrees(ctx)
		case gitPatchChecked:
			msg.digest, msg.err = service.CheckPatchFile(ctx, msg.path)
		}
		return msg
	}))
}

func (m *App) applyGitWorktreeAction(msg gitWorktreeActionMsg) {
	if !m.gitRefTargetCurrent(msg.target) {
		return
	}
	if msg.err != nil {
		m.reportGitRefError(msg.err)
		return
	}
	switch msg.kind {
	case gitWorktreeList:
		m.openGitWorktreeList(msg)
	case gitWorktreeFolder:
		m.promptGitHostPath(msg.target, "Create worktree", "Enter a new folder path relative to the workspace.", "", func(path string) error {
			return m.runGitWorktreeMutation(msg.target, "Created worktree "+path, func(ctx context.Context, service shellport.GitWorktreeActions) error {
				_, err := service.CreateWorktree(ctx, msg.branch, path)
				return err
			})
		})
	case gitPatchChecked:
		m.confirmGitPatchApply(msg)
	}
}

func (m *App) openGitWorktreeList(msg gitWorktreeActionMsg) {
	items := []ui.ContextMenuItem{{Label: "Create worktree…", Action: func() {
		if !m.gitRefTargetCurrent(msg.target) {
			return
		}
		m.openTextPrompt(ui.TextPromptGeneric, "Create worktree", "Enter a new branch name. Git starts it at the current commit.", "", func(value string) error {
			name := strings.TrimSpace(value)
			if name == "" {
				return errors.New("Enter a new branch name.")
			}
			m.runDetachedAsyncCmd(func() tea.Msg {
				return gitWorktreeActionMsg{target: msg.target, kind: gitWorktreeFolder, branch: name}
			})
			return nil
		})
	}}}
	for index, tree := range msg.worktrees {
		label := tree.Branch
		switch {
		case tree.Bare:
			label = "Bare repository"
		case tree.Detached:
			label = "Detached: " + gitRefCommitDetail(tree.Head)
		case label == "":
			label = gitRefCommitDetail(tree.Head)
		}
		if tree.Locked {
			label += " (locked)"
		}
		if tree.Prunable {
			label += " (missing)"
		}
		if index == 0 {
			items = append(items, ui.ContextMenuItem{Label: label, Detail: gitRefStashSubject(tree.Path), Disabled: true})
			continue
		}
		items = append(items, m.gitWorktreeManageRow(msg.target, tree, label))
	}
	if len(msg.worktrees) == 0 {
		items = append(items, ui.ContextMenuItem{Label: "No registered worktrees", Disabled: true})
	}
	m.openGitPushMenu("Git worktrees", items)
}

func (m *App) openGitPatchExport(target gitRefTarget) {
	if !m.gitRefTargetCurrent(target) {
		return
	}
	item := func(label string, area workspace.GitChangeArea) ui.ContextMenuItem {
		return ui.ContextMenuItem{Label: label, Action: func() {
			m.promptGitHostPath(target, "Export patch", "Enter a new file path relative to the workspace.", "changes.patch", func(path string) error {
				return m.runGitWorktreeMutation(target, "Exported patch to "+path, func(ctx context.Context, service shellport.GitWorktreeActions) error {
					return service.ExportPatchFile(ctx, area, path)
				})
			})
		}}
	}
	m.openGitPushMenu("Export patch", []ui.ContextMenuItem{
		item("Staged changes", workspace.GitAreaStaged),
		item("Unstaged tracked changes", workspace.GitAreaWorking),
	})
}

func (m *App) promptGitHostPath(target gitRefTarget, title, prompt, initial string, submit func(string) error) {
	if !m.gitRefTargetCurrent(target) || m.overlayHost == nil {
		return
	}
	m.openTextPrompt(ui.TextPromptGeneric, title, prompt, initial, func(value string) error {
		if !m.gitRefTargetCurrent(target) {
			return errors.New("The repository changed. Open Git repositories and try again.")
		}
		if strings.TrimSpace(value) == "" || strings.IndexFunc(value, unicode.IsControl) >= 0 {
			return errors.New("Enter a path relative to the workspace.")
		}
		return submit(value)
	})
}

func (m *App) confirmGitPatchApply(msg gitWorktreeActionMsg) {
	if m.overlayHost == nil || msg.digest == "" {
		return
	}
	frame := ui.BuildConfirmFrame(m.Theme, ui.ConfirmFrameSpec{
		Title: "Apply patch", Question: "Apply this patch to the working files?",
		Detail: msg.path + "\nThe patch passed the check. Local History keeps a safety copy. Git does not stage the changes.",
		Width:  min(72, max(36, m.width-4)), FocusedIndex: 1,
		Buttons: []ui.ConfirmButtonSpec{{Label: "Apply patch", ActionID: ui.ConfirmActionYes}, {Label: "Cancel", ActionID: ui.ConfirmActionCancel}},
	})
	m.openConfirmModal(gitPatchConfirmOverlay, frame, func(index int) tea.Cmd {
		m.overlayHost.Close(gitPatchConfirmOverlay)
		if index == 0 {
			if err := m.runGitWorktreeMutation(msg.target, "Applied patch: "+msg.path, func(ctx context.Context, service shellport.GitWorktreeActions) error {
				_, err := service.ApplyPatchFile(ctx, msg.path, msg.digest)
				return err
			}); err != nil {
				m.reportGitRefError(err)
			}
		}
		return nil
	}, nil)
}

func (m *App) runGitWorktreeMutation(target gitRefTarget, notice string, run func(context.Context, shellport.GitWorktreeActions) error) error {
	if !m.gitRefTargetCurrent(target) {
		return errors.New("The repository changed. Open Git repositories and try again.")
	}
	if m.gitPanel.Writing() || m.gitPanel.RemoteBusy() != "" || m.gitReadsInFlight != 0 {
		return errors.New("Finish the current Git action and try again.")
	}
	m.runDetachedAsyncCmd(m.sourceControlMutation(notice, nil, func(ctx context.Context, _ shellport.GitService) error {
		if target.owner != m.workspaceSwitchGen.Load() {
			return context.Canceled
		}
		service, err := resolveGitWorktreeActions(target)
		if err != nil {
			return err
		}
		return run(ctx, service)
	}))
	return nil
}
