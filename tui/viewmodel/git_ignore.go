package viewmodel

import (
	"context"
	"errors"
	"path/filepath"

	tea "charm.land/bubbletea/v2"

	"crude/core/shellport"
	"crude/tui/ui"
	"crude/workspace"
)

const gitIgnoreOverlay ui.OverlayID = "git-ignore-file"

type gitIgnoreMsg struct {
	target  gitRefTarget
	port    shellport.GitIgnoreRules
	preview workspace.GitIgnorePreview
	err     error
}

func (m *App) gitIgnoreItem(change workspace.GitChange) (ui.ContextMenuItem, bool) {
	port, ok := m.ws.(shellport.GitIgnoreRules)
	if !ok || change.Area != workspace.GitAreaUntracked || filepath.Base(change.Path) == ".gitignore" {
		return ui.ContextMenuItem{}, false
	}
	target := gitRefTarget{owner: m.workspaceSwitchGen.Load(), repositoryGen: m.gitRepositoryGen, root: m.gitPanel.Snapshot().RepositoryRoot}
	return ui.ContextMenuItem{Label: "Add to .gitignore…", Action: func() {
		if !m.gitRefTargetCurrent(target) {
			return
		}
		m.runDetachedAsyncCmd(m.clientIOCommand(context.Background(), func(ctx context.Context) tea.Msg {
			ctx, cancel := context.WithTimeout(ctx, defaultSourceControlTimeout)
			defer cancel()
			v, err := port.PreviewGitIgnore(ctx, target.root, change.Path)
			return gitIgnoreMsg{target, port, v, err}
		}))
	}}, true
}

func (m *App) applyGitIgnorePreview(msg gitIgnoreMsg) {
	if !m.gitRefTargetCurrent(msg.target) || m.overlayHost.Top() != nil {
		return
	}
	if msg.err != nil {
		m.reportGitRefError(msg.err)
		return
	}
	v := msg.preview
	if v.Root != msg.target.root || v.Token == "" {
		m.reportGitRefError(workspace.ErrGitReviewStale)
		return
	}
	frame := ui.BuildConfirmFrame(m.Theme, ui.ConfirmFrameSpec{Title: "Ignore untracked file", Question: "Add a rule to " + v.IgnoreFile + "?", Detail: v.Rule + "\nThe file stays on disk. Remove this line to show it again.", FocusedIndex: 1,
		Width: min(72, max(36, m.width-4)), Buttons: []ui.ConfirmButtonSpec{{Label: "Add rule", ActionID: ui.ConfirmActionYes}, {Label: "Cancel", ActionID: ui.ConfirmActionCancel}}})
	m.openOneShotConfirm(gitIgnoreOverlay, frame, func(index int) tea.Cmd {
		if index != 0 || !m.gitRefTargetCurrent(msg.target) {
			return nil
		}
		if m.gitDirtyEditor([]workspace.GitChange{{Path: v.IgnoreFile, AbsolutePath: filepath.Join(v.Root, filepath.FromSlash(v.IgnoreFile))}}) != "" {
			m.reportGitRefError(errors.New("save the open ignore file first"))
			return nil
		}
		return m.sourceControlMutation("Added rule to "+v.IgnoreFile, nil, func(ctx context.Context, _ shellport.GitService) error { return msg.port.ApplyGitIgnore(ctx, v) })
	})
}
