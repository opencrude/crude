package viewmodel

import (
	"context"
	"errors"
	"path/filepath"

	"crude/workspace/gitrepo"

	tea "charm.land/bubbletea/v2"

	"crude/core/shellport"
	"crude/tui/ui"
)

const gitIgnoreOverlay ui.OverlayID = "git-ignore-file"

type gitIgnoreMsg struct {
	target  gitRefTarget
	port    shellport.GitIgnoreRules
	preview gitrepo.IgnorePreview
	err     error
}

func (m *App) gitIgnoreItem(change gitrepo.Change) (ui.ContextMenuItem, bool) {
	port, ok := m.ws.(shellport.GitIgnoreRules)
	if !ok || change.Area != gitrepo.AreaUntracked || filepath.Base(change.Path) == ".gitignore" {
		return ui.ContextMenuItem{}, false
	}
	target := gitRefTarget{owner: m.workspaces.switchGen.Load(), repositoryGen: m.git.repositoryGen, root: m.git.panel.Snapshot().RepositoryRoot}
	return ui.ContextMenuItem{Label: "Add to .gitignore…", Mark: m.menuMark(ui.HideIcon), Action: func() {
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
	if !m.gitAnswer(m.gitRefTargetCurrent(msg.target), "Could not ignore the file", msg.err) {
		return
	}
	v := msg.preview
	if v.Root != msg.target.root || v.Token == "" {
		m.gitRefused("Could not ignore the file", gitrepo.ErrReviewStale)
		return
	}
	frame := ui.BuildConfirmFrame(m.Theme, ui.ConfirmFrameSpec{Title: "Ignore untracked file", Question: "Add a rule to " + v.IgnoreFile + "?", Detail: v.Rule + "\nThe file stays on disk. Remove this line to show it again.", FocusedIndex: 1,
		Width: min(72, max(36, m.width-4)), Buttons: []ui.ConfirmButtonSpec{{Label: "Add rule", ActionID: ui.ConfirmActionYes}, {Label: "Cancel", ActionID: ui.ConfirmActionCancel}}})
	m.openOneShotConfirm(gitIgnoreOverlay, frame, func(index int) tea.Cmd {
		if index != 0 || !m.gitRefTargetCurrent(msg.target) {
			return nil
		}
		if m.gitDirtyEditor([]gitrepo.Change{{Path: v.IgnoreFile, AbsolutePath: filepath.Join(v.Root, filepath.FromSlash(v.IgnoreFile))}}) != "" {
			m.gitRefused("Could not ignore the file", errors.New("save the open ignore file first"))
			return nil
		}
		return m.sourceControlMutation("Added rule to "+v.IgnoreFile, nil, func(ctx context.Context, _ shellport.GitService) error { return msg.port.ApplyGitIgnore(ctx, v) })
	})
}
